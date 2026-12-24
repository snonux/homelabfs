package normalnode

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/retention"
	"git.buetow.org/homelabfs/internal/vfs"
)

// fullNode is one node of the full-stream model: its own stream, a real
// Receiver on it for the other nodes' streams, and a real trim held to the
// pins of ownEvidencePins and to the other receivers' checkpoints.
type fullNode struct {
	id   record.UUID
	self record.Launch
	// stream is its current own stream, earlier those of its former journals.
	stream  record.OriginStream
	earlier []*segment.OriginSource
	disk    *vfs.Simulator
	src     *segment.OriginSource
	rcv     *receiver.Receiver
	away    bool
	trims   int
	holds   byte // the lease holder's checkpoint, which changes after a trim only
}

type fullModel struct {
	t      *testing.T
	limits segment.OriginLimits
	clock  time.Time
	nodes  []*fullNode
	lease  int
	cut    [2]*fullNode  // these two do not reach each other
	left   []record.UUID // these are not in S
	loan   bool          // receiver.Config.CheckpointLoan
	timed  bool          // the test moves the clock, not each look at it

	records SnapshotRecords // what a trim asks about snapshot records
}

func (m *fullModel) authority() record.NormalAuthority {
	a := deliveryAuthority()
	here := slices.DeleteFunc(slices.Clone(a.Admitted), func(n record.UUID) bool { return slices.Contains(m.left, n) })
	a.Admitted, a.Volumes[0].Replicas = here, here
	return a
}

// reserveFor turns the reserve on for self's stream among nodes 2 to 4.
func reserveFor(src *segment.OriginSource, self record.UUID) error {
	return src.ReserveRelease(context.Background(), peersOf(deliveryAuthority(), self))
}

func newFullModel(t *testing.T, limits segment.OriginLimits) *fullModel {
	return (&fullModel{t: t, limits: limits}).start()
}

func (m *fullModel) start() *fullModel {
	t := m.t
	m.clock = time.Unix(1000, 0)
	for _, n := range []byte{2, 3, 4} {
		node := &fullNode{id: id(n), stream: deliveryStream(id(n)), self: record.Launch{Node: id(n), Incarnation: id(99)}, disk: newDisk(t, id(n))}
		if err := node.disk.Mkdir(context.Background(), gcIntents, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := node.disk.SyncDir(context.Background(), "."); err != nil {
			t.Fatal(err)
		}
		m.nodes = append(m.nodes, node)
		m.open(node)
	}
	return m
}

func (m *fullModel) open(n *fullNode) {
	m.t.Helper()
	ctx := context.Background()
	var err error
	if n.src, err = segment.OpenRollingOriginSource(ctx, n.disk, n.stream, m.limits); err != nil {
		m.t.Fatal(err)
	}
	if err := n.src.ReserveRelease(ctx, peersOf(m.authority(), n.id)); err != nil {
		m.t.Fatal(err)
	}
	n.rcv, err = receiver.Open(ctx, receiver.Config{Backend: n.disk, Self: n.self, Authority: m.authority(), Volume: id(13),
		Earlier: n.earlier, Own: n.src, OwnStream: n.stream, OwnLimits: m.limits, Interval: time.Second,
		CheckpointLoan: m.loan, Now: m.now})
	if err != nil {
		m.t.Fatal(err)
	}
}

func (m *fullModel) now() time.Time {
	if !m.timed {
		m.clock = m.clock.Add(time.Hour)
	}
	return m.clock
}

// restart is a crash and a new lifetime.
func (m *fullModel) restart(n *fullNode) {
	n.disk.Crash()
	n.self.Incarnation[1]++
	m.open(n)
}

// newJournal is a restart as the daemon does it: the node begins another own
// stream and keeps the earlier ones, which are delivered on.
func (m *fullModel) newJournal(n *fullNode) {
	n.disk.Crash()
	old, err := segment.OpenRollingOriginSource(context.Background(), n.disk, n.stream, m.limits)
	if err != nil {
		m.t.Fatal(err)
	}
	n.earlier = append(n.earlier, old)
	n.self.Incarnation[1]++
	n.stream.Journal[1]++
	mkOriginDir(m.t, n.disk, n.stream)
	m.open(n)
}

// write appends one frame of new work and reports whether there was room.
func (m *fullModel) write(n *fullNode) bool {
	m.t.Helper()
	seq := nextSeq(n.src)
	r := record.NormalRecord{Stream: n.stream, Sequence: seq, Operation: id(80), Creator: n.self, Payload: record.OriginOpen{Segment: id(70), MaximumBytes: 1024}}
	if seq > 1 {
		r.Payload = record.OriginSeal{Segment: id(70), First: seq - 1, Last: seq - 1, Bytes: 1, SHA256: record.Hash{1}}
	}
	b, err := record.EncodeNormal(r)
	if err != nil {
		m.t.Fatal(err)
	}
	_, err = n.src.Append(context.Background(), b)
	if err != nil && !errors.Is(err, segment.ErrNoRoom) {
		m.t.Fatal(err)
	}
	return err == nil
}

// deliver brings to's copy of from's stream up to date.
func (m *fullModel) deliver(from, to *fullNode, most int) {
	m.t.Helper()
	if from.away || to.away || m.cut == [2]*fullNode{from, to} || m.cut == [2]*fullNode{to, from} {
		return
	}
	for _, src := range from.earlier {
		m.deliverStream(from, src, to, most)
	}
	m.deliverStream(from, from.src, to, most)
}

func (m *fullModel) deliverStream(from *fullNode, src *segment.OriginSource, to *fullNode, most int) {
	m.t.Helper()
	ctx := context.Background()
	frames, data := ownFramesFrom(m.t, src)
	if len(frames) == 0 {
		return
	}
	need, err := to.rcv.Need(ctx, frames[0].Ref.Stream)
	if err != nil {
		m.t.Fatal(err)
	}
	for _, f := range frames {
		if f.Ref.Sequence <= need.Through || most == 0 {
			continue
		}
		most--
		if rep, err := to.rcv.Ingest(ctx, from.id, data[f.Ref.Sequence]); err != nil || rep.Action != receiver.Appended {
			m.t.Fatalf("deliver %d: %+v %v", f.Ref.Sequence, rep, err)
		}
	}
}

func (m *fullModel) flush(n *fullNode) {
	m.t.Helper()
	if err := n.rcv.Flush(context.Background()); err != nil {
		m.t.Fatalf("flush at %d: %v", nextSeq(n.src), err)
	}
}

// ownFramesFrom reads the retained frames of src.
func ownFramesFrom(t *testing.T, src *segment.OriginSource) ([]delivery.Frame, map[uint64][]byte) {
	t.Helper()
	c, err := src.Cursor(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var out []delivery.Frame
	data := map[uint64][]byte{}
	first := nextSeq(src)
	if ins := src.Instances(); len(ins) > 0 {
		first = ins[0].First
	}
	for range nextSeq(src) - first {
		b, ref, err := c.Next(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		out, data[ref.Sequence] = append(out, delivery.Frame{Ref: ref, Bytes: int64(len(b))}), b
	}
	return out, data
}

type fullLease struct{ g retention.Grant }

func (l fullLease) Acquire(context.Context, record.UUID) (retention.Lease, error) { return l, nil }
func (l fullLease) Grant() retention.Grant                                        { return l.g }
func (l fullLease) Release() error                                                { return nil }

// trim runs one pass at n: everything is archived, the pins hold.
func (m *fullModel) trim(n *fullNode) {
	m.t.Helper()
	ctx := context.Background()
	stream := n.stream
	frames, _ := ownFramesFrom(m.t, n.src)
	pins, err := ownEvidencePins(ctx, n.id, stream, frames, n.src, elsewhere{records: m.records})
	if err != nil {
		m.t.Fatal(err)
	}
	through := nextSeq(n.src) - 1
	for _, p := range pins {
		through = min(through, p.From-1)
	}
	if ins := n.src.Instances(); len(ins) == 0 || !ins[0].Sealed || ins[0].Last > through {
		return
	}
	m.lease++
	var lease record.UUID
	sum := sha256.Sum256(fmt.Append(nil, "lease", m.lease))
	copy(lease[:], sum[:])
	floors := make([]record.CategoryFloor, record.RetentionCategories)
	for i := range floors {
		floors[i] = record.CategoryFloor{Category: uint16(i + 1), State: record.FloorNone}
	}
	g := retention.Grant{Lease: lease, Authority: record.Hash{1}, Checkpoint: record.Hash{2, n.holds}, Streams: []retention.StreamGrant{{Stream: stream, Checkpoint: through, Floors: floors}}}
	res, err := retention.Trim(ctx, retention.TrimConfig{Self: n.self, Own: n.src, OwnStream: stream, Target: n.src, TargetStream: stream,
		Backend: n.disk, Intents: n.disk, IntentDir: gcIntents, Leases: fullLease{g}, Discharge: retention.DischargeFunc(m.undischarged)})
	if err != nil && !errors.Is(err, retention.ErrNotDischarged) {
		m.t.Fatalf("trim of %d: %v, %+v", n.id[15], err, n.src.Reserve())
	}
	if res.Changed {
		if err := n.src.Reopen(ctx); err != nil {
			m.t.Fatal(err)
		}
		if _, err := n.src.CompactAnchors(ctx); err != nil {
			m.t.Fatal(err)
		}
	}
	if len(res.Reclaimed) > 0 {
		n.trims++
		n.holds++
	}
}

func (m *fullModel) undischarged(ctx context.Context, release record.NormalRef) (out []record.Launch, err error) {
	for _, n := range m.nodes {
		if n.id == release.Stream.Origin {
			continue
		}
		need, err := n.rcv.Need(ctx, release.Stream)
		if err != nil {
			return nil, err
		}
		var through uint64
		if need.Checkpoint != nil {
			r, err := record.DecodeNormal(need.Checkpoint)
			if err != nil {
				return nil, err
			}
			if r.Creator == n.self {
				through = r.Payload.(record.NormalFrontier).Durable
			}
		}
		if n.away || through < release.Sequence {
			out = append(out, n.self)
		}
	}
	return out, nil
}

// round is what every node does when nothing new is written.
func (m *fullModel) round() {
	for _, n := range m.nodes {
		for _, to := range m.nodes {
			if to != n {
				m.deliver(n, to, -1)
			}
		}
	}
	for _, n := range m.nodes {
		m.flush(n)
	}
	for _, n := range m.nodes {
		m.trim(n)
	}
}

// drain lets every node work without new input, then needs room again
// everywhere.
func (m *fullModel) drain(why string) {
	m.t.Helper()
	for _, n := range m.nodes {
		n.away = false
	}
	for range 12 {
		m.round()
	}
	for _, n := range m.nodes {
		if !m.write(n) {
			m.t.Fatalf("%s: node %d stays full after %d trims: %+v, instances %+v", why, n.id[15], n.trims, n.src.Reserve(), n.src.Instances())
		}
	}
}

var fullLimits = segment.OriginLimits{Instance: segment.Limits{Segments: 16, Bytes: 1 << 20}, Instances: 5}

// A stream whose neighbors are quiet is trimmed on and on, since their
// checkpoints in it are written again near its end. With eight instances that
// happens early enough that no frame is ever refused; with five, a refused one
// has room again after a few rounds.
func TestFullStreamWithQuietNeighbors(t *testing.T) {
	for _, instances := range []int{5, 8} {
		limits := fullLimits
		limits.Instances = instances
		m := newFullModel(t, limits)
		busy := m.nodes[0]
		m.write(m.nodes[1])
		m.round()
		refused := 0
		for i := range 600 {
			for tries := 0; !m.write(busy); tries++ {
				if refused++; tries == 4 || instances == 8 {
					t.Fatalf("%d instances: no room for frame %d after %d trims: %+v", instances, i, busy.trims, busy.src.Reserve())
				}
				m.round()
			}
			if i%8 == 7 {
				m.round()
			}
		}
		if busy.trims < 15 {
			t.Fatalf("%d instances: %d trims", instances, busy.trims)
		}
		t.Logf("%d instances: %d trims, %d refusals", instances, busy.trims, refused)
	}
}

// Every own stream is full at once and nothing has been delivered: each trim
// needs a checkpoint in every other full stream.
func TestFullStreamsAllAtOnce(t *testing.T) {
	m := newFullModel(t, fullLimits)
	m.round()
	for range 4 {
		for _, n := range m.nodes {
			for m.write(n) {
			}
		}
		m.drain("all full")
	}
}

// Random work, deliveries, trims, absences and restarts never leave a set of
// streams that stays full once everyone is back.
func TestFullStreamModel(t *testing.T) {
	for seed := range uint64(24) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			r := rand.New(rand.NewPCG(seed, 5))
			m := newFullModel(t, fullLimits)
			if seed%2 == 0 { // the others know no checkpoint of each other yet
				m.round()
			}
			restarts := 0
			for step := range 500 {
				n, to := m.nodes[r.IntN(3)], m.nodes[r.IntN(3)]
				switch k := r.IntN(100); {
				case k < 45:
					for range 1 + r.IntN(8) {
						m.write(n)
					}
				case k < 65 && n != to:
					m.deliver(n, to, 1+r.IntN(20))
				case k < 80:
					m.flush(n)
				case k < 95 && !n.away:
					m.trim(n)
				case k < 97:
					n.away = !n.away
				case k == 99 && restarts == 0 && step > 250:
					restarts++
					m.restart(n)
				}
				if step%125 == 124 {
					m.drain(fmt.Sprintf("step %d", step))
					restarts = 0
				}
			}
		})
	}
}
