package handler_test

// Fork (Agenda Maestros 4x4): "Pasar a otra persona" for mentors and support people (owner
// request, 31 Oct 2026) - who may pass what (fork_team_supervision.go: a member only their
// own upcoming session of their área, the owner and admins any), and who is told
// (fork_host_notices.go teamReassignNotices: the new host, the previous host and the client,
// never the person who did it).

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/calnode/calnode/internal/booking"
	"github.com/calnode/calnode/internal/handler"
	"github.com/calnode/calnode/internal/webhook"
)

const (
	msgNotYours = "Solo puedes pasar a otra persona las sesiones que atiendes tú."
	msgChoose   = "Elige a la persona que atenderá la sesión."
	msgSelf     = "Esa sesión ya es tuya: elige a otra persona."
	msgStarted  = "Esta sesión ya empezó o ya pasó: solo se pasan las sesiones que todavía no empiezan."
	msgType     = "Solo se pueden pasar a otra persona las sesiones de Mentoría o de Soporte."
)

func (f *teamFixture) reassignBody(key, bookingID, body string) (int, string) {
	f.t.Helper()
	rec := f.call(f.h.TeamReassignGuard(f.h.ReassignBooking), http.MethodPost, "/v1/bookings/"+bookingID+"/reassign",
		body, key, "id", bookingID)
	if rec.Code == http.StatusOK {
		return rec.Code, ""
	}
	return rec.Code, errorOf(f.t, rec)
}

// The permission matrix of a MEMBER, every refusal in Spanish and before any write; the
// owner and admins keep passing any session (same-área rule).
func TestTeamReassign_memberPassesOwnSession(t *testing.T) {
	rf := newTeamReassignFixture(t)
	f := rf.teamFixture
	_, oID := seedEventTypeHTTP(t, f.h, f.ownerKey)
	a1 := supAddAdmin(t, f, "a1")
	m1, m2, m5 := "member-key-m1", "member-key-m2", "member-key-m5"

	before := rf.state("bC")
	for _, c := range []struct {
		name, key, body string
		code            int
		want            string
	}{
		{"another member's session", m2, `{"host_id":"m2"}`, http.StatusForbidden, msgNotYours},
		{"to themselves", m1, `{"host_id":"m1"}`, http.StatusBadRequest, msgSelf},
		{"nobody chosen", m1, `{}`, http.StatusBadRequest, msgChoose},
		{"bad JSON", m1, `{"host_id":`, http.StatusBadRequest, msgChoose},
		{"to a support person", m1, `{"host_id":"m5"}`, http.StatusBadRequest, "no tiene un enlace de Mentoría activo"},
		{"to someone with no área", m1, `{"host_id":"m4"}`, http.StatusBadRequest, "no tiene un enlace de Mentoría activo"},
		{"to nobody", m1, `{"host_id":"nadie"}`, http.StatusBadRequest, "Esa persona no existe o está archivada."},
	} {
		code, msg := f.reassignBody(c.key, "bC", c.body)
		if code != c.code || !strings.Contains(msg, c.want) {
			t.Errorf("%s: %d %q; want %d %q", c.name, code, msg, c.code, c.want)
		}
	}
	if got := rf.state("bC"); got != before {
		t.Fatalf("a refused member reassign wrote: %s -> %s", before, got)
	}
	// Unknown booking.
	if code, msg := f.reassignBody(m1, "nope", `{"host_id":"m2"}`); code != http.StatusNotFound || msg != "No existe esa reserva." {
		t.Errorf("unknown booking: %d %q", code, msg)
	}
	// The handler without its guard stays admin-only (the English upstream answer).
	if rec := f.call(f.h.ReassignBooking, http.MethodPost, "/v1/bookings/bC/reassign", `{"host_id":"m2"}`, m1, "id", "bC"); rec.Code != http.StatusForbidden {
		t.Errorf("unguarded member reassign: %d %s", rec.Code, rec.Body.String())
	}

	// Their own session, to another mentor: it moves onto m2's copy, answers and all.
	if code, msg := f.reassignBody(m1, "bC", `{"host_id":"m2"}`); code != http.StatusOK {
		t.Fatalf("mentor passes their own session: %d %q", code, msg)
	}
	if got, want := rf.state("bC"), "m2|"+rf.c2.id+"|m2:1|"+rf.copyQuestion(rf.c2.id); got != want {
		t.Errorf("after m1 -> m2: %s; want %s", got, want)
	}
	// Now it is m2's: m1 may not take it back, m2 may pass it to the template's owner.
	if code, msg := f.reassignBody(m1, "bC", `{"host_id":"m1"}`); code != http.StatusForbidden || msg != msgNotYours {
		t.Errorf("former host: %d %q", code, msg)
	}
	if code, msg := f.reassignBody(m2, "bC", `{"host_id":"`+f.ownerID+`"}`); code != http.StatusOK {
		t.Errorf("mentor passes to the template's owner: %d %q", code, msg)
	}
	// Admins pass any session, members' or the owner's.
	if code, msg := f.reassignBody(a1, "bC", `{"host_id":"m1"}`); code != http.StatusOK {
		t.Errorf("admin passes the owner's session: %d %q", code, msg)
	}

	// Soporte: to another support person only.
	supBooking(t, f, "bS", rf.s5.id, "m5", "2099-03-12T10:00:00Z", "2099-03-12T10:30:00Z")
	if code, msg := f.reassignBody(m5, "bS", `{"host_id":"m1"}`); code != http.StatusBadRequest || !strings.Contains(msg, "no tiene un enlace de Soporte activo") {
		t.Errorf("support person to a mentor: %d %q", code, msg)
	}
	if code, msg := f.reassignBody(m5, "bS", `{"host_id":"m6"}`); code != http.StatusOK {
		t.Errorf("support person to support person: %d %q", code, msg)
	}
	if got, want := rf.state("bS"), "m6|"+rf.s6.id+"|m6:1|"; got != want {
		t.Errorf("after m5 -> m6: %s; want %s", got, want)
	}

	// Started or past, cancelled, or a type outside Mentoría/Soporte: refused.
	past := time.Now().Add(-10 * time.Minute).UTC()
	supBooking(t, f, "bPast", rf.c1.id, "m1", past.Format(time.RFC3339Nano), past.Add(30*time.Minute).Format(time.RFC3339Nano))
	if code, msg := f.reassignBody(m1, "bPast", `{"host_id":"m2"}`); code != http.StatusConflict || msg != msgStarted {
		t.Errorf("started session: %d %q", code, msg)
	}
	supBooking(t, f, "bCan", rf.c1.id, "m1", "2099-04-10T10:00:00Z", "2099-04-10T10:30:00Z")
	mustExec(t, f.db, `UPDATE bookings SET status = 'cancelled' WHERE id = 'bCan'`)
	if code, msg := f.reassignBody(m1, "bCan", `{"host_id":"m2"}`); code != http.StatusConflict || msg != "Esta reserva está cancelada." {
		t.Errorf("cancelled session: %d %q", code, msg)
	}
	// An unpaid Stripe hold (status confirmed, payment pending): not the member's to pass -
	// it may still expire, and neither host would be told.
	supBooking(t, f, "bHold", rf.c1.id, "m1", "2099-04-13T10:00:00Z", "2099-04-13T10:30:00Z")
	mustExec(t, f.db, `UPDATE bookings SET payment_status = 'pending' WHERE id = 'bHold'`)
	holdBefore := rf.state("bHold")
	if code, msg := f.reassignBody(m1, "bHold", `{"host_id":"m2"}`); code != http.StatusConflict ||
		msg != "Esta reserva todavía no está pagada: no se puede pasar a otra persona." {
		t.Errorf("unpaid hold: %d %q", code, msg)
	}
	if rec := f.call(f.h.GetReassignCandidates, http.MethodGet, "/v1/bookings/bHold/reassign-candidates", "", m1, "id", "bHold"); rec.Code != http.StatusConflict {
		t.Errorf("candidates of an unpaid hold: %d %s", rec.Code, rec.Body.String())
	}
	if got := rf.state("bHold"); got != holdBefore {
		t.Errorf("a refused unpaid-hold pass wrote: %s -> %s", holdBefore, got)
	}
	supBooking(t, f, "bOther", oID, "m1", "2099-04-11T10:00:00Z", "2099-04-11T10:30:00Z")
	if code, msg := f.reassignBody(m1, "bOther", `{"host_id":"m2"}`); code != http.StatusForbidden || msg != msgType {
		t.Errorf("another type: %d %q", code, msg)
	}
	// The admin may still pass it (the upstream rule: anyone active).
	if code, msg := f.reassignBody(a1, "bOther", `{"host_id":"m2"}`); code != http.StatusOK {
		t.Errorf("admin, another type: %d %q", code, msg)
	}

	// A member whose área is no longer the session's (a mentor moved to soporte keeps an old
	// Mentoría session): only an admin may pass it.
	supBooking(t, f, "bOld", rf.c1.id, "m1", "2099-04-12T10:00:00Z", "2099-04-12T10:30:00Z")
	mustExec(t, f.db, `UPDATE fork_member_areas SET area = 'soporte' WHERE user_id = 'm1'`)
	if code, msg := f.reassignBody(m1, "bOld", `{"host_id":"m2"}`); code != http.StatusForbidden ||
		msg != "Esta sesión es de Mentoría y tú no estás en esa área: pídele a un administrador que la pase." {
		t.Errorf("área changed: %d %q", code, msg)
	}
	rec := f.call(f.h.GetReassignCandidates, http.MethodGet, "/v1/bookings/bOld/reassign-candidates", "", m1, "id", "bOld")
	if rec.Code != http.StatusForbidden || !strings.Contains(errorOf(t, rec), "pídele a un administrador") {
		t.Errorf("candidates after the área changed: %d %s", rec.Code, rec.Body.String())
	}
}

// The guard's read and the write are separate statements: the transaction re-checks that the
// member still hosts the session and that it has not started, else ErrNotFound and no write.
func TestTeamReassign_memberRecheckedInsideTheTransaction(t *testing.T) {
	rf := newTeamReassignFixture(t)
	f := rf.teamFixture
	ctx := context.Background()
	before := rf.state("bC")
	if _, err := handler.TeamReassignHostAsMemberForTest(f.h, ctx, "bC", "m2", "m2"); !errors.Is(err, booking.ErrNotFound) {
		t.Errorf("no longer (or never) the host: %v; want ErrNotFound", err)
	}
	past := time.Now().Add(-time.Minute).UTC()
	mustExec(t, f.db, `UPDATE bookings SET start_at = ?, end_at = ? WHERE id = 'bC'`,
		past.Format(time.RFC3339Nano), past.Add(30*time.Minute).Format(time.RFC3339Nano))
	if _, err := handler.TeamReassignHostAsMemberForTest(f.h, ctx, "bC", "m2", "m1"); !errors.Is(err, booking.ErrNotFound) {
		t.Errorf("started in between: %v; want ErrNotFound", err)
	}
	if got := rf.state("bC"); got != before {
		t.Errorf("a refused re-check wrote: %s -> %s", before, got)
	}
	mustExec(t, f.db, `UPDATE bookings SET start_at = '2099-03-10T10:00:00Z', end_at = '2099-03-10T10:30:00Z',
		payment_status = 'pending' WHERE id = 'bC'`)
	if _, err := handler.TeamReassignHostAsMemberForTest(f.h, ctx, "bC", "m2", "m1"); !errors.Is(err, booking.ErrNotFound) {
		t.Errorf("unpaid hold in between: %v; want ErrNotFound", err)
	}
	mustExec(t, f.db, `UPDATE bookings SET payment_status = 'none' WHERE id = 'bC'`)
	if got := rf.state("bC"); got != before {
		t.Errorf("a refused re-check wrote: %s -> %s", before, got)
	}
	if b, err := handler.TeamReassignHostAsMemberForTest(f.h, ctx, "bC", "m2", "m1"); err != nil || b.HostID != "m2" {
		t.Errorf("still theirs and upcoming: %v %+v", err, b)
	}
	// The gate's marker approves exactly one booking for exactly one person.
	if !handler.TeamMemberReassignApprovedForTest("bC", "m1", "bC", "m1") ||
		handler.TeamMemberReassignApprovedForTest("bC", "m1", "bX", "m1") ||
		handler.TeamMemberReassignApprovedForTest("bC", "m1", "bC", "m2") {
		t.Error("teamMemberReassignApproved approved the wrong booking or person")
	}
}

// reassignHooks: the owner's two webhooks as in production - the host notices (one webhook,
// flow 49707) and the client's booking.rescheduled (flow 49093), every field ticked.
func reassignHooks(t *testing.T, f *teamFixture) (hostHook, clientHook string) {
	t.Helper()
	ev, _ := json.Marshal([]string{webhook.EventHostCreated, webhook.EventHostCancelled, webhook.EventHostReassigned, webhook.EventHostUnassigned})
	fs, _ := json.Marshal(webhook.AllFields)
	mustExec(t, f.db, `INSERT INTO webhooks (id, user_id, url, events, secret_enc, fields)
		VALUES ('wh-host', ?, 'https://hooks.example.com/host', ?, 'unused', ?)`, f.ownerID, string(ev), string(fs))
	ev, _ = json.Marshal([]string{"booking.created", "booking.cancelled", "booking.rescheduled"})
	mustExec(t, f.db, `INSERT INTO webhooks (id, user_id, url, events, secret_enc, fields)
		VALUES ('wh-client', ?, 'https://hooks.example.com/client', ?, 'unused', ?)`, f.ownerID, string(ev), string(fs))
	return "wh-host", "wh-client"
}

// hostNotice is one host delivery, as "event:host_id".
func hostNotices(t *testing.T, f *teamFixture, hook string) []string {
	t.Helper()
	var out []string
	for _, p := range deliveryPayloads(t, f.db, hook) {
		d, _ := p["data"].(map[string]any)
		out = append(out, p["event"].(string)+":"+d["host_id"].(string))
	}
	return out
}

// The WhatsApp tab: the three new texts are listed, saved and previewed in Go like the
// others; a marker outside its texts is refused on save, naming the text.
func TestWhatsAppMessages_reassignTexts(t *testing.T) {
	h, database, key, _ := setupWorkspaceWithDB(t)
	slug, _ := seedEventTypeHTTP(t, h, key)
	path := "/v1/event-types/" + slug + "/whatsapp-messages"
	got := mustJSON(t, slugCall(h, h.GetWhatsAppMessages, http.MethodGet, path, slug, "", key), http.StatusOK, "GET")
	defaults, _ := got["defaults"].(map[string]any)
	for _, m := range []string{"reassigned", "host_reassigned", "host_unassigned"} {
		if v, ok := got[m]; !ok || v != "" {
			t.Errorf("GET %s = %v", m, v)
		}
		if d, _ := defaults[m].(string); d != webhook.DefaultWhatsAppMessage(m) || d == "" {
			t.Errorf("defaults.%s = %q", m, d)
		}
	}

	p := mustJSON(t, slugCall(h, h.PreviewWhatsAppMessages, http.MethodPost, path+"/preview", slug, `{}`, key), http.StatusOK, "preview")
	userName := scalarOf(t, database, `SELECT name FROM users LIMIT 1`)
	if r, _ := p["reassigned"].(string); !strings.Contains(r, "ahora la atenderá *"+userName+"*") || strings.Contains(r, "Ana Torres") {
		t.Errorf("preview reassigned = %q", r)
	}
	if r, _ := p["host_reassigned"].(string); !strings.Contains(r, "*Te la asignó:* Ana Torres") || !strings.Contains(r, "*Antes la atendía:* Carlos Ramírez") ||
		!strings.Contains(r, "Hora de Perú 🇵🇪") {
		t.Errorf("preview host_reassigned = %q", r)
	}
	if r, _ := p["host_unassigned"].(string); !strings.Contains(r, "*Ahora la atiende:* Carlos Ramírez") || !strings.Contains(r, "*La pasó:* Ana Torres") {
		t.Errorf("preview host_unassigned = %q", r)
	}

	rec := slugCall(h, h.PutWhatsAppMessages, http.MethodPut, path, slug, `{"reassigned":"Lo pasó {asignado_por}"}`, key)
	if rec.Code != http.StatusBadRequest || errorOf(t, rec) != "«Cambio de mentor»: {asignado_por} solo sirve en los avisos al mentor o soporte cuando se pasa una sesión." {
		t.Errorf("PUT {asignado_por} in reassigned: %d %s", rec.Code, rec.Body.String())
	}
	rec = slugCall(h, h.PutWhatsAppMessages, http.MethodPut, path, slug, `{"host_unassigned":"Entra {enlace_mentor}"}`, key)
	if rec.Code != http.StatusBadRequest || !strings.HasPrefix(errorOf(t, rec), "«Aviso al anfitrión: pasaron tu sesión a otra persona»: ") {
		t.Errorf("PUT {enlace_mentor} in host_unassigned: %d %s", rec.Code, rec.Body.String())
	}
	saved := mustJSON(t, slugCall(h, h.PutWhatsAppMessages, http.MethodPut, path, slug,
		`{"reassigned":"Ahora te atiende {mentor} (antes {mentor_anterior}).","host_reassigned":"Te la pasó {asignado_por}. {enlace_mentor}"}`, key),
		http.StatusOK, "PUT reassign texts")
	if saved["reassigned"] != "Ahora te atiende {mentor} (antes {mentor_anterior})." || saved["host_reassigned"] != "Te la pasó {asignado_por}. {enlace_mentor}" {
		t.Errorf("saved = %v", saved)
	}
}

// Who is told on each move: the new host, the previous host and the client - never the
// person who did it. The client's text is "reassigned" on booking.rescheduled.
func TestTeamReassign_noticesNeverToTheActor(t *testing.T) {
	rf := newTeamReassignFixture(t)
	f := rf.teamFixture
	mustExec(t, f.db, `INSERT INTO fork_member_phones (user_id, phone, updated_at) VALUES
		('m1','+51911000001','x'), ('m2','+51911000002','x'), (?, '+51911000009','x')`, f.ownerID)
	mustExec(t, f.db, `INSERT INTO booking_attendees (id, booking_id, name, email, iana_timezone, is_organizer)
		VALUES ('att-bC', 'bC', 'María Pérez', 'maria@example.com', 'America/Lima', 1)`)
	hostHook, clientHook := reassignHooks(t, f)
	ownerName := f.scalar(`SELECT name FROM users WHERE id = ?`, f.ownerID)

	step := func(key, to string, clients int, want []string) {
		t.Helper()
		if code, msg := f.reassignBody(key, "bC", `{"host_id":"`+to+`"}`); code != http.StatusOK {
			t.Fatalf("reassign to %s: %d %q", to, code, msg)
		}
		waitDeliveries(t, f.db, clientHook, clients) // queued after both host notices
		if got := hostNotices(t, f, hostHook); strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("after the reassign to %s: host notices %v; want %v", to, got, want)
		}
	}

	// 1. The owner passes m1's session to m2: both mentors are told, the owner is not.
	step(f.ownerKey, "m2", 1, []string{"booking.host_reassigned:m2", "booking.host_unassigned:m1"})
	got := deliveryPayloads(t, f.db, hostHook)
	msg, _ := got[0]["data"].(map[string]any)["host_whatsapp_message"].(string)
	if !strings.Contains(msg, "*Te la asignó:* "+ownerName) || !strings.Contains(msg, "*Antes la atendía:* Mentor m1") ||
		!strings.Contains(msg, "*Tema a tratar* \"Ventas\"") {
		t.Errorf("host_reassigned to m2 =\n%s", msg)
	}
	msg, _ = got[1]["data"].(map[string]any)["host_whatsapp_message"].(string)
	if !strings.Contains(msg, "*Ahora la atiende:* Mentor m2") || !strings.Contains(msg, "*La pasó:* "+ownerName) {
		t.Errorf("host_unassigned to m1 =\n%s", msg)
	}
	client := deliveryPayloads(t, f.db, clientHook)[0]
	cd, _ := client["data"].(map[string]any)
	cmsg, _ := cd["whatsapp_message"].(string)
	if client["event"] != "booking.rescheduled" || !strings.Contains(cmsg, "ahora la atenderá *Mentor m2*") ||
		!strings.Contains(cmsg, "La fecha y la hora no cambian.") || strings.Contains(cmsg, "hubo un cambio") {
		t.Errorf("client notice = %v\n%s", client["event"], cmsg)
	}
	for _, k := range []string{"host_phone", "host_whatsapp", "host_whatsapp_message"} {
		if _, ok := cd[k]; ok {
			t.Errorf("the client's booking.rescheduled carries %s", k)
		}
	}

	// 2. m2 passes their own session back to m1: m1 is told (by m2), m2 is not.
	step("member-key-m2", "m1", 2, []string{"booking.host_reassigned:m2", "booking.host_unassigned:m1", "booking.host_reassigned:m1"})
	got = deliveryPayloads(t, f.db, hostHook)
	msg, _ = got[2]["data"].(map[string]any)["host_whatsapp_message"].(string)
	if !strings.Contains(msg, "*Te la asignó:* Mentor m2") || !strings.Contains(msg, "*Antes la atendía:* Mentor m2") {
		t.Errorf("host_reassigned to m1 by m2 =\n%s", msg)
	}

	// 3. The owner takes the session: the owner is not told "te asignaron", m1 is told it left.
	step(f.ownerKey, f.ownerID, 3, []string{"booking.host_reassigned:m2", "booking.host_unassigned:m1",
		"booking.host_reassigned:m1", "booking.host_unassigned:m1"})

	// 4. The owner passes a session they host: the new host is told, the owner is not.
	step(f.ownerKey, "m2", 4, []string{"booking.host_reassigned:m2", "booking.host_unassigned:m1",
		"booking.host_reassigned:m1", "booking.host_unassigned:m1", "booking.host_reassigned:m2"})

	// Never a booking.host_created on a move.
	for _, n := range hostNotices(t, f, hostHook) {
		if strings.HasPrefix(n, webhook.EventHostCreated) {
			t.Errorf("host_created on a reassign: %s", n)
		}
	}
}
