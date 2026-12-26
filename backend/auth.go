package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

const tokenTTL = 30 * 24 * time.Hour // PWA no celular: sessão longa para não pedir login toda hora

type ctxKey struct{}

var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("dummy-password-timing"), bcrypt.DefaultCost)

type User struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Name     string `json:"name"`
	IsAdmin  bool   `json:"is_admin"`
	// MustChangePassword: primeiro acesso ou senha redefinida pelo admin.
	MustChangePassword bool `json:"must_change_password"`
}

type claims struct {
	jwt.RegisteredClaims
	Admin bool `json:"adm"`
}

func userFrom(r *http.Request) User { return r.Context().Value(ctxKey{}).(User) }

func (a *App) issueToken(u User) (string, time.Time, error) {
	exp := time.Now().Add(tokenTTL)
	c := claims{
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   u.Username,
			ExpiresAt: jwt.NewNumericDate(exp),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			Issuer:    "contador-estoque",
		},
		Admin: u.IsAdmin,
	}
	s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(a.jwtSecret)
	return s, exp, err
}

func (a *App) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || raw == "" {
			writeErr(w, 401, "não autenticado")
			return
		}
		var c claims
		_, err := jwt.ParseWithClaims(raw, &c, func(t *jwt.Token) (any, error) { return a.jwtSecret, nil },
			jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer("contador-estoque"), jwt.WithExpirationRequired())
		if err != nil {
			writeErr(w, 401, "sessão expirada, entre novamente")
			return
		}
		// Confere no banco: usuário removido perde acesso na hora.
		u, err := a.userByUsername(r.Context(), c.Subject)
		if err != nil {
			writeErr(w, 401, "usuário não encontrado")
			return
		}
		// Enquanto a senha provisória não for trocada, só libera ver o próprio usuário e trocar a senha.
		if u.MustChangePassword && r.URL.Path != "/api/me" && r.URL.Path != "/api/me/password" {
			writeErr(w, 403, "troque sua senha provisória para continuar")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, u)))
	})
}

func (a *App) requireAdmin(next http.Handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !userFrom(r).IsAdmin {
			writeErr(w, 403, "apenas administradores")
			return
		}
		next.ServeHTTP(w, r)
	}
}

func (a *App) userByUsername(ctx context.Context, username string) (User, error) {
	var u User
	err := a.db.QueryRow(ctx, `SELECT id, username, name, is_admin, must_change_password FROM users WHERE username=$1 AND active AND NOT is_service`, username).
		Scan(&u.ID, &u.Username, &u.Name, &u.IsAdmin, &u.MustChangePassword)
	return u, err
}

func (a *App) handleLogin(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	u, err := a.checkPassword(r, in.Username, in.Password)
	if err != nil {
		writeAPIErr(w, err)
		return
	}
	tok, exp, err := a.issueToken(u)
	if err != nil {
		writeErr(w, 500, "erro interno")
		return
	}
	writeJSON(w, 200, map[string]any{"token": tok, "expires_at": exp, "user": u})
}

// checkPassword confere usuário e senha, com o limite de tentativas por IP.
func (a *App) checkPassword(r *http.Request, username, password string) (User, error) {
	ip := clientIP(r)
	if !a.limiter.allow(ip) {
		return User{}, &apiError{429, "muitas tentativas, aguarde alguns minutos"}
	}
	username = strings.ToLower(strings.TrimSpace(username))
	var u User
	var hash string
	err := a.db.QueryRow(r.Context(), `SELECT id, username, name, is_admin, must_change_password, password_hash FROM users WHERE username=$1 AND active AND NOT is_service`, username).
		Scan(&u.ID, &u.Username, &u.Name, &u.IsAdmin, &u.MustChangePassword, &hash)
	if errors.Is(err, pgx.ErrNoRows) {
		// compara contra um hash fixo para não revelar se o usuário existe pelo tempo de resposta
		_ = bcrypt.CompareHashAndPassword(dummyHash, []byte(password))
		a.limiter.fail(ip)
		return User{}, &apiError{401, "usuário ou senha incorretos"}
	}
	if err != nil {
		return User{}, err
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		a.limiter.fail(ip)
		return User{}, &apiError{401, "usuário ou senha incorretos"}
	}
	a.limiter.reset(ip)
	return u, nil
}

func (a *App) handleMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, userFrom(r))
}

func (a *App) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if len(in.New) < 8 {
		writeErr(w, 400, "a nova senha precisa ter pelo menos 8 caracteres")
		return
	}
	if in.New == in.Current {
		writeErr(w, 400, "a nova senha precisa ser diferente da atual")
		return
	}
	u := userFrom(r)
	var hash string
	if err := a.db.QueryRow(r.Context(), `SELECT password_hash FROM users WHERE id=$1`, u.ID).Scan(&hash); err != nil {
		writeErr(w, 500, "erro interno")
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(in.Current)) != nil {
		writeErr(w, 400, "senha atual incorreta")
		return
	}
	newHash, _ := bcrypt.GenerateFromPassword([]byte(in.New), bcrypt.DefaultCost)
	if _, err := a.execAs(r, `UPDATE users SET password_hash=$1, must_change_password=FALSE WHERE id=$2`, string(newHash), u.ID); err != nil {
		writeErr(w, 500, "erro interno")
		return
	}
	u.MustChangePassword = false
	writeJSON(w, 200, u)
}

func clientIP(r *http.Request) string {
	// Atrás de proxy (Traefik/Coolify) o IP real vem no X-Forwarded-For.
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		return strings.TrimSpace(strings.Split(xff, ",")[0])
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// loginLimiter bloqueia um IP por 10 minutos após 8 senhas erradas.
type loginLimiter struct {
	mu   sync.Mutex
	hits map[string]*attempt
}

type attempt struct {
	count int
	until time.Time
	first time.Time
}

func newLoginLimiter() *loginLimiter { return &loginLimiter{hits: map[string]*attempt{}} }

func (l *loginLimiter) allow(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	a := l.hits[ip]
	return a == nil || time.Now().After(a.until)
}

func (l *loginLimiter) fail(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	a := l.hits[ip]
	if a == nil || now.Sub(a.first) > 10*time.Minute {
		a = &attempt{first: now}
		l.hits[ip] = a
	}
	a.count++
	if a.count >= 8 {
		a.until = now.Add(10 * time.Minute)
		a.count = 0
		a.first = now
	}
}

func (l *loginLimiter) reset(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.hits, ip)
}
