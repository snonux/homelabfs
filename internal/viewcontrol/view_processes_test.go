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
	c.state.Families[familyKey] = family{High: number, Floor: floor, Scope: &scope}
	return process
}

// reservation adds a reservation row of process in scope with status.
func (h holderRows) reservation(scope guestbridge.Context, process, status string) string {
	c := h.r.controller
	credentials := h.r.credentials[0]
	credentials.Process = process
	id := digest("nx4 reservation " + process)
	c.state.Reservations[id] = reservationState{Status: status, Reservation: guestbridge.DirtyReservation{ID: id, Scope: scope, Credentials: credentials}}
	return process
}

// TestViewProcessesListsOnlyOpenViewStateOfTheScope: an unretired ticket and
// a reservation that is not CLOSED list their process; a ticket at or below
// its family's floor, a CLOSED reservation, and rows of another session do
// not.
func TestViewProcessesListsOnlyOpenViewStateOfTheScope(t *testing.T) {
	r := newRig(t)
	scope, other := r.scopes[0], r.scopes[1]
	h := holderRows{r}
	c := r.controller
	c.mu.Lock()
	want := map[string]bool{
		h.ticket(scope, "unretired", 3, 2):            true,
		h.ticket(scope, "at-floor", 2, 2):             false,
		h.ticket(scope, "below-floor", 1, 2):          false,
		h.reservation(scope, "reserved", "RESERVED"):  true,
		h.reservation(scope, "frozen", "FROZEN"):      true,
		h.reservation(scope, "closed", "CLOSED"):      false,
		h.ticket(other, "other-ticket", 3, 2):         false,
		h.reservation(other, "other-res", "RESERVED"): false,
	}
	err := c.save()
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
