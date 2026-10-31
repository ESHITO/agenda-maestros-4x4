package webhook

// Fork (Agenda Maestros 4x4): "Pasar a otra persona" (owner request, 31 Oct 2026). When a
// session passes to another person, three people may be told, each with their own text:
//
//	the NEW host       booking.host_reassigned  → moment host_reassigned  (fork_host.go)
//	the PREVIOUS host  booking.host_unassigned  → moment host_unassigned  (fork_host.go)
//	the CLIENT         booking.rescheduled      → moment reassigned       (fork_whatsapp.go)
//
// Never the person who did it (handler.teamReassignNotices decides who gets the two host
// notices). The client's text travels on booking.rescheduled - the event its webhook and
// FunnelChat flow already receive - and the handler marks it as a reassignment by putting a
// Reassignment in the context it gives Enqueue (and WhatsAppNeedsManageURL): the context is
// the only channel, so BookingPayload (the payload upstream shapes) is untouched and a
// booking.rescheduled without one (a real change of date) keeps its own text.
//
// The Reassignment also carries who did it and who attended before, for {asignado_por} and
// {mentor_anterior}; names are read when the text is rendered.

import (
	"context"
	"database/sql"
	"errors"
)

// Reassignment describes one "Pasar a otra persona": who attended before and who did it.
type Reassignment struct {
	PreviousHostID string // the host before the move ({mentor_anterior})
	ActorID        string // the signed-in person who passed it ({asignado_por})
}

type reassignmentKey struct{}

// WithReassignment marks ctx as the side effects of a reassignment: booking.rescheduled
// enqueued with it renders the client's "reassigned" text, and the two host notices fill
// {asignado_por} and {mentor_anterior} from it.
func WithReassignment(ctx context.Context, r Reassignment) context.Context {
	return context.WithValue(ctx, reassignmentKey{}, r)
}

// reassignmentFrom is the Reassignment WithReassignment put in ctx.
func reassignmentFrom(ctx context.Context) (Reassignment, bool) {
	r, ok := ctx.Value(reassignmentKey{}).(Reassignment)
	return r, ok
}

// clientMomentFor is the client moment a delivery of event carries: WhatsAppMomentForEvent,
// except booking.rescheduled of a reassignment, which carries "reassigned".
func clientMomentFor(ctx context.Context, event string) string {
	moment := WhatsAppMomentForEvent(event)
	if moment == WhatsAppRescheduled {
		if _, ok := reassignmentFrom(ctx); ok {
			return WhatsAppReassigned
		}
	}
	return moment
}

// reassignNames are users.name of r.ActorID ({asignado_por}) and of r.PreviousHostID
// ({mentor_anterior}); "" when unknown - the line holding the marker then drops.
func (s *Service) reassignNames(ctx context.Context, r Reassignment) (asignadoPor, mentorAnterior string) {
	return s.userName(ctx, r.ActorID), s.userName(ctx, r.PreviousHostID)
}

// userName is users.name of id, "" when there is none (or on a read error, logged).
func (s *Service) userName(ctx context.Context, id string) string {
	if id == "" {
		return ""
	}
	var name string
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(name, '') FROM users WHERE id = ?`, id).Scan(&name)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		s.log().ErrorContext(ctx, "reassign notice: read a name", "error", err, "user_id", id)
	}
	return name
}
