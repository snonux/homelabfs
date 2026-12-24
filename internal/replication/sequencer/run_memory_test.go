package sequencer_test

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math/rand/v2"
	"testing"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// mStream gives M the next position of its own stream.
type mStream struct {
	f    *fixture
	self record.Launch
}

func (s mStream) Next(record.OriginStream, record.Launch) (record.OriginStream, uint64, error) {
	if s.self == launchA {
		return s.f.stream(launchA.Node), s.f.aNext(), nil
	}
	s.f.bSequence++
	return s.f.stream(launchB.Node), s.f.bSequence, nil
}

// realAccept asks the real ordinary memory role of the grant's M.
func (o *origin) realAccept(phase uint8, target record.NormalRef) record.NormalRef {
	o.f.t.Helper()
	ref, err := o.tryAccept(phase, target)
	if err != nil {
		o.f.t.Fatalf("M refuses phase %d of serial %d: %v", phase, o.g.Slot.Serial, err)
	}
	return ref
}

func (o *origin) tryAccept(phase uint8, target record.NormalRef) (record.NormalRef, error) {
	f, m := o.f, o.f.real[o.g.Recipient]
	keep := func(a memory.Acceptance, err error) (record.NormalRef, error) {
		if err != nil {
			return record.NormalRef{}, err
		}
		if err := f.frames.Retain(a.Ref, a.Frame); err != nil {
			f.t.Fatal(err)
		}
		if o.g.Recipient == launchA {
			f.aWrite(a.Ref, a.Frame, false)
		}
		return a.Ref, nil
	}
	durable := record.Durable{Stream: o.stream, Through: target.Sequence, Last: target}
	if _, held := m.Holding(o.grant); !held || phase == 1 {
		if !held {
			if err := f.toB(o.g.Recipient); err != nil {
				return record.NormalRef{}, err
			}
		}
		if ref, err := keep(m.Prepare(memory.Prepare{Fragment: o.whole})); err != nil || phase == 1 {
			return ref, err
		}
	}
	if phase == 2 {
		return keep(m.Choose(memory.Choice{Grant: o.grant, Choice: o.raw, Durable: durable}))
	}
	return keep(m.Result(memory.Result{Grant: o.grant, Result: o.raw, Selection: f.net.last(f.t, "selected").frame, Durable: durable}))
}

// newStrict is the mixed closure whose A and B each have both real memory roles, tied
// by one memory.OneOrder.
func newStrict(t *testing.T) (*mixed, map[record.Launch]*memory.OneOrder) {
	t.Helper()
	x, orders := newMixed(t), map[record.Launch]*memory.OneOrder{}
	x.real = map[record.Launch]*memory.Recipient{}
	base := record.Hash(sha256.Sum256([]byte("baseline")))
	for l, head := range map[record.Launch]func() *record.SelectedRef{launchA: x.machine.Last, launchB: nil} {
		order, err := memory.NewOneOrder(l, x.authority, base, head)
		if err != nil {
			t.Fatal(err)
		}
		if err := x.mem[l].Share(order, base); err != nil {
			t.Fatal(err)
		}
		r := admission.Resources{Bytes: 64 << 20, Operations: 4096, OwnerRAM: 64 << 20, Dependencies: 64 << 20}
		if x.real[l], err = memory.New(memory.Config{Self: l, Authority: x.authority, Baseline: base, Limits: admission.Limits{Global: r, PerPeer: r, PerVolume: r}, Stream: mStream{x.fixture, l}, OneOrder: order}); err != nil {
			t.Fatal(err)
		}
		orders[l] = order
	}
	x.learn = orders[launchB].Learn
	return x, orders
}

// Random histories of writes and runs from A and from others: both nodes are M in turn,
// in either role, and refuse nothing.
func TestBothMemoryRolesFollowOneOrder(t *testing.T) {
	phases := 0
	for seed := range uint64(12) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			rng := rand.New(rand.NewPCG(seed, 4))
			x, orders := newStrict(t)
			origins := []record.Launch{launchA, launchO1, launchO2}
			if seed%2 == 0 { // the first slot is a run's or a write's
				x.setup(origins[rng.IntN(3)])
				x.settle()
			}
			opened, number := seed%2 == 0, uint64(0)
			for op := byte(1); op <= 24; op++ {
				switch n := rng.IntN(10); {
				case n < 6:
					x.write(origins[rng.IntN(3)], op)
				case !opened:
					x.setup(origins[rng.IntN(3)])
					opened = true
				default:
					number++
					x.plans.reject = 0
					if n == 9 {
						x.plans.reject = fsapi.DestinationExists
					}
					x.rename(origins[rng.IntN(3)], number)
				}
				if rng.IntN(3) == 0 {
					x.settle()
				}
				if n := len(x.machine.Unseen()); n > 0 && rng.IntN(4) == 0 && x.machine.Quiescent() { // ahead of a grant
					n = 1 + rng.IntN(n)
					if err := orders[launchB].Learn(x.machine.Unseen()[:n]); err != nil {
						t.Fatal(err)
					}
					if err := x.machine.PartnerLearned(*orders[launchB].Taken()); err != nil {
						t.Fatal(err)
					}
				}
			}
			x.settle()
			chain := x.chain()
			if last := x.machine.Last(); last == nil || *last != *chain[len(chain)-1].selected {
				t.Fatalf("last %+v", last)
			}
			for _, p := range chain {
				if p.kind != record.NormalGrantKind {
					phases++
				}
			}
		})
	}
	if phases < 100 {
		t.Fatalf("only %d phase slots", phases)
	}
}

// After a run whose M was A, its serials are refused in the order that A's ordinary role
// shares, and B, which saw none of them, takes none without a proof.
func TestASerialOfTheOtherRoleIsRefused(t *testing.T) {
	x, orders := newStrict(t)
	x.setup(launchO1) // M is A, in its phase role
	x.settle()
	chain := x.chain()
	for l, order := range orders {
		for _, p := range chain {
			r := memory.Reservation{Grant: record.NormalRef{Kind: record.NormalGrantKind, Sequence: 999}, Slot: p.slot, Predecessor: p.predecessor, Baseline: sha256.Sum256([]byte("baseline"))}
			_, err := order.Admit(r)
			if l == launchA && !errors.Is(err, memory.ErrConflict) {
				t.Fatalf("A took serial %d a second time: %v", p.slot.Serial, err)
			}
			if l == launchB && p.slot.Serial > 1 && !errors.Is(err, memory.ErrOrder) {
				t.Fatalf("B took serial %d without a proof: %v", p.slot.Serial, err)
			}
			if l == launchB && err == nil {
				break // serial 1 alone cannot be known to B, which saw nothing: a fork of A's
			}
		}
	}
}

// Before B's word no run gets its turn: one is refused, a successor's first one waits,
// and an ordinary write goes on.
func TestNoRunBeforeThePartnersWord(t *testing.T) {
	for _, first := range []bool{false, true} {
		x := newMixed(t)
		x.rebuildMachine(x.ledgers[volume])
		if err := x.machine.AllowRunsAlone(t, map[record.UUID]sequencer.Ledger{second: x.ledgers[second]}, 0); err != nil {
			t.Fatal(err)
		}
		turn, err := x.machine.SubmitRun(origintxn.RunRequest{Origin: launchO1, Volume: volume, Operations: []record.UUID{uid(90)}, Slots: 1, First: first})
		if err != nil {
			t.Fatal(err)
		}
		if err := x.machine.PartnerKnowsOrder(launchA); err == nil {
			t.Fatal("A speaks for B")
		}
		want := sequencer.Denied
		if first {
			want = sequencer.Waiting
		}
		if e := x.step(want); !first && (e.Code != fsapi.Unavailable || turn.State() != origintxn.TurnRefused) || first && turn.State() != origintxn.TurnQueued {
			t.Fatalf("event %+v, state %v", e, turn.State())
		}
		if err := x.machine.PartnerKnowsOrder(launchB); err != nil {
			t.Fatal(err)
		}
		if first {
			x.step(sequencer.RunStarted)
			continue
		}
		if _, err := x.machine.SubmitRun(origintxn.RunRequest{Origin: launchO1, Volume: volume, Operations: []record.UUID{uid(91)}, Slots: 1}); err != nil {
			t.Fatal(err)
		}
		x.step(sequencer.RunStarted)
	}
}
