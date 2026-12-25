package normalnode

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/replication/orderwire"
	"git.buetow.org/homelabfs/internal/transport"
)

// An install ends the sessions and takes B's End of the one order away, under the lock of
// the Replication, and gives a new End before it lets the lock go. A phase frame that the
// Authorizer let in just before finds no End. It is a frame of a session that ended, and is
// refused as every other frame of one: not READY. It was once called "DATA kind 52 is not
// routed", UNSUPPORTED, as if A had sent what no node routes
// (TestLook4d4bASecondInstallInTheMiddleOfARun/all, red once under load). This stops the
// install at that place.
func TestAPhaseFrameOfASessionThatAnInstallEnded(t *testing.T) {
	r := newRunWorld(t, 116)
	r.ready()
	var mu sync.Mutex
	var phase []byte
	a, b := r.nodes[roleA].launch, r.nodes[roleB].r
	r.net.lose.set(func(f transport.Frame) bool {
		mu.Lock()
		defer mu.Unlock()
		if phase == nil && f.Kind == transport.Data && f.Source == a.Node && f.Destination == b.local.Node && orderwire.Phase(f.Body) {
			phase = f.Body
		}
		return false
	})
	if out := answered(r, r.rename(1, "one", "two")); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	r.net.settle()
	mu.Lock()
	frame := phase
	mu.Unlock()
	carrier := r.net.carriers[roleB]
	l, err := carrier.link(a)
	if frame == nil || err != nil {
		t.Fatalf("no phase frame from A to B, or no session: %v", err)
	}
	// The install, up to where it has ended the sessions and released the roles.
	b.mu.Lock()
	b.dropAllLocked()
	b.resetRolesLocked(b.hash)
	b.mu.Unlock()
	if b.order.end.Load() != nil {
		t.Fatal("B has its End still")
	}
	err = carrier.data(t.Context(), l, frame)
	if !errors.Is(err, ErrNotReady) || errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("a phase frame of a session that the install ended: %v", err)
	}
}

// The same frame, but the install has ended: B has a new End with an empty book, and a new
// session with A. The frame is still one of the session that the install ended, and is
// refused as not READY before the new End sees it. Once the new End took it: with nothing
// of the old session's certificates in its book it refused the frame by the order's rule, or
// answered it on a session that is gone, and the carrier kept an error that is none of an
// ended session (TestLook4d4bASecondInstallInTheMiddleOfARun/all, red once under load in a
// whole run). The test holds the order: Authorizer, install, new session, frame.
func TestAPhaseFrameOfAnEndedSessionDoesNotReachTheNewEnd(t *testing.T) {
	for _, reopened := range []bool{false, true} {
		t.Run(fmt.Sprintf("a new session %v", reopened), func(t *testing.T) {
			r := newRunWorld(t, 141)
			r.ready()
			var mu sync.Mutex
			var phases [][]byte
			a, b := r.nodes[roleA].launch, r.nodes[roleB].r
			r.net.lose.set(func(f transport.Frame) bool {
				mu.Lock()
				defer mu.Unlock()
				if f.Kind == transport.Data && f.Source == a.Node && f.Destination == b.local.Node && orderwire.Phase(f.Body) {
					phases = append(phases, f.Body)
				}
				return false
			})
			if out := answered(r, r.rename(1, "one", "two")); out.State != fsapi.Committed {
				t.Fatalf("%+v", out)
			}
			r.net.settle()
			mu.Lock()
			frames := phases
			mu.Unlock()
			r.net.lose.set(nil)
			carrier := r.net.carriers[roleB]
			old, err := carrier.link(a) // the Authorizer let the frames of this session in
			if len(frames) == 0 || err != nil {
				t.Fatalf("no phase frame from A to B, or no session: %v", err)
			}
			before := b.order.end.Load()
			if err := b.Install(r.authority); err != nil {
				t.Fatal(err)
			}
			r.net.settle()
			if reopened {
				r.net.open(roleA, roleB)
				r.net.settle()
			}
			end := b.order.end.Load()
			if end == nil || end == before {
				t.Fatal("B has no new End")
			}
			for i, frame := range frames {
				if err := carrier.data(t.Context(), old, frame); !errors.Is(err, ErrNotReady) {
					t.Fatalf("phase frame %d of the session that the install ended: %v", i, err)
				}
			}
			if !reopened {
				r.net.open(roleA, roleB)
			}
			r.net.open(roleA, roleC)
			r.create("three")
			if out := answered(r, r.rename(2, "two", "one")); out.State != fsapi.Committed || r.names() != "one three" {
				t.Fatalf("after it %+v, %s", out, r.names())
			}
			r.carriersWell()
		})
	}
}
