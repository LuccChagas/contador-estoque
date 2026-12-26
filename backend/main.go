package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type App struct {
	db        *pgxpool.Pool
	jwtSecret []byte
	loc       *time.Location
	limiter   *loginLimiter
	publicURL string // endereço público, ex.: https://estoque.devservice.com.br (vazio = deduz do pedido)
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func main() {
	ctx := context.Background()

	secret := os.Getenv("JWT_SECRET")
	if len(secret) < 32 {
		log.Fatal("JWT_SECRET precisa ter pelo menos 32 caracteres")
	}
	loc, err := time.LoadLocation(env("TZ_APP", "America/Sao_Paulo"))
	if err != nil {
		log.Fatalf("fuso horário inválido: %v", err)
	}

	db, err := connectDB(ctx, env("DATABASE_URL", "postgres://estoque:estoque@localhost:5432/estoque?sslmode=disable"))
	if err != nil {
		log.Fatalf("banco: %v", err)
	}
	defer db.Close()

	if err := migrate(ctx, db); err != nil {
		log.Fatalf("migração: %v", err)
	}
	if err := seedAdmin(ctx, db, env("ADMIN_USER", "admin"), os.Getenv("ADMIN_PASSWORD")); err != nil {
		log.Fatalf("admin: %v", err)
	}

	app := &App{db: db, jwtSecret: []byte(secret), loc: loc, limiter: newLoginLimiter(), publicURL: strings.TrimRight(os.Getenv("PUBLIC_URL"), "/")}

	srv := &http.Server{
		Addr:              ":" + env("PORT", "8080"),
		Handler:           app.routes(env("WEB_DIR", "../web")),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
	}

	go func() {
		log.Printf("ouvindo em %s", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatal(err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	shutdownCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
}

func (a *App) routes(webDir string) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("POST /api/auth/login", a.handleLogin)

	auth := func(h http.HandlerFunc) http.Handler { return a.requireAuth(h) }
	admin := func(h http.HandlerFunc) http.Handler { return a.requireAuth(a.requireAdmin(h)) }

	mux.Handle("GET /api/me", auth(a.handleMe))
	mux.Handle("PUT /api/me/password", auth(a.handleChangePassword))

	mux.Handle("GET /api/products", auth(a.handleListProducts))
	mux.Handle("POST /api/products", auth(a.handleCreateProduct))
	mux.Handle("PUT /api/products/{id}", auth(a.handleUpdateProduct))
	mux.Handle("DELETE /api/products/{id}", admin(a.handleArchiveProduct))
	mux.Handle("GET /api/products/archived", admin(a.handleListArchived))
	mux.Handle("POST /api/products/{id}/restore", admin(a.handleRestoreProduct))
	mux.Handle("POST /api/products/reorder", auth(a.handleReorderProducts))
	mux.Handle("POST /api/products/{id}/move", auth(a.handleMove))

	mux.Handle("GET /api/history", auth(a.handleHistory))
	mux.Handle("GET /api/audit", auth(a.handleAudit))
	mux.Handle("GET /api/snapshot", auth(a.handleSnapshot))

	mux.Handle("GET /api/users", admin(a.handleListUsers))
	mux.Handle("POST /api/users", admin(a.handleCreateUser))
	mux.Handle("DELETE /api/users/{id}", admin(a.handleDeleteUser))
	mux.Handle("POST /api/users/{id}/reactivate", admin(a.handleReactivateUser))
	mux.Handle("PUT /api/users/{id}/password", admin(a.handleResetUserPassword))

	mux.Handle("GET /api/integrations", admin(a.handleListIntegrations))
	mux.Handle("POST /api/integrations", admin(a.handleCreateIntegration))
	mux.Handle("DELETE /api/integrations/{id}", admin(a.handleRevokeIntegration))
	mux.Handle("DELETE /api/integrations/connections/{id}", admin(a.handleRevokeConnection))

	mux.Handle("/mcp", a.mcpHandler())
	a.oauthRoutes(mux)

	mux.Handle("/", staticHandler(webDir))

	return securityHeaders(mux)
}
