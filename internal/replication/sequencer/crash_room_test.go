package sequencer_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/vfs"
)

// fill writes frames of other work into A's stream of v, up to n or until it refuses one.
func (w *crashWorld) fill(v record.UUID, n int) {
	w.t.Helper()
	a := w.nodes[inA]
	a.mu.Lock()
	defer a.mu.Unlock()
	s := w.journal(a.launch.Node, v)
	src, err := a.source(s)
	if err != nil {
		w.t.Fatal(err)
	}
	for range n {
		at := src.Next()
		raw, err := record.EncodeNormal(record.NormalRecord{Stream: s, Sequence: at, Operation: uid(9), Creator: a.launch, Payload: record.NormalFrontier{Stream: s, Received: at - 1, Durable: at - 1}})
		if err != nil {
			w.t.Fatal(err)
		}
		if _, err := src.Append(context.Background(), raw); errors.Is(err, segment.ErrNoRoom) {
			return
		} else if err != nil {
			w.t.Fatal(err)
		}
	}
}

// aFullA has small journals and the gate of the daemon.
func aFullA(t *testing.T, clean func() error) *crashWorld {
	t.Helper()
	w := newCrashWorldWith(t, simulated(t, 5, vfs.Lose), func(w *crashWorld) {
		w.limits = segment.OriginLimits{Instance: segment.Limits{Segments: 96, Bytes: 4 << 20}, Instances: 6}
		w.gates = func() (origintxn.Gate, error) {
			view := w.f.view
			var domains []normalnode.RunDomain
			for _, d := range view.Domains() {
				domains = append(domains, normalnode.RunDomain{Domain: d, Clean: clean})
			}
			return normalnode.NewRunGate(normalnode.RunGateConfig{View: view, Machine: w.machine, Domains: domains})
		}
	})
	w.settle()
	w.setup(w.nodes[inA])
	w.settle()
	if !w.seq.SessionOpen(w.session) || !w.seq.AffinityOpen() {
		t.Fatalf("no session: engine %v, %s", w.seq.Err(), w.errs())
	}
	return w
}

// At each fill level of either stream of A a transaction of A's own is refused before its
// first grant, with nothing left behind, or it goes to its end, although other work takes
// all the room that it may between any two steps. It never stops in the middle.
func TestAFullARefusesBeforeItGrants(t *testing.T) {
	type outcome struct{ done, refused int }
	for name, volumes := range map[string][]record.UUID{"home": {volume}, "other": {second}, "both": {volume, second}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var got outcome
			for _, level := range []int{0, 200, 300, 330, 350, 360, 370, 380, 390, 400, 410, 420} {
				w := aFullA(t, func() error { return nil })
				for _, v := range volumes {
					w.fill(v, level)
				}
				before := len(w.slots())
				w.rename(w.nodes[inA], 1)
				for w.move() {
					w.fill(volume, 1<<20)
					w.fill(second, 1<<20)
				}
				told := w.told[1]
				switch {
				case w.seq.Err() != nil || w.errs() != "":
					t.Fatalf("level %d: engine %v, %s", level, w.seq.Err(), w.errs())
				case told.State == origintxn.Committed:
					got.done++
					if n := len(w.slots()); n != before+12 {
						t.Fatalf("level %d: %d slots of the run", level, n-before)
					}
				case told.State == origintxn.Unknown && len(w.slots()) == before:
					got.refused++
				default:
					t.Fatalf("level %d: %+v, %d slots", level, told, len(w.slots())-before)
				}
			}
			t.Logf("%+v", got)
			if got.done < 2 || got.refused < 2 {
				t.Fatalf("the levels do not reach both sides: %+v", got)
			}
		})
	}
}

// What the gate refuses is granted nothing: work of another node, whose room A does not
// see, and a cache domain that is not clean.
func TestTheGateRefusesBeforeAnyGrant(t *testing.T) {
	var dirty error
	w := aFullA(t, func() error { return dirty })
	gate := w.gate.(*normalnode.RunGate)
	before := len(w.slots())
	w.rename(w.nodes[inO1], 1)
	w.settle()
	if err := gate.Refused(); !errors.Is(err, fsapi.Unsupported) || w.told[1].State != origintxn.Unknown || len(w.slots()) != before {
		t.Fatalf("another node's: %v, %+v, %d slots", err, w.told[1], len(w.slots())-before)
	}
	w.rename(w.nodes[inA], 1)
	w.settle()
	if err := gate.Refused(); err != nil || w.told[1].State != origintxn.Committed {
		t.Fatalf("the same of A: %v, %+v", err, w.told[1])
	}
	if len(w.f.view.Domains()) == 0 {
		return
	}
	dirty = fmt.Errorf("dirty: %w", fsapi.Busy)
	before = len(w.slots())
	w.rename(w.nodes[inA], 2)
	w.settle()
	if err := gate.Refused(); !errors.Is(err, fsapi.Busy) || w.told[2].State != origintxn.Unknown || len(w.slots()) != before {
		t.Fatalf("a dirty domain: %v, %+v", err, w.told[2])
	}
}
