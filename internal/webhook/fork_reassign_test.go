package webhook_test

// Fork (Agenda Maestros 4x4): "Pasar a otra persona" (fork_reassign.go) - the two host
// notices (host_reassigned to the new host, host_unassigned to the previous one), the
// client's "reassigned" text on booking.rescheduled, the markers {asignado_por} and
// {mentor_anterior}, and where each may be used.

import (
	"context"
	"strings"
	"testing"

	"github.com/calnode/calnode/internal/webhook"
)

func TestReassignEventsAndMoments(t *testing.T) {
	for _, e := range []string{webhook.EventHostReassigned, webhook.EventHostUnassigned} {
		if !webhook.IsHostEvent(e) {
			t.Errorf("IsHostEvent(%q) = false", e)
		}
		if webhook.WhatsAppMomentForEvent(e) != "" {
			t.Errorf("WhatsAppMomentForEvent(%q) answered for a host event", e)
		}
	}
	if webhook.EventHostReassigned != "booking.host_reassigned" || webhook.EventHostUnassigned != "booking.host_unassigned" {
		t.Error("the event names FunnelChat's webhook subscribes to changed")
	}
	if webhook.HostWhatsAppMomentForEvent(webhook.EventHostReassigned) != webhook.WhatsAppHostReassigned ||
		webhook.HostWhatsAppMomentForEvent(webhook.EventHostUnassigned) != webhook.WhatsAppHostUnassigned {
		t.Error("HostWhatsAppMomentForEvent maps the reassign notices to the wrong moments")
	}
	// Without a context, booking.rescheduled stays "rescheduled": the reassign text is chosen
	// by the delivery's context only.
	if webhook.WhatsAppMomentForEvent("booking.rescheduled") != webhook.WhatsAppRescheduled {
		t.Error("booking.rescheduled lost its own moment")
	}
	for _, m := range []string{webhook.WhatsAppReassigned, webhook.WhatsAppHostReassigned, webhook.WhatsAppHostUnassigned} {
		if !webhook.ValidWhatsAppMoment(m) || webhook.DefaultWhatsAppMessage(m) == "" || !webhook.IsReassignMoment(m) {
			t.Errorf("moment %s: valid/default/reassign wrong", m)
		}
	}
	if webhook.IsHostMoment(webhook.WhatsAppReassigned) || !webhook.IsHostMoment(webhook.WhatsAppHostReassigned) ||
		!webhook.IsHostMoment(webhook.WhatsAppHostUnassigned) {
		t.Error("IsHostMoment: reassigned is the client's; the other two the host's")
	}
	if webhook.IsHostReassignMoment(webhook.WhatsAppReassigned) || webhook.IsReassignMoment(webhook.WhatsAppRescheduled) ||
		webhook.IsReassignMoment(webhook.WhatsAppHostCreated) {
		t.Error("IsReassignMoment / IsHostReassignMoment too wide")
	}
	if len(webhook.WhatsAppClientMoments) != 7 || len(webhook.WhatsAppHostMoments) != 5 {
		t.Errorf("client %v host %v", webhook.WhatsAppClientMoments, webhook.WhatsAppHostMoments)
	}
}

// {mentor_anterior} only in the three texts of the move, {asignado_por} only in its two host
// texts (never the client's), no {enlace_mentor} in host_unassigned, and the host data never in
// the client's "reassigned".
func TestRenderWhatsAppMoment_reassignMarkers(t *testing.T) {
	v := webhook.WhatsAppValues{
		Nombre: "María", Mentor: "Luis", Enlace: "https://e", Cancelar: "https://c",
		Correo: "m@x.com", EnlaceMentor: "https://h", MentorAnterior: "Carlos", AsignadoPor: "Ana",
	}
	tmpl := "Hola {nombre}\nAtiende: {mentor}\nAntes: {mentor_anterior}\nPasó: {asignado_por}\nEntra: {enlace}\n" +
		"Host: {enlace_mentor}\nCorreo: {correo}"
	for _, c := range []struct{ moment, want string }{
		{webhook.WhatsAppReassigned, "Hola María\nAtiende: Luis\nAntes: Carlos\nEntra: https://e"},
		{webhook.WhatsAppHostReassigned, "Hola María\nAtiende: Luis\nAntes: Carlos\nPasó: Ana\nHost: https://h\nCorreo: m@x.com"},
		{webhook.WhatsAppHostUnassigned, "Hola María\nAtiende: Luis\nAntes: Carlos\nPasó: Ana\nCorreo: m@x.com"},
		{webhook.WhatsAppRescheduled, "Hola María\nAtiende: Luis\nEntra: https://e"},
		{webhook.WhatsAppHostCreated, "Hola María\nAtiende: Luis\nHost: https://h\nCorreo: m@x.com"},
	} {
		if got := webhook.RenderWhatsAppMoment(c.moment, tmpl, v); got != c.want {
			t.Errorf("%s = %q; want %q", c.moment, got, c.want)
		}
	}
}

// The save check for the new texts and markers, word for word in host-notices.ts.
func TestWhatsAppMarkerMisuse_reassign(t *testing.T) {
	for _, c := range []struct{ moment, tmpl, want string }{
		{webhook.WhatsAppReassigned, "Ahora: {mentor}; antes {mentor_anterior}. {enlace} {cancelar}", ""},
		{webhook.WhatsAppHostReassigned, "{asignado_por} {mentor_anterior} {enlace_mentor} {cliente} {fecha_mentor}", ""},
		{webhook.WhatsAppHostUnassigned, "{asignado_por} {mentor_anterior} {mentor} {nombre} {fecha_mentor}", ""},
		{webhook.WhatsAppHostUnassigned, "Entra: {enlace_mentor}",
			"{enlace_mentor} no sirve en el aviso de sesión pasada a otra persona: esa sesión ya no es suya."},
		{webhook.WhatsAppHostUnassigned, "Cliente: {cancelar} {enlace_mentor}",
			"{enlace} y {cancelar} son del cliente; en el aviso de sesión pasada a otra persona no hace falta ningún enlace."},
		{webhook.WhatsAppHostReassigned, "Entra: {enlace}",
			"En los avisos al anfitrión usa {enlace_mentor}; {enlace} y {cancelar} son del cliente."},
		{webhook.WhatsAppReassigned, "Entra: {enlace_mentor}", "{enlace_mentor} solo sirve en los avisos al anfitrión."},
		{webhook.WhatsAppReassigned, "Lo pasó {asignado_por}",
			"{asignado_por} solo sirve en los avisos al mentor o soporte cuando se pasa una sesión."},
		{webhook.WhatsAppHostReassigned, "Motivo: {motivo}", "{motivo} solo sirve en los mensajes de cancelación."},
		{webhook.WhatsAppRescheduled, "Antes: {mentor_anterior}", "{mentor_anterior} solo sirve en los mensajes de cambio de mentor."},
		{webhook.WhatsAppHostCreated, "{ Mentor_Anterior }", "{mentor_anterior} solo sirve en los mensajes de cambio de mentor."},
		{webhook.WhatsAppHostCancelled, "{asignado_por}",
			"{asignado_por} solo sirve en los avisos al mentor o soporte cuando se pasa una sesión."},
		{webhook.WhatsAppCreated, "{asignado_por}",
			"{asignado_por} solo sirve en los avisos al mentor o soporte cuando se pasa una sesión."},
	} {
		if got := webhook.WhatsAppMarkerMisuse(c.moment, c.tmpl); got != c.want {
			t.Errorf("WhatsAppMarkerMisuse(%s, %q) = %q; want %q", c.moment, c.tmpl, got, c.want)
		}
	}
	// The default texts pass their own check.
	for _, m := range webhook.WhatsAppMoments {
		if why := webhook.WhatsAppMarkerMisuse(m, webhook.DefaultWhatsAppMessage(m)); why != "" {
			t.Errorf("default %s refused: %s", m, why)
		}
	}
}

// reassignEnv: hostEnv (the booking bk-wa now hosted by testUserID, "Test User", in Madrid;
// client María in Lima), testUserID is the workspace owner (its webhooks receive everyone's
// notices); otherUser ("Other User", Lima, with a number) attended it before and u-admin
// ("Ana Admin") passed it.
func reassignEnv(t *testing.T) (*env, context.Context) {
	t.Helper()
	e := hostEnv(t, "Ventas")
	for _, q := range []string{
		`UPDATE users SET is_owner = 1, is_admin = 1 WHERE id = '` + testUserID + `'`,
		`UPDATE users SET iana_timezone = 'America/Lima' WHERE id = '` + otherUser + `'`,
		`INSERT INTO fork_member_phones (user_id, phone, updated_at) VALUES ('` + otherUser + `', '+51911222333', 'x')`,
		`INSERT INTO users (id, email, name) VALUES ('u-admin', 'ana@example.com', 'Ana Admin')`,
	} {
		if _, err := e.db.Exec(q); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
	ctx := webhook.WithReassignment(context.Background(), webhook.Reassignment{PreviousHostID: otherUser, ActorID: "u-admin"})
	return e, ctx
}

// The NEW host: the client's details like «Nueva sesión agendada», the date in their zone,
// who assigned it and from whom; the payload addresses only them.
func TestEnqueue_hostReassigned_defaultTextAndAudience(t *testing.T) {
	e, ctx := reassignEnv(t)
	hook := waHook(t, e, []string{webhook.EventHostReassigned, webhook.EventHostUnassigned}, webhook.AllFields)
	if err := e.svc.Enqueue(ctx, webhook.EventHostReassigned, hostPayload()); err != nil {
		t.Fatal(err)
	}
	data := lastData(t, e, hook)
	want := "*Te asignaron una sesión: Soporte 1 a 1*\n" +
		"*Te la asignó:* Ana Admin\n" +
		"*Antes la atendía:* Other User\n" +
		"\n" +
		"*Nombre:* María Pérez (Perú 🇵🇪)\n" +
		"\n" +
		"*Correo electrónico:* maria@example.com\n" +
		"\n" +
		"*Número:* +51987654321\n" +
		"\n" +
		"*Tema a tratar* \"Ventas\"\n" +
		"\n" +
		"*FECHA Y HORA:*\n" +
		"martes 29 de septiembre, 5:00 p. m.\n" + // the NEW host's Madrid
		"Hora de España 🇪🇸 (Madrid)"
	if got := data["host_whatsapp_message"]; got != want {
		t.Errorf("host_reassigned =\n%v\n--- want ---\n%s", got, want)
	}
	if data["host_whatsapp"] != "34612345678" || data["host_id"] != testUserID {
		t.Errorf("host_reassigned destination = %v / %v", data["host_whatsapp"], data["host_id"])
	}
	for _, k := range []string{"attendee_phone", "attendee_whatsapp", "whatsapp_message", "manage_url"} {
		if v, ok := data[k]; ok {
			t.Errorf("host_reassigned carries %s = %v", k, v)
		}
	}

	// Without the reassignment in the context (never the case in the handler), the two lines
	// about the move drop instead of reading empty.
	if err := e.svc.Enqueue(context.Background(), webhook.EventHostReassigned, hostPayload()); err != nil {
		t.Fatal(err)
	}
	if msg, _ := lastData(t, e, hook)["host_whatsapp_message"].(string); strings.Contains(msg, "asignó") || strings.Contains(msg, "Antes") ||
		!strings.HasPrefix(msg, "*Te asignaron una sesión: Soporte 1 a 1*\n\n*Nombre:*") {
		t.Errorf("host_reassigned without a reassignment = %q", msg)
	}
}

// The PREVIOUS host: routed by p.HostID = them (their number, their zone), {mentor} = who
// attends now, no way in, and no client destination in the payload.
func TestEnqueue_hostUnassigned_previousHostZoneAndNoLink(t *testing.T) {
	e, ctx := reassignEnv(t)
	hook := waHook(t, e, []string{webhook.EventHostUnassigned}, webhook.AllFields)
	// A saved text that writes {enlace_mentor} past the panel's check: the line goes, no /h code.
	if err := e.svc.SetWhatsAppMessages(ctx, "et-wa", map[string]string{
		webhook.WhatsAppHostUnassigned: webhook.DefaultWhatsAppMessage(webhook.WhatsAppHostUnassigned) + "\nEntra: {enlace_mentor}",
	}); err != nil {
		t.Fatal(err)
	}
	p := hostPayload()
	p.HostID = otherUser
	if err := e.svc.Enqueue(ctx, webhook.EventHostUnassigned, p); err != nil {
		t.Fatal(err)
	}
	data := lastData(t, e, hook)
	want := "🔁 *Tu sesión pasó a otra persona: Soporte 1 a 1*\n" +
		"*Ahora la atiende:* Test User\n" +
		"*La pasó:* Ana Admin\n" +
		"\n" +
		"*Cliente:* María Pérez\n" +
		"📅 martes 29 de septiembre, 10:00 a. m.\n" + // the PREVIOUS host's Lima, not the booking host's Madrid
		"Hora de Perú 🇵🇪\n" +
		"\n" +
		"Ya no tienes que atenderla."
	if got := data["host_whatsapp_message"]; got != want {
		t.Errorf("host_unassigned =\n%v\n--- want ---\n%s", got, want)
	}
	if data["host_whatsapp"] != "51911222333" || data["host_id"] != otherUser {
		t.Errorf("host_unassigned destination = %v / %v", data["host_whatsapp"], data["host_id"])
	}
	for _, k := range []string{"attendee_phone", "attendee_whatsapp", "whatsapp_message", "manage_url"} {
		if v, ok := data[k]; ok {
			t.Errorf("host_unassigned carries %s = %v", k, v)
		}
	}
	var codes int
	e.db.QueryRow(`SELECT COUNT(*) FROM fork_host_short_links`).Scan(&codes)
	if codes != 0 {
		t.Errorf("host_unassigned minted %d host codes; want 0", codes)
	}
}

// The client: booking.rescheduled of a reassignment carries "reassigned" (the new person,
// same date), a real change of date keeps "rescheduled"; {asignado_por} never reaches them.
func TestEnqueue_rescheduledOfAReassignment_clientText(t *testing.T) {
	e, ctx := reassignEnv(t)
	hook := waHook(t, e, []string{"booking.rescheduled"}, webhook.AllFields)
	if err := e.svc.Enqueue(ctx, "booking.rescheduled", hostPayload()); err != nil {
		t.Fatal(err)
	}
	data := lastData(t, e, hook)
	want := "Hola María Pérez 👋\n" +
		"Tu sesión de *Soporte 1 a 1* del martes 29 de septiembre, a las 10:00 a. m., ahora la atenderá *Test User*.\n" +
		"La fecha y la hora no cambian.\n" +
		"Para entrar a la sesión: https://meet.example.com/sala-cliente\n" +
		"Si necesitas cancelar o cambiar la fecha: https://citas.example.com/manage/0a1b2c"
	if got := data["whatsapp_message"]; got != want {
		t.Errorf("reassigned =\n%v\n--- want ---\n%s", got, want)
	}
	if data["attendee_whatsapp"] != "51987654321" {
		t.Errorf("the client's destination = %v", data["attendee_whatsapp"])
	}
	for _, k := range []string{"host_phone", "host_whatsapp", "host_whatsapp_message"} {
		if v, ok := data[k]; ok {
			t.Errorf("booking.rescheduled carries %s = %v", k, v)
		}
	}
	// A saved text may name the previous person; {asignado_por} could not be saved here, and
	// written straight into the table it resolves empty (its line goes).
	if _, err := e.db.Exec(`INSERT INTO event_type_whatsapp_messages (event_type_id, moment, body)
		VALUES ('et-wa', 'reassigned', 'Antes: {mentor_anterior}
Ahora: {mentor}
Pasó: {asignado_por}')`); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Enqueue(ctx, "booking.rescheduled", hostPayload()); err != nil {
		t.Fatal(err)
	}
	if got := lastData(t, e, hook)["whatsapp_message"]; got != "Antes: Other User\nAhora: Test User" {
		t.Errorf("saved reassigned = %q", got)
	}
	// No reassignment: the plain change-of-date text.
	if err := e.svc.Enqueue(context.Background(), "booking.rescheduled", hostPayload()); err != nil {
		t.Fatal(err)
	}
	if msg, _ := lastData(t, e, hook)["whatsapp_message"].(string); !strings.HasPrefix(msg, "Hola María Pérez, hubo un cambio en tu sesión") {
		t.Errorf("rescheduled = %q", msg)
	}
}

// The manage link is minted for the text the delivery really carries: a reassigned text
// without {cancelar} needs none even when the rescheduled one has it, and vice versa.
func TestWhatsAppNeedsManageURL_reassignment(t *testing.T) {
	e, ctx := reassignEnv(t)
	waHook(t, e, []string{"booking.rescheduled"}, []string{webhook.FieldWhatsAppMessage})
	need := func(ctx context.Context) bool {
		t.Helper()
		ok, err := e.svc.WhatsAppNeedsManageURL(ctx, "booking.rescheduled", testUserID, "bk-wa")
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !need(ctx) || !need(context.Background()) {
		t.Error("both default texts use {cancelar}: want true")
	}
	if err := e.svc.SetWhatsAppMessages(ctx, "et-wa", map[string]string{webhook.WhatsAppReassigned: "Ahora te atiende {mentor}."}); err != nil {
		t.Fatal(err)
	}
	if need(ctx) {
		t.Error("the saved reassigned text has no {cancelar}: want false")
	}
	if !need(context.Background()) {
		t.Error("a real change of date still uses the rescheduled text: want true")
	}
}
