package memory_test

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/memory"
)

// barrier has O sync a NormalBarrier at cut and returns M's input.
func (w *world) barrier(origin record.Launch, cut record.SelectedRef, edit func(*record.NormalBarrier)) (record.NormalRef, memory.BarrierRetain) {
	w.t.Helper()
	a, _ := authorityFor(w.t, launchA)
	recipient := launchA
	if origin.Node == nodeA {
		recipient = launchB
	}
	s := stream(origin.Node)
	last := record.NormalRef{Stream: s, Sequence: w.sequences[origin.Node] + 1, Creator: origin, Kind: record.NormalResultKind}
	b := record.NormalBarrier{Authority: a, Origin: s, Recipient: recipient, Cuts: []record.NormalCut{{Volume: uuid(0x11), Selected: cut}},
		Sources: []record.SourceCoverage{{Stream: s, Holder: origin, Through: last.Sequence, Last: last}}}
	if edit != nil {
		edit(&b)
	}
	w.sequences[origin.Node]++ // the covered result
	ref, raw := w.add(origin, uuid(0xb1), b)
	return ref, memory.BarrierRetain{Barrier: raw, Durable: record.Durable{Stream: s, Through: ref.Sequence, Last: ref}}
}

// After a selected slot, M retains O's synced barrier frame, charges the
// Memory pool once, and answers a redelivery with the same receipt. Only
// verified coverage on another holder releases it.
func TestBarrierRetainedUntilCovered(t *testing.T) {
	w := newWorld(t)
	v := &verifier{}
	r := recipient(t, w, options{coverage: v})
	s := w.grant(grantOptions{})
	run(t, r, s, 1)
	used := r.Usage().Used

	ref, in := w.barrier(launchO, s.selected(), nil)
	got, err := r.RetainBarrier(in)
	if err != nil {
		t.Fatal(err)
	}
	if got != (memory.BarrierReceipt{Barrier: ref, Recipient: launchA, DurableThrough: ref.Sequence}) {
		t.Fatalf("receipt %+v", got)
	}
	if raw, ok := r.Barrier(ref); !ok || string(raw) != string(in.Barrier) {
		t.Fatal("M does not hold the barrier bytes")
	}
	again, err := r.RetainBarrier(in)
	if err != nil || again != got {
		t.Fatalf("redelivered barrier %+v %v", again, err)
	}
	charged := r.Usage().Used
	if charged.Bytes != used.Bytes+uint64(len(in.Barrier)) || charged.Operations != used.Operations+1 {
		t.Fatalf("barrier charge %+v after %+v", charged, used)
	}

	own := record.SourceCoverage{Stream: in.Durable.Stream, Holder: launchO, Through: ref.Sequence, Last: ref}
	if err := r.ReleaseBarrier(ref, own); !errors.Is(err, memory.ErrCoverage) {
		t.Fatalf("release on the origin's own copy %v", err)
	}
	v.err = errors.New("unverified")
	other := own
	other.Holder = launchC
	if err := r.ReleaseBarrier(ref, other); !errors.Is(err, memory.ErrCoverage) {
		t.Fatalf("release on unverified coverage %v", err)
	}
	v.err = nil
	if err := r.ReleaseBarrier(ref, other); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Barrier(ref); ok || r.Usage().Used != used {
		t.Fatalf("barrier still held after release: %+v", r.Usage().Used)
	}
}

// twoSlots runs serials 1 and 2 through r and returns them.
func twoSlots(t *testing.T, w *world, r *memory.Recipient) (*slot, *slot) {
	t.Helper()
	first := w.grant(grantOptions{})
	run(t, r, first, 1)
	second := w.grant(grantOptions{serial: 2, predecessor: ptr(first.selected())})
	run(t, r, second, 1)
	return first, second
}

// requireNotHeld checks that no refused barrier is held and that the
// Memory pool still shows used.
func requireNotHeld(t *testing.T, r *memory.Recipient, used admission.Resources, refused []record.NormalRef) {
	t.Helper()
	for _, ref := range refused {
		if _, ok := r.Barrier(ref); ok {
			t.Fatal("a refused barrier is held")
		}
	}
	if got := r.Usage().Used; got != used {
		t.Fatalf("refused barriers charged %+v, want %+v", got, used)
	}
}

// M refuses a barrier for another authority or sequencer and one older than
// its retained slot; a refused barrier is neither held nor charged.
func TestBarrierAuthorityAndOrderChecks(t *testing.T) {
	w := newWorld(t)
	r := recipient(t, w, options{})
	first, s := twoSlots(t, w, r)
	used := r.Usage().Used
	stranger, _ := authorityFor(t, staleA)
	var refused []record.NormalRef
	for name, c := range map[string]struct {
		cut  record.SelectedRef
		edit func(*record.NormalBarrier)
		want error
	}{
		"other authority": {s.selected(), func(b *record.NormalBarrier) { b.Authority, b.Recipient = stranger, staleA }, memory.ErrAuthority},
		"cut of another sequencer": {s.selected(), func(b *record.NormalBarrier) {
			b.Cuts[0].Selected.Slot.Sequencer, b.Cuts[0].Selected.Certificate.Creator = staleA, staleA
		}, memory.ErrAuthority},
		"older than the retained slot": {first.selected(), nil, memory.ErrOrder},
	} {
		ref, in := w.barrier(launchO, c.cut, c.edit)
		if _, err := r.RetainBarrier(in); !errors.Is(err, c.want) {
			t.Fatalf("%s: %v", name, err)
		}
		refused = append(refused, ref)
	}
	requireNotHeld(t, r, used, refused)
}

// M refuses an owner-origin barrier at A (B is its M) and one whose DURABLE
// stops before the frame.
func TestBarrierRoleAndDurableChecks(t *testing.T) {
	w := newWorld(t)
	r := recipient(t, w, options{})
	_, s := twoSlots(t, w, r)
	used := r.Usage().Used
	owner, ownerIn := w.barrier(launchA, s.selected(), nil)
	if _, err := r.RetainBarrier(ownerIn); !errors.Is(err, memory.ErrRole) {
		t.Fatalf("owner-origin barrier at A instead of B: %v", err)
	}
	stale, in := w.barrier(launchO, s.selected(), nil)
	in.Durable.Through, in.Durable.Last = in.Durable.Through-1, record.NormalRef{}
	if _, err := r.RetainBarrier(in); !errors.Is(err, memory.ErrInvalid) {
		t.Fatalf("barrier not durable on O: %v", err)
	}
	requireNotHeld(t, r, used, []record.NormalRef{owner, stale})
}

// M refuses a barrier while a slot is pending: A issues barriers only with
// no outstanding slot.
func TestBarrierRefusedWhileSlotPending(t *testing.T) {
	w := newWorld(t)
	r := recipient(t, w, options{})
	_, s := twoSlots(t, w, r)
	next := w.grant(grantOptions{serial: 3, predecessor: ptr(s.selected())})
	if _, err := r.Prepare(next.prepare()); err != nil {
		t.Fatal(err)
	}
	used := r.Usage().Used
	ref, pending := w.barrier(launchO, s.selected(), nil)
	if _, err := r.RetainBarrier(pending); !errors.Is(err, memory.ErrState) {
		t.Fatalf("barrier while a slot is pending: %v", err)
	}
	requireNotHeld(t, r, used, []record.NormalRef{ref})
}

// For an owner-origin barrier B is M.
func TestOwnerOriginBarrierRetainedByB(t *testing.T) {
	w := newWorld(t)
	r := recipient(t, w, options{self: launchB})
	s := w.grant(grantOptions{owner: true})
	run(t, r, s, 1)
	ref, in := w.barrier(launchA, s.selected(), nil)
	got, err := r.RetainBarrier(in)
	if err != nil || got.Recipient != launchB || got.Barrier != ref {
		t.Fatalf("owner-origin barrier %+v %v", got, err)
	}
}

// failingStream fails every allocation, as a poisoned node stream would.
type failingStream struct{}

func (failingStream) Next(record.OriginStream, record.Launch) (record.OriginStream, uint64, error) {
	return record.OriginStream{}, 0, errors.New("allocator poisoned")
}

// A receipt that was never emitted (the allocator failed after the lease was
// accepted) leaves no obligation: its credits are released.
func TestUnemittedReceiptReleasesCredits(t *testing.T) {
	w := newWorld(t)
	a, _ := authorityFor(t, launchA)
	r, err := memory.New(memory.Config{Self: launchA, Authority: a, Baseline: baseline, Limits: memoryLimits(1 << 20), Stream: failingStream{}})
	if err != nil {
		t.Fatal(err)
	}
	s := w.grant(grantOptions{})
	if _, err := r.Prepare(s.prepare()); err == nil {
		t.Fatal("PREPARED_ACCEPT without a stream position")
	}
	if used := r.Usage().Used; used.Bytes != 0 || used.Operations != 0 {
		t.Fatalf("credits of an unemitted receipt still charged: %+v", used)
	}
	if _, ok := r.Holding(s.grantRef); ok {
		t.Fatal("unemitted receipt left a holding")
	}
}

// A verifier may read a disk that does not answer. M goes on meanwhile, and a barrier that
// was released twice at once is released once.
func TestReleaseBarrierDoesNotHoldM(t *testing.T) {
	w := newWorld(t)
	asked, answer := make(chan struct{}, 2), make(chan struct{})
	v := &slowVerifier{asked, answer}
	r := recipient(t, w, options{coverage: v})
	s := w.grant(grantOptions{})
	run(t, r, s, 1)
	used := r.Usage().Used
	ref, in := w.barrier(launchO, s.selected(), nil)
	if _, err := r.RetainBarrier(in); err != nil {
		t.Fatal(err)
	}
	c := record.SourceCoverage{Stream: in.Durable.Stream, Holder: launchC, Through: ref.Sequence, Last: ref}
	ended := make(chan error, 2)
	for range 2 {
		go func() { ended <- r.ReleaseBarrier(ref, c) }()
	}
	<-asked
	<-asked
	if held := r.HeldBarriers(); len(held) != 1 || held[0] != ref { // it would hang here
		t.Fatalf("held %v", held)
	}
	close(answer)
	first, second := <-ended, <-ended
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, memory.ErrState) || r.Usage().Used != used || len(r.HeldBarriers()) != 0 {
		t.Fatalf("%v, %v, %+v", first, second, r.Usage().Used)
	}
}

type slowVerifier struct{ asked, answer chan struct{} }

func (v *slowVerifier) VerifyCoverage(memory.Coverage) error {
	v.asked <- struct{}{}
	<-v.answer
	return nil
}
