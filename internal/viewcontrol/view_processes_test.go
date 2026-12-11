package viewcontrol

import (
	"context"
	"testing"

	"git.buetow.org/homelabfs/internal/guestbridge"
)

// Task nx4: pin both filters of ViewProcesses (task tv4). The rows are
// synthetic but go through the controller's own state types and save(), so
// the test reads exactly the committed ledger encoding ViewProcesses decodes.

// holderRows adds view-state rows to the committed ledger under the
// controller lock; each row names its own process.
type holderRows struct {
	r *rig
}

// ticket adds a ticket row of process in scope numbered number, whose family
// floor is floor, and returns the process name.
func (h holderRows) ticket(scope guestbridge.Context, process string, number, floor uint64) string {
	c := h.r.controller
	credentials := h.r.credentials[0]
	credentials.Process = process
	request := guestbridge.Ticket{Anchor: uid(120).String(), Nonce: digest(process), Number: number, Credentials: credentials}
	key, familyKey := ticketKeys(scope, request)
	c.state.Tickets[key] = ticketState{Scope: scope, Request: request, Operation: "VIEW_ACQUIRE"}
	// validateLedger needs Floor <= High and High >= every ticket number.
	c.state.Families[familyKey] = family{High: max(number, floor), Floor: floor, Scope: &scope}
	return process
}

// reservation adds a reservation row of process in scope with status.
func (h holderRows) reservation(scope guestbridge.Context, process, status string) string {
	c := h.r.controller
	credentials := h.r.credentials[0]
	credentials.Process = process
	// validateLedger keys a reservation by its ID, which is its objectID.
	reservation := guestbridge.DirtyReservation{Scope: scope, Credentials: credentials}
	reservation.ID = objectID(reservation)
	c.state.Reservations[reservation.ID] = reservationState{Status: status, Reservation: reservation}
	return process
}

// TestViewProcessesListsOnlyOpenViewStateOfTheScope: an unretired ticket and
// a reservation in any status but CLOSED (every status the controller
// writes) list their process; a ticket at or below its family's floor, a
// CLOSED reservation, and rows of another session do not. The fixture must
// pass validateLedger, so it stays a ledger the controller could reopen.
func TestViewProcessesListsOnlyOpenViewStateOfTheScope(t *testing.T) {
	// Seven reservation rows need more than the rig's default of four.
	r := newRig(t, func(c *Config) { c.Authorization.Enrollment.Bounds.Reservations = 8 })
	scope, other := r.scopes[0], r.scopes[1]
	h := holderRows{r}
	c := r.controller
	c.mu.Lock()
	want := map[string]bool{
		h.ticket(scope, "unretired", 3, 2):                       true,
		h.ticket(scope, "at-floor", 2, 2):                        false,
		h.ticket(scope, "below-floor", 1, 2):                     false,
		h.reservation(scope, "reserved", "RESERVED"):             true,
		h.reservation(scope, "frozen", "FROZEN"):                 true,
		h.reservation(scope, "reserving", "RESERVING"):           true,
		h.reservation(scope, "frozen-pending", "FROZEN_PENDING"): true,
		h.reservation(scope, "cancelling", "CANCELLING"):         true,
		h.reservation(scope, "closed", "CLOSED"):                 false,
		h.ticket(other, "other-ticket", 3, 2):                    false,
		h.reservation(other, "other-res", "RESERVED"):            false,
	}
	err := c.validateLedger()
	if err == nil {
		err = c.save()
	}
	c.mu.Unlock()
	must(t, err)

	busy, err := c.ViewProcesses(context.Background(), scope)
	must(t, err)
	for process, listed := range want {
		if busy[process] != listed {
			t.Errorf("process %q listed=%v, want %v (all: %v)", process, busy[process], listed, busy)
		}
	}
	for process := range busy {
		if _, ok := want[process]; !ok {
			t.Errorf("unexpected process %q listed: %v", process, busy)
		}
	}
	if busy, err := c.ViewProcesses(context.Background(), other); err != nil || !busy["other-ticket"] || !busy["other-res"] || busy["unretired"] {
		t.Fatalf("other scope: %v, %v", busy, err)
	}
}
