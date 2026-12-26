package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type Product struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Unit      string    `json:"unit"`
	Quantity  int       `json:"quantity"`
	Step      int       `json:"step"`
	MinAlert  *int      `json:"min_alert"`
	Position  int       `json:"position"`
	UpdatedAt time.Time `json:"updated_at"`
	UpdatedBy string    `json:"updated_by"`
}

const productCols = `id, name, unit, quantity, step, min_alert, position, updated_at,
	COALESCE((SELECT COALESCE(NULLIF(u.name,''), u.username) FROM users u WHERE u.id = products.updated_by), '')`

func scanProduct(row pgx.Row) (Product, error) {
	var p Product
	err := row.Scan(&p.ID, &p.Name, &p.Unit, &p.Quantity, &p.Step, &p.MinAlert, &p.Position, &p.UpdatedAt, &p.UpdatedBy)
	return p, err
}

type productInput struct {
	Name     *string `json:"name"`
	Unit     *string `json:"unit"`
	Step     *int    `json:"step"`
	MinAlert *int    `json:"min_alert"`
	Quantity *int    `json:"quantity"` // só na criação: estoque inicial
	ClearMin bool    `json:"clear_min_alert"`
}

func (in *productInput) validate(creating bool) string {
	if in.Name != nil {
		n := strings.TrimSpace(*in.Name)
		in.Name = &n
		if n == "" || len(n) > 60 {
			return "nome precisa ter entre 1 e 60 caracteres"
		}
	} else if creating {
		return "informe o nome do produto"
	}
	if in.Unit != nil {
		u := strings.TrimSpace(*in.Unit)
		if u == "" {
			u = "un"
		}
		if len(u) > 12 {
			return "unidade muito longa"
		}
		in.Unit = &u
	}
	if in.Step != nil && (*in.Step < 1 || *in.Step > 100000) {
		return "passo precisa ser entre 1 e 100000"
	}
	if in.MinAlert != nil && *in.MinAlert < 0 {
		return "alerta mínimo não pode ser negativo"
	}
	if in.Quantity != nil && *in.Quantity < 0 {
		return "estoque inicial não pode ser negativo"
	}
	return ""
}

func (a *App) handleListProducts(w http.ResponseWriter, r *http.Request) {
	rows, err := a.db.Query(r.Context(), `SELECT `+productCols+` FROM products WHERE NOT archived ORDER BY position, id`)
	if err != nil {
		writeErr(w, 500, "erro interno")
		return
	}
	defer rows.Close()
	list := []Product{}
	for rows.Next() {
		p, err := scanProduct(rows)
		if err != nil {
			writeErr(w, 500, "erro interno")
			return
		}
		list = append(list, p)
	}
	writeJSON(w, 200, list)
}

func (a *App) handleCreateProduct(w http.ResponseWriter, r *http.Request) {
	var in productInput
	if err := readJSON(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if msg := in.validate(true); msg != "" {
		writeErr(w, 400, msg)
		return
	}
	unit, step, qty := "un", 1, 0
	if in.Unit != nil {
		unit = *in.Unit
	}
	if in.Step != nil {
		step = *in.Step
	}
	if in.Quantity != nil {
		qty = *in.Quantity
	}
	ctx := r.Context()
	tx, err := a.beginAs(r)
	if err != nil {
		writeErr(w, 500, "erro interno")
		return
	}
	defer tx.Rollback(ctx)
	p, err := scanProduct(tx.QueryRow(ctx, `
		INSERT INTO products (name, unit, quantity, step, min_alert, position)
		VALUES ($1, $2, $3, $4, $5, COALESCE((SELECT max(position)+1 FROM products WHERE NOT archived), 0))
		RETURNING `+productCols, *in.Name, unit, qty, step, in.MinAlert))
	if err != nil {
		writeErr(w, 500, "erro interno")
		return
	}
	if qty != 0 {
		if _, err := tx.Exec(ctx, `INSERT INTO movements (product_id, user_id, kind, delta, quantity_after, note) VALUES ($1,$2,'set',$3,$3,'estoque inicial')`,
			p.ID, userFrom(r).ID, qty); err != nil {
			writeErr(w, 500, "erro interno")
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, 500, "erro interno")
		return
	}
	writeJSON(w, 201, p)
}

func (a *App) handleUpdateProduct(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 400, "id inválido")
		return
	}
	var in productInput
	if err := readJSON(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if msg := in.validate(false); msg != "" {
		writeErr(w, 400, msg)
		return
	}
	p, err := scanProduct(a.queryRowAs(r, `
		UPDATE products SET
			name = COALESCE($2, name),
			unit = COALESCE($3, unit),
			step = COALESCE($4, step),
			min_alert = CASE WHEN $6 THEN NULL ELSE COALESCE($5, min_alert) END,
			updated_at = now()
		WHERE id=$1 AND NOT archived
		RETURNING `+productCols, id, in.Name, in.Unit, in.Step, in.MinAlert, in.ClearMin))
	if errors.Is(err, pgx.ErrNoRows) {
		writeErr(w, 404, "produto não encontrado")
		return
	}
	if err != nil {
		writeErr(w, 500, "erro interno")
		return
	}
	writeJSON(w, 200, p)
}

// handleArchiveProduct (só admin) esconde o produto. Nada é apagado: o histórico continua.
func (a *App) handleArchiveProduct(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 400, "id inválido")
		return
	}
	tag, err := a.execAs(r, `UPDATE products SET archived=TRUE, archived_at=now(), archived_by=$2, updated_at=now() WHERE id=$1 AND NOT archived`, id, userFrom(r).ID)
	if err != nil {
		writeErr(w, 500, "erro interno")
		return
	}
	if tag.RowsAffected() == 0 {
		writeErr(w, 404, "produto não encontrado")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

type ArchivedProduct struct {
	Product
	ArchivedAt *time.Time `json:"archived_at"`
	ArchivedBy string     `json:"archived_by"`
}

func (a *App) handleListArchived(w http.ResponseWriter, r *http.Request) {
	rows, err := a.db.Query(r.Context(), `
		SELECT p.id, p.name, p.unit, p.quantity, p.step, p.min_alert, p.position, p.updated_at, '' AS updated_by, p.archived_at,
		       COALESCE(NULLIF(u.name,''), u.username, '')
		FROM products p LEFT JOIN users u ON u.id = p.archived_by
		WHERE p.archived ORDER BY p.archived_at DESC NULLS LAST, p.id`)
	if err != nil {
		writeErr(w, 500, "erro interno")
		return
	}
	defer rows.Close()
	list := []ArchivedProduct{}
	for rows.Next() {
		var p ArchivedProduct
		if err := rows.Scan(&p.ID, &p.Name, &p.Unit, &p.Quantity, &p.Step, &p.MinAlert, &p.Position, &p.UpdatedAt, &p.UpdatedBy, &p.ArchivedAt, &p.ArchivedBy); err != nil {
			writeErr(w, 500, "erro interno")
			return
		}
		list = append(list, p)
	}
	writeJSON(w, 200, list)
}

func (a *App) handleRestoreProduct(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 400, "id inválido")
		return
	}
	p, err := scanProduct(a.queryRowAs(r, `
		UPDATE products SET archived=FALSE, archived_at=NULL, archived_by=NULL, updated_at=now(),
			position = COALESCE((SELECT max(position)+1 FROM products WHERE NOT archived), 0)
		WHERE id=$1 AND archived RETURNING `+productCols, id))
	if errors.Is(err, pgx.ErrNoRows) {
		writeErr(w, 404, "produto não encontrado")
		return
	}
	if err != nil {
		writeErr(w, 500, "erro interno")
		return
	}
	writeJSON(w, 200, p)
}

func (a *App) handleReorderProducts(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs []int64 `json:"ids"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	ctx := r.Context()
	tx, err := a.beginAs(r)
	if err != nil {
		writeErr(w, 500, "erro interno")
		return
	}
	defer tx.Rollback(ctx)
	for i, id := range in.IDs {
		if _, err := tx.Exec(ctx, `UPDATE products SET position=$1 WHERE id=$2`, i, id); err != nil {
			writeErr(w, 500, "erro interno")
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, 500, "erro interno")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// apiError é um erro que pode ser mostrado a quem chamou (tela ou MCP).
type apiError struct {
	status int
	msg    string
}

func (e *apiError) Error() string { return e.msg }

func writeAPIErr(w http.ResponseWriter, err error) {
	var ae *apiError
	if errors.As(err, &ae) {
		writeErr(w, ae.status, ae.msg)
		return
	}
	writeErr(w, 500, "erro interno")
}

// handleMove registra entrada, saída, ajuste ou zeragem de forma atômica.
func (a *App) handleMove(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 400, "id inválido")
		return
	}
	var in struct {
		Kind   string `json:"kind"`   // in | out | set | reset
		Amount int    `json:"amount"` // in/out: quantidade (0 = passo do produto); set: valor final
		Note   string `json:"note"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	ctx := r.Context()
	tx, err := a.beginAs(r)
	if err != nil {
		writeErr(w, 500, "erro interno")
		return
	}
	defer tx.Rollback(ctx)
	_, p, err := applyMove(ctx, tx, userFrom(r).ID, id, in.Kind, in.Amount, in.Note)
	if err != nil {
		writeAPIErr(w, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, 500, "erro interno")
		return
	}
	writeJSON(w, 200, p)
}

// applyMove aplica um movimento dentro da transação e devolve o saldo anterior e o produto atualizado.
// É a única regra de movimentação: a tela e o MCP passam por aqui.
func applyMove(ctx context.Context, tx pgx.Tx, userID, id int64, kind string, amount int, note string) (int, Product, error) {
	fail := func(status int, msg string) (int, Product, error) { return 0, Product{}, &apiError{status, msg} }
	if len(note) > 200 {
		return fail(400, "observação muito longa")
	}

	var cur, step int
	err := tx.QueryRow(ctx, `SELECT quantity, step FROM products WHERE id=$1 AND NOT archived FOR UPDATE`, id).Scan(&cur, &step)
	if errors.Is(err, pgx.ErrNoRows) {
		return fail(404, "produto não encontrado")
	}
	if err != nil {
		return 0, Product{}, err
	}

	var next int
	switch kind {
	case "in", "out":
		amt := amount
		if amt == 0 {
			amt = step
		}
		if amt < 0 || amt > 1_000_000 {
			return fail(400, "quantidade inválida")
		}
		if kind == "in" {
			next = cur + amt
		} else {
			next = cur - amt
		}
	case "set":
		if amount < 0 || amount > 100_000_000 {
			return fail(400, "quantidade inválida")
		}
		next = amount
	case "reset":
		next = 0
	default:
		return fail(400, "tipo de movimento inválido")
	}
	if next < 0 {
		return fail(409, "estoque não pode ficar negativo")
	}

	p, err := scanProduct(tx.QueryRow(ctx, `UPDATE products SET quantity=$2, updated_at=now() WHERE id=$1 RETURNING `+productCols, id, next))
	if err != nil {
		return 0, Product{}, err
	}
	if next != cur {
		if _, err := tx.Exec(ctx, `INSERT INTO movements (product_id, user_id, kind, delta, quantity_after, note) VALUES ($1,$2,$3,$4,$5,$6)`,
			id, userID, kind, next-cur, next, strings.TrimSpace(note)); err != nil {
			return 0, Product{}, err
		}
	}
	return cur, p, nil
}
