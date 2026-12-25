package sequencer_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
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
func aFullA(t *testing.T, clean func() error, domains ...logicalview.Domain) *crashWorld {
	t.Helper()
	w := newCrashWorldWith(t, simulated(t, 5, vfs.Lose), func(w *crashWorld) {
		w.domains = domains
		w.limits = segment.OriginLimits{Instance: segment.Limits{Segments: 96, Bytes: 4 << 20}, Instances: 6}
		w.gates = func() (origintxn.Gate, error) {
			view := w.f.view
			var domains []normalnode.RunDomain
			for _, d := range view.Domains() {
				domains = append(domains, normalnode.RunDomain{Domain: d, Clean: func(context.Context) error { return clean() }})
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
	asked := 0
	w := aFullA(t, func() error { asked++; return dirty }, cacheDomain)
	gate := w.gate.(*normalnode.RunGate)
	before := len(w.slots())
	w.rename(w.nodes[inO1], 1)
	w.settle()
	if err := gate.Refused(); !errors.Is(err, fsapi.Unsupported) || w.told[1].State != origintxn.Unknown || len(w.slots()) != before {
		t.Fatalf("another node's: %v, %+v, %d slots", err, w.told[1], len(w.slots())-before)
	}
	w.rename(w.nodes[inA], 1)
	w.settle()
	if err := gate.Refused(); err != nil || w.told[1].State != origintxn.Committed || asked != 1 {
		t.Fatalf("the same of A: %v, %+v, the domain was asked %d times", err, w.told[1], asked)
	}
	dirty = fmt.Errorf("dirty: %w", fsapi.Busy)
	before = len(w.slots())
	w.rename(w.nodes[inA], 2)
	w.settle()
	if err := gate.Refused(); !errors.Is(err, fsapi.Busy) || w.told[2].State != origintxn.Unknown || len(w.slots()) != before {
		t.Fatalf("a dirty domain: %v, %+v", err, w.told[2])
	}
}

var cacheDomain = logicalview.Domain{ID: uid(83), Session: uid(84)}

// A successor's first run with a decided COMMIT waits for a cache domain that is not clean.
// What A says meanwhile is what the domain says and who must act, and not that B is to be
// replaced. It ends once the domain is clean, without a write through A. If B is lost while
// it waits, A names B.
func TestAFirstRunSaysWhyItWaitsAtTheGate(t *testing.T) {
	for _, lost := range []bool{false, true} {
		t.Run(fmt.Sprintf("B lost %v", lost), func(t *testing.T) {
			t.Parallel()
			waited := 0
			for k := 20; k < 90 && waited < 2; k += 2 {
				var dirty error
				w := aFullA(t, func() error { return dirty }, cacheDomain)
				w.rename(w.nodes[inA], 1)
				for range k {
					w.move()
				}
				w.crash(w.nodes[inA])
				dirty = fmt.Errorf("dirty: %w", fsapi.Busy)
				if err := w.takeover(inA, inB); err != nil {
					t.Fatal(err)
				}
				if w.machine.Unfinished() == nil {
					continue
				}
				waited++
				w.settle()
				u, ok := errors.AsType[*sequencer.Unfinished](w.machine.Unfinished())
				if !ok || !u.AtGate || !errors.Is(u.Why, fsapi.Busy) {
					t.Fatalf("after message %d: %+v", k, u)
				}
				if says := u.Error(); strings.Contains(says, "must install") || !strings.Contains(says, "cache domain "+cacheDomain.ID.String()) || !strings.Contains(says, "unmount") {
					t.Fatalf("after message %d A says %s", k, says)
				}
				if lost {
					b := w.nodes[inB]
					b.mu.Lock()
					b.partner.Phases().Lose()
					b.mu.Unlock()
					b.idle() // it says so
					w.settle()
					if u, ok = errors.AsType[*sequencer.Unfinished](w.machine.Unfinished()); !ok || u.AtGate || errors.Is(u.Why, fsapi.Busy) || !strings.Contains(u.Error(), "must install") {
						t.Fatalf("after message %d, B lost: stuck %v, blocked %v: %v", k, w.machine.Stuck(), w.machine.RunsBlocked(), u)
					}
					continue
				}
				dirty = nil
				w.settle()
				if err := w.machine.Unfinished(); err != nil || w.seq.Err() != nil || w.errs() != "" {
					t.Fatalf("after message %d, clean: %v, engine %v, %s", k, err, w.seq.Err(), w.errs())
				}
			}
			if waited == 0 {
				t.Fatal("no step left a decided COMMIT without its result")
			}
		})
	}
}
