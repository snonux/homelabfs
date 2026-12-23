package origin

import (
	"context"
	"errors"
	"os"
	"path"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/vfs"
)

// roomWorld runs w's origin on a real rolling source of two instances of 20
// frames that already holds filled frames.
func roomWorld(t *testing.T, filled uint64) (*world, *segment.OriginSource) {
	t.Helper()
	sim, err := vfs.NewSimulator(vfs.Config{DataLoss: vfs.Lose})
	if err != nil {
		t.Fatal(err)
	}
	w := newWorld(t)
	dir := "."
	for _, part := range strings.Split(segment.OriginDirectory(w.origin), "/") {
		dir = path.Join(dir, part)
		if err := sim.Mkdir(ctx, dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			t.Fatal(err)
		}
	}
	src, err := segment.OpenRollingOriginSource(ctx, sim, w.origin, segment.OriginLimits{Instance: segment.Limits{Segments: 20}, Instances: 2})
	if err != nil {
		t.Fatal(err)
	}
	for n := uint64(1); n <= filled; n++ {
		r := record.NormalRecord{Stream: w.origin, Sequence: n, Operation: w.origin.Journal, Creator: w.launch, Payload: record.OriginOpen{Segment: w.origin.Journal, MaximumBytes: 1 << 20}}
		if n > 1 {
			r.Payload = record.OriginSeal{Segment: w.origin.Journal, First: n - 1, Last: n - 1, Bytes: 1, SHA256: record.Hash{1}}
		}
		b, err := record.EncodeNormal(r)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := src.Append(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	w.o = w.newOrigin(roomSource{src, w.source}, filled+1)
	return w, src
}

// fill appends one frame of new work, or reports that there is no room.
func (w *world) fill(src *segment.OriginSource) bool {
	w.t.Helper()
	ins := src.Instances()
	n := ins[len(ins)-1].Last + 1
	b, err := record.EncodeNormal(record.NormalRecord{Stream: w.origin, Sequence: n, Operation: w.origin.Journal, Creator: w.launch,
		Payload: record.OriginSeal{Segment: w.origin.Journal, First: n - 1, Last: n - 1, Bytes: 1, SHA256: record.Hash{1}}})
	if err != nil {
		w.t.Fatal(err)
	}
	_, err = src.Append(ctx, b)
	if err != nil && !errors.Is(err, segment.ErrNoRoom) {
		w.t.Fatal(err)
	}
	return err == nil
}

// roomSource mirrors the real source's frames for the world's helpers.
type roomSource struct {
	*segment.OriginSource
	mem *memorySource
}

func (s roomSource) Append(c context.Context, frame []byte) (record.NormalRef, error) {
	ref, err := s.OriginSource.Append(c, frame)
	if err != nil {
		return ref, err
	}
	return s.mem.Append(c, frame)
}

// finish drives a staged op to Replied.
func (w *world) finish(op byte, serial uint64, grant record.NormalRef) {
	w.t.Helper()
	must := func(err error) {
		w.t.Helper()
		if err != nil {
			w.t.Fatal(err)
		}
	}
	prepared, _ := w.accept(op, serial, grant, 1, grant, 0)
	must(w.o.HandleAcceptance(ctx, prepared))
	_, choice := w.source.last(w.t)
	accepted, acceptedRef := w.accept(op, serial, grant, 2, choice, choice.Sequence)
	must(w.o.HandleAcceptance(ctx, accepted))
	sel, selRef := w.selection(op, serial, grant, choice, acceptedRef, 1)
	must(w.o.HandleSelection(ctx, sel))
	_, result := w.source.last(w.t)
	must(w.o.HandlePublished(ctx, w.published(grant, result, record.SelectedRef{Slot: w.slot(serial), Certificate: selRef})))
	resultAccept, _ := w.accept(op, serial, grant, 3, result, result.Sequence)
	must(w.o.HandleAcceptance(ctx, resultAccept))
	if st, _ := w.o.Status(uid(op)); st.State != Replied {
		w.t.Fatalf("state %v", st.State)
	}
}

// The reviewer's second probe (review ib5, B1): retention is switched on while
// an operation is open. Its fragment, COMMIT and result are still taken, the
// origin stays usable, and only new work is refused, before its REQUEST.
func TestReserveLetsOpenOperationFinish(t *testing.T) {
	w, src := roomWorld(t, 23)
	if _, err := w.o.Submit(ctx, w.request(0xad)); err != nil {
		t.Fatal(err)
	}
	if err := src.ReserveRelease(ctx, []record.UUID{}); err != nil {
		t.Fatal(err)
	}
	before := src.Reserve()
	frame, grant := w.grant(0xad, 1, nil)
	if err := w.o.HandleGrant(ctx, frame); err != nil {
		t.Fatal(err)
	}
	during := src.Reserve()
	w.finish(0xad, 1, grant)
	sent := w.peer.count()
	if _, err := w.o.Submit(ctx, w.request(0xae)); !errors.Is(err, ErrFull) || errors.Is(err, ErrUncertain) || w.peer.count() != sent {
		t.Fatalf("new work in a full stream: %v, %d sent", err, w.peer.count()-sent)
	}
	if _, ok := w.o.Status(uid(0xae)); ok {
		t.Fatal("the refused operation was registered")
	}
	if before.Short || !before.Full || during.Open != 1 || during.Owed != 2 {
		t.Fatalf("reserve %+v, then %+v", before, during)
	}
	if st := src.Reserve(); st.Open != 0 || st.Owed != 0 {
		t.Fatalf("reserve %+v", st)
	}
}

// Submissions count against the room before their grants arrive: every one
// that was admitted finishes, however many wait at once.
func TestSubmitReservesTheWholeOperation(t *testing.T) {
	w, src := roomWorld(t, 1)
	if err := src.ReserveRelease(ctx, []record.UUID{}); err != nil {
		t.Fatal(err)
	}
	var ops []byte
	for op := byte(0xa0); ; op++ {
		_, err := w.o.Submit(ctx, w.request(op))
		if errors.Is(err, ErrFull) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		ops = append(ops, op)
	}
	if len(ops) < 2 {
		t.Fatalf("%d operations admitted", len(ops))
	}
	// A claim that was admitted is not counted or refused again.
	if _, err := w.o.Submit(ctx, w.request(ops[0])); err != nil {
		t.Fatal(err)
	}
	for i, op := range ops {
		frame, grant := w.grant(op, 1, nil) // no predecessor to name
		if err := w.o.HandleGrant(ctx, frame); err != nil {
			t.Fatalf("operation %d of %d: %v", i+1, len(ops), err)
		}
		w.finish(op, 1, grant)
	}
}

// refusing refuses chosen frames before any write; admits only says so.
type refusing struct {
	*memorySource
	refuse  func(record.NormalRecord) bool
	blindly bool // Admits lies

	expected []int // every ExpectGrants
}

func (s *refusing) check(frame []byte) error {
	r, err := record.DecodeNormal(frame)
	if err != nil {
		return err
	}
	if s.refuse != nil && s.refuse(r) {
		return segment.ErrNoRoom
	}
	return nil
}

func (s *refusing) Admits(frame []byte) error {
	if s.blindly {
		return nil
	}
	return s.check(frame)
}

func (s *refusing) ExpectGrants(n int) error { s.expected = append(s.expected, n); return nil }

func (s *refusing) Append(c context.Context, frame []byte) (record.NormalRef, error) {
	if err := s.check(frame); err != nil {
		return record.NormalRef{}, err
	}
	return s.memorySource.Append(c, frame)
}

// A refusal before any write is neither committed nor lost: the operation
// keeps its state, nobody waits on a gated origin, and the redelivered message
// finishes it (review ib5, B1 part 2).
func TestRefusedFrameIsRetried(t *testing.T) {
	w := newWorld(t)
	src := &refusing{memorySource: w.source}
	w.o = w.newOrigin(src, 1)
	is := func(want any) func(record.NormalRecord) bool {
		return func(r record.NormalRecord) bool { return typeName(r.Payload) == typeName(want) }
	}
	if _, err := w.o.Submit(ctx, w.request(0xad)); err != nil {
		t.Fatal(err)
	}
	frame, grant := w.grant(0xad, 1, nil)
	state := func(want State) {
		t.Helper()
		if st, _ := w.o.Status(uid(0xad)); st.State != want {
			t.Fatalf("state %v, want %v", st.State, want)
		}
	}
	full := func(err error) {
		t.Helper()
		if !errors.Is(err, ErrFull) || errors.Is(err, ErrUncertain) || errors.Is(err, ErrBlocked) || errors.Is(err, ErrRefused) {
			t.Fatalf("refused frame: %v", err)
		}
	}
	src.refuse = is(record.OriginFragment{})
	sent := w.peer.count()
	full(w.o.HandleGrant(ctx, frame))
	if w.peer.count() != sent {
		t.Fatal("a fragment that was not written was sent")
	}
	state(Submitted)
	src.refuse = nil
	if err := w.o.HandleGrant(ctx, frame); err != nil {
		t.Fatal(err)
	}
	state(Staged)
	src.refuse = is(record.OriginChoice{})
	prepared, _ := w.accept(0xad, 1, grant, 1, grant, 0)
	full(w.o.HandleAcceptance(ctx, prepared))
	state(Staged) // the fragment is durable, no choice is
	src.refuse = nil
	if err := w.o.HandleAcceptance(ctx, prepared); err != nil {
		t.Fatal(err)
	}
	_, choice := w.source.last(t)
	accepted, acceptedRef := w.accept(0xad, 1, grant, 2, choice, choice.Sequence)
	if err := w.o.HandleAcceptance(ctx, accepted); err != nil {
		t.Fatal(err)
	}
	src.refuse = is(record.NormalResult{})
	sel, _ := w.selection(0xad, 1, grant, choice, acceptedRef, 1)
	full(w.o.HandleSelection(ctx, sel))
	state(Committed) // the COMMIT is durable, its result is not
	src.refuse = nil
	if err := w.o.HandleSelection(ctx, sel); err != nil {
		t.Fatal(err)
	}
	state(Resulted)
	if _, err := w.o.SubmitBarrier(ctx, uid(0xb1), FileSync); err != nil {
		t.Fatal(err)
	}
	src.refuse = is(record.NormalBarrier{})
	full(w.o.HandleBarrier(ctx, uid(0xb1), w.body(1, 3)))
	src.refuse = nil
	if err := w.o.HandleBarrier(ctx, uid(0xb1), w.body(1, 3)); err != nil {
		t.Fatal(err)
	}
}

// A barrier that the stream could not take is refused before A hears of it: A
// holds the whole closure until the barrier is done (review ib5 round 2, N2).
func TestSubmitBarrierNeedsRoom(t *testing.T) {
	w := newWorld(t)
	src := &refusing{memorySource: w.source}
	w.o = w.newOrigin(src, 1)
	w.complete(0xad, 1)
	var asked int
	src.refuse = func(r record.NormalRecord) bool {
		if b, ok := r.Payload.(record.NormalBarrier); ok {
			asked = len(b.Sources)
		}
		return true
	}
	sent := w.peer.count()
	if _, err := w.o.SubmitBarrier(ctx, uid(0xb1), FileSync); !errors.Is(err, ErrFull) || errors.Is(err, ErrRefused) {
		t.Fatalf("barrier in a full stream: %v", err)
	}
	if _, ok := w.o.BarrierStatus(uid(0xb1)); ok || w.peer.count() != sent || len(w.peer.barriers) != 0 {
		t.Fatal("the refused barrier was registered or sent")
	}
	if want := len(w.authority.Admitted) * len(w.authority.Volumes); asked != want {
		t.Fatalf("asked for %d sources, want one per origin and volume: %d", asked, want)
	}
	src.refuse = nil
	if _, err := w.o.SubmitBarrier(ctx, uid(0xb1), FileSync); err != nil {
		t.Fatal(err)
	}
	src.refuse = func(record.NormalRecord) bool { return true }
	if st, err := w.o.SubmitBarrier(ctx, uid(0xb1), FileSync); err != nil || st.State != BarrierSubmitted {
		t.Fatalf("a retry of a sent barrier: %+v %v", st, err)
	}
	src.refuse = nil
	if err := w.o.HandleBarrier(ctx, uid(0xb1), w.body(1, 3)); err != nil {
		t.Fatal(err)
	}
}

// The probe for a barrier's room is as large as a body with one source per
// origin, for a real stream too.
func TestSubmitBarrierAsksRealSource(t *testing.T) {
	w, src := roomWorld(t, 5)
	if err := src.ReserveRelease(ctx, []record.UUID{}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.o.SubmitBarrier(ctx, uid(0xb1), FileSync); err != nil {
		t.Fatalf("with room: %v", err)
	}
	for w.fill(src) {
	}
	if _, err := w.o.SubmitBarrier(ctx, uid(0xb2), FileSync); !errors.Is(err, ErrFull) {
		t.Fatalf("without room: %v", err)
	}
}

// A refused DECLINE keeps the cancel, and Cancel tries again.
func TestRefusedDeclineIsRetried(t *testing.T) {
	w := newWorld(t)
	src := &refusing{memorySource: w.source}
	w.o = w.newOrigin(src, 1)
	grant, _ := w.staged(0xad, 1)
	src.refuse = func(record.NormalRecord) bool { return true }
	if _, err := w.o.Cancel(ctx, uid(0xad)); !errors.Is(err, ErrFull) {
		t.Fatalf("cancel: %v", err)
	}
	src.refuse = nil
	prepared, _ := w.accept(0xad, 1, grant, 1, grant, 0)
	if err := w.o.HandleAcceptance(ctx, prepared); err != nil {
		t.Fatal(err)
	}
	if st, err := w.o.Cancel(ctx, uid(0xad)); err != nil || st.State != Declined {
		t.Fatalf("%+v %v", st, err)
	}
}

// A fragment that was already sent when the source refuses it is uncertain:
// M may hold a frame that this stream does not.
func TestRefusalAfterSendIsUncertain(t *testing.T) {
	w := newWorld(t)
	w.o = w.newOrigin(&refusing{memorySource: w.source, blindly: true, refuse: func(record.NormalRecord) bool { return true }}, 1)
	if _, err := w.o.Submit(ctx, w.request(0xad)); err != nil {
		t.Fatal(err)
	}
	frame, _ := w.grant(0xad, 1, nil)
	if err := w.o.HandleGrant(ctx, frame); !errors.Is(err, ErrUncertain) {
		t.Fatalf("%v", err)
	}
}

// Without anything sent, a refusal by Append alone is as good as one by Admits.
func TestRefusalByAppendIsRetried(t *testing.T) {
	w := newWorld(t)
	src := &refusing{memorySource: w.source, blindly: true}
	w.o = w.newOrigin(src, 1)
	if _, err := w.o.Submit(ctx, w.request(0xad)); err != nil {
		t.Fatal(err)
	}
	frame, _ := w.grant(0xad, 1, nil)
	if err := w.o.HandleGrant(ctx, frame); err != nil {
		t.Fatal(err)
	}
	src.refuse = func(record.NormalRecord) bool { return true }
	if _, err := w.o.Cancel(ctx, uid(0xad)); !errors.Is(err, ErrFull) || errors.Is(err, ErrUncertain) {
		t.Fatalf("cancel: %v", err)
	}
	src.refuse = nil
	if _, err := w.o.Cancel(ctx, uid(0xad)); err != nil {
		t.Fatal(err)
	}
}

// The source hears of every submitted operation until its fragment is durable,
// and a new Origin starts with none.
func TestExpectedGrantsAreCounted(t *testing.T) {
	w := newWorld(t)
	src := &refusing{memorySource: w.source}
	w.o = w.newOrigin(src, 1)
	for _, op := range []byte{0xad, 0xae} {
		if _, err := w.o.Submit(ctx, w.request(op)); err != nil {
			t.Fatal(err)
		}
	}
	frame, _ := w.grant(0xad, 1, nil)
	if err := w.o.HandleGrant(ctx, frame); err != nil {
		t.Fatal(err)
	}
	if _, err := w.o.Submit(ctx, w.request(0xaf)); err != nil {
		t.Fatal(err)
	}
	if want := []int{0, 1, 2, 2}; !slices.Equal(src.expected, want) {
		t.Fatalf("announced %v, want %v", src.expected, want)
	}
}

// On the shared stream (O = A) a refused frame gates neither role.
func TestOwnerOriginRefusalDoesNotGate(t *testing.T) {
	w, _ := ownerWorld(t)
	src := &refusing{memorySource: w.source}
	shared := newShared(t, w, src)
	w.o, _ = New(w.ownerConfig(shared))
	if _, err := w.o.Submit(ctx, w.request(0xad)); err != nil {
		t.Fatal(err)
	}
	frame, _ := install(t, w, shared, func() ([]byte, record.NormalRef) {
		return w.grant(0xad, 1, func(g *record.NormalGrant) { g.Recipient = w.authority.OwnerPartner })
	})
	src.refuse = func(record.NormalRecord) bool { return true }
	sent := w.peer.count()
	if err := w.o.HandleGrant(ctx, frame); !errors.Is(err, ErrFull) || w.peer.count() != sent {
		t.Fatalf("%v", err)
	}
	src.refuse = nil
	if err := w.o.HandleGrant(ctx, frame); err != nil {
		t.Fatal(err)
	}
}

// grantRoom is a shared stream that has no room for one more grant.
type grantRoom struct {
	SharedStream
	announced []int
}

func (g *grantRoom) ExpectGrants(n int) error {
	g.announced = append(g.announced, n)
	if n > 0 {
		return segment.ErrNoRoom
	}
	return nil
}

// A remote origin on a stream that others append to announces its grants to
// that stream: without room no REQUEST leaves. Its M stays A.
func TestRemoteSharedStreamKeepsGrantRoom(t *testing.T) {
	w := newWorld(t)
	alloc, err := sequencer.NewStreamAllocator(w.origin, 1, w.source)
	if err != nil {
		t.Fatal(err)
	}
	room := &grantRoom{SharedStream: alloc}
	o, err := New(Config{Authority: w.authority, Stream: w.origin, Launch: w.launch, Session: uid(0xc0), Shared: room, RemoteShared: true, Peer: w.peer})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.Submit(ctx, w.request(0xad)); !errors.Is(err, ErrFull) || w.peer.count() != 0 {
		t.Fatalf("submit without room: %v, %d sent", err, w.peer.count())
	}
	if !slices.Equal(room.announced, []int{0, 1}) || o.m != w.authority.Sequencer {
		t.Fatalf("announced %v, M %v", room.announced, o.m)
	}
}
