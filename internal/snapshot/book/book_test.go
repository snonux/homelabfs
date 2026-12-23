package book

import (
	"bytes"
	"context"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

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
	// epoch is of the last authority that names this node.
	epoch uint64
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
	frame, err := v.frame(set, payload)
	if err != nil {
		return nil, err
	}
	if _, err := v.source.Append(ctx, frame); err != nil {
		return nil, err
	}
	v.next++
	return frame, nil
}

// frame encodes payload for the next position.
func (v *node) frame(set record.UUID, payload any) ([]byte, error) {
	return record.EncodeNormal(record.NormalRecord{Stream: v.stream, Sequence: v.next, Operation: set, Creator: v.launch(), Payload: payload})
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
	auth            record.NormalAuthority
}

// authorityOf names a and b as the pair of the next epoch.
func authorityOf(a, b *node) record.NormalAuthority {
	a.epoch = max(a.epoch, b.epoch) + 1
	b.epoch = a.epoch
	all := []record.UUID{a.launch().Node, b.launch().Node, id(0x3f)}
	slices.SortFunc(all, func(x, y record.UUID) int { return bytes.Compare(x[:], y[:]) })
	return record.NormalAuthority{Cluster: cluster, Registry: id(0xc3), RegistryRevision: 1, RecoveryGeneration: id(0xc4), Closure: closure, ManifestVersion: 1, Admitted: all,
		Volumes:   []record.NormalVolume{{Volume: volume, Generation: id(0x22), Configuration: id(0x33), Epoch: a.epoch, Replicas: all}},
		Sequencer: a.launch(), OwnerPartner: b.launch(), FenceLineage: []record.Hash{{0xfe}}}
}

// join is Join under a new authority for the pair.
func (l *link) join(ctx context.Context) (*Records, error) {
	l.auth = authorityOf(l.a, l.b)
	return l.a.book.Join(ctx, l, l.auth)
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
	answer, _ := l.b.book.Answer(ctx, ask, func() (record.NormalAuthority, error) { return l.auth, l.b.closed })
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
	r, err := l.join(t.Context())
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

func decodeEnd(t *testing.T, body []byte) record.SnapshotBarrier {
	t.Helper()
	v, err := record.DecodeSnapshotPayload(record.NormalSnapshotBarrierKind, body)
	if err != nil {
		t.Fatal(err)
	}
	return v.(record.SnapshotBarrier)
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

// A closed authority at B gets no decision and leaves no trace; what B recorded
// before is confirmed again after it closed.
func TestDecisionNeedsAnOpenAuthority(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	r, l := join(t, a, b)
	body := held(t, r)
	if err := r.Decide(t.Context(), body); err == nil {
		t.Fatal("B decided a set it has no records of")
	}
	settle(t, r)
	b.closed = errClosed
	if err := r.Decide(t.Context(), body); err == nil || decided(b, placeEnd) || r.Decided(set) != nil {
		t.Fatalf("a closed authority: %v", err)
	}
	b.closed = nil
	l.lose = func(record.SnapshotAsk) bool { return true }
	if err := r.Decide(t.Context(), body); !errors.Is(err, errLost) || r.Decided(set) != nil {
		t.Fatalf("lost answer: %v", err)
	}
	b.closed, l.lose = errClosed, nil
	if err := r.Decide(t.Context(), body); err != nil || r.Decided(set) == nil {
		t.Fatalf("asked again after B closed: %v", err)
	}
	b.crash()
	if !decided(b, placeEnd) {
		t.Fatal("the decision was not durable")
	}
}

// B decides no set that ended, nor one with an unknown ack.
func TestDecisionChecksTheSet(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	r, _ := join(t, a, b)
	body := held(t, r)
	settle(t, r)
	v := decodeEnd(t, body)
	v.Acks = []record.NormalRef{v.Acks[0]}
	v.Acks[0].SHA256[0] ^= 1
	other, _ := record.EncodeSnapshotPayload(v)
	if err := r.Decide(t.Context(), other); err == nil {
		t.Fatal("decided with an unknown hold-ack")
	}
	end := requested()
	end.Phase, end.Previous, end.Reason = record.SnapshotAborted, v.Previous, 4
	write(t, r, end)
	settle(t, r)
	if err := r.Decide(t.Context(), body); err == nil {
		t.Fatal("decided an aborted set")
	}
}

// Whichever node of the pair survives and becomes A, with any partner, it
// knows every record and the decision.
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
			if err := r.Decide(t.Context(), body); err != nil {
				t.Fatal(err)
			}
			next := c.join(t, a, b, other)
			wantEntries(t, next, 3)
			if next.Decided(set) == nil {
				t.Fatal("the decision is lost")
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
	if _, err := (&link{a: c, b: a}).join(t.Context()); err == nil {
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
// no decision, which could contradict that record.
func TestUncertainWriteEndsTheRecords(t *testing.T) {
	for _, placed := range []bool{false, true} {
		a, b := newNode(t, 1), newNode(t, 2)
		r, l := join(t, a, b)
		body := held(t, r)
		settle(t, r)
		v := decodeEnd(t, body)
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
		if err := r.Settle(t.Context()); !errors.Is(err, barrier.ErrUncertain) {
			t.Fatalf("settled after an uncertain write: %v", err)
		}
		if err := r.Decide(t.Context(), body); !errors.Is(err, barrier.ErrUncertain) || decided(b, placeEnd) {
			t.Fatalf("decision after an uncertain write: %v", err)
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
	if _, err := l.join(t.Context()); !errors.Is(err, errLost) {
		t.Fatalf("join without B: %v", err)
	}
	l.down = false
	r, err := l.join(t.Context())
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
	if _, err := l.join(t.Context()); !errors.Is(err, errLost) || stored != 1 {
		t.Fatalf("interrupted exchange: %v after %d", err, stored)
	}
	c.crash()
	if _, err := c.book.Entries(t.Context()); !errors.Is(err, ErrMissing) {
		t.Fatalf("C lists a part: %v", err)
	}
	for _, pair := range [][2]*node{{c, newNode(t, 4)}, {newNode(t, 5), c}} {
		if _, err := (&link{a: pair[0], b: pair[1]}).join(t.Context()); !errors.Is(err, ErrMissing) {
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

// Nothing is settled that B did not store: B's answer counts, not that it
// came. Every effect of a barrier relies on it.
func TestSettleNeedsBsConfirmation(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	r, _ := join(t, a, b)
	write(t, r, requested())
	log := b.book.log
	broken, err := barrier.OpenLog(t.Context(), b.sim, "elsewhere.log", record.OriginStream{Origin: id(9)}) // refuses B as creator
	if err != nil {
		t.Fatal(err)
	}
	b.book.log = broken
	for range 2 {
		if err := r.Settle(t.Context()); err == nil {
			t.Fatal("settled although B stored nothing")
		}
	}
	b.book.log = log
	settle(t, r)
	b.crash()
	if e, err := b.book.Entries(t.Context()); err != nil || len(e) != 1 {
		t.Fatalf("B holds %d records %v", len(e), err)
	}
}

// aborted is the ABORTED payload of the set whose RELEASED payload is body.
func aborted(t *testing.T, body []byte) []byte {
	t.Helper()
	v := decodeEnd(t, body)
	v.Phase, v.Acks, v.Reason = record.SnapshotAborted, nil, 4
	b, err := record.EncodeSnapshotPayload(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// decided reports whether n's book holds a decision for one place of the set.
func decided(n *node, what uint8) bool { return n.book.last[place{set, what}].payload != nil }

func endDecision(t *testing.T, epoch uint64, end []byte) item {
	t.Helper()
	b, err := record.EncodeSnapshotDecision(record.SnapshotDecision{Epoch: epoch, End: decodeEnd(t, end)})
	if err != nil {
		t.Fatal(err)
	}
	return item{record.SnapshotItemDecision, b}
}

// ofRecords is the decision that r asks B to record for end.
func ofRecords(t *testing.T, r *Records, end []byte) []byte {
	t.Helper()
	body, err := record.EncodeSnapshotDecision(record.SnapshotDecision{Epoch: r.epoch, Authority: r.hash, End: decodeEnd(t, end)})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// The decision of the highest epoch counts, in whatever order the book learns
// of them and after a restart. One epoch has one decision.
func TestLaterDecisionCounts(t *testing.T) {
	for _, order := range [][]uint64{{1, 2, 3}, {3, 2, 1}, {2, 3, 1}} {
		a, b := newNode(t, 1), newNode(t, 2)
		r, _ := join(t, a, b)
		body := held(t, r)
		ends := map[uint64][]byte{1: body, 2: aborted(t, body), 3: body}
		for _, epoch := range order {
			for range 2 {
				if err := a.book.put(t.Context(), endDecision(t, epoch, ends[epoch]), 0); err != nil {
					t.Fatal(err)
				}
			}
		}
		for range 2 {
			if l := a.book.last[place{set, placeEnd}]; l.epoch != 3 || !bytes.Equal(l.payload, body) || len(a.book.items) != 6 {
				t.Fatalf("order %v: epoch %d counts, %d items", order, l.epoch, len(a.book.items))
			}
			if err := a.book.put(t.Context(), endDecision(t, 2, body), 0); err == nil {
				t.Fatal("two decisions in one epoch")
			}
			a.crash()
		}
	}
	a := newNode(t, 1)
	b, _ := join(t, a, newNode(t, 2))
	other := decodeEnd(t, held(t, b))
	other.Previous.Stream.Volume = id(9)
	other.Acks[0].Stream.Volume = id(9)
	raw, err := record.EncodeSnapshotPayload(other)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.book.put(t.Context(), endDecision(t, 1, raw), 0); err == nil {
		t.Fatal("a decision of another volume")
	}
}

// B records what the installed sequencer decides and nothing else: no other
// authority or epoch, no second end, and nothing after a later sequencer read
// the book.
func TestDecideRefusals(t *testing.T) {
	a, b, c := newNode(t, 1), newNode(t, 2), newNode(t, 3)
	r, l := join(t, a, b)
	body := held(t, r)
	settle(t, r)
	hash, epoch := r.hash, r.epoch
	r.hash = record.Hash{9}
	if err := r.Decide(t.Context(), body); err == nil {
		t.Fatal("decided for another authority")
	}
	r.hash, r.epoch = hash, epoch+1
	if err := r.Decide(t.Context(), body); err == nil {
		t.Fatal("decided for another epoch")
	}
	r.epoch = epoch
	l.lose = func(record.SnapshotAsk) bool { return true }
	if err := r.Decide(t.Context(), body); !errors.Is(err, errLost) || decided(a, placeEnd) {
		t.Fatalf("A decided before it heard B: %v", err)
	}
	l.lose = nil
	if err := r.Decide(t.Context(), aborted(t, body)); err == nil || decided(a, placeEnd) {
		t.Fatalf("a second end: %v", err)
	}
	if err := r.Decide(t.Context(), body); err != nil {
		t.Fatal(err)
	}

	// A of a later epoch read B's decision and has to keep it.
	r, _ = join(t, a, b)
	if err := r.Decide(t.Context(), aborted(t, body)); err == nil {
		t.Fatal("a later sequencer changed the end it had read")
	}
	if answer, err := b.book.Answer(t.Context(), record.SnapshotAsk{Op: record.SnapshotDecide, Body: ofRecords(t, r, aborted(t, body))}, func() (record.NormalAuthority, error) { return r.auth, nil }); err == nil || answer.State != record.SnapshotBusy {
		t.Fatalf("B took a second end: %d %v", answer.State, err)
	}
	if err := r.Decide(t.Context(), body); err != nil {
		t.Fatal(err)
	}

	// C takes over with A while B's answer to A is on its way: A read its
	// own book for C before, so it does not record the decision any more.
	a, b = newNode(t, 1), newNode(t, 2)
	r, l = join(t, a, b)
	body = held(t, r)
	settle(t, r)
	l.lose = func(ask record.SnapshotAsk) bool {
		join(t, c, a)
		return false
	}
	if err := r.Decide(t.Context(), body); err == nil || decided(a, placeEnd) {
		t.Fatalf("decided behind the back of a later sequencer: %v", err)
	}
	if _, err := a.book.Join(t.Context(), l, l.auth); err == nil {
		t.Fatal("an earlier sequencer joined again")
	}
}

// slowFS holds up the next write of a file after it was entered.
type slowFS struct {
	vfs.FS
	entered, leave chan struct{}
}

type slowFile struct {
	vfs.File
	fs *slowFS
}

func (s *slowFS) Open(ctx context.Context, name string, flags int, mode os.FileMode) (vfs.File, error) {
	f, err := s.FS.Open(ctx, name, flags, mode)
	return slowFile{f, s}, err
}

func (f slowFile) WriteAt(ctx context.Context, b []byte, off int64) (int, error) {
	if f.fs.entered != nil {
		close(f.fs.entered)
		f.fs.entered = nil
		<-f.fs.leave
	}
	return f.File.WriteAt(ctx, b, off)
}

// The race that the promise store's lock used to close: B checked the
// authority and writes the decision slowly, and meanwhile B promises, a later
// authority is installed and its sequencer reads B's book. That read waits for
// the write and finds the decision.
func TestLaterSequencerWaitsForASlowDecision(t *testing.T) {
	a, b, c := newNode(t, 1), newNode(t, 2), newNode(t, 3)
	r, _ := join(t, a, b)
	body := held(t, r)
	settle(t, r)
	slow := &slowFS{FS: b.sim}
	slowBook, err := Open(t.Context(), slow, "records.log", b.launch(), cluster, volume)
	if err != nil {
		t.Fatal(err)
	}
	b.book = slowBook
	entered := make(chan struct{})
	slow.entered, slow.leave = entered, make(chan struct{})
	decided := make(chan error, 1)
	go func() { decided <- r.Decide(t.Context(), body) }()
	<-entered
	b.closed = errClosed // the promise, which did not wait
	next := &link{a: b, b: c, auth: authorityOf(b, c)}
	joined := make(chan *Records, 1)
	go func() {
		n, err := b.book.Join(t.Context(), next, next.auth)
		if err != nil {
			t.Error(err)
		}
		joined <- n
	}()
	select {
	case <-joined:
		t.Fatal("the later sequencer did not wait for the write")
	case <-time.After(20 * time.Millisecond):
	}
	close(slow.leave)
	if n := <-joined; n == nil || !bytes.Equal(n.Decided(set), body) {
		t.Fatal("the later sequencer missed the decision")
	}
	if err := <-decided; err != nil { // both hold it: A may end the set that way
		t.Fatal(err)
	}
}

// The same race before the write: a later sequencer reads B's book just after
// B checked the authority. Check and write are one step for it.
func TestCheckAndWriteAreOneStep(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	r, _ := join(t, a, b)
	body := held(t, r)
	settle(t, r)
	read := make(chan []byte, 1)
	answer, err := b.book.Answer(t.Context(), record.SnapshotAsk{Op: record.SnapshotDecide, Body: ofRecords(t, r, body)}, func() (record.NormalAuthority, error) {
		go func() { read <- (&Records{book: b.book}).Decided(set) }()
		time.Sleep(20 * time.Millisecond) // it waits for the lock now
		return r.auth, nil
	})
	if got := <-read; err != nil || answer.State != record.SnapshotOK || !bytes.Equal(got, body) {
		t.Fatalf("answer %d %v, and a read after the check found %d bytes of the decision", answer.State, err, len(got))
	}
}

// The scan leaves the journal of this lifetime alone, whose records reach the
// book when they are placed.
func TestScanSkipsTheCurrentJournal(t *testing.T) {
	a := newNode(t, 1)
	if _, err := a.place(t.Context(), set, requested()); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		skip record.UUID
		want int
	}{{a.stream.Journal, 0}, {id(0x7e), 1}} {
		if err := a.book.Scan(t.Context(), a.sim, c.skip); err != nil || len(a.book.items) != c.want {
			t.Fatalf("skipping %s: %d items %v, want %d", c.skip, len(a.book.items), err, c.want)
		}
	}
}
