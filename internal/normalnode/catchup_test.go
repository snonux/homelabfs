package normalnode

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// catchUpWorld runs the catch-up service of all three roles over real sockets.
// Its rounds step only in tick; the delivery loops run by themselves.
type catchUpWorld struct {
	*socketNet
	disks [roles]*gcDisk
	svc   [roles]*CatchUp // set under mu, which only acceptAt needs

	options  CatchUpOptions
	accepted [roles]chan *transport.Conn

	mu      sync.Mutex
	reports [roles][]string
}

var catchUpLimits = segment.OriginLimits{Instance: segment.Limits{Segments: 64, Bytes: 1 << 20}, Instances: 32}

func newCatchUpWorld(t *testing.T, seed uint64) *catchUpWorld {
	t.Helper()
	return newCatchUpWorldWith(t, seed, CatchUpOptions{Interval: time.Millisecond}, catchUpLimits, func(*catchUpWorld) {})
}

// silentNetwork is a network on which a connection may be silent for any time. An
// endpoint closes one that is silent for longer than its Timeout, and nothing in a
// catchUpWorld opens a session again: on a slow machine it would then wait for ever.
type silentNetwork struct{ transport.Network }

func (n silentNetwork) Listen(ctx context.Context, local netip.AddrPort) (net.Listener, error) {
	l, err := n.Network.Listen(ctx, local)
	if err != nil {
		return nil, err
	}
	return silentListener{l}, nil
}

func (n silentNetwork) Dial(ctx context.Context, local, remote netip.AddrPort) (net.Conn, error) {
	c, err := n.Network.Dial(ctx, local, remote)
	if err != nil {
		return nil, err
	}
	return silentConn{c}, nil
}

// anySilence is the edit of newSocketNetWith for a test in which nobody dials again.
func anySilence(_ int, c *transport.Config) {
	c.Network, c.Timeout = silentNetwork{c.Network}, time.Minute // the maximum
}

type silentListener struct{ net.Listener }

func (l silentListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return silentConn{c}, nil
}

type silentConn struct{ net.Conn }

// SetReadDeadline takes only a deadline that ends a read now, as a cancelled context
// sets it. One in the future is the limit on silence.
func (c silentConn) SetReadDeadline(at time.Time) error {
	if time.Until(at) > 0 {
		at = time.Time{}
	}
	return c.Conn.SetReadDeadline(at)
}

// newCatchUpWorldWith is newCatchUpWorld with o's intervals and retention.
// before runs once the authority is known and before any service looks at a disk.
func newCatchUpWorldWith(t *testing.T, seed uint64, o CatchUpOptions, limits segment.OriginLimits, before func(*catchUpWorld)) *catchUpWorld {
	t.Helper()
	c := &catchUpWorld{options: o}
	w, mem := newCarrierWorldWith(t, seed, true, func(m int, rc *RoleConfig) {
		sim, err := vfs.NewSimulator(vfs.Config{DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose})
		if err != nil {
			t.Fatal(err)
		}
		c.disks[m] = &gcDisk{faultDisk: &faultDisk{Simulator: sim}}
		c.disks[m].inTrim.Store(true) // every mutating step runs the hook
		rc.Journals = NewSharedJournals(c.disks[m], limits)
	})
	c.socketNet = newSocketNetOver(t, w, mem, true, anySilence)
	before(c)
	for m := range w.nodes {
		c.startService(m)
		t.Cleanup(func() { _ = c.svc[m].Close() })
		c.accepted[m] = make(chan *transport.Conn, 16)
		go c.acceptAt(m)
	}
	c.accept = func(ctx context.Context, y int) (*transport.Conn, error) {
		select {
		case conn := <-c.accepted[y]:
			return conn, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return c
}

// setRoom gives a service that already serves another write floor. The product sets the room
// before a service starts and never after (NewClient, into the RoleConfig that newCatchUp
// copies), so it reads it without a lock of its own. A frame that arrives reads it under the
// service's lock, from the goroutine of its connection; a test that changes it on a node that
// serves must hold that lock, or the two race.
func setRoom(svc *CatchUp, room *diskRoom) {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	svc.roles.room = room
}

// startService builds m's service, whose rounds the test steps.
func (c *catchUpWorld) startService(m int) {
	c.w.t.Helper()
	o := c.options
	o.Report = c.report(m)
	o.Dial = func(ctx context.Context, peer fsapi.UUID) (*transport.Conn, error) { return c.bulk(ctx, m, peer) }
	svc, err := newCatchUp(c.w.nodes[m].r, c.carriers[m], o)
	if err != nil {
		c.w.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	svc.cancel = cancel
	svc.run(ctx) // one step, then done: Close waits for it
	c.mu.Lock()
	defer c.mu.Unlock()
	c.svc[m] = svc
}

func (c *catchUpWorld) service(m int) *CatchUp {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.svc[m]
}

func (c *catchUpWorld) report(m int) func(string, record.UUID, error) {
	return func(op string, _ record.UUID, err error) {
		if err == nil {
			return
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		c.reports[m] = append(c.reports[m], op+": "+err.Error())
	}
}

func (c *catchUpWorld) reported(m int, part string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.ContainsFunc(c.reports[m], func(r string) bool { return strings.Contains(r, part) })
}

func (c *catchUpWorld) bulk(ctx context.Context, m int, peer fsapi.UUID) (*transport.Conn, error) {
	y := slices.IndexFunc(c.w.nodes[:], func(o *simNode) bool { return o.launch.Node == peer })
	addr, err := c.endpoints[y].Address()
	if err != nil {
		return nil, err
	}
	return c.endpoints[m].Dial(ctx, peer, addr, transport.Bulk)
}

// acceptAt gives m's bulk connections to its service and queues the others, as
// the daemon's accept loop does. It ends with the endpoint.
func (c *catchUpWorld) acceptAt(m int) {
	for {
		conn, err := c.endpoints[m].Accept(context.Background())
		if err != nil {
			return
		}
		if conn.Info().Class == transport.Bulk {
			c.service(m).Serve(conn)
			continue
		}
		c.accepted[m] <- conn
	}
}

func (c *catchUpWorld) openAll() {
	c.open(roleA, roleB)
	c.open(roleC, roleA)
	c.open(roleC, roleB)
}

func (c *catchUpWorld) tick() {
	for _, s := range c.svc {
		s.step(c.w.t.Context())
	}
	time.Sleep(time.Millisecond)
}

// until ticks until cond holds.
func (c *catchUpWorld) until(what string, cond func() bool) {
	c.w.t.Helper()
	c.await(what, func() bool { c.tick(); return cond() })
}

func (c *catchUpWorld) own(m int) *SharedJournal {
	c.w.t.Helper()
	n := c.w.nodes[m]
	j, err := n.r.roles.cfg.Journals.(*SharedJournals).Journal(c.w.t.Context(), originStream(c.w.authority, n.launch.Node, n.r.roles.cfg.Journal))
	if err != nil {
		c.w.t.Fatal(err)
	}
	return j
}

// write appends k owed frames to m's own stream.
func (c *catchUpWorld) write(m, k int) {
	c.w.t.Helper()
	j := c.own(m)
	for range k {
		err := j.Exclusive(c.w.t.Context(), func() error {
			_, err := j.Append(c.w.t.Context(), ownFrameOf(c.w.t, j.Stream(), j.Next(), c.w.nodes[m].launch))
			return err
		})
		if err != nil {
			c.w.t.Fatal(err)
		}
	}
}

// through is what m knows of the durable coverage of its own stream at to.
func (c *catchUpWorld) through(m, to int) uint64 {
	o, _ := c.svc[m].DeliveryObservation()
	i := slices.IndexFunc(o.Lag, func(l delivery.Lag) bool { return l.Replica == c.w.nodes[to].launch && l.Stream == c.own(m).Stream() })
	if i < 0 {
		return 0
	}
	return o.Lag[i].Through
}

// A failed sync in B's copy of C's stream ends that copy only; the next
// install opens it again and gets the rest.
func TestCatchUpFailedCopyAlone(t *testing.T) {
	c := newCatchUpWorld(t, 61)
	c.openAll()
	c.write(roleC, 2)
	c.until("C's first frames at B", func() bool { return c.through(roleC, roleB) >= 2 })
	failing := fmt.Sprintf("/%s/", c.w.nodes[roleC].launch.Node)
	fail := func(op string) error {
		if strings.HasPrefix(op, "syncdir replica-v3/") && strings.Contains(op, failing) {
			return errInjected
		}
		return nil
	}
	c.disks[roleB].step.Store(&fail)
	c.write(roleC, 3)
	c.until("the failure's report", func() bool { return c.reported(roleB, errInjected.Error()) })
	c.disks[roleB].step.Store(nil)
	c.write(roleA, 4)
	c.write(roleC, 1)
	c.until("the other streams", func() bool {
		return c.through(roleA, roleB) >= 4 && c.through(roleA, roleC) >= 4 && c.through(roleC, roleA) >= 6
	})
	if n := c.through(roleC, roleB); n >= 6 {
		t.Fatalf("a failed copy went on to %d", n)
	}
	c.w.install()
	for _, s := range c.svc {
		s.step(t.Context())
	}
	c.openAll()
	c.until("C's stream after the reinstall", func() bool { return c.through(roleC, roleB) >= 6 })
}

// A write into B's copy of C's stream is cut off (task 9d5, U1). The next install opens the
// copy again and says so, and C sends from the frame that was cut.
func TestCatchUpCopyCutShort(t *testing.T) {
	c := newCatchUpWorld(t, 62)
	c.openAll()
	c.write(roleC, 2)
	c.until("C's first frames at B", func() bool { return c.through(roleC, roleB) >= 2 })
	inCopy := fmt.Sprintf("/%s/", c.w.nodes[roleC].launch.Node)
	var next atomic.Bool
	cut := func(op string) error {
		if strings.HasPrefix(op, "create replica-v3/") && strings.Contains(op, inCopy) {
			next.Store(true)
		} else if op == "write" && next.Swap(false) {
			return errInjected // half of it is in the file
		}
		return nil
	}
	c.disks[roleB].step.Store(&cut)
	c.write(roleC, 3)
	c.until("the failure's report", func() bool { return c.reported(roleB, errInjected.Error()) })
	c.disks[roleB].step.Store(nil)
	c.w.install()
	for _, s := range c.svc {
		s.step(t.Context())
	}
	if !c.reported(roleB, "copy cut short: ") || !c.reported(roleB, "ended within frame 3, ") || !c.reported(roleB, "is in no receiver checkpoint of this node") || !c.reported(roleB, "kept as replica-v3/torn-evidence/") {
		t.Fatalf("B says %q", c.reports[roleB])
	}
	c.openAll()
	c.until("C's stream after the reinstall", func() bool { return c.through(roleC, roleB) >= 5 })
}

// The same for the seal of an instance: B's log names the seal, C's stream goes on, and
// each later start names what lies set aside, or that it cannot be listed (X3).
func TestCatchUpCutSeal(t *testing.T) {
	limits := segment.OriginLimits{Instance: segment.Limits{Segments: 8, Bytes: 1 << 20}, Instances: 32}
	c := newCatchUpWorldWith(t, 91, CatchUpOptions{Interval: time.Millisecond}, limits, func(*catchUpWorld) {})
	c.openAll()
	copied := func(n uint64) func() bool { // the checkpoints wait: these instances are small
		return func() bool { return c.svc[roleB].current().receiver.Status(c.own(roleC).Stream()).Through >= n }
	}
	c.write(roleC, 8)
	c.until("C's first instance at B", copied(8))
	inCopy := fmt.Sprintf("/%s/", c.w.nodes[roleC].launch.Node)
	var next atomic.Bool
	cut := func(op string) error {
		if strings.HasPrefix(op, "create replica-v3/") && strings.Contains(op, inCopy) && strings.HasSuffix(op, ".seal") {
			next.Store(true)
		} else if op == "write" && next.Swap(false) {
			return errInjected // half of it is in the file
		}
		return nil
	}
	c.disks[roleB].step.Store(&cut)
	c.write(roleC, 1)
	c.until("the failure's report", func() bool { return c.reported(roleB, errInjected.Error()) })
	c.disks[roleB].step.Store(nil)
	restart := func() {
		c.w.install()
		for _, s := range c.svc {
			s.step(t.Context())
		}
	}
	restart()
	if !c.reported(roleB, "copy cut short: ") || !c.reported(roleB, "within the seal behind frame 8, 40 bytes") || c.reported(roleB, "cut writes kept: ") {
		t.Fatalf("B says %q", c.reports[roleB])
	}
	c.openAll()
	c.until("C's stream after the reinstall", copied(9))
	restart()
	if !c.reported(roleB, "cut writes kept: ") || !c.reported(roleB, "1 ends of cut writes") {
		t.Fatalf("B says %q", c.reports[roleB])
	}
	c.disks[roleB].noEvidence.Store(true)
	restart()
	if !c.reported(roleB, "is unknown; the copy itself is open") || !copied(9)() {
		t.Fatalf("B says %q", c.reports[roleB])
	}
}

// Whatever step of B's disk fails, and with a crash after it: a checkpoint
// that another node got names only frames that B still has, and is itself still
// in B's own stream.
func TestCatchUpCheckpointsSurviveCrash(t *testing.T) {
	const steps = 40
	var hit atomic.Int64
	t.Run("steps", func(t *testing.T) {
		for k := range int64(steps) {
			t.Run(fmt.Sprint(k), func(t *testing.T) {
				t.Parallel()
				if checkpointAfterFault(t, k) {
					hit.Add(1)
				}
			})
		}
	})
	if n := hit.Load(); !t.Failed() && n < 25 {
		t.Fatalf("only %d of %d steps were reached", n, steps)
	}
}

func checkpointAfterFault(t *testing.T, k int64) (hit bool) {
	c := newCatchUpWorld(t, uint64(100+k))
	c.openAll()
	c.write(roleC, 1)
	c.until("C's first frame at B", func() bool { return c.through(roleC, roleB) >= 1 })
	var seen atomic.Int64
	step := func(string) error {
		if seen.Add(1) == k+1 {
			return errInjected
		}
		return nil
	}
	c.disks[roleB].step.Store(&step)
	c.write(roleC, 4)
	c.until("the fault or the frames", func() bool { return seen.Load() > k || c.through(roleC, roleB) >= 5 })
	for range 20 {
		c.tick()
	}
	hit = seen.Load() > k
	b, stream := c.w.nodes[roleB].launch, c.own(roleC).Stream()
	frame := c.svc[roleC].transport.table.checkpoint(b, stream)
	own := originStream(c.w.authority, b.Node, c.w.nodes[roleB].r.roles.cfg.Journal)
	if err := c.svc[roleB].Close(); err != nil {
		t.Fatal(err)
	}
	c.disks[roleB].step.Store(nil)
	c.disks[roleB].Crash()
	c.keptAtB(own, stream, frame)
	return hit
}

// keptAtB opens B's disk after a crash: frame, B's checkpoint of stream that
// another node got, is in its own stream, and so is all it covers in the copy.
func (c *catchUpWorld) keptAtB(own, stream record.OriginStream, frame []byte) {
	t := c.w.t
	t.Helper()
	ref, err := record.NormalReference(frame)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewSharedJournals(c.disks[roleB], catchUpLimits).Journal(t.Context(), own)
	if err != nil {
		t.Fatalf("B's own stream does not open: %v", err)
	}
	if got, err := journal.Read(t.Context(), ref); err != nil || !slices.Equal(got, frame) {
		t.Fatalf("the crash took back checkpoint %d: %v", ref.Sequence, err)
	}
	r, err := receiver.Open(t.Context(), receiver.Config{Backend: c.disks[roleB], Self: record.Launch{Node: own.Origin, Incarnation: id(201)}, Authority: c.w.authority,
		Volume: stream.Volume, Own: journal.OriginSource, OwnStream: own, OwnLimits: catchUpLimits})
	if err != nil {
		t.Fatal(err)
	}
	st := r.Status(stream)
	if st.State != receiver.StateOK || st.Through < st.CheckpointThrough || st.Through < 1 {
		t.Fatalf("the crash took back a frame below a checkpoint: %+v", st)
	}
}
