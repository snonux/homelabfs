package sequencer

import (
	"fmt"
	"strings"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Unfinished is the exception of docs/spec/Transactions/06-one-order-joining.md, item 3: an
// earlier authority decided a COMMIT and protected no RESULT. Somebody may have seen it
// already, and A's view does not show it before the successor's first run has ended. So
// until then nobody may read here, and no cut of the view may be kept.
type Unfinished struct {
	Partner      record.Launch
	Since        time.Time
	Transactions []record.TxnID
	// Why is what the run waits for, or nil once it has the closure.
	Why error
	// AtGate: Why is something that A lacks beside B (origintxn.Gate), so another B would not
	// help. The run has the closure and begins by itself once that is there.
	AtGate bool
}

// Error implements error.
func (u *Unfinished) Error() string {
	var b strings.Builder
	why := u.Why
	if why == nil {
		why = fmt.Errorf("%s: WAITING(resume): the run is under way", errPrefix)
	}
	fmt.Fprintf(&b, "%v; since %s A finishes what an earlier authority decided, with B %v, and refuses every read and write", why, u.Since.UTC().Format(time.RFC3339), u.Partner.Node)
	for _, t := range u.Transactions {
		fmt.Fprintf(&b, "; transaction %d of session %v at %v", t.Request.Number, t.Request.Session.Nonce, t.Request.Session.Anchor)
	}
	if u.AtGate {
		b.WriteString("; A asks again by itself and goes on once that is there, and another B does not help")
	} else {
		b.WriteString("; if that B does not come back, an operator must install a new authority with another B")
	}
	return b.String()
}

// Unwrap says that the same may be asked again later.
func (u *Unfinished) Unwrap() error { return fsapi.Unavailable }

// Unfinished is an *Unfinished while there is one, or nil. It takes no lock. Once it is
// nil the view shows all that was decided, and it stays nil.
func (m *Machine) Unfinished() error {
	if u := m.unfinished.Load(); u != nil {
		return u
	}
	return nil
}

// waitsFor notes why the decided first run does not go on.
func (m *Machine) waitsFor(why error) {
	if u := m.unfinished.Load(); u != nil {
		next := *u
		next.Why, next.AtGate = why, false
		m.unfinished.Store(&next)
	}
}
