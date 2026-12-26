package normalnode

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/transport"
)

// In a mesh each pair has exactly one dialler, and each node pins the first
// incarnation it sees of a node that the authority does not bind.
func TestMeshDialsEachPairOnceAndPins(t *testing.T) {
	w := newSimWorld(t, 43)
	w.installBare()
	for _, n := range w.nodes {
		n.r.joinMesh()
	}
	pairs := map[[2]int]int{}
	for x, n := range w.nodes {
		for _, l := range n.r.DialPeers() {
			y := slices.IndexFunc(w.nodes[:], func(o *simNode) bool { return o.launch.Node == l.Node })
			pairs[[2]int{min(x, y), max(x, y)}]++
		}
	}
	if len(pairs) != 3 || pairs[[2]int{roleA, roleB}] != 1 || pairs[[2]int{roleA, roleC}] != 1 || pairs[[2]int{roleB, roleC}] != 1 {
		t.Fatalf("diallers per pair: %v", pairs)
	}
	c := w.nodes[roleC].identity()
	if err := w.negotiate(roleB, c, "b1"); err != nil {
		t.Fatalf("B refused C's first incarnation: %v", err)
	}
	later := c
	later.Incarnation = sim.UUID(43, "later")
	if err := w.negotiate(roleB, later, "b2"); err == nil {
		t.Fatal("B replaced C's incarnation")
	}
}

// catchUpNet is the socket world with a catch-up transport on every node.
type catchUpNet struct {
	*socketNet
	tr [roles]*catchUpTransport

	mu      sync.Mutex
	got     []record.NormalRef // ingested at B
	through map[record.OriginStream]uint64
	action  func(ref record.NormalRef) (receiver.Action, error) // overrides B's verdict
	reports []string
}

func newCatchUpNet(t *testing.T, seed uint64) *catchUpNet {
	t.Helper()
	return catchUpOver(t, newSocketNet(t, seed, true))
}

func catchUpOver(t *testing.T, s *socketNet) *catchUpNet {
	t.Helper()
	n := &catchUpNet{socketNet: s, through: map[record.OriginStream]uint64{}}
	for m := range n.tr {
		n.tr[m] = newCatchUpTransport(n.carriers[m], func(ctx context.Context, peer fsapi.UUID) (*transport.Conn, error) {
			return n.bulk(ctx, m, peer)
		}, n.ingest, func(op string, _ record.UUID, err error) {
			if err == nil {
				return
			}
			n.mu.Lock()
			defer n.mu.Unlock()
			n.reports = append(n.reports, op+": "+err.Error())
		})
		t.Cleanup(n.tr[m].close)
	}
	return n
}

// bulk dials a bulk connection from m to peer and serves it there.
func (n *catchUpNet) bulk(ctx context.Context, m int, peer fsapi.UUID) (*transport.Conn, error) {
	y := slices.IndexFunc(n.w.nodes[:], func(o *simNode) bool { return o.launch.Node == peer })
	addr, err := n.endpoints[y].Address()
	if err != nil {
		return nil, err
	}
	conn, err := n.endpoints[m].Dial(ctx, peer, addr, transport.Bulk)
	if err != nil {
		return nil, err
	}
	accepted, err := n.endpoints[y].Accept(ctx)
	if err != nil {
		return nil, errors.Join(err, conn.Close())
	}
	n.tr[y].serve(accepted)
	return conn, nil
}

func (n *catchUpNet) ingest(_ context.Context, _ record.UUID, frame []byte) (receiver.Reply, error) {
	ref, err := record.NormalReference(frame)
	if err != nil {
		return receiver.Reply{}, err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.action != nil {
		if a, err := n.action(ref); a != 0 || err != nil {
			return receiver.Reply{Action: a}, err
		}
	}
	through := n.through[ref.Stream]
	switch {
	case ref.Sequence > through+1:
		return receiver.Reply{Action: receiver.Hole, Through: through}, nil
	case ref.Sequence <= through:
		return receiver.Reply{Action: receiver.Duplicate, Through: through}, nil
	}
	n.through[ref.Stream] = ref.Sequence
	n.got = append(n.got, ref)
	return receiver.Reply{Action: receiver.Appended, Through: ref.Sequence}, nil
}

func (n *catchUpNet) ingested() int { n.mu.Lock(); defer n.mu.Unlock(); return len(n.got) }

func (n *catchUpNet) reported(part string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.ContainsFunc(n.reports, func(r string) bool { return strings.Contains(r, part) })
}

// stream is a journal of role m in the world's authority.
func (n *catchUpNet) stream(m int, journal string) record.OriginStream {
	return originStream(n.w.authority, n.w.nodes[m].launch.Node, sim.UUID(n.w.seed, journal))
}

func (n *catchUpNet) frame(s record.OriginStream, m int, seq uint64) []byte {
	n.w.t.Helper()
	r := record.NormalRecord{Stream: s, Sequence: seq, Operation: sim.UUID(seq, "op"), Creator: n.w.nodes[m].launch,
		Payload: record.OriginOpen{Segment: s.Journal, MaximumBytes: 1024}}
	if seq > 1 {
		r.Payload = record.OriginSeal{Segment: s.Journal, First: seq - 1, Last: seq - 1, Bytes: 1, SHA256: record.Hash{1}}
	}
	return n.encode(r)
}

func (n *catchUpNet) encode(r record.NormalRecord) []byte {
	n.w.t.Helper()
	raw, err := record.EncodeNormal(r)
	if err != nil {
		n.w.t.Fatal(err)
	}
	return raw
}

// checkpointOf is the receiver checkpoint of role m, frame seq of its own
// stream, that covers s through the given frame.
func (n *catchUpNet) checkpointOf(m int, seq uint64, s record.OriginStream, last record.NormalRef) receiver.Checkpoint {
	n.w.t.Helper()
	self := n.w.nodes[m].launch
	raw := n.encode(record.NormalRecord{Stream: n.stream(m, "own"), Sequence: seq, Operation: sim.UUID(seq, "ck"), Creator: self,
		Payload: record.NormalFrontier{Stream: s, Received: last.Sequence, Durable: last.Sequence,
			Sources: []record.SourceCoverage{{Stream: s, Holder: self, Through: last.Sequence, Last: last}}}})
	ref, err := record.NormalReference(raw)
	if err != nil {
		n.w.t.Fatal(err)
	}
	return receiver.Checkpoint{Stream: s, Last: last, Ref: ref, Frame: raw}
}

func (n *catchUpNet) dialB(m int) delivery.Peer {
	n.w.t.Helper()
	ctx, cancel := context.WithTimeout(n.w.t.Context(), 10*time.Second)
	defer cancel()
	p, err := n.tr[m].dial(ctx, n.w.nodes[roleB].launch)
	if err != nil {
		n.w.t.Fatal(err)
	}
	n.w.t.Cleanup(func() { _ = p.Close() })
	return p
}

func (n *catchUpNet) deliver(p delivery.Peer, frame []byte) {
	n.w.t.Helper()
	if _, err := p.Deliver(n.w.t.Context(), frame); err != nil {
		n.w.t.Fatal(err)
	}
}

// ended waits until the replica closed p's connection.
func (n *catchUpNet) ended(p delivery.Peer, s record.OriginStream) {
	n.w.t.Helper()
	n.await("the end of the bulk connection", func() bool { _, err := p.Need(n.w.t.Context(), s); return err != nil })
}

// Frames go from C to B, which depend on each other for nothing, and B's
// checkpoint comes back exactly; a new session starts without it.
func TestCatchUpFramesAndProgress(t *testing.T) {
	n := newCatchUpNet(t, 51)
	if _, err := n.tr[roleC].dial(t.Context(), n.w.nodes[roleB].launch); !errors.Is(err, ErrNotReady) {
		t.Fatalf("dialled without a session: %v", err)
	}
	id, link := n.open(roleC, roleB)
	p, s := n.dialB(roleC), n.stream(roleC, "c")
	for seq := uint64(1); seq <= 3; seq++ {
		n.deliver(p, n.frame(s, roleC, seq))
	}
	n.await("three frames at B", func() bool { return n.ingested() == 3 })
	ck := n.checkpointOf(roleB, 2, s, n.got[2])
	for range progressSteady - 1 {
		n.tr[roleB].push(t.Context(), []receiver.Checkpoint{ck})
	}
	time.Sleep(10 * time.Millisecond)
	if n.tr[roleC].table.checkpoint(n.w.nodes[roleB].launch, s) != nil {
		t.Fatal("PROGRESS before the session was steady")
	}
	n.tr[roleB].push(t.Context(), []receiver.Checkpoint{ck})
	n.await("B's checkpoint at C", func() bool {
		got, err := p.Need(t.Context(), s)
		if err != nil {
			t.Fatal(err)
		}
		return slices.Equal(got.Checkpoint, ck.Frame) && got.Received == 3
	})
	_ = link.Close()
	n.await("the session's end", func() bool { return !n.w.nodes[roleB].r.SessionReady(id) && !n.w.nodes[roleC].r.SessionReady(id) })
	n.ended(p, s)
	n.open(roleC, roleB)
	p = n.dialB(roleC)
	if got, err := p.Need(t.Context(), s); err != nil || got.Checkpoint != nil || got.Received != 0 {
		t.Fatalf("a new session has PROGRESS of the old one: %+v %v", got, err)
	}
	n.await("B's checkpoint on the new session", func() bool {
		n.tr[roleB].push(t.Context(), []receiver.Checkpoint{ck}) // B may not have accepted the connection yet
		got, _ := p.Need(t.Context(), s)
		return got.Received == 3
	})
}

// A gap ends the connection; the next one goes on. A foreign creator's frame
// ends it too. A stream that takes nothing more is dropped alone.
func TestCatchUpRefusesFrames(t *testing.T) {
	n := newCatchUpNet(t, 52)
	id, _ := n.open(roleC, roleB)
	s, other := n.stream(roleC, "c"), n.stream(roleC, "c2")
	p := n.dialB(roleC)
	n.deliver(p, n.frame(s, roleC, 1))
	n.deliver(p, n.frame(s, roleC, 3))
	n.ended(p, s)
	n.await("the gap report", func() bool { return n.reported("gap in journal") })
	p = n.dialB(roleC)
	n.deliver(p, n.frame(s, roleC, 2))
	n.await("the frame after the gap", func() bool { return n.ingested() == 2 })
	n.deliver(p, n.frame(n.stream(roleA, "a"), roleA, 1)) // C holds a copy of A's stream
	n.ended(p, s)
	n.await("the report", func() bool { return n.reported("only the creator's own") })

	n.mu.Lock()
	n.action = func(ref record.NormalRef) (receiver.Action, error) {
		if ref.Stream == s {
			return 0, errInjected
		}
		return 0, nil
	}
	n.mu.Unlock()
	p = n.dialB(roleC)
	n.deliver(p, n.frame(s, roleC, 3))
	n.deliver(p, n.frame(s, roleC, 4))
	n.deliver(p, n.frame(other, roleC, 1))
	n.await("the other stream", func() bool { return n.ingested() == 3 })
	if _, err := p.Need(t.Context(), s); err != nil {
		t.Fatalf("a failed copy ended the connection: %v", err)
	}
	if !n.w.nodes[roleB].r.SessionReady(id) || !n.w.nodes[roleC].r.SessionReady(id) {
		t.Fatal("a refused frame ended the session")
	}
}

// A creator that owes nothing opens no new bulk connection when its session is
// replaced. It still gets the checkpoints there: the trim of a copy waits for
// them.
func TestProgressOnNextSessionWithoutBulk(t *testing.T) {
	n := newCatchUpNet(t, 58)
	id, link := n.open(roleC, roleB)
	p, s := n.dialB(roleC), n.stream(roleC, "c")
	n.deliver(p, n.frame(s, roleC, 1))
	n.await("the frame", func() bool { return n.ingested() == 1 })
	_ = link.Close()
	n.await("the session's end", func() bool { return !n.w.nodes[roleB].r.SessionReady(id) && !n.w.nodes[roleC].r.SessionReady(id) })
	n.open(roleC, roleB)
	ck := n.checkpointOf(roleB, 2, s, n.got[0])
	n.await("B's checkpoint at C", func() bool {
		n.tr[roleB].push(t.Context(), []receiver.Checkpoint{ck})
		return n.tr[roleC].table.checkpoint(n.w.nodes[roleB].launch, s) != nil
	})
}

// A full copy that has room again asks its creator, by a repeated PROGRESS, to
// start again behind the checkpoint. Frames sent before that are skipped, the
// creator starts again exactly once, and the connection stays.
func TestCatchUpFullCopyStartsAgain(t *testing.T) {
	n := newCatchUpNet(t, 56)
	n.open(roleC, roleB)
	p, s := n.dialB(roleC), n.stream(roleC, "c")
	n.deliver(p, n.frame(s, roleC, 1))
	n.await("the first frame", func() bool { return n.ingested() == 1 })
	block := func(ref record.NormalRef) (receiver.Action, error) { return receiver.Blocked, nil }
	n.mu.Lock()
	n.action = block
	n.mu.Unlock()
	n.deliver(p, n.frame(s, roleC, 2))
	n.await("the full copy", func() bool { return n.reported("frame 2 not taken") })
	n.mu.Lock()
	n.action = nil
	n.mu.Unlock()
	n.tr[roleB].roomAgain(func(record.OriginStream) bool { return true })
	n.deliver(p, n.frame(s, roleC, 3)) // a hole at B
	n.deliver(p, n.frame(s, roleC, 4))

	ck := n.checkpointOf(roleB, 2, s, n.got[0])
	for range progressSteady {
		n.tr[roleB].push(t.Context(), []receiver.Checkpoint{ck})
	}
	n.await("the checkpoint", func() bool { got, _ := p.Need(t.Context(), s); return got.Received == 1 && got.HoleAt == 0 })
	n.tr[roleB].push(t.Context(), []receiver.Checkpoint{ck})
	n.await("the request", func() bool { got, _ := p.Need(t.Context(), s); return got.HoleAt == 2 })
	for seq := uint64(2); seq <= 5; seq++ {
		if got, err := p.Deliver(t.Context(), n.frame(s, roleC, seq)); err != nil || got.HoleAt != 0 {
			t.Fatalf("frame %d: %+v %v", seq, got, err)
		}
	}
	n.await("the rest", func() bool { return n.ingested() == 5 })
	for range 3 {
		n.tr[roleB].push(t.Context(), []receiver.Checkpoint{ck})
	}
	time.Sleep(20 * time.Millisecond)
	if got, err := p.Need(t.Context(), s); err != nil || got.HoleAt != 0 {
		t.Fatalf("asked again: %+v %v", got, err)
	}
}

// A request that arrives while the creator sends is told with the next reply,
// once, and a later checkpoint does not hide it. A new session ends it.
func TestProgressTableRestart(t *testing.T) {
	n := newCatchUpNet(t, 57)
	s, b := n.stream(roleC, "c"), n.w.nodes[roleB].launch
	var refs [2]record.NormalRef
	for i := range refs {
		var err error
		if refs[i], err = record.NormalReference(n.frame(s, roleC, uint64(i+1))); err != nil {
			t.Fatal(err)
		}
	}
	table, one, two := newProgressTable(), sim.UUID(1, "one"), sim.UUID(1, "two")
	take := func(session record.UUID, seq uint64, last record.NormalRef) {
		t.Helper()
		if err := table.take(b, session, n.checkpointOf(roleB, seq, s, last).Frame); err != nil {
			t.Fatal(err)
		}
	}
	take(one, 5, refs[0])
	take(one, 5, refs[0])
	take(one, 6, refs[1])
	if got := table.sent(one, b, s); got.HoleAt != 2 {
		t.Fatalf("the reply to a frame: %+v", got)
	}
	if got := table.sent(one, b, s); got.HoleAt != 0 {
		t.Fatalf("told twice: %+v", got)
	}
	take(one, 6, refs[1])
	take(two, 6, refs[1])
	if got := table.on(two, b, s); got.HoleAt != 0 || got.Received != 2 {
		t.Fatalf("a new session: %+v", got)
	}
}

// A second bulk connection of a peer replaces the first, and close ends all.
func TestCatchUpOneConnectionPerPeer(t *testing.T) {
	n := newCatchUpNet(t, 53)
	n.open(roleC, roleB)
	s := n.stream(roleC, "c")
	first, second := n.dialB(roleC), n.dialB(roleC)
	n.ended(first, s)
	n.deliver(second, n.frame(s, roleC, 1))
	n.await("a frame on the second", func() bool { return n.ingested() == 1 })
	n.tr[roleB].close()
	n.ended(second, s)
}

// The table keeps only valid checkpoints of the reporting launch, and none
// that goes back.
func TestProgressTableRefusals(t *testing.T) {
	n := newCatchUpNet(t, 54)
	s, b := n.stream(roleC, "c"), n.w.nodes[roleB].launch
	refs := make([]record.NormalRef, 4)
	for i := range refs {
		var err error
		if refs[i], err = record.NormalReference(n.frame(s, roleC, uint64(i+1))); err != nil {
			t.Fatal(err)
		}
	}
	table, session := newProgressTable(), sim.UUID(1, "s")
	ck := n.checkpointOf(roleB, 5, s, refs[2])
	if err := table.take(b, session, ck.Frame); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string][]byte{
		"no checkpoint": n.frame(s, roleC, 1),
		"garbage":       []byte("x"),
		"going back":    n.checkpointOf(roleB, 6, s, refs[1]).Frame,
	} {
		if err := table.take(b, session, bad); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
	if err := table.take(n.w.nodes[roleA].launch, session, ck.Frame); err == nil {
		t.Error("B's checkpoint taken from A")
	}
	if err := table.take(b, session, n.checkpointOf(roleB, 4, s, refs[2]).Frame); err != nil {
		t.Errorf("an older frame ended the session: %v", err)
	}
	if !slices.Equal(table.checkpoint(b, s), ck.Frame) {
		t.Error("the latest checkpoint was replaced")
	}
	table.keep(func(l record.Launch) bool { return l == n.w.nodes[roleA].launch })
	if table.checkpoint(b, s) != nil {
		t.Error("a forgotten launch is still known")
	}
}

// A node without the catch-up service refuses a PROGRESS and closes the session,
// so it gets none: only a node that opened a bulk connection does.
func TestNoProgressWithoutBulkConnection(t *testing.T) {
	n := newCatchUpNet(t, 55)
	n.carriers[roleC].progress.Store(nil)
	id, _ := n.open(roleC, roleB)
	s := n.stream(roleC, "c")
	ref, err := record.NormalReference(n.frame(s, roleC, 1))
	if err != nil {
		t.Fatal(err)
	}
	ck := []receiver.Checkpoint{n.checkpointOf(roleB, 2, s, ref)}
	for range 50 {
		n.tr[roleB].push(t.Context(), ck)
		time.Sleep(time.Millisecond)
	}
	if !n.w.nodes[roleC].r.SessionReady(id) || !n.w.nodes[roleB].r.SessionReady(id) {
		t.Fatal("a PROGRESS ended the session of a node that takes none")
	}
	n.dialB(roleC) // now C shows that it has the service; here it has not
	n.await("the session's end", func() bool {
		n.tr[roleB].push(t.Context(), ck)
		return !n.w.nodes[roleC].r.SessionReady(id)
	})
}

// A catch-up service is attached to a carrier that already runs: the daemon starts the
// node, which accepts sessions, and the service after it (replicationServe.startServices),
// and a restart in these tests builds a new service on the carrier of the one before. The
// carrier's worker reads who takes a PROGRESS while that is set; under -race this is the
// test of it. The new service takes what comes after it.
func TestCatchUpServiceOnACarrierThatReceives(t *testing.T) {
	n, _ := pushingPair(t, 8931)
	carrier := n.carriers[roleC]
	cks := n.manyCheckpoints(4)
	// move pushes a new frame for each stream, but only to a worker that has nothing to do:
	// nothing acknowledges a PROGRESS, and an inbox that is full closes the session, so how
	// often it is called must not depend on how fast C's worker is.
	move := func() {
		carrier.mu.Lock()
		waiting := len(carrier.inbox)
		carrier.mu.Unlock()
		if waiting > 0 {
			return
		}
		for i := range cks {
			cks[i].Ref.Sequence += 1000 // only the frame's place decides what is due
		}
		n.tr[roleB].push(t.Context(), cks)
	}
	n.await("a PROGRESS that C takes", func() bool { move(); return n.tr[roleC].table.most() > 0 })
	for range 20 {
		move() // C's worker is at these while the service is set
		next := newCatchUpTransport(carrier, nil, n.ingest, func(string, record.UUID, error) {})
		t.Cleanup(next.close)
		n.await("a PROGRESS that the new service takes", func() bool { move(); return next.table.most() > 0 })
	}
}
