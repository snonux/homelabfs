package memory_test

import (
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/memory"
)

// certificates builds A's certificates from serial 1 to n, each naming the one before.
func certificates(t *testing.T, w *world, n uint64) (raws [][]byte, cuts []record.SelectedRef) {
	t.Helper()
	var last *record.SelectedRef
	for serial := uint64(1); serial <= n; serial++ {
		s := w.grant(grantOptions{serial: serial, predecessor: last})
		s.choose(2, nil)
		accepted := s.choiceRef // some acceptance: a certificate only names it
		accepted.Kind = record.NormalAcceptanceKind
		s.resolve(2, accepted)
		cut := s.selected()
		raws, cuts, last = append(raws, s.selection), append(cuts, cut), &cut
	}
	return raws, cuts
}

func ordered(t *testing.T, w *world, self record.Launch, head func() *record.SelectedRef) (*memory.Recipient, *memory.OneOrder) {
	t.Helper()
	a, _ := authorityFor(t, launchA)
	order, err := memory.NewOneOrder(self, a, baseline, head)
	if err != nil {
		t.Fatal(err)
	}
	r, err := memory.New(memory.Config{Self: self, Authority: a, Baseline: baseline, Limits: memoryLimits(1 << 20), Stream: w, OneOrder: order})
	if err != nil {
		t.Fatal(err)
	}
	return r, order
}

// B takes a slot of A's only with a whole row of certificates from the last slot that
// it knows to the predecessor, and what it refused leaves nothing behind.
func TestBNeedsEachCertificateBetween(t *testing.T) {
	w := newWorld(t)
	raws, cuts := certificates(t, w, 4)
	elsewhere := newWorld(t)
	elsewhere.sequences[nodeA] = 100
	fork, _ := certificates(t, elsewhere, 4)
	r, order := ordered(t, w, launchB, nil)
	s := w.grant(grantOptions{owner: true, serial: 5, predecessor: &cuts[3]})
	take := func(s *slot, c ...[]byte) error {
		_, err := r.Prepare(memory.Prepare{Fragment: s.fragment, Certificates: c})
		return err
	}
	for name, c := range map[string][][]byte{
		"none":            nil,
		"the first lost":  raws[1:],
		"one lost":        {raws[0], raws[1], raws[3]},
		"the last lost":   raws[:3],
		"one twice":       {raws[0], raws[1], raws[1], raws[2], raws[3]},
		"newest first":    {raws[3], raws[2], raws[1], raws[0]},
		"of another line": {raws[0], raws[1], fork[2], raws[3]},
		"another line":    fork,
	} {
		if err := take(s, c...); !errors.Is(err, memory.ErrOrder) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := take(s, raws[0], s.fragment, raws[2], raws[3]); !errors.Is(err, memory.ErrInvalid) {
		t.Errorf("a frame that is no certificate: %v", err)
	}
	rec, err := record.DecodeNormal(raws[1])
	if err != nil {
		t.Fatal(err)
	}
	selection := rec.Payload.(record.SlotSelection) // of another authority of A's
	selection.Slot.Authority[0] ^= 1
	previous := *selection.Predecessor
	previous.Slot.Authority = selection.Slot.Authority
	selection.Predecessor = &previous
	_, foreign := w.add(launchA, rec.Operation, selection)
	if err := take(s, raws[0], foreign); !errors.Is(err, memory.ErrInvalid) {
		t.Errorf("a certificate of another authority: %v", err)
	}
	if !order.Empty() {
		t.Fatal("a refusal left something")
	}
	if err := take(s, raws...); err != nil {
		t.Fatal(err)
	}
	if err := take(s); err != nil { // the same again
		t.Fatal(err)
	}
	other := w.grant(grantOptions{owner: true, serial: 5, predecessor: &cuts[3], cuts: []record.NormalCut{}})
	if err := take(other); !errors.Is(err, memory.ErrConflict) {
		t.Fatalf("a second grant of the open serial: %v", err)
	}
	next := w.grant(grantOptions{owner: true, serial: 6, predecessor: &record.SelectedRef{Slot: s.grant.Slot, Certificate: cuts[3].Certificate}})
	if err := take(next); !errors.Is(err, memory.ErrOrder) {
		t.Fatalf("a slot beside the open one: %v", err)
	}
	// What B knows may come again beside the open slot (C5 of the review of 4d), no other row.
	for n := range len(raws) + 1 {
		if err := order.Learn(raws[:n]); err != nil || order.Taken() != nil {
			t.Fatalf("%d known certificates beside an open slot: %v", n, err)
		}
	}
	above := w.grant(grantOptions{serial: 5, predecessor: &cuts[3], cuts: []record.NormalCut{}})
	above.choose(2, nil)
	accepted := above.choiceRef
	accepted.Kind = record.NormalAcceptanceKind
	above.resolve(2, accepted)
	for name, c := range map[string][][]byte{"the open slot's own": append(slices.Clone(raws), above.selection), "another line": fork} {
		if err := order.Learn(c); !errors.Is(err, memory.ErrOrder) {
			t.Fatalf("%s beside an open slot: %v", name, err)
		}
	}
	run(t, r, s, 2)
	cut := s.selected()
	if err := take(next); !errors.Is(err, memory.ErrOrder) {
		t.Fatalf("another certificate at the last serial: %v", err)
	}
	if err := take(other); !errors.Is(err, memory.ErrConflict) {
		t.Fatalf("a second grant of a serial that is done: %v", err)
	}
	run(t, r, w.grant(grantOptions{owner: true, serial: 6, predecessor: &cut}), 2)
}

// Certificates may come ahead, in parts; all of a part count, or none.
func TestBLearnsAhead(t *testing.T) {
	w := newWorld(t)
	raws, cuts := certificates(t, w, 5)
	r, order := ordered(t, w, launchB, nil)
	if err := order.Learn(raws[:2]); err != nil {
		t.Fatal(err)
	}
	if err := order.Learn([][]byte{raws[2], raws[4]}); !errors.Is(err, memory.ErrOrder) {
		t.Fatalf("a gap: %v", err)
	}
	taken := func(want int) {
		t.Helper()
		if got := order.Taken(); got == nil || *got != cuts[want-1] {
			t.Fatalf("taken %+v, want serial %d", got, want)
		}
	}
	taken(2)
	// What B knows may come again, as A cannot know that B's answer was lost (C1 of the
	// review of 4c; this was refused before). What is wrong in it is refused all the same.
	elsewhere := newWorld(t)
	elsewhere.sequences[nodeA] = 100
	fork, _ := certificates(t, elsewhere, 5)
	for name, c := range map[string][][]byte{
		"another one for the last slot": {fork[1]},
		"another line up to the last":   fork[:2],
		"another line beyond the last":  fork[:3],
		"a gap in what is known":        {raws[0], raws[2]},
		"known ones in a wrong order":   {raws[1], raws[0]},
		"a known one twice":             {raws[0], raws[0], raws[1], raws[2]},
	} {
		if err := order.Learn(c); !errors.Is(err, memory.ErrOrder) {
			t.Errorf("%s: %v", name, err)
		}
		taken(2)
	}
	for _, c := range []struct{ from, to, last int }{{1, 3, 3}, {0, 2, 3}, {0, 3, 3}, {0, 0, 3}, {2, 4, 4}} {
		if err := order.Learn(raws[c.from:c.to]); err != nil {
			t.Fatalf("one again, %+v: %v", c, err)
		}
		taken(c.last)
	}
	s := w.grant(grantOptions{owner: true, serial: 6, predecessor: &cuts[4]})
	if _, err := r.Prepare(memory.Prepare{Fragment: s.fragment, Certificates: raws[1:]}); err != nil { // with some that B knows
		t.Fatal(err)
	}
	if order.Taken() != nil {
		t.Fatal("an answer beside an open slot")
	}
}

// If M cannot keep the bytes of a grant, its slot is free again.
func TestAGrantWithoutRoomIsTakenBack(t *testing.T) {
	w := newWorld(t)
	a, _ := authorityFor(t, launchA)
	raws, cuts := certificates(t, w, 2)
	order, err := memory.NewOneOrder(launchB, a, baseline, nil)
	if err != nil {
		t.Fatal(err)
	}
	r, err := memory.New(memory.Config{Self: launchB, Authority: a, Baseline: baseline, Limits: memoryLimits(10), Stream: w, OneOrder: order})
	if err != nil {
		t.Fatal(err)
	}
	s := w.grant(grantOptions{owner: true, serial: 3, predecessor: &cuts[1]})
	for range 2 {
		if _, err := r.Prepare(memory.Prepare{Fragment: s.fragment, Certificates: raws}); !errors.Is(err, memory.ErrCapacity) || !order.Empty() {
			t.Fatalf("%v, empty %v", err, order.Empty())
		}
	}
}

// On A the predecessor is the Machine's last slot and nothing else.
func TestATakesOnlyTheMachinesLastSlot(t *testing.T) {
	w := newWorld(t)
	_, cuts := certificates(t, w, 4)
	var head *record.SelectedRef
	r, _ := ordered(t, w, launchA, func() *record.SelectedRef { return head })
	prepare := func(serial uint64, previous *record.SelectedRef, c ...[]byte) error {
		_, err := r.Prepare(memory.Prepare{Fragment: w.grant(grantOptions{serial: serial, predecessor: previous}).fragment, Certificates: c})
		return err
	}
	if err := prepare(3, &cuts[1]); !errors.Is(err, memory.ErrOrder) {
		t.Fatalf("over a Machine that gave out nothing: %v", err)
	}
	head = &cuts[2]
	for name, err := range map[string]error{
		"serial 1":          prepare(1, nil),
		"an older slot":     prepare(3, &cuts[1]),
		"a newer slot":      prepare(5, &cuts[3]),
		"with certificates": prepare(4, &cuts[2], []byte("x")),
		"other certificate": prepare(4, &record.SelectedRef{Slot: cuts[2].Slot, Certificate: cuts[1].Certificate}),
	} {
		if !errors.Is(err, memory.ErrOrder) {
			t.Errorf("%s: %v", name, err)
		}
	}
	older := w.grant(grantOptions{serial: 4, predecessor: &cuts[2], cuts: []record.NormalCut{{Volume: uuid(0x11), Selected: cuts[1]}}})
	if _, err := r.Prepare(older.prepare()); !errors.Is(err, memory.ErrOrder) {
		t.Errorf("a cut below the predecessor: %v", err)
	}
	if err := prepare(4, &cuts[2]); err != nil {
		t.Fatal(err)
	}
}

// The first slot names the baseline of both roles.
func TestTheFirstSlotNamesTheBaseline(t *testing.T) {
	w := newWorld(t)
	r, _ := ordered(t, w, launchA, func() *record.SelectedRef { return nil })
	other := record.Hash{9}
	if _, err := r.Prepare(w.grant(grantOptions{baseline: &other}).prepare()); !errors.Is(err, memory.ErrOrder) {
		t.Fatalf("another baseline: %v", err)
	}
	run(t, r, w.grant(grantOptions{}), 1)
}

// An order belongs to one launch, authority and baseline.
func TestAnOrderOfAnotherIsNotShared(t *testing.T) {
	w := newWorld(t)
	a, h := authorityFor(t, launchA)
	order, err := memory.NewOneOrder(launchB, a, baseline, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !order.Binds(launchB, h, baseline) || order.Binds(launchA, h, baseline) || order.Binds(launchB, record.Hash{1}, baseline) || order.Binds(launchB, h, record.Hash{1}) || memory.PhasesAlone(launchB, a).Binds(launchB, h, record.Hash{}) {
		t.Fatal("it binds another one")
	}
	if _, err := memory.New(memory.Config{Self: launchA, Authority: a, Baseline: baseline, Limits: memoryLimits(1), Stream: w, OneOrder: order}); err == nil {
		t.Fatal("A took B's")
	}
	head := func() *record.SelectedRef { return nil }
	for name, err := range map[string]error{
		"A without its Machine": second(memory.NewOneOrder(launchA, a, baseline, nil)),
		"B with a Machine":      second(memory.NewOneOrder(launchB, a, baseline, head)),
		"another node":          second(memory.NewOneOrder(launchC, a, baseline, nil)),
		"without a baseline":    second(memory.NewOneOrder(launchB, a, record.Hash{}, nil)),
	} {
		if err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if err := func() error {
		o, err := memory.NewOneOrder(launchA, a, baseline, head)
		return errors.Join(err, o.Learn(nil))
	}(); !errors.Is(err, memory.ErrRole) {
		t.Fatalf("A learns its own order: %v", err)
	}
}

func second(_ *memory.OneOrder, err error) error { return err }

// Without an order a certificate is refused, and today's rule stands.
func TestWithoutAnOrderNothingIsProved(t *testing.T) {
	w := newWorld(t)
	raws, cuts := certificates(t, w, 2)
	if _, err := recipient(t, w, options{}).Prepare(memory.Prepare{Fragment: w.grant(grantOptions{}).fragment, Certificates: raws}); !errors.Is(err, memory.ErrOrder) {
		t.Fatalf("the first slot with certificates: %v", err)
	}
	r := recipient(t, w, options{self: launchB})
	s := w.grant(grantOptions{owner: true, serial: 3, predecessor: &cuts[1]})
	for _, c := range [][][]byte{nil, raws} {
		if _, err := r.Prepare(memory.Prepare{Fragment: s.fragment, Certificates: slices.Clone(c)}); !errors.Is(err, memory.ErrOrder) {
			t.Fatalf("with %d certificates: %v", len(c), err)
		}
	}
}

// A barrier waits for the open slot of either role, and names on A the Machine's last
// slot, on B none behind the last one that B knows.
func TestABarrierKeepsTheOrder(t *testing.T) {
	w := newWorld(t)
	raws, cuts := certificates(t, w, 3)
	head := &cuts[2]
	a, _ := ordered(t, w, launchA, func() *record.SelectedRef { return head })
	b, order := ordered(t, w, launchB, nil)
	if err := order.Learn(raws); err != nil {
		t.Fatal(err)
	}
	retain := func(r *memory.Recipient, origin record.Launch, cut record.SelectedRef) error {
		_, in := w.barrier(origin, cut, nil)
		_, err := r.RetainBarrier(in)
		return err
	}
	fork := record.SelectedRef{Slot: cuts[2].Slot, Certificate: cuts[1].Certificate}
	for name, err := range map[string]error{
		"A, behind": retain(a, launchO, cuts[1]),
		"A, a fork": retain(a, launchO, fork),
		"B, behind": retain(b, launchA, cuts[1]),
		"B, a fork": retain(b, launchA, fork),
	} {
		if !errors.Is(err, memory.ErrOrder) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := errors.Join(retain(a, launchO, cuts[2]), retain(b, launchA, cuts[2])); err != nil {
		t.Fatal(err)
	}
	// The other role of B has a slot open.
	if _, err := order.Admit(memory.Reservation{Grant: record.NormalRef{Kind: record.TxnClaimKind}, Slot: record.OrderedSlot{Authority: cuts[2].Slot.Authority, Sequencer: launchA, Serial: 4}, Predecessor: &cuts[2]}); err != nil {
		t.Fatal(err)
	}
	if err := retain(b, launchA, cuts[2]); !errors.Is(err, memory.ErrState) {
		t.Fatalf("beside an open slot: %v", err)
	}
}

// A phase engine that counts its own serials has no proof of a gap, but one serial is
// granted once.
func TestPhasesAloneTakeASerialOnce(t *testing.T) {
	w := newWorld(t)
	_, cuts := certificates(t, w, 4)
	a, _ := authorityFor(t, launchA)
	order := memory.PhasesAlone(launchB, a)
	admit := func(serial uint64, grant byte, previous *record.SelectedRef) error {
		ref := record.NormalRef{Kind: record.TxnClaimKind, SHA256: record.Hash{grant}}
		_, err := order.Admit(memory.Reservation{Grant: ref, Slot: record.OrderedSlot{Authority: cuts[0].Slot.Authority, Sequencer: launchA, Serial: serial}, Predecessor: previous})
		if err == nil {
			order.Protected(ref, cuts[serial-1].Certificate)
		}
		return err
	}
	if err := admit(3, 1, &cuts[1]); err != nil { // 1 and 2 went to the other M
		t.Fatal(err)
	}
	for serial, previous := range map[uint64]*record.SelectedRef{1: nil, 2: &cuts[0], 3: &cuts[1]} {
		if err := admit(serial, 2, previous); !errors.Is(err, memory.ErrConflict) {
			t.Errorf("serial %d again: %v", serial, err)
		}
	}
	if err := admit(4, 2, &record.SelectedRef{Slot: cuts[2].Slot, Certificate: cuts[0].Certificate}); !errors.Is(err, memory.ErrOrder) {
		t.Fatalf("a fork: %v", err)
	}
	if err := admit(4, 2, &cuts[2]); err != nil {
		t.Fatal(err)
	}
}
