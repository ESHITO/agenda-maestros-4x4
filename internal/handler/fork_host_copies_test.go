package handler_test

// Fork (Agenda Maestros 4x4): who gets a copy of a person's host notices
// (fork_host_copies.go) - owner only, the validation, and that a PUT replaces the list.

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/calnode/calnode/internal/handler"
)

func noticeCopies(t *testing.T, h *handler.Handler, method, key, userID, body string) *httptest.ResponseRecorder {
	t.Helper()
	fn := h.GetNoticeCopies
	if method == http.MethodPut {
		fn = h.PutNoticeCopies
	}
	req := authReq(method, "/v1/users/"+userID+"/notice-copies", body, key)
	req.SetPathValue("id", userID)
	rec := httptest.NewRecorder()
	h.RequireAuth(fn)(rec, req)
	return rec
}

func TestNoticeCopies_ownerOnlyAndReplaces(t *testing.T) {
	h, database, ownerKey, _ := setupWorkspaceWithDB(t)
	adminKey := addMember(t, database, "a1", "UTC")
	mustExec(t, database, `UPDATE users SET is_admin = 1 WHERE id = 'a1'`)
	memberKey := addMember(t, database, "m1", "UTC")
	addMember(t, database, "m2", "UTC")
	addMember(t, database, "x1", "UTC")
	mustExec(t, database, `UPDATE users SET archived_at = '2026-09-01T00:00:00Z' WHERE id = 'x1'`)

	const m2 = `{"user_ids":["m2"]}`
	for _, c := range []struct {
		name, method, key, target, body string
		want                            int
	}{
		{"admin reads", http.MethodGet, adminKey, "m1", "", http.StatusForbidden},
		{"admin sets", http.MethodPut, adminKey, "m1", m2, http.StatusForbidden},
		{"member sets their own", http.MethodPut, memberKey, "m1", m2, http.StatusForbidden},
		{"nobody signed in", http.MethodPut, "", "m1", m2, http.StatusUnauthorized},
		{"unknown host", http.MethodPut, ownerKey, "nobody", m2, http.StatusNotFound},
		{"archived host", http.MethodPut, ownerKey, "x1", m2, http.StatusNotFound},
		{"unknown helper", http.MethodPut, ownerKey, "m1", `{"user_ids":["nobody"]}`, http.StatusBadRequest},
		{"archived helper", http.MethodPut, ownerKey, "m1", `{"user_ids":["x1"]}`, http.StatusBadRequest},
		{"themselves", http.MethodPut, ownerKey, "m1", `{"user_ids":["m1"]}`, http.StatusBadRequest},
		{"no list", http.MethodPut, ownerKey, "m1", `{}`, http.StatusBadRequest},
		{"too many", http.MethodPut, ownerKey, "m1", `{"user_ids":["1","2","3","4","5","6"]}`, http.StatusBadRequest},
	} {
		if rec := noticeCopies(t, h, c.method, c.key, c.target, c.body); rec.Code != c.want {
			t.Errorf("%s: %d; want %d - %s", c.name, rec.Code, c.want, rec.Body.String())
		}
	}
	if n := scalarOf(t, database, `SELECT COUNT(*) FROM fork_host_notice_copies`); n != "0" {
		t.Fatalf("a refused request wrote %s rows", n)
	}

	rec := noticeCopies(t, h, http.MethodPut, ownerKey, "m1", `{"user_ids":["m2","m2"]}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"user_ids":["m2"]`) || !strings.Contains(rec.Body.String(), `"has_whatsapp":false`) {
		t.Errorf("owner adds m2: %d %s", rec.Code, rec.Body.String())
	}
	if rec := noticeCopies(t, h, http.MethodPut, ownerKey, "m1", `{"user_ids":["a1"]}`); !strings.Contains(rec.Body.String(), `"user_ids":["a1"]`) {
		t.Errorf("a PUT replaces the list: %s", rec.Body.String())
	}
	if rec := noticeCopies(t, h, http.MethodPut, ownerKey, "m1", `{"user_ids":[]}`); rec.Code != http.StatusOK {
		t.Errorf("empty the list: %d", rec.Code)
	}
	if rec := noticeCopies(t, h, http.MethodGet, ownerKey, "m1", ""); !strings.Contains(rec.Body.String(), `"user_ids":[]`) {
		t.Errorf("after emptying: %s", rec.Body.String())
	}
}
