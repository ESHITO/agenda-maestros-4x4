package webhook

// Fork (Agenda Maestros 4x4): COPIES of the host notices (owner request, 8 Dec 2026).
//
// A host can have someone who helps them keep up with their sessions: every host notice of
// that host (nueva sesión, faltan 5 minutos, cancelada, asignada, pasada a otra persona) is
// also sent to the helper's OWN number. It opens with a header that says the notice is the
// host's alone and that the host is getting it too, and asks the helper to CALL them when it
// is about to start (copyHeader). fork_host_notice_copies(host_user_id, copy_user_id)
// holds who follows whom; the owner sets it (handler/fork_host_copies.go). Nobody else is
// affected: a host with no row has no copies.
//
// A copy is a second Enqueue of the SAME event with ctx marked by WithNoticeCopy: hostNotice
// then reads the copy person's number instead of the host's, enrichHostWhatsApp writes the
// header, uses the recipient's own zone and keeps the host's entry link (owner, 9 Dec 2026:
// the follower must be able to enter too), and everything else - the webhooks, the field
// audience, the delivery - is the host notice's own, so the same FunnelChat flow sends it.
//
// A copy goes out exactly when the host's notice does. So when the host cancels or passes
// their own session there is no copy either (they are never told about their own action), and
// a helper who made the change themselves gets none about it.

import (
	"context"
	"strings"
)

type noticeCopyKey struct{}

// NoticeCopy is who a copied host notice is addressed to.
type NoticeCopy struct {
	UserID string
}

// WithNoticeCopy marks ctx so Enqueue addresses a host notice to userID's number.
func WithNoticeCopy(ctx context.Context, userID string) context.Context {
	return context.WithValue(ctx, noticeCopyKey{}, NoticeCopy{UserID: userID})
}

func noticeCopyFrom(ctx context.Context) (NoticeCopy, bool) {
	c, ok := ctx.Value(noticeCopyKey{}).(NoticeCopy)
	return c, ok && c.UserID != ""
}

// HostCopyRecipients lists the people who get a copy of hostID's notices, active only.
func (s *Service) HostCopyRecipients(ctx context.Context, hostID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT c.copy_user_id FROM fork_host_notice_copies c
		JOIN users u ON u.id = c.copy_user_id
		WHERE c.host_user_id = ? AND u.archived_at IS NULL AND c.copy_user_id != c.host_user_id
		ORDER BY c.created_at, c.copy_user_id`, hostID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// enqueueHostCopies sends the copies of a host notice (see the file comment). No-op for any
// other event, for a copy itself, and for a host nobody follows. The list is read and closed
// before any Enqueue: the pool is a single connection.
func (s *Service) enqueueHostCopies(ctx context.Context, event string, p BookingPayload) {
	if !IsHostEvent(event) || p.HostID == "" {
		return
	}
	if _, isCopy := noticeCopyFrom(ctx); isCopy {
		return
	}
	ids, err := s.HostCopyRecipients(ctx, p.HostID)
	if err != nil {
		s.log().ErrorContext(ctx, "host notice copies: cannot read the recipients",
			"error", err, "event", event, "booking_id", p.ID, "host_id", p.HostID)
		return
	}
	if len(ids) == 0 {
		return
	}
	hostPhone, _ := s.MemberPhone(ctx, p.HostID)
	move, isMove := reassignmentFrom(ctx)
	for _, id := range ids {
		// They passed the session themselves: never a notice about one's own action.
		if isMove && move.ActorID == id {
			continue
		}
		// Same number as the host's own: they would get the notice twice.
		if ph, _ := s.MemberPhone(ctx, id); ph != "" && ph == hostPhone {
			continue
		}
		if err := s.enqueue(WithNoticeCopy(ctx, id), event, p); err != nil {
			s.log().ErrorContext(ctx, "host notice copies: enqueue", "error", err, "event", event, "booking_id", p.ID)
		}
	}
}

// copyHeader is the first lines of a copied text of moment (owner, 22 Dec 2026): the notice
// is the HOST's alone - the copy person may attend sessions of their own - and the host is
// getting this very message at the same time; the helper gets it too, to keep them in mind,
// and to CALL them when it starts in 5 minutes. hostTold is whether the host really gets it
// (they have a number): it never claims so otherwise. The rest is the host's own text, in
// the recipient's zone. No pronoun for the host: it may be anybody ("llámale").
func copyHeader(moment, copyName, hostName string, hostTold bool) string {
	host := strings.TrimSpace(hostName)
	short := firstWord(host)
	if host == "" {
		host, short = "otra persona", "quien la atiende"
	}
	intro := "Esta sesión es solo de " + short + ", no es tuya."
	if to := firstWord(copyName); to != "" {
		intro = to + ", esta sesión es solo de " + short + ", no es tuya."
	}
	told := " A " + short + " también le llega este mismo mensaje."
	if !hostTold {
		told = " Este mensaje te llega solo a ti, porque " + short + " no tiene su WhatsApp puesto en la agenda."
	}

	title, ask := "👀 *AVISO PARA "+strings.ToUpper(host)+"*", " Te lo enviamos para que lo sepas y se lo recuerdes."
	if !hostTold {
		ask = " Avísale, por favor."
	}
	if moment == WhatsAppHostReminder5m {
		title, ask = "📞 *AVISO PARA "+strings.ToUpper(host)+": empieza en 5 minutos*", " Llámale ahora para que entre a tiempo."
	}
	return title + "\n_" + intro + told + ask + "_\n\n*Mensaje de " + short + ":*\n\n"
}

// firstWord is the first word of a name ("" for none).
func firstWord(name string) string {
	if f := strings.Fields(name); len(f) > 0 {
		return f[0]
	}
	return ""
}
