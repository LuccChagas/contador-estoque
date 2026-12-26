package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/crypto/bcrypt"
)

// Teste de ponta a ponta: servidor HTTP real, Postgres real e o cliente MCP oficial.
// Precisa de um banco VAZIO e descartável em TEST_DATABASE_URL.

type env2e struct {
	t   *testing.T
	app *App
	srv *httptest.Server
}

func setup(t *testing.T) *env2e {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("defina TEST_DATABASE_URL com um banco descartável")
	}
	ctx := context.Background()
	// cada teste usa um schema próprio
	admin, err := pgxpool.New(ctx, dsn)
	must(t, err)
	schema := "t_" + hashToken(randomToken(""))[:12]
	_, err = admin.Exec(ctx, `CREATE SCHEMA `+schema)
	must(t, err)
	cfg, err := pgxpool.ParseConfig(dsn)
	must(t, err)
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	must(t, err)
	must(t, migrate(ctx, db))
	hash, _ := bcrypt.GenerateFromPassword([]byte("senha-teste"), bcrypt.MinCost)
	_, err = db.Exec(ctx, `INSERT INTO users (username, name, password_hash, is_admin, must_change_password)
		VALUES ('admin','Luccas',$1,TRUE,FALSE), ('paulinha','Paulinha',$1,FALSE,FALSE), ('nova','Nova',$1,FALSE,TRUE)`, string(hash))
	must(t, err)
	loc, _ := time.LoadLocation("America/Sao_Paulo")
	app := &App{db: db, jwtSecret: []byte(strings.Repeat("x", 32)), loc: loc, limiter: newLoginLimiter()}
	srv := httptest.NewServer(app.routes("../web"))
	t.Cleanup(func() {
		srv.Close()
		db.Close()
		_, _ = admin.Exec(ctx, `DROP SCHEMA `+schema+` CASCADE`)
		admin.Close()
	})
	return &env2e{t, app, srv}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (e *env2e) api(user, method, path, body string) (int, map[string]any) {
	e.t.Helper()
	u, err := e.app.userByUsername(context.Background(), user)
	must(e.t, err)
	tok, _, _ := e.app.issueToken(u)
	req, _ := http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	res, err := http.DefaultClient.Do(req)
	must(e.t, err)
	defer res.Body.Close()
	out := map[string]any{}
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func (e *env2e) key(name, level string) string {
	e.t.Helper()
	st, r := e.api("admin", "POST", "/api/integrations", `{"name":"`+name+`","level":"`+level+`"}`)
	if st != 201 {
		e.t.Fatalf("criar chave: %d %v", st, r)
	}
	return r["key"].(string)
}

type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

func (e *env2e) connect(token string) (*mcp.ClientSession, error) {
	c := mcp.NewClient(&mcp.Implementation{Name: "teste", Version: "1"}, nil)
	return c.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint: e.srv.URL + "/mcp", HTTPClient: &http.Client{Transport: bearer(token)}, DisableStandaloneSSE: true}, nil)
}

func (e *env2e) session(token string) *mcp.ClientSession {
	e.t.Helper()
	s, err := e.connect(token)
	must(e.t, err)
	e.t.Cleanup(func() { s.Close() })
	return s
}

// call devolve o resultado estruturado, ou o texto do erro da ferramenta.
func call(t *testing.T, s *mcp.ClientSession, name string, args map[string]any) (map[string]any, string) {
	t.Helper()
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return nil, err.Error()
	}
	if res.IsError {
		return nil, res.Content[0].(*mcp.TextContent).Text
	}
	b, _ := json.Marshal(res.StructuredContent)
	out := map[string]any{}
	must(t, json.Unmarshal(b, &out))
	return out, ""
}

func ok(t *testing.T, s *mcp.ClientSession, name string, args map[string]any) map[string]any {
	t.Helper()
	out, e := call(t, s, name, args)
	if e != "" {
		t.Fatalf("%s: %s", name, e)
	}
	return out
}

func denied(t *testing.T, s *mcp.ClientSession, name string, args map[string]any, want string) {
	t.Helper()
	_, e := call(t, s, name, args)
	if !strings.Contains(e, want) || e == "" {
		t.Fatalf("%s: esperava erro com %q, veio %q", name, want, e)
	}
}

func item(name string, q int) map[string]any { return map[string]any{"produto": name, "quantidade": q} }
func items(ref string, list ...map[string]any) map[string]any {
	m := map[string]any{"itens": list}
	if ref != "" {
		m["referencia"] = ref
	}
	return m
}

func (e *env2e) qty(name string) (n int) {
	must(e.t, e.app.db.QueryRow(context.Background(), `SELECT quantity FROM products WHERE name=$1`, name).Scan(&n))
	return
}

func TestMCPFerramentas(t *testing.T) {
	e := setup(t)
	s := e.session(e.key("UaiZap", levelAdmin))

	ok(t, s, "cadastrar_produto", map[string]any{"nome": "Gelo 5kg", "unidade": "pct", "estoque_inicial": 50, "alerta_minimo": 10})
	ok(t, s, "cadastrar_produto", map[string]any{"nome": "Açaí 10L", "estoque_inicial": 5})
	denied(t, s, "cadastrar_produto", map[string]any{"nome": "gelo  5KG"}, "já existe")

	// nome sem acento e com caixa diferente
	r := ok(t, s, "registrar_saida", items("pedido-1", item("GELO 5kg", 42), item("acai 10l", 2)))
	if first := r["itens"].([]any)[0].(map[string]any); first["saldo_atual"] != 8.0 || first["estoque_baixo"] != true || r["ja_processado"] != false {
		t.Fatalf("saída: %v", r)
	}
	// repetição não movimenta; referência reaproveitada com outros itens é recusada
	if r = ok(t, s, "registrar_saida", items("pedido-1", item("GELO 5kg", 42), item("acai 10l", 2))); r["ja_processado"] != true {
		t.Fatalf("repetição: %v", r)
	}
	denied(t, s, "registrar_saida", items("pedido-1", item("Gelo 5kg", 1)), "já foi usada")
	// lote é tudo ou nada, e a referência recusada pode ser tentada de novo
	denied(t, s, "registrar_saida", items("pedido-2", item("Gelo 5kg", 3), item("Açaí 10L", 9)), "só há 3")
	if e.qty("Gelo 5kg") != 8 || e.qty("Açaí 10L") != 3 {
		t.Fatal("lote recusado alterou o estoque")
	}
	ok(t, s, "registrar_saida", items("pedido-2", item("Gelo 5kg", 3)))
	denied(t, s, "registrar_saida", items("", item("Gelo", 1)), "não encontrado")
	denied(t, s, "registrar_saida", items("", item("Gelo 5kg", 1), item("gelo 5kg", 1)), "mais de uma vez")
	denied(t, s, "registrar_entrada", items("", item("Gelo 5kg", 0)), "maior que zero")
	denied(t, s, "registrar_entrada", items("", item("Gelo 5kg", -5)), "maior que zero")
	ok(t, s, "registrar_entrada", items("", item("Gelo 5kg", 20)))
	ok(t, s, "ajustar_contagem", items("", item("Gelo 5kg", 0), item("Açaí 10L", 7)))
	if e.qty("Gelo 5kg") != 0 || e.qty("Açaí 10L") != 7 {
		t.Fatal("ajuste errado")
	}

	if l := ok(t, s, "listar_produtos", map[string]any{"estoque_baixo": true})["produtos"].([]any); len(l) != 1 {
		t.Fatalf("estoque baixo: %v", l)
	}
	h := ok(t, s, "consultar_historico", map[string]any{"agrupar": "none"})
	b, _ := json.Marshal(h)
	for _, want := range []string{"UaiZap (integração)", "[pedido-1]", "-03:00"} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("histórico sem %q: %s", want, b)
		}
	}
	if len(h["lancamentos"].([]any)) != 8 {
		t.Fatalf("esperava 8 movimentos: %s", b)
	}
	if h = ok(t, s, "consultar_historico", map[string]any{"agrupar": "none", "limite": 2}); h["cortado"] != true || len(h["lancamentos"].([]any)) != 2 {
		t.Fatal("limite do histórico")
	}
	denied(t, s, "consultar_historico", map[string]any{"de": "ontem"}, "data inválida")
	today := time.Now().In(e.app.loc).Format("2006-01-02")
	if l := ok(t, s, "estoque_em_data", map[string]any{"em": today})["produtos"].([]any); len(l) != 2 {
		t.Fatalf("snapshot: %v", l)
	}

	ok(t, s, "editar_produto", map[string]any{"produto": "Gelo 5kg", "novo_nome": "Gelo 5 kg", "remover_alerta": true})
	ids := []int64{}
	rows, _ := e.app.db.Query(context.Background(), `SELECT id FROM products ORDER BY id DESC`)
	for rows.Next() {
		var id int64
		_ = rows.Scan(&id)
		ids = append(ids, id)
	}
	ok(t, s, "reordenar_produtos", map[string]any{"produto_ids": ids})
	denied(t, s, "reordenar_produtos", map[string]any{"produto_ids": ids[:1]}, "faltou")
	ok(t, s, "remover_produto", map[string]any{"produto": "Gelo 5 kg"})
	denied(t, s, "registrar_entrada", items("", item("Gelo 5 kg", 1)), "não encontrado")
	rem := ok(t, s, "listar_produtos_removidos", nil)["produtos"].([]any)
	if len(rem) != 1 || rem[0].(map[string]any)["archived_by"] != "UaiZap (integração)" {
		t.Fatalf("removidos: %v", rem)
	}
	ok(t, s, "restaurar_produto", map[string]any{"produto_id": rem[0].(map[string]any)["id"]})
	// 2 criações, 1 edição, 2 mudanças de ordem, 1 remoção e 1 restauração
	if l := ok(t, s, "consultar_alteracoes", nil)["alteracoes"].([]any); len(l) != 7 {
		t.Fatalf("alterações: %d", len(l))
	}
}

func TestMCPNiveisERevogacao(t *testing.T) {
	e := setup(t)
	names := func(s *mcp.ClientSession) string {
		r, err := s.ListTools(context.Background(), nil)
		must(t, err)
		l := []string{}
		for _, x := range r.Tools {
			if b, _ := json.Marshal(x.InputSchema); strings.Contains(string(b), `"null"`) {
				t.Fatalf("%s aceita null: %s", x.Name, b)
			}
			l = append(l, x.Name)
		}
		return strings.Join(l, " ")
	}
	read, write := e.session(e.key("Painel", levelRead)), e.session(e.key("Pedidos", levelWrite))
	if n := names(read); strings.Contains(n, "registrar") || strings.Contains(n, "remover") || !strings.Contains(n, "listar_produtos") {
		t.Fatal(n)
	}
	if n := names(write); !strings.Contains(n, "registrar_saida") || strings.Contains(n, "remover_produto") {
		t.Fatal(n)
	}
	denied(t, read, "cadastrar_produto", map[string]any{"nome": "X"}, "unknown tool")
	denied(t, write, "remover_produto", map[string]any{"produto_id": 1}, "unknown tool")

	// só admin gerencia chaves, e a chave não serve para a API da tela
	if st, _ := e.api("paulinha", "GET", "/api/integrations", ""); st != 403 {
		t.Fatal(st)
	}
	k := e.key("Temp", levelWrite)
	req, _ := http.NewRequest("GET", e.srv.URL+"/api/products", nil)
	req.Header.Set("Authorization", "Bearer "+k)
	if res, _ := http.DefaultClient.Do(req); res.StatusCode != 401 {
		t.Fatal(res.StatusCode)
	}
	// integrações não aparecem na equipe
	var n int
	must(t, e.app.db.QueryRow(context.Background(), `SELECT count(*) FROM users WHERE is_service`).Scan(&n))
	if n != 3 {
		t.Fatal(n)
	}

	tmp := e.session(k)
	_, list := e.api("admin", "GET", "/api/integrations", "")
	id := list["keys"].([]any)[2].(map[string]any)["id"].(float64)
	if st, _ := e.api("admin", "DELETE", "/api/integrations/"+json.Number(jsonNum(id)).String(), ""); st != 200 {
		t.Fatal("revogar")
	}
	if _, err := tmp.ListTools(context.Background(), nil); err == nil {
		t.Fatal("chave revogada ainda funciona")
	}
	if _, err := e.connect("est_errada"); err == nil {
		t.Fatal("chave errada aceita")
	}
	res, _ := http.Post(e.srv.URL+"/mcp", "application/json", strings.NewReader("{}"))
	if res.StatusCode != 401 || !strings.Contains(res.Header.Get("WWW-Authenticate"), e.srv.URL+"/.well-known/oauth-protected-resource/mcp") {
		t.Fatal(res.StatusCode, res.Header)
	}
}

func jsonNum(f float64) string { b, _ := json.Marshal(f); return string(b) }

func TestMCPConcorrencia(t *testing.T) {
	e := setup(t)
	s := e.session(e.key("Pedidos", levelWrite))
	ok(t, s, "cadastrar_produto", map[string]any{"nome": "A", "estoque_inicial": 100})
	ok(t, s, "cadastrar_produto", map[string]any{"nome": "B", "estoque_inicial": 100})
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// metade repete a mesma referência; a ordem dos itens alterna
			if i%2 == 0 {
				call(t, s, "registrar_saida", items("mesmo", item("A", 1), item("B", 1)))
			} else if i%4 == 1 {
				call(t, s, "registrar_saida", items("", item("A", 1), item("B", 1)))
			} else {
				call(t, s, "registrar_saida", items("", item("B", 1), item("A", 1)))
			}
		}()
	}
	wg.Wait()
	if a, b := e.qty("A"), e.qty("B"); a != 79 || b != 79 {
		t.Fatalf("esperava 79/79, veio %d/%d", a, b)
	}
}

func TestOAuth(t *testing.T) {
	e := setup(t)
	noRedir := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	post := func(path string, f url.Values) (*http.Response, map[string]any) {
		res, err := noRedir.PostForm(e.srv.URL+path, f)
		must(t, err)
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		m := map[string]any{"_raw": string(b)}
		_ = json.Unmarshal(b, &m)
		return res, m
	}
	register := func(uri string) (int, string) {
		res, err := http.Post(e.srv.URL+"/oauth/register", "application/json",
			strings.NewReader(`{"client_name":"Claude <b>","redirect_uris":["`+uri+`"],"scope":"x","token_endpoint_auth_method":"none"}`))
		must(t, err)
		m := map[string]any{}
		_ = json.NewDecoder(res.Body).Decode(&m)
		id, _ := m["client_id"].(string)
		return res.StatusCode, id
	}
	for _, bad := range []string{"http://evil.com/cb", "javascript:alert(1)", "https://u@x.com/", "https:///x"} {
		if st, _ := register(bad); st != 400 {
			t.Fatalf("%s aceito", bad)
		}
	}
	const cb = "https://claude.ai/api/mcp/auth_callback"
	_, cid := register(cb)
	verifier := strings.Repeat("v", 50)
	sum := sha256.Sum256([]byte(verifier))
	form := func(user, pass, level string) url.Values {
		return url.Values{"response_type": {"code"}, "code_challenge_method": {"S256"}, "client_id": {cid}, "redirect_uri": {cb}, "state": {"st"},
			"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "resource": {e.srv.URL + "/mcp"},
			"username": {user}, "password": {pass}, "level": {level}, "action": {"allow"}}
	}
	// a tela escapa o nome do cliente e mostra o destino
	res, _ := http.Get(e.srv.URL + "/oauth/authorize?" + form("", "", "").Encode())
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 || strings.Contains(string(b), "Claude <b>") || !strings.Contains(string(b), "claude.ai") {
		t.Fatal("tela", res.StatusCode)
	}
	// redirect não registrado nunca redireciona
	f := form("admin", "senha-teste", levelAdmin)
	f.Set("redirect_uri", "https://evil.com/")
	if r, _ := post("/oauth/authorize", f); r.StatusCode != 400 || r.Header.Get("Location") != "" {
		t.Fatal("redirect aberto")
	}
	for _, c := range [][3]string{{"admin", "errada", levelRead}, {"paulinha", "senha-teste", levelAdmin}, {"nova", "senha-teste", levelRead}, {"admin", "senha-teste", "x"}} {
		if r, _ := post("/oauth/authorize", form(c[0], c[1], c[2])); r.StatusCode < 400 {
			t.Fatalf("aceitou %v", c)
		}
	}
	f = form("admin", "senha-teste", levelAdmin)
	f.Del("code_challenge")
	if r, _ := post("/oauth/authorize", f); !strings.Contains(r.Header.Get("Location"), "error=invalid_request") {
		t.Fatal("sem PKCE")
	}
	f = form("", "", "")
	f.Set("action", "deny")
	if r, _ := post("/oauth/authorize", f); !strings.Contains(r.Header.Get("Location"), "error=access_denied") {
		t.Fatal("cancelar")
	}

	code := func(user, level string) string {
		r, _ := post("/oauth/authorize", form(user, "senha-teste", level))
		u, _ := url.Parse(r.Header.Get("Location"))
		if u.Host != "claude.ai" || u.Query().Get("state") != "st" || u.Query().Get("iss") != e.srv.URL {
			t.Fatal(u)
		}
		return u.Query().Get("code")
	}
	exchange := func(c, v string) (*http.Response, map[string]any) {
		return post("/oauth/token", url.Values{"grant_type": {"authorization_code"}, "code": {c}, "client_id": {cid}, "redirect_uri": {cb}, "code_verifier": {v}, "resource": {e.srv.URL + "/mcp"}})
	}
	if r, m := exchange(code("paulinha", levelWrite), "errado"); r.StatusCode != 400 || m["error"] != "invalid_grant" {
		t.Fatal("verifier errado aceito")
	}
	c := code("paulinha", levelWrite)
	_, tok := exchange(c, verifier)
	if r, _ := exchange(c, verifier); r.StatusCode != 400 {
		t.Fatal("código reutilizado")
	}
	access, r1 := tok["access_token"].(string), tok["refresh_token"].(string)
	s := e.session(access)
	ok(t, s, "cadastrar_produto", map[string]any{"nome": "Gelo", "estoque_inicial": 3})
	h, _ := json.Marshal(ok(t, s, "consultar_historico", nil))
	if !strings.Contains(string(h), "Paulinha") {
		t.Fatalf("autoria: %s", h)
	}

	refresh := func(rt string) (*http.Response, map[string]any) {
		return post("/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {rt}, "client_id": {cid}})
	}
	_, t2 := refresh(r1)
	if _, err := e.connect(access); err == nil {
		t.Fatal("access antigo ainda vale")
	}
	r2 := t2["refresh_token"].(string)
	// passado o minuto de tolerância, reusar o refresh antigo derruba a conexão
	_, _ = e.app.db.Exec(context.Background(), `UPDATE oauth_grants SET rotated_at = now() - interval '2 minutes'`)
	if r, m := refresh(r1); r.StatusCode != 400 || m["error"] != "invalid_grant" {
		t.Fatal("refresh antigo aceito")
	}
	if r, _ := refresh(r2); r.StatusCode != 400 {
		t.Fatal("conexão deveria ter caído")
	}

	// expiração, rebaixamento de admin e troca de senha
	_, tok = exchange(code("admin", levelAdmin), verifier)
	access = tok["access_token"].(string)
	s = e.session(access)
	ok(t, s, "listar_produtos_removidos", nil)
	_, _ = e.app.db.Exec(context.Background(), `UPDATE users SET is_admin=FALSE WHERE username='admin'`)
	denied(t, s, "listar_produtos_removidos", nil, "unknown tool")
	if st, m := e.api("admin", "PUT", "/api/me/password", `{"current":"senha-teste","new":"outra-senha"}`); st != 200 {
		t.Fatal(st, m)
	}
	if _, err := e.connect(access); err == nil {
		t.Fatal("trocar a senha deveria derrubar a conexão")
	}

	// Claude Code: porta local livre
	if !redirectAllowed([]string{"http://localhost/callback"}, "http://localhost:3118/callback") ||
		redirectAllowed([]string{"http://localhost/callback"}, "http://localhost:3118/outro") ||
		redirectAllowed([]string{"https://claude.ai/x"}, "https://claude.ai:444/x") {
		t.Fatal("regra de redirect")
	}
	if res, _ := http.Get(e.srv.URL + "/.well-known/openid-configuration"); res.StatusCode != 404 {
		t.Fatal("descoberta inexistente deve ser 404")
	}
}

// A tela continua funcionando depois da refatoração do login e dos movimentos.
func TestAPIDaTela(t *testing.T) {
	e := setup(t)
	res, _ := http.Post(e.srv.URL+"/api/auth/login", "application/json", strings.NewReader(`{"username":" Admin ","password":"senha-teste"}`))
	if res.StatusCode != 200 {
		t.Fatal(res.StatusCode)
	}
	_, p := e.api("paulinha", "POST", "/api/products", `{"name":"Gelo","step":5,"quantity":10}`)
	path := "/api/products/" + jsonNum(p["id"].(float64)) + "/move"
	for _, c := range []struct {
		body string
		st   int
		qty  float64
	}{{`{"kind":"in"}`, 200, 15}, {`{"kind":"out","amount":4}`, 200, 11}, {`{"kind":"out","amount":40}`, 409, 0}, {`{"kind":"set","amount":7}`, 200, 7}, {`{"kind":"reset"}`, 200, 0}, {`{"kind":"x"}`, 400, 0}} {
		st, r := e.api("paulinha", "POST", path, c.body)
		if st != c.st || (st == 200 && r["quantity"] != c.qty) {
			t.Fatalf("%s: %d %v", c.body, st, r)
		}
	}
	if st, _ := e.api("paulinha", "DELETE", "/api/products/1", ""); st != 403 {
		t.Fatal("não-admin removeu produto")
	}
}
