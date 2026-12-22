package csihostapi

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/csirecord"
)

// PausedHost gives the real server over real records, and a client, to
// csidriver_test.go, which cannot be in this package because csidriver imports it.
type PausedHost struct {
	*Client
	h *host
}

// The view and boot that the server knows.
var (
	PausedVolume = volA
	PausedBoot   = boot1
)

// StageChecked is a place for Pause: inside Stage, after the installed authority
// was read and before the records are asked.
const StageChecked Operation = "Stage, authority read"

// Transition installs the next export authority in the same daemon.
func (p PausedHost) Transition(t *testing.T) {
	t.Helper()
	// Nothing is recorded yet, or it is busy: Stage and Status readopt it then.
	err := p.h.backend.transition(context.Background(), volA)
	if err != nil && !errors.Is(err, csirecord.ErrNotStaged) && !errors.Is(err, csirecord.ErrBusy) {
		t.Fatal(err)
	}
}

// NewPausedHost starts a server.
func NewPausedHost(t *testing.T) PausedHost {
	t.Helper()
	h := running(t, nil)
	return PausedHost{h.newClient(h.addr), h}
}

// Pause stops the next request of o inside the server, before the records are
// asked. reached is closed when it is there; it goes on after release, and done
// is closed when its backend call has returned.
func (p PausedHost) Pause(o Operation) (reached, done <-chan struct{}, release func()) {
	in, out, gate := make(chan struct{}), make(chan struct{}), make(chan struct{})
	b := p.h.backend
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pause = func(at Operation) func() {
		if at != o {
			return func() {}
		}
		b.mu.Lock()
		b.pause = nil
		b.mu.Unlock()
		close(in)
		<-gate
		return func() { close(out) }
	}
	return in, out, func() { close(gate) }
}

// Claim and Current read the records.
func (p PausedHost) Claim(t *testing.T) csirecord.Claim {
	t.Helper()
	r, err := csirecord.ReadClaim(context.Background(), p.h.backend.claims, volA)
	if err != nil {
		t.Fatal(err)
	}
	return r.Claim
}

// Current returns the stage record.
func (p PausedHost) Current() (csirecord.Stage, bool) { return p.h.backend.store.Current(volA) }
