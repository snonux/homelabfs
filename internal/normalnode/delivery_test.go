package normalnode

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Fixture for the async delivery wiring (R21). The node under test is id(2),
// the origin of the held stream; id(3) and id(4) are replicas of volume
// id(13), each an R15 receiver on its own crashable disk reached through an
// in-process session that can be taken offline.

func deliveryAuthority() record.NormalAuthority {
	ids := []record.UUID{id(2), id(3), id(4)}
	return record.NormalAuthority{Cluster: id(1), Admitted: ids,
		Volumes: []record.NormalVolume{{Volume: id(13), Generation: id(14), Configuration: id(15), Epoch: 1, Replicas: ids}}}
}

func deliveryStream(origin record.UUID) record.OriginStream {
	return record.OriginStream{Cluster: id(1), Volume: id(13), Generation: id(14), Configuration: id(15), Epoch: 1, Origin: origin, Journal: id(50)}
}

func newDisk(t *testing.T, origin record.UUID) *vfs.Simulator {
	t.Helper()
	disk, err := vfs.NewSimulator(vfs.Config{DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose})
	if err != nil {
		t.Fatal(err)
	}
	cur := "."
	for _, part := range strings.Split(segment.OriginDirectory(deliveryStream(origin)), "/") {
		next := path.Join(cur, part)
		if err := disk.Mkdir(context.Background(), next, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			t.Fatal(err)
		}
		if err := disk.SyncDir(context.Background(), cur); err != nil {
			t.Fatal(err)
		}
		cur = next
	}
	return disk
}

func openOrigin(t *testing.T, disk segment.Backend, origin record.UUID) *segment.OriginSource {
	t.Helper()
	src, err := segment.OpenRollingOriginSource(context.Background(), disk, deliveryStream(origin), segment.OriginLimits{})
	if err != nil {
		t.Fatal(err)
	}
	return src
}

// heldLog appends alternating OriginOpen/OriginSeal frames to id(2)'s stream.
type heldLog struct {
	t      *testing.T
	src    *segment.OriginSource
	frames [][]byte
}

func (h *heldLog) append(k int) {
	h.t.Helper()
	s := deliveryStream(id(2))
	for range k {
		n := uint64(len(h.frames) + 1)
		r := record.NormalRecord{Stream: s, Sequence: n, Operation: id(byte(80 + n)), Creator: record.Launch{Node: id(2), Incarnation: id(99)}}
		r.Payload = record.OriginOpen{Segment: id(70), MaximumBytes: 1024}
		if n > 1 {
			prev, err := record.NormalReference(h.frames[n-2])
			if err != nil {
				h.t.Fatal(err)
			}
			if prev.Kind != record.NormalSeal {
				r.Payload = record.OriginSeal{Segment: id(70), First: n - 1, Last: n - 1, Bytes: uint64(len(h.frames[n-2])), SHA256: prev.SHA256}
			} else {
				r.Payload = record.OriginOpen{Segment: id(70), Previous: &prev, MaximumBytes: 1024}
			}
		}
		b, err := record.EncodeNormal(r)
		if err != nil {
			h.t.Fatal(err)
		}
		if _, err := h.src.Append(context.Background(), b); err != nil {
			h.t.Fatal(err)
		}
		h.frames = append(h.frames, b)
	}
}

// testReplica is one receiver lifetime. offline refuses every dial and fails
// every open session, as a replica that is down or partitioned.
type testReplica struct {
	mu      sync.Mutex
	launch  record.Launch
	disk    *vfs.Simulator
	rcv     *receiver.Receiver
	offline atomic.Bool
	// inside, when set, runs in every Deliver that got past offline, with the sender's
	// context: a test holds a send inside the replica with it.
	inside atomic.Pointer[func(context.Context)]
}

func newTestReplica(t *testing.T, node record.UUID) *testReplica {
	t.Helper()
	return openTestReplica(t, newDisk(t, node), record.Launch{Node: node, Incarnation: id(byte(60 + node[15]))})
}

// openTestReplica opens launch's receiver on disk, which may hold an
// earlier lifetime's durable checkpoints and own stream (a restart, R22).
func openTestReplica(t *testing.T, disk *vfs.Simulator, launch record.Launch) *testReplica {
	t.Helper()
	clock := time.Unix(1000, 0)
	rcv, err := receiver.Open(context.Background(), receiver.Config{
		Backend: disk, Self: launch, Authority: deliveryAuthority(), Volume: id(13),
		Own: openOrigin(t, disk, launch.Node), OwnStream: deliveryStream(launch.Node), Interval: time.Second,
		Now: func() time.Time { clock = clock.Add(time.Hour); return clock },
	})
	if err != nil {
		t.Fatal(err)
	}
	return &testReplica{launch: launch, disk: disk, rcv: rcv}
}

var errOffline = errors.New("replica offline")

// testPeer is one in-process session; the replica's mutex serializes its
// receiver, whose clock is not safe for concurrent use.
//
// The receiver works under a context of its own, as a real one does: the product ingests under
// the context of the receiving service (catchUpTransport.read), and the cancellation of a
// sender ends at the wire. A receiver that is cancelled in the middle of an append fails that
// copy until its next open (receiver.apply), which for a real node comes with its restart;
// this replica outlives the origin's restarts, so with the sender's context one cut send left
// it without a copy for good (TestRetentionCloseAtAnyStep stuck that way). The sender whose
// context ended gets no answer, as on a connection that it gave up.
type testPeer struct{ r *testReplica }

func (p testPeer) Deliver(ctx context.Context, frame []byte) (delivery.Progress, error) {
	if p.r.offline.Load() {
		return delivery.Progress{}, errOffline
	}
	if hold := p.r.inside.Load(); hold != nil {
		(*hold)(ctx)
	}
	p.r.mu.Lock()
	defer p.r.mu.Unlock()
	own := context.WithoutCancel(ctx)
	rep, err := p.r.rcv.Ingest(own, id(2), frame)
	if err != nil {
		return delivery.Progress{}, err
	}
	return p.answer(ctx)(p.progressLocked(own, rep.Stream, rep.Through, rep.HoleAt))
}

func (p testPeer) Need(ctx context.Context, s record.OriginStream) (delivery.Progress, error) {
	if p.r.offline.Load() {
		return delivery.Progress{}, errOffline
	}
	p.r.mu.Lock()
	defer p.r.mu.Unlock()
	own := context.WithoutCancel(ctx)
	rep, err := p.r.rcv.Need(own, s)
	if err != nil {
		return delivery.Progress{}, err
	}
	return p.answer(ctx)(p.progressLocked(own, s, rep.Through, 0))
}

// answer hands the replica's answer to a sender that still waits for it.
func (testPeer) answer(ctx context.Context) func(delivery.Progress, error) (delivery.Progress, error) {
	return func(p delivery.Progress, err error) (delivery.Progress, error) {
		if cut := ctx.Err(); cut != nil {
			return delivery.Progress{}, cut
		}
		return p, err
	}
}

// progressLocked flushes the receiver's checkpoints and reports PROGRESS.
func (p testPeer) progressLocked(ctx context.Context, s record.OriginStream, through, hole uint64) (delivery.Progress, error) {
	if err := p.r.rcv.Flush(ctx); err != nil {
		return delivery.Progress{}, err
	}
	need, err := p.r.rcv.Need(ctx, s)
	if err != nil {
		return delivery.Progress{}, err
	}
	return delivery.Progress{Checkpoint: need.Checkpoint, Received: through, HoleAt: hole}, nil
}

func (p testPeer) Close() error { return nil }

// faultDisk is the origin's disk with one injectable read fault: a
// read-only open of the held frame at sequence seq fails with errInjected
// (failRead), fails with an error of its own that wraps DeadlineExceeded
// (failDeadline), or blocks until its context ends (blockRead), sending on
// blocked (when set) once it is blocked. Writes, and reads of every other
// frame, pass through.
type faultDisk struct {
	*vfs.Simulator
	seq                               atomic.Uint64
	failRead, failDeadline, blockRead atomic.Bool
	blocked                           chan struct{}
	frames                            atomic.Int64 // of journals that were opened to be read
}

var errInjected = errors.New("injected local journal read failure")

func (d *faultDisk) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if flag == os.O_RDONLY && strings.HasSuffix(name, ".hfsn") {
		d.frames.Add(1)
	}
	if flag == os.O_RDONLY && d.seq.Load() != 0 && strings.HasSuffix(name, fmt.Sprintf("/s%020d.hfsn", d.seq.Load())) {
		switch {
		case d.failRead.Load():
			return nil, errInjected
		case d.failDeadline.Load():
			return nil, fmt.Errorf("source I/O timeout: %w", context.DeadlineExceeded)
		case d.blockRead.Load():
			if d.blocked != nil {
				select {
				case d.blocked <- struct{}{}:
				default:
				}
			}
			<-ctx.Done()
			return nil, ctx.Err()
		}
	}
	return d.Simulator.Open(ctx, name, flag, mode)
}

// deliveryFixture's replicas map is read by the delivery goroutine (dial)
// while a test may replace an entry (a restarted replica), so dial and
// setReplica hold mu (x55). Reads in the test goroutine itself need no lock.
type deliveryFixture struct {
	disk     *faultDisk
	held     *heldLog
	mu       sync.Mutex
	replicas map[record.UUID]*testReplica
}

// setReplica replaces node's replica while the delivery loop may be dialling.
func (f *deliveryFixture) setReplica(node record.UUID, r *testReplica) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.replicas[node] = r
}

func newDeliveryFixture(t *testing.T) *deliveryFixture {
	disk := &faultDisk{Simulator: newDisk(t, id(2))}
	f := &deliveryFixture{disk: disk, held: &heldLog{t: t, src: openOrigin(t, disk, id(2))}, replicas: map[record.UUID]*testReplica{}}
	for _, n := range []record.UUID{id(3), id(4)} {
		f.replicas[n] = newTestReplica(t, n)
	}
	return f
}

func (f *deliveryFixture) dial(_ context.Context, l record.Launch) (delivery.Peer, error) {
	f.mu.Lock()
	r := f.replicas[l.Node]
	f.mu.Unlock()
	if r == nil || r.launch != l {
		return nil, errors.New("no such replica lifetime")
	}
	if r.offline.Load() {
		return nil, errOffline
	}
	return testPeer{r}, nil
}

func (f *deliveryFixture) options(t *testing.T) *DeliveryOptions {
	t.Helper()
	budget, err := admission.New(admission.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	return &DeliveryOptions{
		Volume: id(13), Replicas: []record.Launch{f.replicas[id(3)].launch, f.replicas[id(4)].launch},
		Held: []delivery.Held{{Stream: deliveryStream(id(2)), Source: f.held.src}},
		Dial: f.dial, Credits: budget, Interval: time.Millisecond, PassTimeout: time.Second,
	}
}

func deliveryStart(t *testing.T, opts *DeliveryOptions) *Node {
	t.Helper()
	cfg, _ := setup(t)
	cfg.Replication = ReplicationConfig{Enabled: true, AuthorityFile: writeAuthority(t, cfg, id(1), 0o600), Delivery: opts}
	n, err := Start(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	return n
}

// waitObservation polls the node's lag observation until ok accepts it.
func waitObservation(t *testing.T, n *Node, ok func(DeliveryObservation) bool) DeliveryObservation {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		o, on := n.DeliveryObservation()
		if !on {
			t.Fatal("delivery is off")
		}
		if ok(o) {
			return o
		}
		if time.Now().After(deadline) {
			t.Fatalf("observation never matched: %+v", o)
		}
		time.Sleep(time.Millisecond)
	}
}

// adminLag reads the lag through a real admin socket served with the
// node's hook, as an operator would.
func adminLag(t *testing.T, n *Node) admin.ReplicationLag {
	t.Helper()
	dir, err := os.MkdirTemp("", "hfl-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "admin.sock")
	srv, err := admin.Listen(context.Background(), admin.Config{SocketPath: sock, NodeID: "node", VolumeID: "volume", Generation: "generation",
		Status: func(context.Context) (admin.Status, error) { return admin.Status{}, nil }, Audit: func(context.Context, admin.Event) error { return nil },
		ReplicationLag: n.AdminReplicationLag})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()
	resp, err := admin.Call(context.Background(), sock, admin.Request{Version: 1, Operation: "replication-lag"})
	if err != nil || resp.ReplicationLag == nil {
		t.Fatalf("admin lag read: %+v %v", resp, err)
	}
	return *resp.ReplicationLag
}

func disconnected(o DeliveryObservation, l record.Launch) bool {
	for _, d := range o.Disconnected {
		if d == l {
			return true
		}
	}
	return false
}

// The default configuration starts no delivery daemon; the single-node path
// zq3 tests is unchanged (docs/Direction.md item 3).
func TestDefaultStartBuildsNoDelivery(t *testing.T) {
	cfg, _ := setup(t)
	if cfg.Replication.Delivery != nil {
		t.Fatal("default configuration enables delivery")
	}
	n, err := Start(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	if _, on := n.DeliveryObservation(); on || n.delivery != nil || len(n.services) != 0 {
		t.Fatal("default start built a delivery daemon")
	}
	lag, err := n.AdminReplicationLag(context.Background())
	if err == nil || lag.Enabled {
		t.Fatalf("default node reports lag: %+v %v", lag, err)
	}
}

// Delivery is part of the all-origin wiring: without it, and with an
// invalid sender configuration, Start fails closed and releases the lifetime.
func TestDeliveryStartRefusals(t *testing.T) {
	f := newDeliveryFixture(t)
	noDial := f.options(t)
	noDial.Dial = nil
	negative := f.options(t)
	negative.Interval = -time.Second
	cases := map[string]ReplicationConfig{
		"wiring off":       {Delivery: f.options(t)},
		"no dialer":        {Enabled: true, Delivery: noDial},
		"negative ticking": {Enabled: true, Delivery: negative},
	}
	for name, rc := range cases {
		cfg, _ := setup(t)
		if rc.Enabled {
			rc.AuthorityFile = writeAuthority(t, cfg, id(1), 0o600)
		}
		cfg.Replication = rc
		if n, err := Start(context.Background(), cfg); err == nil {
			_ = n.Close()
			t.Fatalf("%s: started", name)
		}
		next, err := cluster.Start(context.Background(), cfg.ControlDir, id(1), id(2))
		if err != nil {
			t.Fatalf("%s: lifetime not released: %v", name, err)
		}
		_ = next.Close()
	}
}

// R21 verification: a replica that is offline while the origin appends
// reports a nonzero lag; after it rejoins, the running daemon catches it up
// and the admin lag returns to zero for every (replica, stream) pair.
func TestDeliveryCatchesUpOfflineReplicaAndAdminLagReturnsToZero(t *testing.T) {
	f := newDeliveryFixture(t)
	f.held.append(5)
	late := f.replicas[id(4)]
	late.offline.Store(true)
	n := deliveryStart(t, f.options(t))
	waitObservation(t, n, func(o DeliveryObservation) bool {
		return disconnected(o, late.launch) && len(o.Lag) == 2 && !o.Converged
	})
	f.held.append(4) // the origin keeps appending while r is away
	late.offline.Store(false)
	// Converged speaks of the tail its pass read: a pass that began before the
	// second append may truly report it at 5. So wait for a pass that saw all 9;
	// one that never comes fails the wait.
	o := waitObservation(t, n, func(o DeliveryObservation) bool {
		return o.Converged && !slices.ContainsFunc(o.Lag, func(l delivery.Lag) bool { return l.Through < 9 })
	})
	for _, l := range o.Lag {
		if l.State != delivery.StateCurrent || l.Through != 9 || l.FramesBehind != 0 {
			t.Fatalf("lag entry not zero: %+v", l)
		}
	}
	lag := adminLag(t, n)
	if !lag.Enabled || !lag.Converged || len(lag.Entries) != 2 || lag.Stopped != "" {
		t.Fatalf("admin lag: %+v", lag)
	}
	for _, e := range lag.Entries {
		if e.State != "CURRENT" || e.FramesBehind != 0 || e.BytesBehind != 0 || e.Through != 9 || e.OwedTail != 9 {
			t.Fatalf("admin lag entry not zero: %+v", e)
		}
	}
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	if _, on := n.DeliveryObservation(); !on {
		t.Fatal("observation lost at close")
	}
}

// A replica that is away while it is still owed frames is named
// disconnected and its lag is nonzero, so nothing reads as converged.
// CURRENT is a checkpoint fact, not liveness: a replica that goes away after
// reaching CURRENT, with nothing new owed, keeps reading CURRENT.
func TestAdminLagReportsOfflineReplica(t *testing.T) {
	f := newDeliveryFixture(t)
	f.held.append(3)
	away := f.replicas[id(3)]
	away.offline.Store(true)
	n := deliveryStart(t, f.options(t))
	waitObservation(t, n, func(o DeliveryObservation) bool { return disconnected(o, away.launch) && o.Passes >= 2 })
	lag := adminLag(t, n)
	if lag.Converged || !strings.Contains(strings.Join(lag.Disconnected, ","), away.launch.Node.String()) {
		t.Fatalf("admin lag: %+v", lag)
	}
	for _, e := range lag.Entries {
		if e.ReplicaNode == away.launch.Node.String() && (e.State == "CURRENT" || e.FramesBehind == 0) {
			t.Fatalf("offline replica reported current: %+v", e)
		}
	}
}

// A dial that hangs until its context ends is ended by the pass deadline:
// the sender records the replica disconnected and the pass finishes
// normally (Pass returns nil, so this is not the cut-pass path; see
// TestDeliveryCutPassRetries). The observation never waits for it, and
// Close ends the loop.
func TestDeliveryPassTimeoutBoundsHungPeer(t *testing.T) {
	f := newDeliveryFixture(t)
	f.held.append(2)
	release := make(chan struct{})
	opts := f.options(t)
	opts.PassTimeout = 20 * time.Millisecond
	opts.Dial = func(ctx context.Context, l record.Launch) (delivery.Peer, error) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-release:
			return nil, errOffline
		}
	}
	n := deliveryStart(t, opts)
	o := waitObservation(t, n, func(o DeliveryObservation) bool { return o.Passes >= 3 })
	if o.Converged || o.Stopped != nil {
		t.Fatalf("hung peers: %+v", o)
	}
	done := make(chan error, 1)
	go func() { done <- n.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("close blocked on a hung peer")
	}
	close(release)
}

// convergedNode starts a node over 5 held frames and waits until both
// replicas are CURRENT.
func convergedNode(t *testing.T, f *deliveryFixture, opts *DeliveryOptions) *Node {
	t.Helper()
	f.held.append(5)
	n := deliveryStart(t, opts)
	waitObservation(t, n, func(o DeliveryObservation) bool { return o.Converged })
	return n
}

// A local journal read failure (not a context error) stops the loop for
// good (fail closed): passes stop, Stopped is set, nothing reads as
// converged, and the admin lag says so.
func TestDeliveryLocalReadFailureStopsLoop(t *testing.T) {
	f := newDeliveryFixture(t)
	n := convergedNode(t, f, f.options(t))
	f.disk.seq.Store(6)
	f.disk.failRead.Store(true)
	f.held.append(1)
	o := waitObservation(t, n, func(o DeliveryObservation) bool { return o.Stopped != nil })
	if !errors.Is(o.Stopped, errInjected) || o.Converged {
		t.Fatalf("stopped loop: %+v", o)
	}
	time.Sleep(50 * time.Millisecond) // 50 intervals
	if later, _ := n.DeliveryObservation(); later.Passes != o.Passes {
		t.Fatalf("a stopped loop kept passing: %d -> %d", o.Passes, later.Passes)
	}
	lag := adminLag(t, n)
	if !strings.Contains(lag.Stopped, errInjected.Error()) || lag.Converged {
		t.Fatalf("admin lag of a stopped loop: %+v", lag)
	}
}

// A pass cut by its own deadline (here a local read blocked until the pass
// context ends) is retried: the loop keeps passing, never stops, never
// reads as converged and reports the cut; once the read unblocks it
// converges again. The deadline is generous, so that under -race only the
// blocked read hits it (review round 2: 10 ms cut the catch-up itself).
func TestDeliveryCutPassRetries(t *testing.T) {
	f := newDeliveryFixture(t)
	opts := f.options(t)
	opts.PassTimeout = 300 * time.Millisecond
	n := convergedNode(t, f, opts)
	f.disk.seq.Store(6)
	f.disk.blockRead.Store(true)
	f.held.append(1)
	o := waitObservation(t, n, func(o DeliveryObservation) bool { return o.CutPasses >= 3 })
	if o.Stopped != nil || o.Converged || !o.LastPassCut {
		t.Fatalf("cut passes: %+v", o)
	}
	lag := adminLag(t, n)
	if lag.Stopped != "" || lag.Converged || lag.CutPasses < 3 {
		t.Fatalf("admin lag after cut passes: %+v", lag)
	}
	f.disk.blockRead.Store(false)
	o = waitObservation(t, n, func(o DeliveryObservation) bool { return o.Converged })
	if o.LastPassCut || o.Lag[0].Through != 6 {
		t.Fatalf("not converged after unblocking: %+v", o)
	}
}

// The loop does not wait for an installed authority: it runs on an unready
// node, and the replicas and the transport authorizer enforce authority.
func TestDeliveryRunsWithoutInstalledAuthority(t *testing.T) {
	f := newDeliveryFixture(t)
	f.held.append(2)
	cfg, _ := setup(t)
	cfg.Replication = ReplicationConfig{Enabled: true, AuthorityFile: filepath.Join(t.TempDir(), "absent"), Delivery: f.options(t)}
	n, err := Start(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	if !errors.Is(n.Replication().Ready(), ErrNotReady) {
		t.Fatal("node ready without authority")
	}
	waitObservation(t, n, func(o DeliveryObservation) bool { return o.Converged })
}

// DeliveryObservation hands out copies: changing one never changes the next.
func TestDeliveryObservationIsACopy(t *testing.T) {
	f := newDeliveryFixture(t)
	f.replicas[id(4)].offline.Store(true)
	f.held.append(2)
	n := deliveryStart(t, f.options(t))
	o := waitObservation(t, n, func(o DeliveryObservation) bool { return len(o.Lag) == 2 && len(o.Disconnected) > 0 })
	o.Lag[0].State, o.Disconnected[0] = delivery.StateLost, record.Launch{}
	again, _ := n.DeliveryObservation()
	if again.Lag[0].State == delivery.StateLost || again.Disconnected[0] == (record.Launch{}) {
		t.Fatal("observation aliases the loop's state")
	}
}

// Every D6 state has its admin name; an unnamed one reads UNKNOWN, never
// CURRENT, and causes are named.
func TestAdminLagEntryNames(t *testing.T) {
	cases := map[delivery.State]string{
		delivery.StateUnknown: "UNKNOWN", delivery.StateBehind: "BEHIND", delivery.StateCurrent: "CURRENT",
		delivery.StateHole: "HOLE", delivery.StateConflict: "CONFLICT", delivery.StateLost: "LOST",
		delivery.StateUnavailable: "UNAVAILABLE", 0: "UNKNOWN", 99: "UNKNOWN",
	}
	for st, want := range cases {
		if got := adminLagEntry(delivery.Lag{State: st}).State; got != want {
			t.Fatalf("state %d: %s, want %s", st, got, want)
		}
	}
	e := adminLagEntry(delivery.Lag{State: delivery.StateBehind, Causes: []delivery.Cause{delivery.CauseCheckpointBlocked, 7}})
	if len(e.Causes) != 2 || e.Causes[0] != "CHECKPOINT_BLOCKED" || e.Causes[1] != "CAUSE_7" {
		t.Fatalf("causes: %v", e.Causes)
	}
}

// Close during a pass blocked in a local read ends the loop without
// recording a stop: a pass ended by Close is not a local failure.
func TestDeliveryCloseDuringPassIsNotAStop(t *testing.T) {
	f := newDeliveryFixture(t)
	f.disk.blocked = make(chan struct{}, 1)
	opts := f.options(t)
	opts.PassTimeout = time.Hour
	n := convergedNode(t, f, opts)
	f.disk.seq.Store(6)
	f.disk.blockRead.Store(true)
	f.held.append(1)
	<-f.disk.blocked // a pass is now blocked in the read
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	if o, _ := n.DeliveryObservation(); o.Stopped != nil {
		t.Fatalf("close recorded as a stop: %v", o.Stopped)
	}
}

// A held source whose own I/O fails with an error wrapping DeadlineExceeded
// while the pass deadline has not expired is a local failure, not a cut:
// the loop stops fail closed.
func TestDeliverySourceDeadlineErrorStopsLoop(t *testing.T) {
	f := newDeliveryFixture(t)
	n := convergedNode(t, f, f.options(t))
	f.disk.seq.Store(6)
	f.disk.failDeadline.Store(true)
	f.held.append(1)
	o := waitObservation(t, n, func(o DeliveryObservation) bool { return o.Stopped != nil })
	if !errors.Is(o.Stopped, context.DeadlineExceeded) || o.Converged || o.CutPasses != 0 {
		t.Fatalf("source deadline error: %+v", o)
	}
}

// PassTimeout zero bounds each pass by the interval: a read blocked from the
// first pass is cut about every interval, not held for a longer default.
func TestDeliveryDefaultPassTimeoutIsInterval(t *testing.T) {
	f := newDeliveryFixture(t)
	f.held.append(2)
	f.disk.seq.Store(1)
	f.disk.blockRead.Store(true)
	opts := f.options(t)
	opts.Interval, opts.PassTimeout = 50*time.Millisecond, 0
	n := deliveryStart(t, opts)
	o := waitObservation(t, n, func(o DeliveryObservation) bool { return o.CutPasses >= 2 })
	if o.Stopped != nil || o.Converged || !o.LastPassCut {
		t.Fatalf("default pass timeout: %+v", o)
	}
}
