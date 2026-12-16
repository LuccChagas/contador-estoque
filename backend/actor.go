package main

import (
	"context"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// As alterações são gravadas pelo banco no audit_log (gatilhos). Para saber QUEM
// alterou, cada escrita roda numa transação com app.user_id definido.

func actorID(r *http.Request) string {
	if u, ok := r.Context().Value(ctxKey{}).(User); ok {
		return strconv.FormatInt(u.ID, 10)
	}
	return ""
}

func setActor(ctx context.Context, tx pgx.Tx, r *http.Request) error {
	_, err := tx.Exec(ctx, `SELECT set_config('app.user_id', $1, true)`, actorID(r))
	return err
}

func (a *App) beginAs(r *http.Request) (pgx.Tx, error) {
	ctx := r.Context()
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	if err := setActor(ctx, tx, r); err != nil {
		_ = tx.Rollback(ctx)
		return nil, err
	}
	return tx, nil
}

func (a *App) execAs(r *http.Request, sql string, args ...any) (pgconn.CommandTag, error) {
	ctx := r.Context()
	tx, err := a.beginAs(r)
	if err != nil {
		return pgconn.CommandTag{}, err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, sql, args...)
	if err != nil {
		return tag, err
	}
	return tag, tx.Commit(ctx)
}

type actorRow struct {
	ctx context.Context
	tx  pgx.Tx
	row pgx.Row
	err error
}

func (ar *actorRow) Scan(dest ...any) error {
	if ar.err != nil {
		return ar.err
	}
	defer ar.tx.Rollback(ar.ctx)
	if err := ar.row.Scan(dest...); err != nil {
		return err
	}
	return ar.tx.Commit(ar.ctx)
}

func (a *App) queryRowAs(r *http.Request, sql string, args ...any) pgx.Row {
	tx, err := a.beginAs(r)
	if err != nil {
		return &actorRow{err: err}
	}
	return &actorRow{ctx: r.Context(), tx: tx, row: tx.QueryRow(r.Context(), sql, args...)}
}
