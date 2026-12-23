package webhook_test

import (
	"context"
	"strings"
	"testing"

	"github.com/calnode/calnode/internal/webhook"
)

// The number of the copy person in these tests (made up, like every number here).
const copyPhone = "+51900111222"

// copyEnv is e with "sec" (Carla Ruiz, in Madrid) getting a copy of hostID's notices.
func copyEnv(t *testing.T, e *env, hostID string) {
	t.Helper()
	for _, q := range []string{
		`INSERT INTO users (id, email, name, iana_timezone) VALUES ('sec', 'sec@example.com', 'Carla Ruiz', 'Europe/Madrid')`,
		`INSERT INTO fork_member_phones (user_id, phone, updated_at) VALUES ('sec', '` + copyPhone + `', 'x')`,
		`INSERT INTO fork_host_notice_copies (host_user_id, copy_user_id, created_at) VALUES ('` + hostID + `', 'sec', 'x')`,
	} {
		if _, err := e.db.Exec(q); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
}

func deliveries(t *testing.T, e *env, webhookID string) int {
	t.Helper()
	var n int
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM webhook_deliveries WHERE webhook_id = ?`, webhookID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A host with a copy person: the notice is sent twice - the host's own, untouched, then one
// to the copy person's number. A host nobody follows, an archived copy person and the same
// number twice stay at one delivery; a host with no number still has their copy sent.
func TestEnqueue_hostNoticeCopies(t *testing.T) {
	e := hostEnv(t, "Ventas")
	ctx := context.Background()
	id := waHook(t, e, []string{webhook.EventHostCreated, webhook.EventHostReminder5m}, webhook.AllFields)
	send := func(event string) int {
		t.Helper()
		before := deliveries(t, e, id)
		if err := e.svc.Enqueue(ctx, event, hostPayload()); err != nil {
			t.Fatal(err)
		}
		return deliveries(t, e, id) - before
	}
	exec := func(q string) {
		t.Helper()
		if _, err := e.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}

	if n := send(webhook.EventHostCreated); n != 1 {
		t.Fatalf("no copy person: deliveries = %d; want 1", n)
	}
	own := lastData(t, e, id)["host_whatsapp_message"].(string)

	copyEnv(t, e, testUserID)
	if n := send(webhook.EventHostCreated); n != 2 {
		t.Fatalf("with a copy person: deliveries = %d; want 2 (the host's + the copy)", n)
	}
	d := lastData(t, e, id)
	if d["host_whatsapp"] != strings.TrimPrefix(copyPhone, "+") {
		t.Errorf("copy host_whatsapp = %v; want the copy person's number", d["host_whatsapp"])
	}
	// The client's own destinations never travel in a copy either.
	for _, k := range []string{"attendee_phone", "attendee_whatsapp", "whatsapp_message", "manage_url"} {
		if v, ok := d[k]; ok {
			t.Errorf("a copy carries %s = %v", k, v)
		}
	}
	// The host's own delivery (the first of the two) is exactly what it was without a copy.
	var hostRaw string
	if err := e.db.QueryRow(`SELECT payload FROM webhook_deliveries WHERE webhook_id = ? ORDER BY rowid DESC LIMIT 1 OFFSET 1`, id).Scan(&hostRaw); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(hostRaw, `"host_whatsapp":"34612345678"`) || strings.Contains(hostRaw, "no es tuya") {
		t.Errorf("the host's own notice changed: %s", hostRaw)
	}
	if strings.Contains(own, "no es tuya") {
		t.Errorf("a host nobody follows got a header: %q", own)
	}

	// Same number as the host's own: no second delivery.
	exec(`UPDATE fork_member_phones SET phone = '+34612345678' WHERE user_id = 'sec'`)
	if n := send(webhook.EventHostCreated); n != 1 {
		t.Errorf("same number: deliveries = %d; want 1", n)
	}
	exec(`UPDATE fork_member_phones SET phone = '` + copyPhone + `' WHERE user_id = 'sec'`)

	// The host has no number: the helper is still told, so they can tell the host.
	exec(`DELETE FROM fork_member_phones WHERE user_id = '` + testUserID + `'`)
	if n := send(webhook.EventHostCreated); n != 1 {
		t.Errorf("host with no number: deliveries = %d; want 1 (the copy)", n)
	}
	alone := lastData(t, e, id)
	if alone["host_whatsapp"] != strings.TrimPrefix(copyPhone, "+") {
		t.Errorf("host with no number: sent to %v; want the copy person", alone["host_whatsapp"])
	}
	// It must not claim the host got it too.
	if msg, _ := alone["host_whatsapp_message"].(string); strings.Contains(msg, "también le llega") || !strings.Contains(msg, "te llega solo a ti") {
		t.Errorf("host with no number: header %q", msg)
	}

	// An archived copy person gets nothing.
	exec(`UPDATE users SET archived_at = '2026-09-01T00:00:00Z' WHERE id = 'sec'`)
	if n := send(webhook.EventHostCreated); n != 0 {
		t.Errorf("archived copy person: deliveries = %d; want 0", n)
	}
}

// The header (owner, 22 Dec 2026): the notice is the host's alone, the host is getting this
// same message too, and CALL them when it is about to start. The rest is the host's text.
func TestEnqueue_hostNoticeCopies_headers(t *testing.T) {
	e := hostEnv(t, "Ventas")
	copyEnv(t, e, testUserID)
	id := waHook(t, e, []string{webhook.EventHostCreated, webhook.EventHostReminder5m, webhook.EventHostCancelled}, webhook.AllFields)
	for _, c := range []struct{ event, header, body string }{
		{webhook.EventHostCreated,
			"👀 *AVISO PARA TEST USER*\n_Carla, esta sesión es solo de Test, no es tuya. A Test también le llega este mismo mensaje. Te lo enviamos para que lo sepas y se lo recuerdes._\n\n*Mensaje de Test:*\n\n",
			"*Nombre:* María Pérez"},
		{webhook.EventHostReminder5m,
			"📞 *AVISO PARA TEST USER: empieza en 5 minutos*\n_Carla, esta sesión es solo de Test, no es tuya. A Test también le llega este mismo mensaje. Llámale ahora para que entre a tiempo._\n\n*Mensaje de Test:*\n\n",
			"*ENTRA AHORA:*"}, // the helper can enter too (owner, 9 Dec 2026)
		{webhook.EventHostCancelled,
			"👀 *AVISO PARA TEST USER*\n_Carla, esta sesión es solo de Test, no es tuya. A Test también le llega este mismo mensaje. Te lo enviamos para que lo sepas y se lo recuerdes._\n\n*Mensaje de Test:*\n\n",
			"*Motivo:* _Viaje_"},
	} {
		p := hostPayload()
		p.CancellationReason = "Viaje"
		if err := e.svc.Enqueue(context.Background(), c.event, p); err != nil {
			t.Fatal(err)
		}
		msg, _ := lastData(t, e, id)["host_whatsapp_message"].(string)
		if !strings.HasPrefix(msg, c.header) {
			t.Errorf("%s: header =\n%s\n--- want ---\n%s", c.event, msg, c.header)
		}
		if !strings.Contains(msg, c.body) {
			t.Errorf("%s: missing %q in\n%s", c.event, c.body, msg)
		}
	}
}

// "Pasar a otra persona": the helper of the new host and of the previous one are told; a
// helper who passed the session themselves is not told about it.
func TestEnqueue_hostNoticeCopies_reassign(t *testing.T) {
	e, ctx := reassignEnv(t)
	copyEnv(t, e, testUserID)
	id := waHook(t, e, []string{webhook.EventHostReassigned, webhook.EventHostUnassigned}, webhook.AllFields)

	if err := e.svc.Enqueue(ctx, webhook.EventHostReassigned, hostPayload()); err != nil {
		t.Fatal(err)
	}
	if n := deliveries(t, e, id); n != 2 {
		t.Fatalf("reassigned: deliveries = %d; want 2", n)
	}
	if msg, _ := lastData(t, e, id)["host_whatsapp_message"].(string); !strings.Contains(msg, "AVISO PARA TEST USER") || !strings.Contains(msg, "*Te asignaron una sesión:") {
		t.Errorf("reassigned header: %q", msg)
	}

	if err := e.svc.Enqueue(ctx, webhook.EventHostUnassigned, hostPayload()); err != nil {
		t.Fatal(err)
	}
	if msg, _ := lastData(t, e, id)["host_whatsapp_message"].(string); !strings.Contains(msg, "AVISO PARA TEST USER") || !strings.Contains(msg, "Ya no tienes que atenderla.") {
		t.Errorf("unassigned header: %q", msg)
	}

	before := deliveries(t, e, id)
	mine := webhook.WithReassignment(context.Background(), webhook.Reassignment{PreviousHostID: otherUser, ActorID: "sec"})
	if err := e.svc.Enqueue(mine, webhook.EventHostReassigned, hostPayload()); err != nil {
		t.Fatal(err)
	}
	if n := deliveries(t, e, id) - before; n != 1 {
		t.Errorf("the helper passed it: deliveries = %d; want 1 (the host's only)", n)
	}
}
