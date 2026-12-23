package authz

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// PromiseFloor reports whether an authority is closed by the node's durable
// promise floor (RC07, Takeover.md RC01 P2 and P5; implemented by
// recovery/promise.Store). The Authorizer calls Closed with its own lock held,
// on every Check, so Closed must be bounded, must never wait for a write, a
// sync or a coordination read, and must not call back into the Authorizer.
// promise.Store meets this by reading an immutable snapshot published after
// each durable change. A non-nil error means closed or not yet known (an
// incomplete or quarantined floor): both refuse.
type PromiseFloor interface {
	Closed(record.NormalAuthority) error
}

// SetPromiseFloor binds the node's promise floor, once, before Install. From
// then on an authority the floor closes cannot be installed, and once the
// floor closes the installed authority (a promise accepted after Install)
// every launch loses its roles: no frame passes Check, nothing negotiates,
// declares or is expected, whatever ExpectIncarnation was called with.
// Without a floor (wiring before RC07) the Authorizer behaves as before.
func (a *Authorizer) SetPromiseFloor(f PromiseFloor) error {
	if f == nil {
		return fmt.Errorf("nil promise floor")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.floor != nil {
		return fmt.Errorf("promise floor already set")
	}
	a.floor = f
	return nil
}

// Closed returns why the promise floor refuses auth, or nil: also nil without
// a floor. It does not wait for a write of the floor.
func (a *Authorizer) Closed(auth record.NormalAuthority) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.closedLocked(auth)
}

// closedLocked reports whether auth is closed by the floor. Callers hold a.mu.
func (a *Authorizer) closedLocked(auth record.NormalAuthority) error {
	if a.floor == nil {
		return nil
	}
	if err := a.floor.Closed(auth); err != nil {
		return fmt.Errorf("authority closed by promise floor: %w", err)
	}
	return nil
}
