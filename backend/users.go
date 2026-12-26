package main

import (
	"net/http"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

var usernameRe = regexp.MustCompile(`^[a-z0-9._-]{3,32}$`)

type UserRow struct {
	User
	Active    bool      `json:"active"`
	CreatedAt time.Time `json:"created_at"`
}

func (a *App) handleListUsers(w http.ResponseWriter, r *http.Request) {
	rows, err := a.db.Query(r.Context(), `SELECT id, username, name, is_admin, must_change_password, active, created_at FROM users WHERE NOT is_service ORDER BY active DESC, username`)
	if err != nil {
		writeErr(w, 500, "erro interno")
		return
	}
	defer rows.Close()
	list := []UserRow{}
	for rows.Next() {
		var u UserRow
		if err := rows.Scan(&u.ID, &u.Username, &u.Name, &u.IsAdmin, &u.MustChangePassword, &u.Active, &u.CreatedAt); err != nil {
			writeErr(w, 500, "erro interno")
			return
		}
		list = append(list, u)
	}
	writeJSON(w, 200, list)
}

func (a *App) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username string `json:"username"`
		Name     string `json:"name"`
		Password string `json:"password"`
		IsAdmin  bool   `json:"is_admin"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	in.Username = strings.ToLower(strings.TrimSpace(in.Username))
	in.Name = strings.TrimSpace(in.Name)
	if !usernameRe.MatchString(in.Username) {
		writeErr(w, 400, "usuário: 3 a 32 caracteres (letras minúsculas, números, ponto, traço)")
		return
	}
	if len(in.Password) < 8 {
		writeErr(w, 400, "senha precisa ter pelo menos 8 caracteres")
		return
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.DefaultCost)
	var u UserRow
	err := a.queryRowAs(r, `
		INSERT INTO users (username, name, password_hash, is_admin, must_change_password) VALUES ($1,$2,$3,$4,TRUE)
		ON CONFLICT (username) DO NOTHING
		RETURNING id, username, name, is_admin, must_change_password, active, created_at`, in.Username, in.Name, string(hash), in.IsAdmin).
		Scan(&u.ID, &u.Username, &u.Name, &u.IsAdmin, &u.MustChangePassword, &u.Active, &u.CreatedAt)
	if err != nil {
		writeErr(w, 409, "usuário já existe")
		return
	}
	writeJSON(w, 201, u)
}

func (a *App) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 400, "id inválido")
		return
	}
	if id == userFrom(r).ID {
		writeErr(w, 400, "você não pode remover a si mesmo")
		return
	}
	// Desativa em vez de apagar: o nome continua aparecendo no histórico.
	tag, err := a.execAs(r, `UPDATE users SET active=FALSE WHERE id=$1 AND active AND NOT is_service`, id)
	if err != nil {
		writeErr(w, 500, "erro interno")
		return
	}
	if tag.RowsAffected() == 0 {
		writeErr(w, 404, "usuário não encontrado")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *App) handleResetUserPassword(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 400, "id inválido")
		return
	}
	var in struct {
		Password string `json:"password"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if len(in.Password) < 8 {
		writeErr(w, 400, "senha precisa ter pelo menos 8 caracteres")
		return
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.DefaultCost)
	tag, err := a.execAs(r, `UPDATE users SET password_hash=$1, must_change_password=TRUE WHERE id=$2 AND NOT is_service`, string(hash), id)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, 404, "usuário não encontrado")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *App) handleReactivateUser(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 400, "id inválido")
		return
	}
	tag, err := a.execAs(r, `UPDATE users SET active=TRUE WHERE id=$1 AND NOT active AND NOT is_service`, id)
	if err != nil {
		writeErr(w, 500, "erro interno")
		return
	}
	if tag.RowsAffected() == 0 {
		writeErr(w, 404, "usuário não encontrado")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
