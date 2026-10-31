package handler

import (
	"context"

	"github.com/calnode/calnode/internal/booking"
)

// TeamReassignHostAsMemberForTest runs the reassign's transaction (teamReassignHost) as
// TeamReassignGuard leaves it for a member: with the marker approving bookingID for
// memberID. The in-transaction re-check is what it exercises (the guard's read can be stale).
func TeamReassignHostAsMemberForTest(h *Handler, ctx context.Context, bookingID, newHostID, memberID string) (*booking.Booking, error) {
	ctx = withTeamMemberReassign(ctx, teamMemberReassign{bookingID: bookingID, hostID: memberID})
	b, _, err := h.teamReassignHost(ctx, bookingID, newHostID)
	return b, err
}

// TeamMemberReassignApprovedForTest is ReassignBooking's widened gate for a context the
// guard marked with (markedBooking, markedHost), asked about (bookingID, actorID).
func TeamMemberReassignApprovedForTest(markedBooking, markedHost, bookingID, actorID string) bool {
	ctx := withTeamMemberReassign(context.Background(), teamMemberReassign{bookingID: markedBooking, hostID: markedHost})
	return teamMemberReassignApproved(ctx, bookingID, actorID) && !teamMemberReassignApproved(context.Background(), bookingID, actorID)
}
