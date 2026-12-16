package main

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	maxHistoryRows = 20000
	autoGap        = 10 * time.Minute // cliques seguidos com até 10 min de intervalo viram um lançamento só
)

type movementRow struct {
	ID            int64
	ProductID     int64
	ProductName   string
	Unit          string
	User          string
	Kind          string
	Delta         int
	QuantityAfter int
	Note          string
	At            time.Time
}

type HistoryGroup struct {
	Start          time.Time `json:"start"`
	End            time.Time `json:"end"`
	ProductID      int64     `json:"product_id"`
	ProductName    string    `json:"product_name"`
	Unit           string    `json:"unit"`
	In             int       `json:"in"`
	Out            int       `json:"out"`
	Adjust         int       `json:"adjust"`
	Net            int       `json:"net"`
	Count          int       `json:"count"`
	QuantityBefore int       `json:"quantity_before"`
	QuantityAfter  int       `json:"quantity_after"`
	Users          []string  `json:"users"`
	Notes          []string  `json:"notes,omitempty"`
	Kinds          []string  `json:"kinds"`
	key            string
}

type ProductTotal struct {
	ProductID   int64  `json:"product_id"`
	ProductName string `json:"product_name"`
	Unit        string `json:"unit"`
	In          int    `json:"in"`
	Out         int    `json:"out"`
	Adjust      int    `json:"adjust"`
	Net         int    `json:"net"`
	Count       int    `json:"count"`
	Start       int    `json:"quantity_start"`
	End         int    `json:"quantity_end"`
}

func (a *App) parseDay(s string, endOfDay bool) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	d, err := time.ParseInLocation("2006-01-02", s, a.loc)
	if err != nil {
		return time.Time{}, false
	}
	if endOfDay {
		d = d.AddDate(0, 0, 1)
	}
	return d, true
}

func (a *App) bucketKey(t time.Time, group string) (string, time.Time) {
	t = t.In(a.loc)
	var start time.Time
	switch group {
	case "hour":
		start = time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), 0, 0, 0, a.loc)
	case "day":
		start = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, a.loc)
	case "week":
		wd := (int(t.Weekday()) + 6) % 7 // segunda = 0
		start = time.Date(t.Year(), t.Month(), t.Day()-wd, 0, 0, 0, 0, a.loc)
	case "month":
		start = time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, a.loc)
	}
	return start.Format(time.RFC3339), start
}

func addUnique(list []string, v string) []string {
	if v == "" {
		return list
	}
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}

func (a *App) handleHistory(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	group := q.Get("group")
	if group == "" {
		group = "auto"
	}
	switch group {
	case "auto", "none", "hour", "day", "week", "month":
	default:
		writeErr(w, 400, "agrupamento inválido")
		return
	}

	where := []string{"TRUE"}
	args := []any{}
	if from, ok := a.parseDay(q.Get("from"), false); ok {
		args = append(args, from)
		where = append(where, "m.created_at >= $"+strconv.Itoa(len(args)))
	}
	if to, ok := a.parseDay(q.Get("to"), true); ok {
		args = append(args, to)
		where = append(where, "m.created_at < $"+strconv.Itoa(len(args)))
	}
	if ps := q.Get("products"); ps != "" {
		ids := []int64{}
		for _, s := range strings.Split(ps, ",") {
			if id, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil {
				ids = append(ids, id)
			}
		}
		if len(ids) > 0 {
			args = append(args, ids)
			where = append(where, "m.product_id = ANY($"+strconv.Itoa(len(args))+")")
		}
	}
	args = append(args, maxHistoryRows+1)

	rows, err := a.db.Query(r.Context(), `
		SELECT m.id, m.product_id, p.name, p.unit, COALESCE(NULLIF(u.name,''), u.username, ''), m.kind, m.delta, m.quantity_after, m.note, m.created_at
		FROM movements m
		JOIN products p ON p.id = m.product_id
		LEFT JOIN users u ON u.id = m.user_id
		WHERE `+strings.Join(where, " AND ")+`
		ORDER BY m.created_at DESC, m.id DESC
		LIMIT $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		writeErr(w, 500, "erro interno")
		return
	}
	defer rows.Close()
	var list []movementRow
	for rows.Next() {
		var m movementRow
		if err := rows.Scan(&m.ID, &m.ProductID, &m.ProductName, &m.Unit, &m.User, &m.Kind, &m.Delta, &m.QuantityAfter, &m.Note, &m.At); err != nil {
			writeErr(w, 500, "erro interno")
			return
		}
		list = append(list, m)
	}
	truncated := len(list) > maxHistoryRows
	if truncated {
		list = list[:maxHistoryRows]
	}
	// processa do mais antigo para o mais novo
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].At.Equal(list[j].At) {
			return list[i].ID < list[j].ID
		}
		return list[i].At.Before(list[j].At)
	})

	groups := []*HistoryGroup{}
	open := map[string]*HistoryGroup{}    // agrupamento por período
	lastAuto := map[int64]*HistoryGroup{} // modo auto: último grupo de cada produto
	totals := map[int64]*ProductTotal{}

	for _, m := range list {
		var g *HistoryGroup
		switch group {
		case "none":
		case "auto":
			if lg := lastAuto[m.ProductID]; lg != nil && lg.key == m.User && m.At.Sub(lg.End) <= autoGap &&
				!isAdjust(m.Kind) && !hasAdjust(lg) {
				g = lg
			}
		default:
			k, _ := a.bucketKey(m.At, group)
			g = open[strconv.FormatInt(m.ProductID, 10)+"|"+k]
		}
		if g == nil {
			g = &HistoryGroup{
				Start: m.At, ProductID: m.ProductID, ProductName: m.ProductName, Unit: m.Unit,
				QuantityBefore: m.QuantityAfter - m.Delta, Users: []string{}, Kinds: []string{}, key: m.User,
			}
			if group != "none" && group != "auto" {
				k, start := a.bucketKey(m.At, group)
				g.Start = start
				open[strconv.FormatInt(m.ProductID, 10)+"|"+k] = g
			}
			groups = append(groups, g)
		}
		g.End = m.At
		g.Count++
		g.QuantityAfter = m.QuantityAfter
		g.Net += m.Delta
		switch m.Kind {
		case "in":
			g.In += m.Delta
		case "out":
			g.Out += -m.Delta
		default:
			g.Adjust += m.Delta
		}
		g.Users = addUnique(g.Users, m.User)
		g.Kinds = addUnique(g.Kinds, m.Kind)
		g.Notes = addUnique(g.Notes, m.Note)
		if group == "auto" {
			lastAuto[m.ProductID] = g
		}

		t := totals[m.ProductID]
		if t == nil {
			t = &ProductTotal{ProductID: m.ProductID, ProductName: m.ProductName, Unit: m.Unit, Start: m.QuantityAfter - m.Delta}
			totals[m.ProductID] = t
		}
		t.Count++
		t.Net += m.Delta
		t.End = m.QuantityAfter
		switch m.Kind {
		case "in":
			t.In += m.Delta
		case "out":
			t.Out += -m.Delta
		default:
			t.Adjust += m.Delta
		}
	}

	// mais recentes primeiro
	sort.SliceStable(groups, func(i, j int) bool { return groups[i].End.After(groups[j].End) })
	tl := make([]*ProductTotal, 0, len(totals))
	for _, t := range totals {
		tl = append(tl, t)
	}
	sort.Slice(tl, func(i, j int) bool { return tl[i].ProductName < tl[j].ProductName })

	writeJSON(w, 200, map[string]any{
		"group":     group,
		"groups":    groups,
		"totals":    tl,
		"truncated": truncated,
	})
}

func isAdjust(kind string) bool { return kind == "set" || kind == "reset" }

func hasAdjust(g *HistoryGroup) bool {
	for _, k := range g.Kinds {
		if isAdjust(k) {
			return true
		}
	}
	return false
}
