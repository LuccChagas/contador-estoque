package main

import (
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

type AuditEntry struct {
	ID         int64          `json:"id"`
	Entity     string         `json:"entity"`
	EntityID   int64          `json:"entity_id"`
	EntityName string         `json:"entity_name"`
	Action     string         `json:"action"`
	User       string         `json:"user"`
	Before     map[string]any `json:"before"`
	After      map[string]any `json:"after"`
	Changed    []string       `json:"changed"`
	At         time.Time      `json:"at"`
}

// campos que não interessam ao usuário na comparação
var auditHidden = map[string]bool{"id": true, "created_at": true, "archived_at": true, "archived_by": true, "position": true}

func changedFields(before, after map[string]any) []string {
	out := []string{}
	for k, v := range after {
		if auditHidden[k] {
			continue
		}
		bv, ok := before[k]
		bj, _ := json.Marshal(bv)
		aj, _ := json.Marshal(v)
		if !ok || string(bj) != string(aj) {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// GET /api/audit?entity=product&entity_id=1&from=AAAA-MM-DD&to=AAAA-MM-DD
func (a *App) handleAudit(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	where := []string{"al.action <> 'snapshot'"}
	args := []any{}
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, strings.ReplaceAll(cond, "?", "$"+strconv.Itoa(len(args))))
	}
	if e := q.Get("entity"); e == "product" || e == "user" {
		add("al.entity = ?", e)
	}
	if id, err := strconv.ParseInt(q.Get("entity_id"), 10, 64); err == nil {
		add("al.entity_id = ?", id)
	}
	if from, ok := a.parseDay(q.Get("from"), false); ok {
		add("al.created_at >= ?", from)
	}
	if to, ok := a.parseDay(q.Get("to"), true); ok {
		add("al.created_at < ?", to)
	}
	// usuários comuns não veem o registro de alterações de usuários
	if !userFrom(r).IsAdmin {
		where = append(where, "al.entity = 'product'")
	}
	rows, err := a.db.Query(r.Context(), `
		SELECT al.id, al.entity, al.entity_id,
		       COALESCE(CASE al.entity WHEN 'product' THEN (SELECT name FROM products WHERE id = al.entity_id)
		                               ELSE (SELECT username FROM users WHERE id = al.entity_id) END, ''),
		       al.action, COALESCE(NULLIF(u.name,''), u.username, 'sistema'),
		       COALESCE(al.before, '{}'::jsonb), COALESCE(al.after, '{}'::jsonb), al.created_at
		FROM audit_log al LEFT JOIN users u ON u.id = al.user_id
		WHERE `+strings.Join(where, " AND ")+`
		ORDER BY al.created_at DESC, al.id DESC LIMIT 500`, args...)
	if err != nil {
		writeErr(w, 500, "erro interno")
		return
	}
	defer rows.Close()
	list := []AuditEntry{}
	for rows.Next() {
		var e AuditEntry
		if err := rows.Scan(&e.ID, &e.Entity, &e.EntityID, &e.EntityName, &e.Action, &e.User, &e.Before, &e.After, &e.At); err != nil {
			writeErr(w, 500, "erro interno")
			return
		}
		e.Changed = changedFields(e.Before, e.After)
		list = append(list, e)
	}
	writeJSON(w, 200, list)
}

type SnapshotProduct struct {
	ID        int64      `json:"id"`
	Name      string     `json:"name"`
	Unit      string     `json:"unit"`
	Quantity  int        `json:"quantity"`
	MinAlert  *int       `json:"min_alert"`
	Archived  bool       `json:"archived"`
	LastMove  *time.Time `json:"last_move_at"`
	LastBy    string     `json:"last_move_by"`
	Movements int        `json:"movements_until"`
}

// GET /api/snapshot?at=2026-12-16T12:00 (horário local) — como o estoque estava naquele momento.
func (a *App) handleSnapshot(w http.ResponseWriter, r *http.Request) {
	raw := r.URL.Query().Get("at")
	at, err := time.ParseInLocation("2006-01-02T15:04", raw, a.loc)
	if err != nil {
		if at, err = time.Parse(time.RFC3339, raw); err != nil {
			writeErr(w, 400, "data/hora inválida")
			return
		}
	}
	rows, err := a.db.Query(r.Context(), `
		WITH ver AS (
		  SELECT DISTINCT ON (entity_id) entity_id, after
		  FROM audit_log WHERE entity = 'product' AND created_at <= $1
		  ORDER BY entity_id, created_at DESC, id DESC
		), mv AS (
		  SELECT DISTINCT ON (m.product_id) m.product_id, m.quantity_after, m.created_at,
		         COALESCE(NULLIF(u.name,''), u.username, '') AS who
		  FROM movements m LEFT JOIN users u ON u.id = m.user_id
		  WHERE m.created_at <= $1
		  ORDER BY m.product_id, m.created_at DESC, m.id DESC
		), cnt AS (
		  SELECT product_id, count(*) AS n FROM movements WHERE created_at <= $1 GROUP BY product_id
		)
		SELECT ver.entity_id, ver.after->>'name', COALESCE(ver.after->>'unit','un'),
		       COALESCE(mv.quantity_after, 0), (ver.after->>'min_alert')::int,
		       COALESCE((ver.after->>'archived')::boolean, false), mv.created_at, COALESCE(mv.who, ''), COALESCE(cnt.n, 0)
		FROM ver LEFT JOIN mv ON mv.product_id = ver.entity_id LEFT JOIN cnt ON cnt.product_id = ver.entity_id
		ORDER BY COALESCE((ver.after->>'position')::int, 0), ver.entity_id`, at)
	if err != nil {
		writeErr(w, 500, "erro interno")
		return
	}
	defer rows.Close()
	list := []SnapshotProduct{}
	for rows.Next() {
		var p SnapshotProduct
		if err := rows.Scan(&p.ID, &p.Name, &p.Unit, &p.Quantity, &p.MinAlert, &p.Archived, &p.LastMove, &p.LastBy, &p.Movements); err != nil {
			writeErr(w, 500, "erro interno")
			return
		}
		list = append(list, p)
	}
	writeJSON(w, 200, map[string]any{"at": at, "products": list})
}
