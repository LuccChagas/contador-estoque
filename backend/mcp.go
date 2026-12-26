package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/text/unicode/norm"
)

// Servidor MCP em /mcp (Streamable HTTP, sem sessão). As ferramentas passam pelos mesmos
// handlers e pela mesma applyMove da tela, então valem as mesmas regras, histórico e auditoria.

const mcpInstructions = `Estoque da Refrigério Distribuidora (gelo, açaí e outros produtos).
- As quantidades são inteiras, na unidade de cada produto (campo unit).
- Consulte listar_produtos para saber os nomes e ids. Um produto pode ser indicado pelo id ou pelo nome completo.
- Venda ou retirada: registrar_saida. Compra ou reposição: registrar_entrada. Contagem física: ajustar_contagem.
- Sempre que houver um identificador externo (ex.: número do pedido), envie em "referencia". Repetir a mesma chamada com a mesma referência não movimenta duas vezes, então é seguro tentar de novo depois de uma falha.
- O histórico não pode ser alterado nem apagado. Para desfazer, registre o movimento contrário com outra referência (ex.: "pedido-123-estorno").
- O estoque nunca fica negativo: se faltar em um item, a chamada inteira é recusada e nada muda.
- Datas em AAAA-MM-DD e horários no fuso de São Paulo.`

type principalKey struct{}

func (a *App) mcpHandler() http.Handler {
	servers := map[string]*mcp.Server{}
	for level := range levelRank {
		servers[level] = a.newMCPServer(level)
	}
	// Cada chamada recebe só as ferramentas do nível dela: as demais nem aparecem na lista.
	h := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		ti := auth.TokenInfoFromContext(r.Context())
		if ti == nil {
			return nil
		}
		p, _ := ti.Extra["principal"].(principal)
		return servers[p.Level]
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, MaxRequestBodyBytes: 1 << 20})

	verify := func(ctx context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
		p, err := a.principalByToken(ctx, token)
		if errors.Is(err, errBadToken) {
			return nil, fmt.Errorf("%w: %v", auth.ErrInvalidToken, err)
		}
		if err != nil {
			log.Printf("mcp: autenticação: %v", err)
			return nil, errors.New("erro interno")
		}
		return &auth.TokenInfo{UserID: strconv.FormatInt(p.User.ID, 10), Extra: map[string]any{"principal": p}}, nil
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth.RequireBearerToken(verify, &auth.RequireBearerTokenOptions{
			ResourceMetadataURL:    a.baseURL(r) + "/.well-known/oauth-protected-resource/mcp",
			AllowMissingExpiration: true, // a validade é conferida no banco (principalByToken)
		})(h).ServeHTTP(w, r)
	})
}

/* ---------- chamada interna aos handlers da API ---------- */

type memResponse struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (m *memResponse) Header() http.Header         { return m.header }
func (m *memResponse) WriteHeader(s int)           { m.status = s }
func (m *memResponse) Write(b []byte) (int, error) { return m.body.Write(b) }

func (a *App) internalRequest(ctx context.Context, u User, query url.Values, id int64, body any) *http.Request {
	b, _ := json.Marshal(body)
	r, _ := http.NewRequestWithContext(context.WithValue(ctx, ctxKey{}, u), http.MethodPost, "/interno?"+query.Encode(), bytes.NewReader(b))
	r.SetPathValue("id", strconv.FormatInt(id, 10))
	return r
}

func callAPI[T any](h http.HandlerFunc, r *http.Request) (T, error) {
	var out T
	w := &memResponse{header: http.Header{}, status: 200}
	h(w, r)
	if w.status >= 400 {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(w.body.Bytes(), &e)
		return out, &apiError{w.status, e.Error}
	}
	return out, json.Unmarshal(w.body.Bytes(), &out)
}

/* ---------- produtos por nome ou id ---------- */

type productRef struct {
	ProdutoID int64  `json:"produto_id,omitempty" jsonschema:"id do produto (preferível; veja listar_produtos)"`
	Produto   string `json:"produto,omitempty" jsonschema:"nome completo do produto, se não souber o id. Maiúsculas e acentos não importam"`
}

// foldName ignora maiúsculas, acentos e espaços repetidos.
func foldName(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return unicode.ToLower(r)
	}, norm.NFD.String(s))
	return strings.Join(strings.Fields(s), " ")
}

// resolveProduct só aceita correspondência exata: adivinhar o produto movimentaria o estoque errado.
func resolveProduct(list []Product, ref productRef) (Product, error) {
	name := foldName(ref.Produto)
	if ref.ProdutoID == 0 && name == "" {
		return Product{}, &apiError{400, "informe produto_id ou produto"}
	}
	var hits []Product
	names := make([]string, 0, len(list))
	for _, p := range list {
		names = append(names, fmt.Sprintf("%s (id %d)", p.Name, p.ID))
		if (ref.ProdutoID == 0 || p.ID == ref.ProdutoID) && (name == "" || foldName(p.Name) == name) {
			hits = append(hits, p)
		}
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		what := fmt.Sprintf("%q", ref.Produto)
		if ref.ProdutoID != 0 {
			what = strings.TrimSpace(fmt.Sprintf("id %d %s", ref.ProdutoID, ref.Produto))
		}
		return Product{}, &apiError{404, fmt.Sprintf("produto não encontrado: %s. Produtos ativos: %s", what, strings.Join(names, ", "))}
	default:
		return Product{}, &apiError{409, fmt.Sprintf("há %d produtos com o nome %q, use produto_id", len(hits), ref.Produto)}
	}
}

func (a *App) mcpProducts(ctx context.Context, u User) ([]Product, error) {
	list, err := callAPI[[]Product](a.handleListProducts, a.internalRequest(ctx, u, nil, 0, nil))
	for i := range list {
		list[i].UpdatedAt = list[i].UpdatedAt.In(a.loc)
	}
	return list, err
}

func (a *App) mcpResolve(ctx context.Context, u User, ref productRef) (Product, error) {
	list, err := a.mcpProducts(ctx, u)
	if err != nil {
		return Product{}, err
	}
	return resolveProduct(list, ref)
}

func isLow(p Product) bool { return p.MinAlert != nil && p.Quantity <= *p.MinAlert }

/* ---------- movimentos em lote ---------- */

type moveItem struct {
	productRef
	Quantidade int `json:"quantidade" jsonschema:"quantidade inteira, na unidade do produto"`
}

type moveInput struct {
	Itens      []moveItem `json:"itens" jsonschema:"de 1 a 100 itens. Ou todos são registrados, ou nenhum"`
	Observacao string     `json:"observacao,omitempty" jsonschema:"aparece no histórico (até 200 caracteres)"`
	Referencia string     `json:"referencia,omitempty" jsonschema:"identificador único no sistema de origem, ex.: pedido-123. Evita registrar duas vezes a mesma operação"`
}

type moveResult struct {
	ProdutoID     int64  `json:"produto_id"`
	Produto       string `json:"produto"`
	Unidade       string `json:"unidade"`
	SaldoAnterior int    `json:"saldo_anterior"`
	SaldoAtual    int    `json:"saldo_atual"`
	EstoqueBaixo  bool   `json:"estoque_baixo"`
}

type moveOutput struct {
	Itens        []moveResult `json:"itens"`
	JaProcessado bool         `json:"ja_processado" jsonschema:"true quando a referência já tinha sido registrada: nada mudou agora e os saldos são os daquele momento"`
}

func (a *App) mcpMove(ctx context.Context, u User, kind string, in moveInput) (moveOutput, error) {
	var out moveOutput
	fail := func(status int, msg string) (moveOutput, error) { return moveOutput{}, &apiError{status, msg} }
	in.Referencia, in.Observacao = strings.TrimSpace(in.Referencia), strings.TrimSpace(in.Observacao)
	if len(in.Itens) == 0 || len(in.Itens) > 100 {
		return fail(400, "envie de 1 a 100 itens")
	}
	if utf8.RuneCountInString(in.Referencia) > 100 {
		return fail(400, "referência muito longa (até 100 caracteres)")
	}
	for _, it := range in.Itens {
		if it.Quantidade < 0 || (it.Quantidade == 0 && kind != "set") {
			return fail(400, "quantidade precisa ser maior que zero")
		}
	}
	note := in.Observacao
	if in.Referencia != "" {
		note = strings.TrimSpace(note + " [" + in.Referencia + "]") // deixa a origem visível no histórico
	}

	// Antes da transação, para cada chamada usar uma conexão do banco por vez.
	list, err := a.mcpProducts(ctx, u)
	if err != nil {
		return out, err
	}
	tx, err := a.beginAs(a.internalRequest(ctx, u, nil, 0, nil))
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)

	if in.Referencia != "" {
		// O INSERT espera outra chamada com a mesma referência terminar, então duas simultâneas não passam juntas.
		args, _ := json.Marshal(struct {
			Kind  string
			Itens []moveItem
		}{kind, in.Itens})
		hash := hashToken(string(args))
		tag, err := tx.Exec(ctx, `INSERT INTO mcp_requests (user_id, ref, args_hash) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, u.ID, in.Referencia, hash)
		if err != nil {
			return out, err
		}
		if tag.RowsAffected() == 0 {
			var prev string
			var saved []byte
			if err := tx.QueryRow(ctx, `SELECT args_hash, result FROM mcp_requests WHERE user_id=$1 AND ref=$2`, u.ID, in.Referencia).Scan(&prev, &saved); err != nil {
				return out, err
			}
			if prev != hash {
				return fail(409, fmt.Sprintf("a referência %q já foi usada em outra operação, com itens diferentes. Nada foi alterado", in.Referencia))
			}
			if err := json.Unmarshal(saved, &out); err != nil {
				return out, err
			}
			out.JaProcessado = true
			return out, nil
		}
	}

	type line struct {
		p   Product
		qty int
	}
	lines := make([]line, 0, len(in.Itens))
	seen := map[int64]bool{}
	for _, it := range in.Itens {
		p, err := resolveProduct(list, it.productRef)
		if err != nil {
			return out, err
		}
		if seen[p.ID] {
			return fail(400, fmt.Sprintf("%s aparece mais de uma vez, junte em um item só", p.Name))
		}
		seen[p.ID] = true
		lines = append(lines, line{p, it.Quantidade})
	}
	// Ordem fixa de bloqueio: dois pedidos com os mesmos produtos não travam um ao outro.
	sort.Slice(lines, func(i, j int) bool { return lines[i].p.ID < lines[j].p.ID })
	for _, l := range lines {
		before, p, err := applyMove(ctx, tx, u.ID, l.p.ID, kind, l.qty, note)
		if err != nil {
			var ae *apiError
			if errors.As(err, &ae) {
				msg := l.p.Name + ": " + ae.msg
				if ae.status == 409 {
					var cur int
					_ = tx.QueryRow(ctx, `SELECT quantity FROM products WHERE id=$1`, l.p.ID).Scan(&cur)
					msg = fmt.Sprintf("%s: só há %d %s, não dá para tirar %d", l.p.Name, cur, l.p.Unit, l.qty)
				}
				return fail(ae.status, msg+". Nada foi alterado")
			}
			return out, err
		}
		out.Itens = append(out.Itens, moveResult{p.ID, p.Name, p.Unit, before, p.Quantity, isLow(p)})
	}
	if in.Referencia != "" {
		saved, _ := json.Marshal(out)
		if _, err := tx.Exec(ctx, `UPDATE mcp_requests SET result=$3 WHERE user_id=$1 AND ref=$2`, u.ID, in.Referencia, saved); err != nil {
			return out, err
		}
	}
	return out, tx.Commit(ctx)
}

/* ---------- ferramentas ---------- */

type noInput struct{}

type listInput struct {
	Busca        string `json:"busca,omitempty" jsonschema:"parte do nome"`
	EstoqueBaixo bool   `json:"estoque_baixo,omitempty" jsonschema:"true traz só os produtos no alerta mínimo ou abaixo dele"`
}

type productOut struct {
	Product
	Low bool `json:"low" jsonschema:"está no alerta mínimo ou abaixo dele"`
}

type productsOut struct {
	Produtos []productOut `json:"produtos"`
}

type createInput struct {
	Nome           string `json:"nome"`
	Unidade        string `json:"unidade,omitempty" jsonschema:"ex.: un, pct, kg. Padrão: un"`
	EstoqueInicial int    `json:"estoque_inicial,omitempty"`
	AlertaMinimo   *int   `json:"alerta_minimo,omitempty" jsonschema:"avisa quando o saldo chega neste número"`
	Passo          int    `json:"passo,omitempty" jsonschema:"quantidade somada a cada toque na tela. Padrão: 1"`
}

type editInput struct {
	productRef
	NovoNome      string `json:"novo_nome,omitempty"`
	Unidade       string `json:"unidade,omitempty"`
	AlertaMinimo  *int   `json:"alerta_minimo,omitempty"`
	RemoverAlerta bool   `json:"remover_alerta,omitempty" jsonschema:"true tira o alerta de estoque baixo"`
	Passo         int    `json:"passo,omitempty" jsonschema:"quantidade somada a cada toque na tela"`
}

type periodInput struct {
	De         string  `json:"de,omitempty" jsonschema:"data inicial AAAA-MM-DD"`
	Ate        string  `json:"ate,omitempty" jsonschema:"data final AAAA-MM-DD, inclusive"`
	ProdutoIDs []int64 `json:"produto_ids,omitempty" jsonschema:"filtra por produtos. Vazio = todos"`
}

type historyInput struct {
	periodInput
	Agrupar string `json:"agrupar,omitempty" jsonschema:"day (padrão), hour, week, month, auto (junta toques seguidos) ou none (cada movimento)"`
	Limite  int    `json:"limite,omitempty" jsonschema:"máximo de lançamentos, os mais recentes primeiro. Padrão 100, máximo 500"`
}

type historyOut struct {
	Totais      []ProductTotal `json:"totais" jsonschema:"entradas, saídas, ajustes e saldo de cada produto no período inteiro"`
	Lancamentos []HistoryGroup `json:"lancamentos"`
	Cortado     bool           `json:"cortado" jsonschema:"true quando havia mais lançamentos que o limite"`
	Incompleto  bool           `json:"incompleto" jsonschema:"true quando o período é grande demais e os totais não cobrem tudo: use um período menor"`
}

type auditInput struct {
	De        string `json:"de,omitempty" jsonschema:"data inicial AAAA-MM-DD"`
	Ate       string `json:"ate,omitempty" jsonschema:"data final AAAA-MM-DD, inclusive"`
	ProdutoID int64  `json:"produto_id,omitempty"`
	Limite    int    `json:"limite,omitempty" jsonschema:"padrão 50, máximo 500"`
}

type auditOut struct {
	Alteracoes []AuditEntry `json:"alteracoes"`
	Cortado    bool         `json:"cortado"`
}

type snapshotInput struct {
	Em string `json:"em" jsonschema:"data e hora AAAA-MM-DDTHH:MM (São Paulo), ou só AAAA-MM-DD para o fim daquele dia"`
}

type snapshotOut struct {
	Em       time.Time         `json:"em"`
	Produtos []SnapshotProduct `json:"produtos"`
}

type archivedOut struct {
	Produtos []ArchivedProduct `json:"produtos"`
}

type orderInput struct {
	ProdutoIDs []int64 `json:"produto_ids" jsonschema:"todos os produtos ativos, na ordem desejada"`
}

type okOut struct {
	OK      bool   `json:"ok"`
	Produto string `json:"produto,omitempty"`
}

type idInput struct {
	ProdutoID int64 `json:"produto_id"`
}

func checkDates(ds ...string) error {
	for _, d := range ds {
		if d != "" {
			if _, err := time.Parse("2006-01-02", d); err != nil {
				return &apiError{400, "data inválida: " + d + " (use AAAA-MM-DD)"}
			}
		}
	}
	return nil
}

func clampLimit(n, def int) int {
	if n <= 0 {
		return def
	}
	return min(n, 500)
}

func strPtr(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return &s
}

func intPtr(n int) *int {
	if n == 0 {
		return nil
	}
	return &n
}

// dropNull troca tipos como ["null","array"] por "array": alguns clientes MCP não aceitam lista de tipos.
func dropNull(s *jsonschema.Schema) {
	if len(s.Types) == 2 && s.Types[0] == "null" {
		s.Type, s.Types = s.Types[1], nil
	}
	for _, p := range s.Properties {
		dropNull(p)
	}
	if s.Items != nil {
		dropNull(s.Items)
	}
}

// tool registra uma ferramenta se o nível permitir e traduz os erros: os da regra de negócio
// chegam ao cliente, os internos ficam só no log.
func tool[In, Out any](s *mcp.Server, level, need string, t *mcp.Tool, f func(ctx context.Context, u User, in In) (Out, error)) {
	if levelRank[level] < levelRank[need] {
		return
	}
	no := false
	t.Annotations.OpenWorldHint = &no
	schema, err := jsonschema.For[In](nil)
	if err != nil {
		panic(err) // erro de programação: aparece já na subida
	}
	dropNull(schema)
	t.InputSchema = schema
	mcp.AddTool(s, t, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		var zero Out
		if req.Extra == nil || req.Extra.TokenInfo == nil {
			return nil, zero, errors.New("não autenticado")
		}
		p, ok := req.Extra.TokenInfo.Extra["principal"].(principal)
		if !ok || levelRank[p.Level] < levelRank[need] {
			return nil, zero, errors.New("esta conexão não tem permissão para isso")
		}
		out, err := f(ctx, p.User, in)
		if err != nil {
			var ae *apiError
			if errors.As(err, &ae) && ae.status < 500 {
				return nil, zero, ae
			}
			log.Printf("mcp: %s: %v", t.Name, err)
			return nil, zero, errors.New("erro interno, tente de novo")
		}
		return nil, out, nil
	})
}

func (a *App) newMCPServer(level string) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "estoque-refrigerio", Title: "Estoque Refrigério", Version: "1.0.0"},
		&mcp.ServerOptions{Instructions: mcpInstructions})
	yes, no := true, false
	read := func() *mcp.ToolAnnotations { return &mcp.ToolAnnotations{ReadOnlyHint: true} }
	additive := func() *mcp.ToolAnnotations { return &mcp.ToolAnnotations{DestructiveHint: &no} }
	overwrite := func() *mcp.ToolAnnotations {
		return &mcp.ToolAnnotations{DestructiveHint: &yes, IdempotentHint: true}
	}

	/* consulta */

	tool(s, level, levelRead, &mcp.Tool{Name: "listar_produtos", Title: "Listar produtos", Annotations: read(),
		Description: "Produtos ativos com saldo atual, unidade, alerta mínimo e última atualização. Use também para achar o que está com estoque baixo."},
		func(ctx context.Context, u User, in listInput) (productsOut, error) {
			list, err := a.mcpProducts(ctx, u)
			out := productsOut{Produtos: []productOut{}}
			for _, p := range list {
				if strings.Contains(foldName(p.Name), foldName(in.Busca)) && (!in.EstoqueBaixo || isLow(p)) {
					out.Produtos = append(out.Produtos, productOut{p, isLow(p)})
				}
			}
			return out, err
		})

	tool(s, level, levelRead, &mcp.Tool{Name: "consultar_historico", Title: "Consultar histórico", Annotations: read(),
		Description: "Entradas, saídas e ajustes de um período, com totais por produto e quem fez. Sem datas, traz os últimos 7 dias."},
		func(ctx context.Context, u User, in historyInput) (historyOut, error) {
			var out historyOut
			if err := checkDates(in.De, in.Ate); err != nil {
				return out, err
			}
			if in.De == "" && in.Ate == "" {
				in.De = time.Now().In(a.loc).AddDate(0, 0, -6).Format("2006-01-02")
			}
			if in.Agrupar == "" {
				in.Agrupar = "day"
			}
			ids := make([]string, len(in.ProdutoIDs))
			for i, id := range in.ProdutoIDs {
				ids[i] = strconv.FormatInt(id, 10)
			}
			h, err := callAPI[struct {
				Groups    []HistoryGroup `json:"groups"`
				Totals    []ProductTotal `json:"totals"`
				Truncated bool           `json:"truncated"`
			}](a.handleHistory, a.internalRequest(ctx, u, url.Values{"from": {in.De}, "to": {in.Ate}, "group": {in.Agrupar}, "products": {strings.Join(ids, ",")}}, 0, nil))
			if err != nil {
				return out, err
			}
			limit := clampLimit(in.Limite, 100)
			out = historyOut{Totais: h.Totals, Lancamentos: h.Groups, Incompleto: h.Truncated}
			if len(out.Lancamentos) > limit {
				out.Lancamentos, out.Cortado = out.Lancamentos[:limit], true
			}
			for i := range out.Lancamentos {
				g := &out.Lancamentos[i]
				g.Start, g.End = g.Start.In(a.loc), g.End.In(a.loc)
			}
			return out, nil
		})

	tool(s, level, levelRead, &mcp.Tool{Name: "estoque_em_data", Title: "Estoque em uma data", Annotations: read(),
		Description: "Como estava o estoque de cada produto em uma data e hora do passado (máquina do tempo)."},
		func(ctx context.Context, u User, in snapshotInput) (snapshotOut, error) {
			if len(in.Em) == len("2006-01-02") {
				if err := checkDates(in.Em); err != nil {
					return snapshotOut{}, err
				}
				end, _ := a.parseDay(in.Em, true)
				in.Em = end.Add(-time.Second).Format(time.RFC3339)
			}
			r, err := callAPI[struct {
				At       time.Time         `json:"at"`
				Products []SnapshotProduct `json:"products"`
			}](a.handleSnapshot, a.internalRequest(ctx, u, url.Values{"at": {in.Em}}, 0, nil))
			for i, p := range r.Products {
				if p.LastMove != nil {
					t := p.LastMove.In(a.loc)
					r.Products[i].LastMove = &t
				}
			}
			return snapshotOut{r.At.In(a.loc), r.Products}, err
		})

	tool(s, level, levelRead, &mcp.Tool{Name: "consultar_alteracoes", Title: "Consultar alterações de cadastro", Annotations: read(),
		Description: "Registro de quem criou, editou, removeu ou restaurou produtos, com os valores de antes e depois. Movimentos de estoque ficam em consultar_historico."},
		func(ctx context.Context, u User, in auditInput) (auditOut, error) {
			if err := checkDates(in.De, in.Ate); err != nil {
				return auditOut{}, err
			}
			q := url.Values{"entity": {"product"}, "from": {in.De}, "to": {in.Ate}}
			if in.ProdutoID != 0 {
				q.Set("entity_id", strconv.FormatInt(in.ProdutoID, 10))
			}
			list, err := callAPI[[]AuditEntry](a.handleAudit, a.internalRequest(ctx, u, q, 0, nil))
			out := auditOut{Alteracoes: list}
			if limit := clampLimit(in.Limite, 50); len(list) > limit {
				out = auditOut{list[:limit], true}
			}
			for i := range out.Alteracoes {
				out.Alteracoes[i].At = out.Alteracoes[i].At.In(a.loc)
			}
			return out, err
		})

	/* operação */

	move := func(kind string) func(context.Context, User, moveInput) (moveOutput, error) {
		return func(ctx context.Context, u User, in moveInput) (moveOutput, error) {
			return a.mcpMove(ctx, u, kind, in)
		}
	}
	tool(s, level, levelWrite, &mcp.Tool{Name: "registrar_entrada", Title: "Registrar entrada", Annotations: additive(),
		Description: "Soma quantidades ao estoque de um ou mais produtos (compra, reposição, devolução)."}, move("in"))
	tool(s, level, levelWrite, &mcp.Tool{Name: "registrar_saida", Title: "Registrar saída", Annotations: additive(),
		Description: "Tira quantidades do estoque de um ou mais produtos (venda, entrega, perda). Para um pedido, mande todos os itens juntos e o número do pedido em referencia."}, move("out"))
	tool(s, level, levelWrite, &mcp.Tool{Name: "ajustar_contagem", Title: "Ajustar contagem", Annotations: overwrite(),
		Description: "Define o saldo final contado fisicamente. Substitui o saldo atual e grava a diferença como ajuste. Quantidade 0 zera o produto."}, move("set"))

	tool(s, level, levelWrite, &mcp.Tool{Name: "cadastrar_produto", Title: "Cadastrar produto", Annotations: additive(),
		Description: "Cria um produto. Recusa se já existe um produto ativo com o mesmo nome."},
		func(ctx context.Context, u User, in createInput) (Product, error) {
			list, err := a.mcpProducts(ctx, u)
			if err != nil {
				return Product{}, err
			}
			for _, p := range list {
				if foldName(p.Name) == foldName(in.Nome) {
					return Product{}, &apiError{409, fmt.Sprintf("já existe o produto %s (id %d)", p.Name, p.ID)}
				}
			}
			p, err := callAPI[Product](a.handleCreateProduct, a.internalRequest(ctx, u, nil, 0, productInput{
				Name: &in.Nome, Unit: strPtr(in.Unidade), Step: intPtr(in.Passo), MinAlert: in.AlertaMinimo, Quantity: &in.EstoqueInicial}))
			p.UpdatedAt = p.UpdatedAt.In(a.loc)
			return p, err
		})

	tool(s, level, levelWrite, &mcp.Tool{Name: "editar_produto", Title: "Editar produto", Annotations: overwrite(),
		Description: "Muda nome, unidade, alerta mínimo ou passo. Só os campos enviados mudam. O saldo não muda por aqui."},
		func(ctx context.Context, u User, in editInput) (Product, error) {
			p, err := a.mcpResolve(ctx, u, in.productRef)
			if err != nil {
				return p, err
			}
			if strings.TrimSpace(in.NovoNome+in.Unidade) == "" && in.AlertaMinimo == nil && !in.RemoverAlerta && in.Passo == 0 {
				return p, &apiError{400, "informe o que mudar"}
			}
			p, err = callAPI[Product](a.handleUpdateProduct, a.internalRequest(ctx, u, nil, p.ID, productInput{
				Name: strPtr(in.NovoNome), Unit: strPtr(in.Unidade), Step: intPtr(in.Passo), MinAlert: in.AlertaMinimo, ClearMin: in.RemoverAlerta}))
			p.UpdatedAt = p.UpdatedAt.In(a.loc)
			return p, err
		})

	tool(s, level, levelWrite, &mcp.Tool{Name: "reordenar_produtos", Title: "Reordenar produtos", Annotations: overwrite(),
		Description: "Muda a ordem em que os produtos aparecem no app."},
		func(ctx context.Context, u User, in orderInput) (okOut, error) {
			list, err := a.mcpProducts(ctx, u)
			if err != nil {
				return okOut{}, err
			}
			want := map[int64]bool{}
			for _, id := range in.ProdutoIDs {
				want[id] = true
			}
			for _, p := range list {
				if !want[p.ID] {
					return okOut{}, &apiError{400, fmt.Sprintf("faltou %s (id %d) na lista", p.Name, p.ID)}
				}
			}
			if len(in.ProdutoIDs) != len(list) {
				return okOut{}, &apiError{400, "a lista tem ids repetidos ou que não são de produtos ativos"}
			}
			return callAPI[okOut](a.handleReorderProducts, a.internalRequest(ctx, u, nil, 0, map[string]any{"ids": in.ProdutoIDs}))
		})

	/* administração */

	tool(s, level, levelAdmin, &mcp.Tool{Name: "listar_produtos_removidos", Title: "Listar produtos removidos", Annotations: read(),
		Description: "Produtos removidos da contagem, que podem ser restaurados."},
		func(ctx context.Context, u User, _ noInput) (archivedOut, error) {
			list, err := callAPI[[]ArchivedProduct](a.handleListArchived, a.internalRequest(ctx, u, nil, 0, nil))
			return archivedOut{list}, err
		})
	tool(s, level, levelAdmin, &mcp.Tool{Name: "remover_produto", Title: "Remover produto", Annotations: overwrite(),
		Description: "Tira o produto da contagem. Nada é apagado: o histórico fica e dá para desfazer com restaurar_produto. Confirme com a pessoa antes."},
		func(ctx context.Context, u User, in productRef) (okOut, error) {
			p, err := a.mcpResolve(ctx, u, in)
			if err != nil {
				return okOut{}, err
			}
			out, err := callAPI[okOut](a.handleArchiveProduct, a.internalRequest(ctx, u, nil, p.ID, nil))
			out.Produto = p.Name
			return out, err
		})
	tool(s, level, levelAdmin, &mcp.Tool{Name: "restaurar_produto", Title: "Restaurar produto", Annotations: additive(),
		Description: "Devolve à contagem um produto removido, com o saldo que ele tinha."},
		func(ctx context.Context, u User, in idInput) (Product, error) {
			p, err := callAPI[Product](a.handleRestoreProduct, a.internalRequest(ctx, u, nil, in.ProdutoID, nil))
			p.UpdatedAt = p.UpdatedAt.In(a.loc)
			return p, err
		})
	return s
}
