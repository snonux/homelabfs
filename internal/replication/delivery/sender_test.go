package delivery_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

func u(n byte) record.UUID { return record.UUID{0: n, 15: n} }

// Nodes: O=21 is an outside origin (in S, not in R); r1=10 and r2=11 are the
// replicas of volume 2.
var (
	originNode = u(21)
	r1Node     = u(10)
	r2Node     = u(11)
)

func unitAuthority() record.NormalAuthority {
	return record.NormalAuthority{
		Cluster:  u(1),
		Admitted: []record.UUID{r1Node, r2Node, originNode},
		Volumes:  []record.NormalVolume{{Volume: u(2), Generation: u(3), Configuration: u(4), Epoch: 1, Replicas: []record.UUID{r1Node, r2Node}}},
	}
}

func unitStream(origin record.UUID) record.OriginStream {
	return record.OriginStream{Cluster: u(1), Volume: u(2), Generation: u(3), Configuration: u(4), Epoch: 1, Origin: origin, Journal: u(50)}
}

// originLog appends a contiguous stream of alternating OriginOpen and
// OriginSeal frames to a real OriginSource and remembers their exact bytes.
type originLog struct {
	t      testing.TB
	stream record.OriginStream
	launch record.Launch
	src    *segment.OriginSource
	frames [][]byte
}

func (o *originLog) next() record.NormalRecord {
	n := uint64(len(o.frames) + 1)
	r := record.NormalRecord{Stream: o.stream, Sequence: n, Operation: u(byte(80 + n)), Creator: o.launch}
	if n == 1 {
		r.Payload = record.OriginOpen{Segment: u(70), MaximumBytes: 1024}
		return r
	}
	prev, err := record.NormalReference(o.frames[n-2])
	if err != nil {
		o.t.Fatal(err)
	}
	if prev.Kind != record.NormalSeal {
		r.Payload = record.OriginSeal{Segment: u(70), First: n - 1, Last: n - 1, Bytes: uint64(len(o.frames[n-2])), SHA256: prev.SHA256}
		return r
	}
	r.Payload = record.OriginOpen{Segment: u(70), Previous: &prev, MaximumBytes: 1024}
	return r
}

// append durably appends k more frames at the creator.
func (o *originLog) append(k int) {
	o.t.Helper()
	for range k {
		b, err := record.EncodeNormal(o.next())
		if err != nil {
			o.t.Fatal(err)
		}
		if _, err := o.src.Append(context.Background(), b); err != nil {
			o.t.Fatal(err)
		}
		o.frames = append(o.frames, b)
	}
}

func mkdirs(t testing.TB, b segment.Backend, dir string) {
	t.Helper()
	cur := "."
	for _, part := range strings.Split(dir, "/") {
		next := path.Join(cur, part)
		if err := b.Mkdir(context.Background(), next, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			t.Fatal(err)
		}
		if err := b.SyncDir(context.Background(), cur); err != nil {
			t.Fatal(err)
		}
		cur = next
	}
}

func openSource(t testing.TB, b segment.Backend, s record.OriginStream) *segment.OriginSource {
	t.Helper()
	src, err := segment.OpenRollingOriginSource(context.Background(), b, s, segment.OriginLimits{})
	if err != nil {
		t.Fatal(err)
	}
	return src
}

func newOrigin(t testing.TB) (*originLog, *vfs.Simulator) {
	t.Helper()
	disk, err := vfs.NewSimulator(vfs.Config{DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose})
	if err != nil {
		t.Fatal(err)
	}
	s := unitStream(originNode)
	mkdirs(t, disk, segment.OriginDirectory(s))
	return &originLog{t: t, stream: s, launch: record.Launch{Node: originNode, Incarnation: u(60)}, src: openSource(t, disk, s)}, disk
}

// replica is one receiver r on its own crashable disk. Restart crashes the
// disk, takes a new incarnation and re-derives everything from durable state.
type replica struct {
	t      testing.TB
	disk   *vfs.Simulator
	launch record.Launch
	rcv    *receiver.Receiver
	clock  time.Time
	// frozen stops the receiver clock, so checkpoints after the first are
	// held back by the batching interval while the copy keeps growing.
	frozen bool
}

func newReplica(t testing.TB, node record.UUID) *replica {
	t.Helper()
	disk, err := vfs.NewSimulator(vfs.Config{DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose})
	if err != nil {
		t.Fatal(err)
	}
	mkdirs(t, disk, segment.OriginDirectory(unitStream(node)))
	r := &replica{t: t, disk: disk, launch: record.Launch{Node: node, Incarnation: u(60)}, clock: time.Unix(1000, 0)}
	r.open()
	return r
}

func (r *replica) open() {
	r.t.Helper()
	own := openSource(r.t, r.disk, unitStream(r.launch.Node))
	rcv, err := receiver.Open(context.Background(), receiver.Config{
		Backend: r.disk, Self: r.launch, Authority: unitAuthority(), Volume: u(2),
		Own: own, OwnStream: unitStream(r.launch.Node), Interval: time.Second,
		Now: func() time.Time {
			if !r.frozen {
				r.clock = r.clock.Add(time.Hour)
			}
			return r.clock
		},
	})
	if err != nil {
		r.t.Fatal(err)
	}
	r.rcv = rcv
}

func (r *replica) restart() {
	r.t.Helper()
	r.disk.Crash()
	r.launch.Incarnation[1]++
	r.open()
}

// memPeer is an in-process session to one replica. It counts delivered frames
// and can fail (disconnect) before ingesting a given delivery.
type memPeer struct {
	r              *replica
	launch         record.Launch // the dialed lifetime; a restarted replica refuses the session
	flushOnDeliver bool
	failAt         int // fail the failAt-th Deliver of this session (1-based); 0 never
	delivered      [][]byte
	closed         bool
	// dropOnce loses that sequence once in transit: it is never ingested.
	dropOnce uint64
	// forgeHoleOnce replaces the HoleAt of the next Deliver reply once.
	forgeHoleOnce uint64
	// needHoleOnce makes the next Need report HoleAt = copy length + 1 (the
	// receiver's own need value) instead of no hole.
	needHoleOnce bool
	needs        int
}

var errDisconnected = errors.New("session disconnected")

func (p *memPeer) progress(ctx context.Context, s record.OriginStream, rep receiver.Reply) (delivery.Progress, error) {
	if err := p.r.rcv.Flush(ctx); err != nil {
		return delivery.Progress{}, err
	}
	need, err := p.r.rcv.Need(ctx, s)
	if err != nil {
		return delivery.Progress{}, err
	}
	return delivery.Progress{Checkpoint: need.Checkpoint, Received: rep.Through, HoleAt: rep.HoleAt}, nil
}

func (p *memPeer) Deliver(ctx context.Context, frame []byte) (delivery.Progress, error) {
	if p.closed || p.r.launch != p.launch || (p.failAt != 0 && len(p.delivered)+1 == p.failAt) {
		p.closed = true
		return delivery.Progress{}, errDisconnected
	}
	p.delivered = append(p.delivered, bytes.Clone(frame))
	if ref, err := record.NormalReference(frame); err == nil && p.dropOnce != 0 && ref.Sequence == p.dropOnce {
		p.dropOnce = 0
		return delivery.Progress{}, nil // lost in transit; the socket send succeeded
	}
	rep, err := p.r.rcv.Ingest(ctx, originNode, frame)
	if err != nil {
		return delivery.Progress{}, err
	}
	if p.forgeHoleOnce != 0 {
		rep.HoleAt, p.forgeHoleOnce = p.forgeHoleOnce, 0
	}
	if !p.flushOnDeliver {
		return delivery.Progress{Checkpoint: rep.Checkpoint, Received: rep.Through, HoleAt: rep.HoleAt}, nil
	}
	return p.progress(ctx, rep.Stream, rep)
}

func (p *memPeer) Need(ctx context.Context, s record.OriginStream) (delivery.Progress, error) {
	if p.closed || p.r.launch != p.launch {
		return delivery.Progress{}, errDisconnected
	}
	rep, err := p.r.rcv.Need(ctx, s)
	if err != nil {
		return delivery.Progress{}, err
	}
	p.needs++
	if p.needHoleOnce {
		p.needHoleOnce = false
	} else {
		rep.HoleAt = 0 // a need resumes at the checkpoint; it reports no hole
	}
	return p.progress(ctx, s, rep)
}

func (p *memPeer) Close() error { p.closed = true; return nil }

// memCluster wires one origin, its replicas and the sessions the sender dialed.
type memCluster struct {
	t        *testing.T
	origin   *originLog
	disk     *vfs.Simulator
	replicas map[record.UUID]*replica
	sessions map[record.UUID][]*memPeer
	// configure adjusts each new session before it is returned.
	configure func(*memPeer)
}

func newCluster(t *testing.T) *memCluster {
	o, disk := newOrigin(t)
	c := &memCluster{t: t, origin: o, disk: disk, replicas: map[record.UUID]*replica{}, sessions: map[record.UUID][]*memPeer{}}
	for _, n := range []record.UUID{r1Node, r2Node} {
		c.replicas[n] = newReplica(t, n)
	}
	return c
}

func (c *memCluster) dial(_ context.Context, l record.Launch) (delivery.Peer, error) {
	r := c.replicas[l.Node]
	if r == nil || r.launch != l {
		return nil, errors.New("no such replica lifetime")
	}
	p := &memPeer{r: r, launch: l, flushOnDeliver: true}
	if c.configure != nil {
		c.configure(p)
	}
	c.sessions[l.Node] = append(c.sessions[l.Node], p)
	return p, nil
}

func (c *memCluster) launches() []record.Launch {
	return []record.Launch{c.replicas[r1Node].launch, c.replicas[r2Node].launch}
}

func catchUpBudget(t testing.TB) *admission.Budget {
	t.Helper()
	b, err := admission.New(admission.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (c *memCluster) sender(budget *admission.Budget, batch int) *delivery.Sender {
	c.t.Helper()
	s, err := delivery.NewSender(delivery.SenderConfig{
		Self: c.origin.launch, Volume: u(2), Replicas: c.launches(),
		Held: []delivery.Held{{Stream: c.origin.stream, Source: c.origin.src}},
		Dial: c.dial, Credits: budget, Batch: batch,
	})
	if err != nil {
		c.t.Fatal(err)
	}
	return s
}

func pass(t *testing.T, s *delivery.Sender) delivery.PassReport {
	t.Helper()
	rep, err := s.Pass(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

// assertConverged checks a zero lag vector for every replica and that each
// replica's verified copy holds every origin frame.
func (c *memCluster) assertConverged(rep delivery.PassReport) {
	c.t.Helper()
	if !rep.Converged() || len(rep.Obligations) != 0 {
		c.t.Fatalf("not converged: obligations %+v lag %+v", rep.Obligations, rep.Lag)
	}
	if len(rep.Lag) != len(c.replicas) {
		c.t.Fatalf("lag has %d entries, want %d", len(rep.Lag), len(c.replicas))
	}
	tail := uint64(len(c.origin.frames))
	for _, l := range rep.Lag {
		if l.State != delivery.StateCurrent || l.Through != tail || l.FramesBehind != 0 || l.BytesBehind != 0 || len(l.Causes) != 0 {
			c.t.Fatalf("lag entry not zero: %+v", l)
		}
	}
	for _, r := range c.replicas {
		if st := r.rcv.Status(c.origin.stream); st.State != receiver.StateOK || st.Through != tail || st.CheckpointThrough != tail {
			c.t.Fatalf("replica %x status %+v, want through %d", r.launch.Node[0], st, tail)
		}
	}
}

func TestSenderConvergesWithZeroLag(t *testing.T) {
	c := newCluster(t)
	c.origin.append(5)
	s := c.sender(catchUpBudget(t), 0)
	rep := pass(t, s)
	if rep.Sent != 10 {
		t.Fatalf("sent %d frames, want 5 to each of 2 replicas", rep.Sent)
	}
	c.assertConverged(rep)
	if again := pass(t, s); again.Sent != 0 || !again.Converged() {
		t.Fatalf("converged sender sent %d more frames", again.Sent)
	}
	if got := s.Lag(); len(got) != 2 || got[0].State != delivery.StateCurrent {
		t.Fatalf("reported lag %+v", got)
	}
	// Removing r2 from R closes its session at once.
	s.SetReplicas(c.launches()[:1])
	if p := c.sessions[r2Node][0]; !p.closed {
		t.Fatal("session to a replica removed from R left open")
	}
	if rep := pass(t, s); len(rep.Lag) != 1 || rep.Lag[0].Replica.Node != r1Node {
		t.Fatalf("lag after removing r2: %+v", rep.Lag)
	}
}

// A disconnect mid-stream drops the session; the next pass redials and resends
// exact original frames from the durable checkpoint, never from a queue.
func TestReconnectResendsExactFramesFromCheckpoint(t *testing.T) {
	c := newCluster(t)
	c.origin.append(6)
	r1 := c.replicas[r1Node]
	r1.frozen = true // r1 writes its Durable=0 checkpoint, then no more for now
	first := true
	c.configure = func(p *memPeer) {
		if p.r.launch.Node == r1Node && first {
			p.failAt, first = 4, false
		}
	}
	s := c.sender(catchUpBudget(t), 0)
	rep := pass(t, s)
	if len(rep.Disconnected) != 1 || rep.Disconnected[0].Node != r1Node {
		t.Fatalf("disconnected %+v, want r1", rep.Disconnected)
	}
	if l := lagOf(t, rep, r1Node); l.State == delivery.StateCurrent || l.Through != 0 {
		t.Fatalf("r1 discharged after a mid-stream disconnect: %+v", l)
	}
	if st := r1.rcv.Status(c.origin.stream); st.Through != 3 || st.CheckpointThrough != 0 {
		t.Fatalf("r1 copy %+v, want 3 frames and a Durable=0 checkpoint", st)
	}
	// The redial resumes at the durable checkpoint (Durable=0), not at the
	// copy length or anything the old session sent: frames 1..3 go again as
	// exact duplicates and 4..6 extend the copy.
	rep = pass(t, s)
	sessions := c.sessions[r1Node]
	if len(sessions) != 2 {
		t.Fatalf("r1 sessions %d, want one redial", len(sessions))
	}
	again := sessions[1].delivered
	if len(again) != 6 {
		t.Fatalf("redial delivered %d frames, want all 6 again", len(again))
	}
	for i, b := range again {
		if !bytes.Equal(b, c.origin.frames[i]) {
			t.Fatalf("resent frame %d differs from the creator's bytes", i+1)
		}
	}
	if st := r1.rcv.Status(c.origin.stream); st.State != receiver.StateOK || st.Through != 6 {
		t.Fatalf("r1 copy after resend %+v", st)
	}
	r1.frozen = false
	for i := 0; i < 3 && !rep.Converged(); i++ {
		rep = pass(t, s)
	}
	c.assertConverged(rep)
}

// After the sender and a replica restart, the sender keeps no queue: it
// re-derives obligations from its journal and the replicas' checkpoints and
// sends only the missing suffix.
func TestRestartRecomputesFromJournalAndCheckpoints(t *testing.T) {
	c := newCluster(t)
	c.origin.append(6)
	s := c.sender(catchUpBudget(t), 4)
	if rep := pass(t, s); rep.Sent != 8 || rep.Converged() {
		t.Fatalf("batch-limited pass sent %d (converged %v), want 4 per replica", rep.Sent, rep.Converged())
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	c.disk.Crash()
	c.origin.src = openSource(t, c.disk, c.origin.stream)
	c.origin.append(2)
	c.replicas[r1Node].restart()
	c.sessions = map[record.UUID][]*memPeer{}
	s = c.sender(catchUpBudget(t), 0)
	rep := pass(t, s)
	if rep.Sent != 8 {
		t.Fatalf("restarted sender sent %d frames, want only frames 5..8 to each replica", rep.Sent)
	}
	for node, ps := range c.sessions {
		if got := ps[0].delivered; len(got) != 4 || !bytes.Equal(got[0], c.origin.frames[4]) {
			t.Fatalf("replica %x resumed with %d frames", node[0], len(got))
		}
	}
	c.assertConverged(rep)
}

// RAM receipts never discharge: a peer that reports Received but never a
// durable checkpoint keeps its lag non-zero, and the sender does not loop.
func TestReceivedWithoutCheckpointNeverDischarges(t *testing.T) {
	c := newCluster(t)
	c.origin.append(3)
	s, err := delivery.NewSender(delivery.SenderConfig{
		Self: c.origin.launch, Volume: u(2), Replicas: c.launches()[:1],
		Held: []delivery.Held{{Stream: c.origin.stream, Source: c.origin.src}},
		Dial: func(context.Context, record.Launch) (delivery.Peer, error) {
			return &receiptPeer{}, nil
		},
		Credits: catchUpBudget(t),
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		rep := pass(t, s)
		if rep.Converged() || len(rep.Obligations) != 1 {
			t.Fatalf("RAM receipt discharged: %+v", rep)
		}
		if l := rep.Lag[0]; l.Through != 0 || l.Received != 3 || l.State == delivery.StateCurrent {
			t.Fatalf("lag %+v", l)
		}
	}
}

type receiptPeer struct{ received uint64 }

func (p *receiptPeer) Deliver(_ context.Context, frame []byte) (delivery.Progress, error) {
	ref, err := record.NormalReference(frame)
	if err != nil {
		return delivery.Progress{}, err
	}
	p.received = ref.Sequence
	return delivery.Progress{Received: p.received}, nil
}

func (p *receiptPeer) Need(context.Context, record.OriginStream) (delivery.Progress, error) {
	return delivery.Progress{Received: p.received}, nil
}

func (p *receiptPeer) Close() error { return nil }

// Exhausted CatchUp credits throttle delivery but never drop the obligation.
func TestCatchUpCreditsThrottleWithoutDroppingObligation(t *testing.T) {
	c := newCluster(t)
	c.origin.append(2)
	cfg := admission.DefaultConfig()
	cfg.Pools[admission.CatchUp] = admission.Limits{} // disabled pool: no credits
	empty, err := admission.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	rep := pass(t, c.sender(empty, 0))
	if rep.Sent != 0 || len(rep.Throttled) != 2 || len(rep.Obligations) != 2 || rep.Converged() {
		t.Fatalf("throttled pass: sent %d throttled %+v obligations %+v", rep.Sent, rep.Throttled, rep.Obligations)
	}
	full := catchUpBudget(t)
	c.sessions = map[record.UUID][]*memPeer{}
	s := c.sender(full, 0)
	c.assertConverged(pass(t, s))
	if u := full.Usage(); u.Pools[admission.CatchUp] != (admission.Resources{}) {
		t.Fatalf("CatchUp credits still held after delivery: %+v", u.Pools[admission.CatchUp])
	}
}

// A replica restarted under a new incarnation is a new holder lifetime: until
// SetReplicas installs it, the sender cannot dial it; afterwards the old
// launch's checkpoints no longer count and the new lifetime re-asserts.
func TestNewReplicaLifetimeNeedsExplicitInstall(t *testing.T) {
	c := newCluster(t)
	c.origin.append(2)
	s := c.sender(catchUpBudget(t), 0)
	c.assertConverged(pass(t, s))
	old := c.replicas[r2Node].launch
	c.replicas[r2Node].restart()
	c.origin.append(1)
	rep := pass(t, s)
	if !slices.Contains(rep.Disconnected, old) {
		t.Fatalf("stale r2 lifetime still served: %+v", rep.Disconnected)
	}
	if l := lagOf(t, rep, r2Node); l.Replica != old || l.State == delivery.StateCurrent {
		t.Fatalf("r2 lag under the old lifetime %+v", l)
	}
	s.SetReplicas(c.launches())
	rep = pass(t, s)
	c.assertConverged(rep)
	if l := lagOf(t, rep, r2Node); l.Replica != c.replicas[r2Node].launch || l.Holder != l.Replica {
		t.Fatalf("r2 discharged by a checkpoint of another lifetime: %+v", l)
	}
}

func lagOf(t *testing.T, rep delivery.PassReport, node record.UUID) delivery.Lag {
	t.Helper()
	for _, l := range rep.Lag {
		if l.Replica.Node == node {
			return l
		}
	}
	t.Fatalf("no lag for %x", node[0])
	return delivery.Lag{}
}

func TestNewSenderRejectsInvalidConfig(t *testing.T) {
	c := newCluster(t)
	good := delivery.SenderConfig{
		Self: c.origin.launch, Volume: u(2), Replicas: c.launches(),
		Held: []delivery.Held{{Stream: c.origin.stream, Source: c.origin.src}},
		Dial: c.dial, Credits: catchUpBudget(t),
	}
	for name, mutate := range map[string]func(*delivery.SenderConfig){
		"no dialer":           func(c *delivery.SenderConfig) { c.Dial = nil },
		"no credits":          func(c *delivery.SenderConfig) { c.Credits = nil },
		"no source":           func(c *delivery.SenderConfig) { c.Held = []delivery.Held{{Stream: c.Held[0].Stream}} },
		"other volume stream": func(c *delivery.SenderConfig) { c.Held[0].Stream.Volume = u(9) },
		"duplicate holding":   func(c *delivery.SenderConfig) { c.Held = append(c.Held, c.Held[0]) },
		"invalid self":        func(c *delivery.SenderConfig) { c.Self = record.Launch{} },
	} {
		cfg := good
		cfg.Held = append([]delivery.Held(nil), good.Held...)
		mutate(&cfg)
		if _, err := delivery.NewSender(cfg); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// Run passes on every tick, so a later tick delivers what an earlier one could
// not, and stops when its context ends.
func TestRunPassesOnEachTick(t *testing.T) {
	c := newCluster(t)
	s := c.sender(catchUpBudget(t), 0)
	ctx, cancel := context.WithCancel(context.Background())
	tick := make(chan time.Time)
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx, tick) }()
	tick <- time.Time{} // nothing written yet: nothing owed
	c.origin.append(3)
	tick <- time.Time{}
	tick <- time.Time{} // unbuffered: the previous pass has finished
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run returned %v", err)
	}
	for _, l := range s.Lag() {
		if l.State != delivery.StateCurrent || l.Through != 3 {
			t.Fatalf("lag after ticks %+v", l)
		}
	}
	if len(s.Lag()) != 2 {
		t.Fatalf("lag %+v", s.Lag())
	}
}
