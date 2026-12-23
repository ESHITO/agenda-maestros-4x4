package handler

// Fork (Agenda Maestros 4x4): who gets a COPY of a person's host notices (webhook/fork_host_copies.go).
//
//	GET /v1/users/{id}/notice-copies   {"user_ids": [...], "people": [{"id","name","has_whatsapp"}]}
//	PUT /v1/users/{id}/notice-copies   {"user_ids": [...]}   replaces the list ([] = none)
//
// OWNER ONLY (403 otherwise): the owner decides who follows whose sessions. A copy person
// needs their own WhatsApp number to receive anything (has_whatsapp tells the panel).

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

type noticeCopyPerson struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	HasWhatsApp bool   `json:"has_whatsapp"`
	Phone       string `json:"phone"` // E.164, "" when none (owner-only endpoint)
}

type noticeCopiesJSON struct {
	UserIDs []string           `json:"user_ids"`
	People  []noticeCopyPerson `json:"people"`
}

func (h *Handler) noticeCopiesOf(r *http.Request, hostID string) (noticeCopiesJSON, error) {
	out := noticeCopiesJSON{UserIDs: []string{}, People: []noticeCopyPerson{}}
	rows, err := h.db.QueryContext(r.Context(), `
		SELECT c.copy_user_id, COALESCE(u.name, ''),
		       EXISTS (SELECT 1 FROM fork_member_phones p WHERE p.user_id = c.copy_user_id),
		       COALESCE((SELECT p.phone FROM fork_member_phones p WHERE p.user_id = c.copy_user_id), '')
		FROM fork_host_notice_copies c JOIN users u ON u.id = c.copy_user_id
		WHERE c.host_user_id = ? AND u.archived_at IS NULL
		ORDER BY c.created_at, c.copy_user_id`, hostID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var p noticeCopyPerson
		if err := rows.Scan(&p.ID, &p.Name, &p.HasWhatsApp, &p.Phone); err != nil {
			return out, err
		}
		out.UserIDs = append(out.UserIDs, p.ID)
		out.People = append(out.People, p)
	}
	return out, rows.Err()
}

func (h *Handler) noticeCopiesTarget(w http.ResponseWriter, r *http.Request) (string, bool) {
	actor, _ := userFromContext(r.Context())
	if !actor.IsOwner {
		h.writeError(w, http.StatusForbidden, "Solo el propietario decide quién recibe copia de los avisos de otra persona.")
		return "", false
	}
	id := r.PathValue("id")
	var archived sql.NullString
	err := h.db.QueryRowContext(r.Context(), `SELECT archived_at FROM users WHERE id = ?`, id).Scan(&archived)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && archived.Valid) {
		h.writeError(w, http.StatusNotFound, "No existe esa persona.")
		return "", false
	}
	if err != nil {
		h.logger.ErrorContext(r.Context(), "notice copies: load target", "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return "", false
	}
	return id, true
}

// GetNoticeCopies answers who gets a copy of {id}'s notices.
func (h *Handler) GetNoticeCopies(w http.ResponseWriter, r *http.Request) {
	id, ok := h.noticeCopiesTarget(w, r)
	if !ok {
		return
	}
	out, err := h.noticeCopiesOf(r, id)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "notice copies: read", "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	h.writeJSON(w, http.StatusOK, out)
}

// PutNoticeCopies replaces the list of people who get a copy of {id}'s notices.
func (h *Handler) PutNoticeCopies(w http.ResponseWriter, r *http.Request) {
	id, ok := h.noticeCopiesTarget(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	var req struct {
		UserIDs []string `json:"user_ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.UserIDs == nil {
		h.writeError(w, http.StatusBadRequest, "Falta «user_ids» (la lista de personas, o [] para ninguna).")
		return
	}
	if len(req.UserIDs) > 5 {
		h.writeError(w, http.StatusBadRequest, "Como máximo 5 personas reciben copia.")
		return
	}
	seen := map[string]bool{}
	for _, c := range req.UserIDs {
		if c == id {
			h.writeError(w, http.StatusBadRequest, "Una persona ya recibe sus propios avisos: no se pone copia a sí misma.")
			return
		}
		var archived sql.NullString
		err := h.db.QueryRowContext(r.Context(), `SELECT archived_at FROM users WHERE id = ?`, c).Scan(&archived)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && archived.Valid) {
			h.writeError(w, http.StatusBadRequest, "Una de las personas elegidas no existe o está archivada.")
			return
		}
		if err != nil {
			h.writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		seen[c] = true
	}
	tx, err := h.db.BeginTx(r.Context(), nil)
	if err != nil {
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	defer tx.Rollback() //nolint:errcheck
	if _, err := tx.ExecContext(r.Context(), `DELETE FROM fork_host_notice_copies WHERE host_user_id = ?`, id); err != nil {
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	now := time.Now().UTC().Format(time.RFC3339)
	for c := range seen {
		if _, err := tx.ExecContext(r.Context(),
			`INSERT INTO fork_host_notice_copies (host_user_id, copy_user_id, created_at) VALUES (?, ?, ?)`, id, c, now); err != nil {
			h.writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
	}
	if err := tx.Commit(); err != nil {
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	out, err := h.noticeCopiesOf(r, id)
	if err != nil {
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	h.writeJSON(w, http.StatusOK, out)
}
