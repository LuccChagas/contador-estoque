package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// OAuth 2.1 mínimo para o MCP: registro dinâmico de cliente, código com PKCE (S256) e refresh rotativo.
// É o que o Claude exige para conectar um servidor remoto. A pessoa entra com o login do estoque.

const (
	codeTTL        = 5 * time.Minute
	accessTTL      = time.Hour
	refreshTTL     = 90 * 24 * time.Hour
	refreshGrace   = time.Minute // resposta perdida na rede: o refresh anterior ainda vale por 1 minuto
	maxOAuthClient = 1000
)

var scopeOf = map[string]string{levelRead: "estoque:leitura", levelWrite: "estoque:operacao", levelAdmin: "estoque:admin"}

func (a *App) baseURL(r *http.Request) string {
	if a.publicURL != "" {
		return a.publicURL
	}
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func (a *App) oauthRoutes(mux *http.ServeMux) {
	resource := publicJSON(func(r *http.Request) any {
		b := a.baseURL(r)
		return map[string]any{
			"resource":                 b + "/mcp",
			"resource_name":            "Estoque Refrigério",
			"authorization_servers":    []string{b},
			"bearer_methods_supported": []string{"header"},
			"scopes_supported":         []string{scopeOf[levelRead], scopeOf[levelWrite], scopeOf[levelAdmin]},
		}
	})
	mux.Handle("/.well-known/oauth-protected-resource", resource)
	mux.Handle("/.well-known/oauth-protected-resource/mcp", resource)
	mux.Handle("/.well-known/oauth-authorization-server", publicJSON(func(r *http.Request) any {
		b := a.baseURL(r)
		return map[string]any{
			"issuer":                                         b,
			"authorization_endpoint":                         b + "/oauth/authorize",
			"token_endpoint":                                 b + "/oauth/token",
			"registration_endpoint":                          b + "/oauth/register",
			"response_types_supported":                       []string{"code"},
			"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
			"token_endpoint_auth_methods_supported":          []string{"none"},
			"code_challenge_methods_supported":               []string{"S256"},
			"scopes_supported":                               []string{scopeOf[levelRead], scopeOf[levelWrite], scopeOf[levelAdmin]},
			"authorization_response_iss_parameter_supported": true,
		}
	}))
	mux.HandleFunc("POST /oauth/register", a.handleOAuthRegister)
	mux.HandleFunc("GET /oauth/authorize", a.handleAuthorizePage)
	mux.HandleFunc("POST /oauth/authorize", a.handleAuthorizeSubmit)
	mux.HandleFunc("POST /oauth/token", a.handleOAuthToken)
	// Sem isto o frontend responderia index.html com 200 e confundiria os clientes na descoberta.
	notFound := func(w http.ResponseWriter, r *http.Request) { writeErr(w, 404, "rota não encontrada") }
	mux.HandleFunc("/.well-known/", notFound)
	mux.HandleFunc("/oauth/", notFound)
}

func publicJSON(f func(*http.Request) any) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "*")
		switch r.Method {
		case http.MethodOptions:
			w.WriteHeader(204)
		case http.MethodGet, http.MethodHead:
			writeJSON(w, 200, f(r))
		default:
			writeErr(w, 405, "método não permitido")
		}
	})
}

func oauthErr(w http.ResponseWriter, status int, code, desc string) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, status, map[string]string{"error": code, "error_description": desc})
}

func isLoopback(u *url.URL) bool {
	h := u.Hostname()
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

func validRedirect(s string) bool {
	u, err := url.Parse(s)
	if err != nil || len(s) > 500 || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return false
	}
	return u.Scheme == "https" || (u.Scheme == "http" && isLoopback(u))
}

// redirectAllowed exige igualdade exata. Em endereços locais a porta é livre (RFC 8252), como o Claude Code usa.
func redirectAllowed(registered []string, got string) bool {
	if !validRedirect(got) {
		return false
	}
	g, _ := url.Parse(got)
	for _, s := range registered {
		if s == got {
			return true
		}
		u, err := url.Parse(s)
		if err == nil && u.Scheme == "http" && g.Scheme == "http" && isLoopback(u) &&
			u.Hostname() == g.Hostname() && u.EscapedPath() == g.EscapedPath() && u.RawQuery == g.RawQuery {
			return true
		}
	}
	return false
}

func (a *App) handleOAuthRegister(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ClientName   string   `json:"client_name"`
		RedirectURIs []string `json:"redirect_uris"`
	}
	// não usa readJSON: clientes mandam outros campos do RFC 7591, que devem ser ignorados
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
		oauthErr(w, 400, "invalid_client_metadata", "JSON inválido")
		return
	}
	if len(in.RedirectURIs) == 0 || len(in.RedirectURIs) > 10 {
		oauthErr(w, 400, "invalid_redirect_uri", "informe de 1 a 10 redirect_uris")
		return
	}
	for _, u := range in.RedirectURIs {
		if !validRedirect(u) {
			oauthErr(w, 400, "invalid_redirect_uri", "use https, ou http em localhost")
			return
		}
	}
	name := strings.TrimSpace(in.ClientName)
	if name == "" || !utf8.ValidString(name) {
		name = "Aplicativo sem nome"
	}
	if rs := []rune(name); len(rs) > 60 {
		name = string(rs[:60])
	}
	ctx := r.Context()
	// O registro é aberto: limpa quem se registrou e nunca foi autorizado, e limita o total.
	if _, err := a.db.Exec(ctx, `DELETE FROM oauth_clients c WHERE created_at < now() - interval '1 day'
		AND NOT EXISTS (SELECT 1 FROM oauth_grants g WHERE g.client_id = c.id)`); err != nil {
		oauthErr(w, 500, "server_error", "erro interno")
		return
	}
	id := randomToken("")
	tag, err := a.db.Exec(ctx, `INSERT INTO oauth_clients (id, name, redirect_uris)
		SELECT $1, $2, $3 WHERE (SELECT count(*) FROM oauth_clients) < $4`, id, name, in.RedirectURIs, maxOAuthClient)
	if err != nil {
		oauthErr(w, 500, "server_error", "erro interno")
		return
	}
	if tag.RowsAffected() == 0 {
		oauthErr(w, 503, "temporarily_unavailable", "muitos registros pendentes, tente mais tarde")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 201, map[string]any{
		"client_id":                  id,
		"client_id_issued_at":        time.Now().Unix(),
		"client_name":                name,
		"redirect_uris":              in.RedirectURIs,
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
	})
}

type authRequest struct {
	ClientID, RedirectURI, State, Challenge, Resource string
	ClientName, RedirectHost                          string
	Loopback                                          bool
	Username, Error                                   string // tela
}

var challengeRe = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

// parseAuthRequest valida o pedido. Se o cliente ou o redirect não conferem, mostra o erro na tela
// e nunca redireciona. Os demais erros voltam para o cliente.
func (a *App) parseAuthRequest(w http.ResponseWriter, r *http.Request, v url.Values) (*authRequest, bool) {
	q := &authRequest{ClientID: v.Get("client_id"), RedirectURI: v.Get("redirect_uri"), State: v.Get("state"),
		Challenge: v.Get("code_challenge"), Resource: v.Get("resource")}
	var uris []string
	err := a.db.QueryRow(r.Context(), `SELECT name, redirect_uris FROM oauth_clients WHERE id=$1`, q.ClientID).Scan(&q.ClientName, &uris)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		renderAuth(w, 500, &authRequest{Error: "Erro interno, tente de novo."})
		return nil, false
	}
	if err != nil || !redirectAllowed(uris, q.RedirectURI) {
		renderAuth(w, 400, &authRequest{Error: "Pedido de conexão inválido ou antigo. Remova e adicione o conector de novo no aplicativo."})
		return nil, false
	}
	u, _ := url.Parse(q.RedirectURI)
	q.RedirectHost, q.Loopback = u.Host, isLoopback(u)
	switch {
	case v.Get("response_type") != "code":
		a.redirectBack(w, r, q, url.Values{"error": {"unsupported_response_type"}})
	case v.Get("code_challenge_method") != "S256" || !challengeRe.MatchString(q.Challenge):
		a.redirectBack(w, r, q, url.Values{"error": {"invalid_request"}, "error_description": {"PKCE S256 obrigatorio"}})
	case !a.resourceOK(r, q.Resource):
		a.redirectBack(w, r, q, url.Values{"error": {"invalid_target"}})
	default:
		return q, true
	}
	return nil, false
}

func (a *App) resourceOK(r *http.Request, res string) bool {
	res = strings.TrimRight(res, "/")
	return res == "" || res == a.baseURL(r) || res == a.baseURL(r)+"/mcp"
}

func (a *App) redirectBack(w http.ResponseWriter, r *http.Request, q *authRequest, extra url.Values) {
	u, _ := url.Parse(q.RedirectURI)
	v := u.Query()
	for k := range extra {
		v.Set(k, extra.Get(k))
	}
	if q.State != "" {
		v.Set("state", q.State)
	}
	v.Set("iss", a.baseURL(r))
	u.RawQuery = v.Encode()
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, u.String(), http.StatusSeeOther)
}

func (a *App) handleAuthorizePage(w http.ResponseWriter, r *http.Request) {
	if q, ok := a.parseAuthRequest(w, r, r.URL.Query()); ok {
		renderAuth(w, 200, q)
	}
}

func (a *App) handleAuthorizeSubmit(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		renderAuth(w, 400, &authRequest{Error: "Pedido inválido."})
		return
	}
	q, ok := a.parseAuthRequest(w, r, r.PostForm)
	if !ok {
		return
	}
	if r.PostForm.Get("action") == "deny" {
		a.redirectBack(w, r, q, url.Values{"error": {"access_denied"}})
		return
	}
	q.Username = r.PostForm.Get("username")
	fail := func(status int, msg string) {
		q.Error = msg
		renderAuth(w, status, q)
	}
	level := r.PostForm.Get("level")
	if levelRank[level] == 0 {
		fail(400, "Escolha o que o aplicativo pode fazer.")
		return
	}
	u, err := a.checkPassword(r, q.Username, r.PostForm.Get("password"))
	if err != nil {
		var ae *apiError
		if errors.As(err, &ae) {
			fail(ae.status, ae.msg)
		} else {
			fail(500, "erro interno")
		}
		return
	}
	if u.MustChangePassword {
		fail(403, "Entre no app do estoque e crie sua senha antes de conectar.")
		return
	}
	if level == levelAdmin && !u.IsAdmin {
		fail(403, "Só administradores podem liberar a remoção de produtos. Escolha outra opção.")
		return
	}
	ctx := r.Context()
	code := randomToken("")
	_, _ = a.db.Exec(ctx, `DELETE FROM oauth_codes WHERE expires_at < now()`)
	if _, err := a.db.Exec(ctx, `INSERT INTO oauth_codes (code_hash, client_id, user_id, redirect_uri, code_challenge, level, expires_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`, hashToken(code), q.ClientID, u.ID, q.RedirectURI, q.Challenge, level, time.Now().Add(codeTTL)); err != nil {
		fail(500, "erro interno")
		return
	}
	a.redirectBack(w, r, q, url.Values{"code": {code}})
}

func (a *App) handleOAuthToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		oauthErr(w, 400, "invalid_request", "formulário inválido")
		return
	}
	f := r.PostForm
	if !a.resourceOK(r, f.Get("resource")) {
		oauthErr(w, 400, "invalid_target", "resource desconhecido")
		return
	}
	switch f.Get("grant_type") {
	case "authorization_code":
		a.exchangeCode(w, r, f)
	case "refresh_token":
		a.refreshGrant(w, r, f)
	default:
		oauthErr(w, 400, "unsupported_grant_type", "use authorization_code ou refresh_token")
	}
}

func (a *App) exchangeCode(w http.ResponseWriter, r *http.Request, f url.Values) {
	ctx := r.Context()
	var clientID, redirectURI, challenge, level string
	var userID int64
	// DELETE ... RETURNING: o código vale uma vez só, mesmo com pedidos simultâneos.
	err := a.db.QueryRow(ctx, `DELETE FROM oauth_codes WHERE code_hash=$1 AND expires_at > now()
		RETURNING client_id, user_id, redirect_uri, code_challenge, level`, hashToken(f.Get("code"))).
		Scan(&clientID, &userID, &redirectURI, &challenge, &level)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		oauthErr(w, 500, "server_error", "erro interno")
		return
	}
	sum := sha256.Sum256([]byte(f.Get("code_verifier")))
	got := base64.RawURLEncoding.EncodeToString(sum[:])
	if err != nil || clientID != f.Get("client_id") || redirectURI != f.Get("redirect_uri") ||
		subtle.ConstantTimeCompare([]byte(got), []byte(challenge)) != 1 {
		oauthErr(w, 400, "invalid_grant", "código inválido ou expirado")
		return
	}
	access, refresh := randomToken(accessPrefix), randomToken(refreshPrefix)
	if _, err := a.db.Exec(ctx, `INSERT INTO oauth_grants (client_id, user_id, level, access_hash, access_expires_at, refresh_hash, refresh_expires_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`, clientID, userID, level, hashToken(access), time.Now().Add(accessTTL), hashToken(refresh), time.Now().Add(refreshTTL)); err != nil {
		oauthErr(w, 500, "server_error", "erro interno")
		return
	}
	writeTokens(w, access, refresh, level)
}

func (a *App) refreshGrant(w http.ResponseWriter, r *http.Request, f url.Values) {
	ctx := r.Context()
	internal := func() { oauthErr(w, 500, "server_error", "erro interno") }
	invalid := func() { oauthErr(w, 400, "invalid_grant", "conexão expirada ou revogada, conecte de novo") }
	tx, err := a.db.Begin(ctx)
	if err != nil {
		internal()
		return
	}
	defer tx.Rollback(ctx)
	old := hashToken(f.Get("refresh_token"))
	var id int64
	var level string
	var current, inGrace bool
	err = tx.QueryRow(ctx, `
		SELECT g.id, g.level, g.refresh_hash = $1, g.rotated_at > now() - $3::interval
		FROM oauth_grants g JOIN users u ON u.id = g.user_id
		WHERE (g.refresh_hash = $1 OR g.prev_refresh_hash = $1) AND g.client_id = $2
		  AND g.revoked_at IS NULL AND g.refresh_expires_at > now() AND u.active AND NOT u.must_change_password
		FOR UPDATE OF g`, old, f.Get("client_id"), refreshGrace).Scan(&id, &level, &current, &inGrace)
	if errors.Is(err, pgx.ErrNoRows) {
		invalid()
		return
	}
	if err != nil {
		internal()
		return
	}
	if !current && !inGrace {
		// Refresh antigo reapareceu: pode ter sido roubado. Derruba a conexão inteira.
		if _, err := tx.Exec(ctx, `UPDATE oauth_grants SET revoked_at=now() WHERE id=$1`, id); err != nil || tx.Commit(ctx) != nil {
			internal()
			return
		}
		invalid()
		return
	}
	access, refresh := randomToken(accessPrefix), randomToken(refreshPrefix)
	if _, err := tx.Exec(ctx, `UPDATE oauth_grants SET access_hash=$2, access_expires_at=$3, prev_refresh_hash=refresh_hash,
		refresh_hash=$4, refresh_expires_at=$5, rotated_at=now() WHERE id=$1`,
		id, hashToken(access), time.Now().Add(accessTTL), hashToken(refresh), time.Now().Add(refreshTTL)); err != nil || tx.Commit(ctx) != nil {
		internal()
		return
	}
	writeTokens(w, access, refresh, level)
}

func writeTokens(w http.ResponseWriter, access, refresh, level string) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{
		"access_token": access, "token_type": "Bearer", "expires_in": int(accessTTL.Seconds()),
		"refresh_token": refresh, "scope": scopeOf[level],
	})
}

func renderAuth(w http.ResponseWriter, status int, q *authRequest) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := authPage.Execute(w, q); err != nil {
		log.Printf("tela de autorização: %v", err)
	}
}

// Sem JavaScript; usa o app.css para seguir a identidade da Refrigério.
var authPage = template.Must(template.New("auth").Parse(`<!doctype html>
<html lang="pt-BR">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
  <title>Conectar ao Estoque</title>
  <meta name="theme-color" content="#032146">
  <meta name="color-scheme" content="dark">
  <link rel="icon" type="image/png" sizes="192x192" href="/icons/icon-192.png">
  <link rel="stylesheet" href="/app.css">
</head>
<body>
  <main class="login">
    <div class="login-top">
      <div class="logo-slot"><p class="wordmark">Refrigério</p></div>
      <span class="tag-para"><span>Controle de estoque</span></span>
    </div>
    <div class="login-side">
      <form class="login-card" method="post" action="/oauth/authorize">
        <h1 class="title-x">Conectar<em>ao estoque</em></h1>
        {{if .ClientID}}
        <p class="muted"><b>{{.ClientName}}</b> quer usar o estoque em seu nome. Depois de autorizar, você volta para <b>{{.RedirectHost}}</b>.</p>
        {{if .Loopback}}<p class="muted">Esse endereço é um programa neste computador. Só continue se foi você que iniciou a conexão.</p>{{end}}
        <input type="hidden" name="response_type" value="code">
        <input type="hidden" name="code_challenge_method" value="S256">
        <input type="hidden" name="client_id" value="{{.ClientID}}">
        <input type="hidden" name="redirect_uri" value="{{.RedirectURI}}">
        <input type="hidden" name="state" value="{{.State}}">
        <input type="hidden" name="code_challenge" value="{{.Challenge}}">
        <input type="hidden" name="resource" value="{{.Resource}}">
        <label>O que ele pode fazer
          <select name="level">
            <option value="leitura">Só consultar</option>
            <option value="operacao" selected>Consultar e movimentar</option>
            <option value="admin">Tudo, inclusive remover produtos</option>
          </select>
        </label>
        <label>Usuário
          <input name="username" value="{{.Username}}" autocomplete="username" autocapitalize="none" autocorrect="off" required>
        </label>
        <label>Senha
          <input name="password" type="password" autocomplete="current-password" required>
        </label>
        {{if .Error}}<p class="error" role="alert">{{.Error}}</p>{{end}}
        <button class="btn primary block" type="submit" name="action" value="allow">Autorizar</button>
        <button class="btn ghost block" type="submit" name="action" value="deny" formnovalidate>Cancelar</button>
        {{else}}<p class="error" role="alert">{{.Error}}</p>{{end}}
      </form>
    </div>
  </main>
</body>
</html>
`))
