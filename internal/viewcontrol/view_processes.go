package viewcontrol

import (
	"context"
	"encoding/json"

	"git.buetow.org/homelabfs/internal/controlledvalidation"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/guestbridge"
	bolt "go.etcd.io/bbolt"
)

var _ controlledvalidation.ViewProcesses = (*Controller)(nil)

// viewHolders is the part of the ledger ViewProcesses reads. Decoding only
// these fields keeps ticket payloads, replies and sources out of the claim
// RETIRE that asks.
type viewHolders struct {
	Tickets map[string]struct {
		Scope   guestbridge.Context
		Request guestbridge.Ticket
	}
	Families     map[string]struct{ Floor uint64 }
	Reservations map[string]struct {
		Reservation guestbridge.DirtyReservation
		Status      string
	}
}

// ViewProcesses lists the processes that still have view state in scope: an
// unretired view ticket or a reservation that is not closed (task tv4). The
// session's provider keeps the credential rows of an exited process while it
// is listed (controlledvalidation process_credentials.go), because the guest
// sends VIEW_RELEASE, VIEW_RETIRE, DIRTY_FREEZE, VIEW_QUERY and VIEW_CANCEL
// with the credentials of the process that issued the lease or ticket, also
// after that process exited, and the bridge admits them only against the
// retained row.
//
// An active lease needs no clause of its own: its holder's GRANTED
// acquisition (or renewal) ticket cannot retire while the lease is active
// (retirementBlocked), so that ticket lists the holder.
//
// Like CheckFrozenBinding it reads the committed ledger and takes no
// controller lock, so the provider may call it inside its own retirement
// transaction. A ticket whose VIEW_RETIRE is not committed yet is still
// listed; the provider then keeps the rows until its next RETIRE.
func (c *Controller) ViewProcesses(_ context.Context, scope guestbridge.Context) (map[string]bool, error) {
	if c.closed.Load() {
		return nil, fsapi.Permission
	}
	var state viewHolders
	err := c.db.View(func(tx *bolt.Tx) error {
		return json.Unmarshal(tx.Bucket([]byte(version)).Get([]byte("state")), &state)
	})
	if err != nil {
		return nil, err
	}
	busy := map[string]bool{}
	for _, t := range state.Tickets {
		_, family := ticketKeys(t.Scope, t.Request)
		if t.Scope == scope && t.Request.Number > state.Families[family].Floor {
			busy[t.Request.Credentials.Process] = true
		}
	}
	for _, r := range state.Reservations {
		if r.Status != "CLOSED" && r.Reservation.Scope == scope {
			busy[r.Reservation.Credentials.Process] = true
		}
	}
	return busy, nil
}
