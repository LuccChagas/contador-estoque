package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// Níveis de acesso do MCP, do menor para o maior.
const (
	levelRead  = "leitura"  // só consulta
	levelWrite = "operacao" // consulta, movimenta, cadastra e edita
	levelAdmin = "admin"    // também remove (soft delete) e restaura produtos
)

var levelRank = map[string]int{levelRead: 1, levelWrite: 2, levelAdmin: 3}

const (
	apiKeyPrefix  = "est_"
	accessPrefix  = "esa_"
	refreshPrefix = "esr_"
)

// randomToken gera um segredo de 256 bits.
func randomToken(prefix string) string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // crypto/rand nunca devolve erro nas versões atuais do Go
	return prefix + base64.RawURLEncoding.EncodeToString(b)
}

// hashToken: os segredos têm 256 bits aleatórios, então SHA-256 simples basta (não são senhas).
func hashToken(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

type Integration struct {
	ID         int64      `json:"id"`
	Name       string     `json:"name"`
	Level      string     `json:"level"`
	KeyHint    string     `json:"key_hint"`
	CreatedBy  string     `json:"created_by"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	RevokedAt  *time.Time `json:"revoked_at"`
}

type Connection struct {
	ID         int64      `json:"id"`
	Client     string     `json:"client"`
	User       string     `json:"user"`
	Level      string     `json:"level"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
}

func (a *App) handleListIntegrations(w http.ResponseWriter, r *http.Request) {
	rows, err := a.db.Query(r.Context(), `
		SELECT k.id, k.name, k.level, k.key_hint, COALESCE(NULLIF(u.name,''), u.username), k.created_at, k.last_used_at, k.revoked_at
		FROM api_keys k JOIN users u ON u.id = k.created_by
		ORDER BY k.revoked_at IS NOT NULL, k.id`)
	if err != nil {
		writeErr(w, 500, "erro interno")
		return
	}
	keys, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Integration])
	if err != nil {
		writeErr(w, 500, "erro interno")
		return
	}
	rows, err = a.db.Query(r.Context(), `
		SELECT g.id, c.name, COALESCE(NULLIF(u.name,''), u.username), g.level, g.created_at, g.last_used_at
		FROM oauth_grants g JOIN oauth_clients c ON c.id = g.client_id JOIN users u ON u.id = g.user_id
		WHERE g.revoked_at IS NULL AND g.refresh_expires_at > now() ORDER BY g.id`)
	if err != nil {
		writeErr(w, 500, "erro interno")
		return
	}
	conns, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Connection])
	if err != nil {
		writeErr(w, 500, "erro interno")
		return
	}
	writeJSON(w, 200, map[string]any{"mcp_url": a.baseURL(r) + "/mcp", "keys": keys, "connections": conns})
}

func (a *App) handleCreateIntegration(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name  string `json:"name"`
		Level string `json:"level"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || utf8.RuneCountInString(in.Name) > 40 {
		writeErr(w, 400, "nome precisa ter entre 1 e 40 caracteres")
		return
	}
	if levelRank[in.Level] == 0 {
		writeErr(w, 400, "nível de acesso inválido")
		return
	}
	key := randomToken(apiKeyPrefix)
	ctx := r.Context()
	tx, err := a.beginAs(r)
	if err != nil {
		writeErr(w, 500, "erro interno")
		return
	}
	defer tx.Rollback(ctx)
	// Usuário de serviço: não entra pela tela ('!' não é um hash válido) e nunca é administrador do app.
	var uid int64
	username := "int-" + strings.ToLower(hashToken(key)[:10])
	if err := tx.QueryRow(ctx, `
		INSERT INTO users (username, name, password_hash, is_admin, must_change_password, is_service)
		VALUES ($1, $2, '!', FALSE, FALSE, TRUE) RETURNING id`, username, in.Name+" (integração)").Scan(&uid); err != nil {
		writeErr(w, 500, "erro interno")
		return
	}
	out := Integration{Name: in.Name, Level: in.Level, KeyHint: key[len(key)-4:], CreatedBy: userFrom(r).Name}
	if err := tx.QueryRow(ctx, `
		INSERT INTO api_keys (user_id, name, level, key_hash, key_hint, created_by) VALUES ($1,$2,$3,$4,$5,$6)
		RETURNING id, created_at`, uid, in.Name, in.Level, hashToken(key), out.KeyHint, userFrom(r).ID).Scan(&out.ID, &out.CreatedAt); err != nil {
		writeErr(w, 500, "erro interno")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, 500, "erro interno")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	// "key" só aparece nesta resposta.
	writeJSON(w, 201, map[string]any{"key": key, "mcp_url": a.baseURL(r) + "/mcp", "integration": out})
}

func (a *App) handleRevokeIntegration(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 400, "id inválido")
		return
	}
	tag, err := a.execAs(r, `
		WITH k AS (UPDATE api_keys SET revoked_at=now() WHERE id=$1 AND revoked_at IS NULL RETURNING user_id)
		UPDATE users SET active=FALSE FROM k WHERE users.id = k.user_id`, id)
	if err != nil {
		writeErr(w, 500, "erro interno")
		return
	}
	if tag.RowsAffected() == 0 {
		writeErr(w, 404, "integração não encontrada")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *App) handleRevokeConnection(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 400, "id inválido")
		return
	}
	tag, err := a.db.Exec(r.Context(), `UPDATE oauth_grants SET revoked_at=now() WHERE id=$1 AND revoked_at IS NULL`, id)
	if err != nil {
		writeErr(w, 500, "erro interno")
		return
	}
	if tag.RowsAffected() == 0 {
		writeErr(w, 404, "conexão não encontrada")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// principal é quem está chamando o MCP: um sistema (chave) ou uma pessoa (OAuth).
type principal struct {
	User  User
	Level string
}

var errBadToken = errors.New("chave inválida, revogada ou expirada")

// principalByToken confere no banco a cada chamada: revogar corta o acesso na hora.
func (a *App) principalByToken(ctx context.Context, token string) (principal, error) {
	var p principal
	var sql string
	switch {
	case strings.HasPrefix(token, apiKeyPrefix):
		sql = `SELECT u.id, u.username, u.name, u.is_admin, u.must_change_password, k.level, k.last_used_at
			FROM api_keys k JOIN users u ON u.id = k.user_id
			WHERE k.key_hash=$1 AND k.revoked_at IS NULL AND u.active`
	case strings.HasPrefix(token, accessPrefix):
		sql = `SELECT u.id, u.username, u.name, u.is_admin, u.must_change_password, g.level, g.last_used_at
			FROM oauth_grants g JOIN users u ON u.id = g.user_id
			WHERE g.access_hash=$1 AND g.revoked_at IS NULL AND g.access_expires_at > now() AND u.active AND NOT u.must_change_password`
	default:
		return p, errBadToken
	}
	hash := hashToken(token)
	var lastUsed *time.Time
	err := a.db.QueryRow(ctx, sql, hash).
		Scan(&p.User.ID, &p.User.Username, &p.User.Name, &p.User.IsAdmin, &p.User.MustChangePassword, &p.Level, &lastUsed)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, errBadToken
	}
	if err != nil {
		return p, err
	}
	isKey := strings.HasPrefix(token, apiKeyPrefix)
	// Pessoa que deixou de ser administradora perde o nível admin também no MCP.
	if !isKey && p.Level == levelAdmin && !p.User.IsAdmin {
		p.Level = levelWrite
	}
	if lastUsed == nil || time.Since(*lastUsed) > time.Minute {
		if isKey {
			_, _ = a.db.Exec(ctx, `UPDATE api_keys SET last_used_at=now() WHERE key_hash=$1`, hash)
		} else {
			_, _ = a.db.Exec(ctx, `UPDATE oauth_grants SET last_used_at=now() WHERE access_hash=$1`, hash)
		}
	}
	return p, nil
}
