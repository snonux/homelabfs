package normalnode

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/recovery/fence"
)

// Task 9d5: node C comes back on a volume that goes on (Takeover part 20). A has retired
// frames of C's journal by then.

// returnMount is a lab mount whose A has retired most of n synced changes. The file has the
// data of the last one.
func newReturnMount(t *testing.T, seed uint64, n int) (*retireMount, fsapi.ObjectID) {
	t.Helper()
	w := newRetireMountWith(t, seed, 8, true)
	f := w.file("file")
	for i := range n {
		w.writesSynced(f, fmt.Sprint("write ", i))
		if i%8 == 7 {
			if err := w.round(); err != nil {
				t.Fatal(err)
			}
		}
	}
	w.net.settle()
	return w, f
}

// stopsAt lets C stop at the k-th message of q, and shuts its launch out. A's copy of C's
// stream has all of C's frames then if copied.
func (w *retireMount) stopsAt(k int64, q fsapi.Command, copied bool) {
	t := w.retireWorld.t
	t.Helper()
	at := w.lost(w.ac, k)
	q.Mount = w.root.Home
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = w.mount.Dispatch(ctx, fsapi.NewRequest(fsapi.Cred{}), q)
	}()
	defer func() { cancel(); <-done }()
	select {
	case <-at:
	case <-time.After(100 * time.Millisecond):
	}
	w.net.settle()
	stopAll(t, w.nodes[roleC].r, fence.OriginChoice)
	w.away(roleC, w.ac)
	w.net.settle()
	if copied {
		if err := w.copies.feed(roleC, nil); err != nil {
			t.Fatal(err)
		}
	}
}

// returns is what C's next launch gives A: a report above the floor that A told it. edit
// changes that floor.
func (w *retireMount) returns(edit func(*record.ReportFloor)) *openSeal {
	t := w.retireWorld.t
	t.Helper()
	next := w.nodes[roleC].identity()
	next.Incarnation = record.UUID{0x61}
	sessions := RestartSessions{Node: w.hosts[roleA]}
	launch := record.Launch{Node: next.Node, Incarnation: next.Incarnation}
	if _, err := sessions.ReturnFloor(launch); !errors.Is(err, ErrNotReady) {
		t.Fatalf("A tells its floor before it shut C's launch out: %v", err)
	}
	desc, err := sessions.Advertise()
	if err == nil {
		err = sessions.Negotiate(cluster.Identity{Node: next.Node, Incarnation: next.Incarnation, Cluster: w.authority.Cluster}, id(198), desc)
	}
	if err != nil {
		t.Fatal(err)
	}
	floor, err := sessions.ReturnFloor(launch)
	if err != nil {
		t.Fatal(err)
	}
	n := w.nodes[roleC]
	stream := originStream(w.authority, n.launch.Node, n.r.roles.cfg.Journal)
	scan, err := recovery.ScanStreamAbove(t.Context(), w.disks[roleC], stream, segment.OriginLimits{}, floor)
	if err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		other := *scan.Floor
		edit(&other)
		scan.Floor = &other
	}
	o := &openSeal{c: w.clientWorld, a: w.closureOfA(), s: clientSubmissionOf(t, w.clientWorld, scan)}
	o.x = serialExclusion{authority: w.authority, old: n.launch, successor: o.s.Successor, attempt: o.s.Attempt, exclusion: o.s.Exclusion, continuous: true}
	o.ticket = &RestartSeal{sessions: sessions, prior: w.nodes[roleA].r.exclusion(next.Node), report: o.s.Reports[0].Ref, attestation: o.s.Attestation, exclusion: &o.x, proposal: o.s.Reports[0].Raw}
	o.tail = recovery.LastFrames(scan.Frames)
	return o
}

// ends lets A end C's open write as C had decided, and completes the return.
//
// between runs before each step.
func (o *openSeal) ends(between ...func()) error {
	t := o.c.t
	t.Helper()
	step := func() {
		for _, f := range between {
			f()
		}
	}
	step()
	successor := o.x.successor
	at := o.ticket.report.Sequence + 1
	var added [][]byte
	w, open := record.OpenWriteOf(o.tail)
	p := o.s.Reports[0].Payload
	switch {
	case o.ticket.Unstaged() != nil:
		w = o.stage(o.ticket.Unstaged(), at, successor)
		added = append(added, w.Fragment, o.choice(w, 2, at+1, successor))
		at += 2
	case !open || len(p.Results) == len(p.Fragments):
		return o.activateWith()
	case len(p.Choices) == len(p.Fragments):
		if err := o.activateWith(); err != nil {
			return err
		}
		step()
		return o.ticket.finish(t.Context(), o.result(w, o.tail[len(o.tail)-1], at, successor))
	default:
		added = append(added, o.choice(w, 2, at, successor))
		at++
	}
	if err := o.activateWith(added...); err != nil {
		return err
	}
	step()
	return o.ticket.finish(t.Context(), o.result(w, added[len(added)-1], at, successor))
}

func (w *retireMount) floor() *recovery.HistoryBase {
	f := &w.closureOfA().floor
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.base
}

// The floor is right before the last slot of the newest checkpoint, moves with each, and A
// has nothing below it.
func TestFloorMovesWithTheCheckpoints(t *testing.T) {
	w, f := newReturnMount(t, 90401, 0)
	if w.floor() != nil {
		t.Fatal("a floor without a checkpoint")
	}
	var last uint64
	for i := range 40 {
		w.writesSynced(f, fmt.Sprint(i))
		if i%8 != 7 {
			continue
		}
		if err := w.round(); err != nil {
			t.Fatal(err)
		}
		b := w.floor()
		if b == nil || b.Floor.Slot <= last || b.Floor.Slot != w.published() {
			t.Fatalf("change %d: %+v after slot %d", i, b, last)
		}
		last = b.Floor.Slot
		refs := w.closureOfA().frames.Refs()
		if i := slices.IndexFunc(refs, func(r record.NormalRef) bool {
			return r.Stream == b.Floor.Last.Stream && r.Sequence <= b.Floor.Through || r.Stream == w.closureOfA().serial.Stream() && r.Sequence <= b.Own
		}); i >= 0 {
			t.Fatalf("A still has %+v below %+v", refs[i], b)
		}
		has := 0
		for _, r := range refs {
			if r.Stream == b.Floor.Last.Stream && r.Sequence > b.Floor.Through {
				has++
			}
		}
		if own := len(w.copies.journal(roleC)); has != own-int(b.Floor.Through) {
			t.Fatalf("A has %d of C's %d frames above %d", has, own, b.Floor.Through)
		}
	}
}

// C stops at every message of a write or of a sync, with a floor below. A's copy of its
// stream is as far as C's disk or behind it.
func TestReturnAboveAFloor(t *testing.T) {
	seen := map[string]int{}
	for k := range int64(14) {
		for _, sync := range []bool{false, true} {
			for _, copied := range []bool{false, true} {
				w, f := newReturnMount(t, 90410+uint64(k), 11)
				b := w.floor()
				q := fsapi.Command{Operation: fsapi.Write, Object: f, Data: []byte("open")}
				if sync {
					q = fsapi.Command{Operation: fsapi.Sync, Object: f, Durability: fsapi.FileDurability}
				}
				what := fmt.Sprintf("message %d, sync %v, copied %v", k+1, sync, copied)
				w.stopsAt(k+1, q, copied)
				o := w.returns(nil)
				p := o.s.Reports[0].Payload
				if b == nil || p.Floor == nil || len(p.Fragments) > 8 || p.VerifiedThrough <= p.Floor.Through {
					t.Fatalf("%s: floor %+v, report %+v", what, b, p)
				}
				if !o.seal(o.tail) {
					t.Fatalf("%s: A refuses %d fragments, %d choices, %d results", what, len(p.Fragments), len(p.Choices), len(p.Results))
				}
				if o.ticket.Unstaged() != nil {
					seen["unstaged"]++
				} else if len(p.Results) < len(p.Fragments) {
					seen["open"]++
				} else {
					seen["whole"]++
				}
				pass := func() { // A's catch-up and its producer go on beside the return
					if !sync && k != 4 {
						return // such a pass waits 2 s for the end of the write
					}
					w.p = func() *checkpointer { stopProducer(t, w.p); return w.producerAt(roleA, w.disk, 1) }()
					if err := errors.Join(w.closureOfA().releasePublished(), w.p.pass(t.Context())); err != nil {
						t.Logf("%s: a pass: %v", what, err)
					}
				}
				if err := o.ends(pass); err != nil {
					t.Fatalf("%s: %v", what, err)
				}
				o.admitted()
				if o.a.returns.count() != 1 || !o.c.quiescent() {
					t.Fatalf("%s: %d returns", what, o.a.returns.count())
				}
			}
		}
	}
	if seen["open"] == 0 || seen["unstaged"] == 0 || seen["whole"] == 0 {
		t.Fatalf("%v", seen)
	}
}

// Another floor in C's report than A's own is refused, in whatever it differs.
func TestReturnWithAnotherFloor(t *testing.T) {
	for what, edit := range map[string]func(*record.ReportFloor){
		"digest": func(f *record.ReportFloor) { f.Prefix[0] ^= 1 },
		"slot":   func(f *record.ReportFloor) { f.Slot-- },
		"last":   func(f *record.ReportFloor) { f.Last.SHA256[0] ^= 1 },
	} {
		w, f := newReturnMount(t, 90430, 9)
		w.stopsAt(3, fsapi.Command{Operation: fsapi.Write, Object: f, Data: []byte("open")}, true)
		o := w.returns(edit)
		if o.seal(o.tail) {
			t.Errorf("%s: sealed", what)
		}
		o.latched()
	}
}

// From the moment a returning C was told the floor, a pass moves nothing and A forgets no
// frame. After the return is complete the next pass does.
func TestFloorStandsWhileCReturns(t *testing.T) {
	w, f := newReturnMount(t, 90440, 13)
	w.stopsAt(100, fsapi.Command{Operation: fsapi.Write, Object: f, Data: []byte("whole")}, true)
	o := w.returns(nil)
	before, frames := w.floor(), len(w.closureOfA().frames.Refs())
	w.p = func() *checkpointer { stopProducer(t, w.p); return w.producerAt(roleA, w.disk, 1) }()
	if err := errors.Join(w.closureOfA().releasePublished(), w.p.pass(t.Context())); err != nil {
		t.Fatal(err)
	}
	if w.floor() != before || len(w.closureOfA().frames.Refs()) < frames {
		t.Fatalf("%+v and %d frames, before %+v and %d", w.floor(), len(w.closureOfA().frames.Refs()), before, frames)
	}
	if !o.seal(o.tail) {
		t.Fatal("no seal after a pass")
	}
	if err := o.ends(); err != nil {
		t.Fatal(err)
	}
	o.admitted()
	if o.a.floor.frozen || len(o.a.floor.reports) != 1 {
		t.Fatal("the floor still stands")
	}
}

// A's copy has a frame that C's disk lost, and A was never told that it is durable: C's next
// launch would write another one there.
func TestReturnBehindACopy(t *testing.T) {
	w, f := newReturnMount(t, 90450, 9)
	w.stopsAt(100, fsapi.Command{Operation: fsapi.Write, Object: f, Data: []byte("whole")}, true)
	o := w.returns(nil)
	r := &o.s.Reports[0]
	h := recovery.SerialHistory{Base: w.floor()}
	if !o.a.copyFits(t.Context(), &h, r) {
		t.Fatal("the copy ends with C's journal")
	}
	short := *r
	last := *r.Payload.Last
	last.SHA256[0] ^= 1
	short.Payload.Last, short.Frames = &last, nil
	if o.a.copyFits(t.Context(), &h, &short) {
		t.Fatal("the copy ends in a frame that C has not")
	}
	end := o.a.copies.end
	o.a.copies.end = nil
	if o.seal(o.tail) {
		t.Fatal("sealed without a look at the copy")
	}
	o.a.copies.end = end
	if !o.seal(o.tail) {
		t.Fatal("no seal")
	}
}

// A pass that did not read everything below the next floor leaves the floor and every frame.
func TestFloorNeedsTheWholeCopy(t *testing.T) {
	ref := func(s byte, n uint64, k uint16) record.NormalRef {
		return record.NormalRef{Stream: record.OriginStream{Origin: record.UUID{s}}, Sequence: n, Kind: k}
	}
	own, c := byte(1), byte(2)
	fresh := func() *nextFloor {
		return &nextFloor{slot: 5, grant: ref(own, 9, record.NormalGrantKind), fragment: ref(c, 4, record.NormalFragmentKind), result: ref(c, 7, record.NormalResultKind),
			reports: map[record.NormalRef]bool{ref(c, 2, record.NormalLifetimeReportKind): false}}
	}
	frames := []record.NormalRef{ref(own, 8, record.NormalFrontierKind), ref(c, 1, record.NormalOpen), ref(c, 2, record.NormalLifetimeReportKind), ref(c, 3, record.NormalResultKind),
		ref(c, 4, record.NormalFragmentKind), ref(c, 5, record.NormalLifetimeReportKind), ref(c, 6, record.NormalChoiceKind), ref(c, 7, record.NormalResultKind), ref(c, 8, record.NormalBarrierKind)}
	run := func(refs []record.NormalRef) *recovery.HistoryBase {
		f := fresh()
		w := &streamWalk{sums: sha256.New()}
		for _, r := range refs {
			f.took(r, w)
		}
		return f.base()
	}
	if b := run(frames); b == nil || b.Own != 8 || b.Floor.Through != 3 || b.Floor.Slot != 5 || b.Floor.Last != frames[3] {
		t.Fatalf("%+v", b)
	}
	for i := range 4 {
		if run(slices.Delete(slices.Clone(frames), i, i+1)) != nil {
			t.Errorf("without %+v", frames[i])
		}
	}
	if run(frames[:7]) != nil {
		t.Error("without the result")
	}
	if run(slices.Insert(slices.Clone(frames), 6, ref(c, 6, record.NormalBarrierKind))) != nil {
		t.Error("a sync amid the write")
	}
	var none *nextFloor
	none.took(frames[0], nil)
	if none.base() != nil {
		t.Error("a floor from nothing")
	}
}
