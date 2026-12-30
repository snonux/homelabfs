package normalnode

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
)

// epochGrants says for each volume at which epoch its grant is, 0 for none, or that etcd is away.
type epochGrants struct {
	epoch map[fsapi.UUID]uint64
	away  map[fsapi.UUID]bool
}

func (g *epochGrants) GetGrant(_ context.Context, v fsapi.UUID) (coord.Allocation, error) {
	switch e := g.epoch[v]; {
	case g.away[v]:
		return coord.Allocation{}, errAway
	case e == 0:
		return coord.Allocation{}, coord.ErrNotFound
	default:
		return coord.Allocation{Revision: 7, Grant: coord.Grant{Format: 1, Cluster: id(1), Volume: v, PolicyRevision: 1,
			History: cluster.History{Generation: id(11), Configuration: id(77), Epoch: e, CoordinatorTerm: e}}}, nil
	}
}

// twoVolumes gives the node an authority over volumes 13 and 23.
func twoVolumes(t *testing.T, g promise.GrantReader) *heldNode {
	t.Helper()
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.cfg.Replication.Promises.Grants = g
	second := h.auth.Volumes[0]
	second.Volume, second.Generation, second.Configuration = id(23), id(24), id(25)
	h.change(func(a *record.NormalAuthority) { a.Volumes = append(h.auth.Volumes, second) })
	raw, err := record.EncodeNormalAuthority(h.auth)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.cfg.Replication.AuthorityFile, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return h
}

// Finding 25, cured. The floor of the first volume closes the authority. The other volumes are asked
// all the same, COMPLETE is said only when all are known, and then this launch can take a promise,
// which needs the floor of every volume.
func TestReviewT63EveryVolumeIsAsked(t *testing.T) {
	for name, g := range map[string]*epochGrants{
		"both grants are above the floor":  {epoch: map[fsapi.UUID]uint64{id(13): 4, id(23): 4}},
		"etcd goes away between two reads": {epoch: map[fsapi.UUID]uint64{id(13): 4}, away: map[fsapi.UUID]bool{id(23): true}},
		"only the first grant is above it": {epoch: map[fsapi.UUID]uint64{id(13): 4}},
	} {
		t.Run(name, func(t *testing.T) {
			h := twoVolumes(t, g)
			n := h.start()
			if got, _ := n.Held(); g.away != nil && (got.Reason != HeldClosed || got.Floor != FloorWaiting || got.WaitingSince.IsZero() || !errors.Is(got.LastRead, errAway)) {
				t.Fatalf("one volume waits: %+v", got)
			}
			g.away = nil // etcd is there from now on
			for range 20 {
				if ok, err := n.InstallAuthority(); ok || err == nil {
					t.Fatal(ok, err)
				}
			}
			if got := h.held(n, HeldClosed, FloorComplete); !got.WaitingSince.IsZero() {
				t.Fatalf("%+v", got)
			}
			p, err := record.DecodeTransitionPromise(h.promise(9))
			if err != nil {
				t.Fatal(err)
			}
			hash, err := record.NormalAuthorityHash(h.auth)
			if err != nil {
				t.Fatal(err)
			}
			second := p.Exclusions[0] // the promise names every volume
			second.Stream.Volume, second.Stream.Generation, second.Stream.Configuration = id(23), id(24), id(25)
			p.PredecessorAuthority, p.Exclusions = hash, append(p.Exclusions, second)
			if r, err := n.Promises().Promise(t.Context(), h.auth, p, g); err != nil || r.Outcome != promise.Accepted {
				t.Fatal(r, err)
			}
		})
	}
}

// The same with one volume: complete is complete.
func TestReviewT63OneVolumeIsComplete(t *testing.T) {
	g := &epochGrants{epoch: map[fsapi.UUID]uint64{id(13): 4}}
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.cfg.Replication.Promises.Grants = g
	n := h.start()
	h.held(n, HeldClosed, FloorRecoveryOnly)
	_, _ = n.InstallAuthority()
	h.held(n, HeldClosed, FloorComplete)
	p, err := record.DecodeTransitionPromise(h.promise(9))
	if err != nil {
		t.Fatal(err)
	}
	if r, err := n.Promises().Promise(t.Context(), h.auth, p, g); err != nil || r.Outcome != promise.Accepted {
		t.Fatal(r, err)
	}
}

// Finding 26, cured in slice 6b. A D3 at each point of an install of a held node: before the
// door is shut it is answered and the node does not install; from then on it gets no answer, and
// the node has its rights. Never both.
func TestReviewT63NoInstallOverAnAnsweredGate(t *testing.T) {
	gate := func(h *heldNode, n *Node, d *participant.Door) error {
		_, err := askDoor(h.t.Context(), d, h.ask(n, participant.StepGate))
		return err
	}
	for name, before := range map[string]bool{"before the door is shut": true, "after the look": false} {
		t.Run(name, func(t *testing.T) {
			h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
			h.grants.say(errAway)
			n := h.start()
			h.grants.say(nil)
			door := h.steps(n)
			asked := errors.New("not asked")
			if before { // after the looks of installOrHold, which found nothing
				n.repl.earlier = func(context.Context, record.NormalAuthority) error { asked = gate(h, n, door); return nil }
			} else {
				last := n.repl.before
				n.repl.before = func(ctx context.Context, a record.NormalAuthority) (func(bool), error) {
					done, err := last(ctx, a)
					asked = gate(h, n, door)
					return done, err
				}
			}
			ok, err := n.InstallAuthority()
			if before {
				if asked != nil || ok || !errors.Is(err, participant.ErrGatesStopped) || permitted(n) {
					t.Fatalf("asked: %v; installed %v, %v", asked, ok, err)
				}
				h.held(n, HeldGates, FloorComplete)
				return
			}
			if !errors.Is(asked, participant.ErrInstalling) || !ok || err != nil || !permitted(n) {
				t.Fatalf("asked: %v; installed %v, %v", asked, ok, err)
			}
			if err := gate(h, n, door); !errors.Is(err, participant.ErrNoSteps) {
				t.Fatalf("a node with an authority: %v", err)
			}
			if h.answers() != 0 {
				t.Fatal("a refused ask left an answer")
			}
		})
	}
}

// Finding 27, cured in slice 6a: a node that stored D3 and restarts before C1 does not install its
// old authority again, with the key and without it.
func TestReviewT63AStoredGateHoldsTheNode(t *testing.T) {
	for name, key := range map[string]bool{"with the key": true, "the key taken away": false} {
		t.Run(name, func(t *testing.T) {
			h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
			h.grants.say(errAway)
			n := h.start()
			if _, err := askDoor(t.Context(), h.steps(n), h.ask(n, participant.StepGate)); err != nil {
				t.Fatal(err)
			}
			if err := n.Close(); err != nil {
				t.Fatal(err)
			}
			h.grants.say(nil)
			if !key {
				h.cfg.Replication.Takeover = nil
			}
			if n = h.start(); n.Replication().Installed() || permitted(n) {
				t.Fatal("a stored D3 holds nobody")
			}
		})
	}
}

// Finding 28, cured. An install that fails for a reason without a name is told as OTHER, with its
// error, and not as the hold of before, here a wait for etcd that is over.
func TestReviewT63NoStaleReason(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.grants.say(errAway)
	n := h.start()
	h.held(n, HeldStartupFloor, FloorWaiting)
	h.grants.say(nil)
	broken := errors.New("the journal cannot be opened")
	n.repl.earlier = func(context.Context, record.NormalAuthority) error { return broken }
	if ok, err := n.InstallAuthority(); ok || !errors.Is(err, broken) {
		t.Fatal(ok, err)
	}
	s := n.AdminNotInstalled()
	if s == nil || s.Reason != HeldOther || s.Floor != FloorComplete || s.Error != broken.Error() || s.LastError != "" {
		t.Fatalf("%+v", s)
	}
}

// Leaving the hold: a floor that was once complete does not install by itself. If etcd goes away
// again, or the authority file becomes one of another volume, a fresh read decides.
func TestReviewT63NoInstallFromAnOldRead(t *testing.T) {
	g := &epochGrants{epoch: map[fsapi.UUID]uint64{}, away: map[fsapi.UUID]bool{}}
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Hour})
	h.cfg.Replication.Promises.Grants = g
	other := h.auth
	other.Volumes = []record.NormalVolume{h.auth.Volumes[0]}
	other.Volumes[0].Volume = id(23)
	n := h.start()
	if !n.Replication().Installed() {
		t.Fatal("not installed")
	}
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	n = h.start()
	n.repl.auth.Uninstall()
	n.repl.mu.Lock()
	n.repl.authority = nil // as after a transition that failed
	n.repl.mu.Unlock()
	g.away[id(13)], g.away[id(23)] = true, true
	for _, a := range []record.NormalAuthority{h.auth, other} {
		n.takeover.floor = nil // complete, says the last read
		if held, err := n.installOrHold(t.Context(), a); !held || !errors.Is(err, errAway) || permitted(n) {
			t.Fatalf("held %v, %v", held, err)
		}
	}
}
