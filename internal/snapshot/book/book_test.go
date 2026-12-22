package book

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
	"git.buetow.org/homelabfs/internal/vfs"
)

func id(b byte) record.UUID {
	var u record.UUID
	for i := range u {
		u[i] = b
	}
	return u
}

var (
	cluster, volume, closure = id(0xc1), id(0xf1), id(0xc2)
	errLost                  = errors.New("the answer was lost")
	errClosed                = errors.New("the authority is closed at B")
	set                      = id(0x51)
)

// node is one node's disk and book over its lifetimes.
type node struct {
	t       *testing.T
	n, life byte
	sim     *vfs.Simulator
	book    *Book
	stream  record.OriginStream
	source  *segment.OriginSource
	next    uint64
	// closed is what this node's promise floor and install say, as B.
	closed error
}

func newNode(t *testing.T, n byte) *node {
	t.Helper()
	sim, err := vfs.NewSimulator(vfs.Config{Seed: uint64(n), DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose})
	if err != nil {
		t.Fatal(err)
	}
	v := &node{t: t, n: n, sim: sim}
	if err := v.start(); err != nil {
		t.Fatal(err)
	}
	return v
}

func (v *node) launch() record.Launch {
	return record.Launch{Node: id(v.n), Incarnation: id(0x40 + v.life)}
}

// start begins a lifetime: open the book, scan the earlier streams, and make
// the directory of a fresh journal.
func (v *node) start() error {
	v.life++
	v.closed, v.next, v.source = nil, 1, nil
	v.stream = record.OriginStream{Cluster: cluster, Volume: volume, Generation: id(0x22), Configuration: id(0x33), Epoch: uint64(v.life), Origin: id(v.n), Journal: id(0x80 + v.n*8 + v.life)}
	b, err := Open(v.t.Context(), v.sim, "records.log", v.launch(), cluster, volume)
	if err != nil {
		return err
	}
	v.book = b
	return b.Scan(v.t.Context(), v.sim, v.stream.Journal)
}

// crash loses what is not durable and starts the next lifetime.
func (v *node) crash() {
	v.t.Helper()
	v.sim.Crash()
	if err := v.start(); err != nil {
		v.t.Fatal(err)
	}
}

func (v *node) place(ctx context.Context, set record.UUID, payload any) ([]byte, error) {
	if v.source == nil {
		dir := segment.OriginDirectory(v.stream)
		for i := range dir + "/" {
			if i > 0 && (i == len(dir) || dir[i] == '/') {
				_ = v.sim.Mkdir(ctx, dir[:i], 0o700)
			}
		}
		for d := dir; d != "."; d = parent(d) {
			if err := v.sim.SyncDir(ctx, parent(d)); err != nil {
				return nil, err
			}
		}
		s, err := segment.OpenOriginSource(ctx, v.sim, v.stream, segment.Limits{})
		if err != nil {
			return nil, err
		}
		v.source = s
	}
	frame, err := record.EncodeNormal(record.NormalRecord{Stream: v.stream, Sequence: v.next, Operation: set, Creator: v.launch(), Payload: payload})
	if err != nil {
		return nil, err
	}
	if _, err := v.source.Append(ctx, frame); err != nil {
		return nil, err
	}
	v.next++
	return frame, nil
}

func parent(d string) string {
	for i := len(d) - 1; i >= 0; i-- {
		if d[i] == '/' {
			return d[:i]
		}
	}
	return "."
}

// link joins A to B in memory. fail decides what happens to an ask: lost
// before B (down) or answered with the answer lost.
type link struct {
	a, b *node
	down bool
	lose func(record.SnapshotAsk) bool
	// noPlace fails A's next writes, durable or not.
	noPlace, placed bool
}

func (l *link) Ask(ctx context.Context, ask record.SnapshotAsk) (record.SnapshotAnswer, error) {
	if l.down {
		return record.SnapshotAnswer{}, errLost
	}
	ask.Nonce = id(1)
	b, err := record.EncodeControl(record.NormalControl{Header: record.ControlHeader{Authority: record.Hash{1}, Closure: closure, Sender: l.a.launch(), Receiver: l.b.launch(), Session: id(2)}, Payload: ask})
	if err != nil {
		return record.SnapshotAnswer{}, err
	}
	if _, err := record.DecodeControl(b); err != nil {
		return record.SnapshotAnswer{}, err
	}
	answer, _ := l.b.book.Answer(ctx, ask, func(fn func() error) error {
		if l.b.closed != nil {
			return l.b.closed
		}
		return fn()
	})
	if l.lose != nil && l.lose(ask) {
		return record.SnapshotAnswer{}, errLost
	}
	return answer, nil
}

func (l *link) Place(ctx context.Context, set record.UUID, payload any) ([]byte, error) {
	if l.noPlace {
		if l.placed {
			_, _ = l.a.place(ctx, set, payload)
		}
		return nil, errors.New("uncertain sync")
	}
	return l.a.place(ctx, set, payload)
}

func join(t *testing.T, a, b *node) (*Records, *link) {
	t.Helper()
	l := &link{a: a, b: b}
	r, err := a.book.Join(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	return r, l
}

func requested() record.SnapshotBarrier {
	return record.SnapshotBarrier{Closure: closure, Set: set, Phase: record.SnapshotRequested, Request: record.Hash{1}, GateMS: 1, CutMS: 1, HoldMS: 1}
}

// write appends one record as the machine would.
func write(t *testing.T, r *Records, payload any) record.NormalRef {
	t.Helper()
	ref, err := try(t, r, payload)
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

func try(t *testing.T, r *Records, payload any) (record.NormalRef, error) {
	t.Helper()
	body, err := record.EncodeSnapshotPayload(payload)
	if err != nil {
		t.Fatal(err)
	}
	kind := record.NormalSnapshotBarrierKind
	switch payload.(type) {
	case record.SnapshotHoldAck:
		kind = record.NormalSnapshotHoldAckKind
	case record.BackupRelease:
		kind = record.NormalBackupReleaseKind
	}
	return r.Append(t.Context(), r.book.self, kind, body)
}

// held writes a set up to its last hold-ack and returns the RELEASED payload.
func held(t *testing.T, r *Records) []byte {
	t.Helper()
	first := write(t, r, requested())
	cut := requested()
	cert := record.NormalRef{Stream: first.Stream, Sequence: 900, Creator: first.Creator, Kind: record.NormalSelectionKind}
	cut.Phase, cut.Previous, cut.Checkpoint = record.SnapshotCutTaken, &first, &record.Hash{2}
	cut.Cuts = []record.NormalCut{{Volume: volume, Selected: record.SelectedRef{Slot: record.OrderedSlot{Sequencer: first.Creator, Serial: 1}, Certificate: cert}}}
	cut.Floors = []record.SnapshotFloor{{Stream: first.Stream, Floor: 1}}
	cutRef := write(t, r, cut)
	ack := write(t, r, record.SnapshotHoldAck{Closure: closure, Set: set, Node: id(3), Barrier: cutRef, Dataset: "d", Snapshot: "d@t", HoldTag: "t", Holder: "h"})
	released := requested()
	released.Phase, released.Previous, released.Acks = record.SnapshotReleased, &cutRef, []record.NormalRef{ack}
	body, err := record.EncodeSnapshotPayload(released)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func settle(t *testing.T, r *Records) {
	t.Helper()
	if err := r.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func wantEntries(t *testing.T, r *Records, want int) {
	t.Helper()
	if got := len(r.Entries()); got != want {
		t.Fatalf("%d records, want %d", got, want)
	}
}

// A closed authority at B gets no permit and leaves no trace; what B recorded
// before is confirmed again after it closed.
func TestPermitNeedsAnOpenAuthority(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	r, l := join(t, a, b)
	body := held(t, r)
	if err := r.Permit(t.Context(), body); err == nil {
		t.Fatal("B permitted a set it has no records of")
	}
	settle(t, r)
	b.closed = errClosed
	if err := r.Permit(t.Context(), body); err == nil || b.book.permits[set] != nil || r.Permitted(set) != nil {
		t.Fatalf("a closed authority: %v", err)
	}
	b.closed = nil
	l.lose = func(record.SnapshotAsk) bool { return true }
	if err := r.Permit(t.Context(), body); !errors.Is(err, errLost) || r.Permitted(set) != nil {
		t.Fatalf("lost answer: %v", err)
	}
	b.closed, l.lose = errClosed, nil
	if err := r.Permit(t.Context(), body); err != nil || r.Permitted(set) == nil {
		t.Fatalf("asked again after B closed: %v", err)
	}
	b.crash()
	if b.book.permits[set] == nil {
		t.Fatal("the permit was not durable")
	}
}

// B gives no permit for a set that ended, nor for one with an unknown ack.
func TestPermitChecksTheSet(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	r, _ := join(t, a, b)
	body := held(t, r)
	settle(t, r)
	v, _ := decodePermit(body)
	v.Acks = []record.NormalRef{v.Acks[0]}
	v.Acks[0].SHA256[0] ^= 1
	other, _ := record.EncodeSnapshotPayload(v)
	if err := r.Permit(t.Context(), other); err == nil {
		t.Fatal("permitted with an unknown hold-ack")
	}
	end := requested()
	end.Phase, end.Previous, end.Reason = record.SnapshotAborted, v.Previous, 4
	write(t, r, end)
	settle(t, r)
	if err := r.Permit(t.Context(), body); err == nil {
		t.Fatal("permitted an aborted set")
	}
}

// Whichever node of the pair survives and becomes A, with any partner, it
// knows every record and the permit.
func TestSuccessorsKnowEverything(t *testing.T) {
	for _, c := range []struct {
		name string
		join func(t *testing.T, a, b, c *node) *Records
	}{
		{"A restarts with B", func(t *testing.T, a, b, _ *node) *Records { a.crash(); r, _ := join(t, a, b); return r }},
		{"A restarts with C", func(t *testing.T, a, _, c *node) *Records { a.crash(); r, _ := join(t, a, c); return r }},
		{"B with C", func(t *testing.T, _, b, c *node) *Records { b.crash(); r, _ := join(t, b, c); return r }},
		{"C with B", func(t *testing.T, _, b, c *node) *Records { r, _ := join(t, c, b); return r }},
		{"C with A", func(t *testing.T, a, _, c *node) *Records { r, _ := join(t, c, a); return r }},
		{"C with B, then C with A", func(t *testing.T, a, b, c *node) *Records {
			join(t, c, b)
			c.crash()
			r, _ := join(t, c, a)
			return r
		}},
		{"B with C, then C alone knows", func(t *testing.T, _, b, c *node) *Records {
			join(t, b, c)
			c.crash()
			r, _ := join(t, c, newNode(t, 4))
			return r
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, b, other := newNode(t, 1), newNode(t, 2), newNode(t, 3)
			r, _ := join(t, a, b)
			body := held(t, r)
			settle(t, r)
			if err := r.Permit(t.Context(), body); err != nil {
				t.Fatal(err)
			}
			next := c.join(t, a, b, other)
			wantEntries(t, next, 3)
			if next.Permitted(set) == nil {
				t.Fatal("the permit is lost")
			}
		})
	}
}

// A record that reached only A's stream, because A died or its book failed
// before the copy, is found by the scan and by a successor that asks A.
func TestRecordInTheStreamOnly(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	join(t, a, b)
	body, _ := record.EncodeSnapshotPayload(requested())
	if _, err := a.place(t.Context(), set, requested()); err != nil { // the book never hears of it
		t.Fatal(err)
	}
	a.crash()
	r, _ := join(t, a, b)
	wantEntries(t, r, 1)
	if string(r.Entries()[0].Body) != string(body) {
		t.Fatal("another record")
	}
	if e, err := b.book.Entries(t.Context()); err != nil || len(e) != 1 {
		t.Fatalf("B: %d records %v", len(e), err)
	}

	// The book's file fails under a live A that becomes C's partner.
	c := newNode(t, 3)
	log := a.book.log
	broken, err := barrier.OpenLog(t.Context(), a.sim, "elsewhere.log", record.OriginStream{Origin: id(9)}) // refuses A as creator
	if err != nil {
		t.Fatal(err)
	}
	a.book.log = broken
	end := requested()
	first := r.Entries()[0].Ref
	end.Phase, end.Previous, end.Reason = record.SnapshotAborted, &first, 4
	write(t, r, end)
	if _, err := c.book.Join(t.Context(), &link{a: c, b: a}); err == nil {
		t.Fatal("A answered without a record it wrote")
	}
	if err := r.Settle(t.Context()); err == nil {
		t.Fatal("settled without the book")
	}
	a.book.log = log
	next, _ := join(t, c, a)
	wantEntries(t, next, 2)
}

// After a write that may or may not be durable A appends nothing and asks for
// no permit, which could contradict that record.
func TestUncertainWriteEndsTheRecords(t *testing.T) {
	for _, placed := range []bool{false, true} {
		a, b := newNode(t, 1), newNode(t, 2)
		r, l := join(t, a, b)
		body := held(t, r)
		settle(t, r)
		v, _ := decodePermit(body)
		end := requested()
		end.Phase, end.Previous, end.Reason = record.SnapshotAborted, v.Previous, 4
		l.noPlace, l.placed = true, placed
		if _, err := try(t, r, end); err == nil {
			t.Fatal("an uncertain write succeeded")
		}
		l.noPlace = false
		if _, err := try(t, r, end); err == nil {
			t.Fatal("appended after an uncertain write")
		}
		if err := r.Permit(t.Context(), body); err == nil || b.book.permits[set] != nil {
			t.Fatalf("permit after an uncertain write: %v", err)
		}
		a.crash()
		next, _ := join(t, a, b)
		want := 3
		if placed {
			want++
		}
		wantEntries(t, next, want)
	}
}

// B down: no records at the start, nothing settles later, and A goes on once
// B is back. A repeat of a stored record changes nothing.
func TestJoinAndSettleNeedB(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	l := &link{a: a, b: b, down: true}
	if _, err := a.book.Join(t.Context(), l); !errors.Is(err, errLost) {
		t.Fatalf("join without B: %v", err)
	}
	l.down = false
	r, err := a.book.Join(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	write(t, r, requested())
	l.lose = func(record.SnapshotAsk) bool { return true }
	if err := r.Settle(t.Context()); !errors.Is(err, errLost) {
		t.Fatalf("settled without an answer: %v", err)
	}
	l.lose = nil
	settle(t, r)
	b.crash()
	if e, err := b.book.Entries(t.Context()); err != nil || len(e) != 1 {
		t.Fatalf("B after a crash: %d records %v", len(e), err)
	}
}

// A partner that was told of more records than it got refuses to be A alone,
// and opens once the other one has them.
func TestPartialCopyFailsClosed(t *testing.T) {
	a, b, c := newNode(t, 1), newNode(t, 2), newNode(t, 3)
	r, _ := join(t, a, b)
	held(t, r)
	settle(t, r)
	stored := 0
	l := &link{a: b, b: c}
	l.lose = func(ask record.SnapshotAsk) bool { // B dies after the first copy to C
		if ask.Op == record.SnapshotStore {
			stored++
			l.down = true
		}
		return l.down
	}
	if _, err := b.book.Join(t.Context(), l); !errors.Is(err, errLost) || stored != 1 {
		t.Fatalf("interrupted exchange: %v after %d", err, stored)
	}
	c.crash()
	if _, err := c.book.Entries(t.Context()); !errors.Is(err, ErrMissing) {
		t.Fatalf("C lists a part: %v", err)
	}
	for _, pair := range [][2]*node{{c, newNode(t, 4)}, {newNode(t, 5), c}} {
		if _, err := pair[0].book.Join(t.Context(), &link{a: pair[0], b: pair[1]}); !errors.Is(err, ErrMissing) {
			t.Fatalf("a pair with a part of the records: %v", err)
		}
	}
	next, _ := join(t, c, a)
	wantEntries(t, next, 3)
}

// A dies for good in the middle of sending a batch. What B did not get had no
// effect yet, so B goes on with C.
func TestBGoesOnAfterAPartialBatch(t *testing.T) {
	a, b, c := newNode(t, 1), newNode(t, 2), newNode(t, 3)
	r, l := join(t, a, b)
	held(t, r)
	l.lose = func(record.SnapshotAsk) bool { l.down = true; return true }
	if err := r.Settle(t.Context()); !errors.Is(err, errLost) {
		t.Fatalf("interrupted batch: %v", err)
	}
	b.crash()
	next, _ := join(t, b, c)
	wantEntries(t, next, 1)
}

// The book refuses other volumes' records, other kinds and a second record at
// a known position.
func TestBookRefusesForeignItems(t *testing.T) {
	a := newNode(t, 1)
	frame, err := a.place(t.Context(), set, requested())
	if err != nil {
		t.Fatal(err)
	}
	put := func(b []byte) error { return a.book.put(t.Context(), item{record.SnapshotItemRecord, b}, 0) }
	if err := errors.Join(put(frame), put(frame)); err != nil || len(a.book.items) != 1 {
		t.Fatalf("a repeat: %v, %d items", err, len(a.book.items))
	}
	for name, change := range map[string]func(*record.NormalRecord){
		"position": func(r *record.NormalRecord) { r.Creator.Incarnation = id(0x77) },
		"volume":   func(r *record.NormalRecord) { r.Stream.Volume = id(9) },
		"cluster":  func(r *record.NormalRecord) { r.Stream.Cluster = id(9) },
		"kind": func(r *record.NormalRecord) {
			r.Sequence, r.Payload = 1, record.OriginOpen{Segment: id(1), MaximumBytes: 1024}
		},
	} {
		r, err := record.DecodeNormal(frame)
		if err != nil {
			t.Fatal(err)
		}
		change(&r)
		b, err := record.EncodeNormal(r)
		if err != nil {
			t.Fatal(err)
		}
		if err := put(b); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := put([]byte("x")); err == nil {
		t.Error("garbage accepted")
	}
}

// A damaged stream of an earlier lifetime fails the start; its torn last
// frame does not.
func TestScanFailsClosed(t *testing.T) {
	a := newNode(t, 1)
	for range 3 {
		if _, err := a.place(t.Context(), set, requested()); err != nil {
			t.Fatal(err)
		}
	}
	damage := func(name string, size int64) {
		f, err := a.sim.Open(t.Context(), segment.OriginDirectory(a.stream)+"/"+name, 2, 0)
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(f.Truncate(t.Context(), size), f.Sync(t.Context()), f.Close()); err != nil {
			t.Fatal(err)
		}
	}
	dir := a.stream
	damage("s00000000000000000003.hfsn", 100)
	a.crash()
	if e, err := a.book.Entries(t.Context()); err != nil || len(e) != 2 {
		t.Fatalf("over a torn tail: %d records %v", len(e), err)
	}
	a.stream = dir
	damage("s00000000000000000001.hfsn", 100)
	if err := a.start(); err == nil {
		t.Fatal("started over a damaged stream")
	}
}
