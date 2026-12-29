package normalnode

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Independent review of the bulk connections, the resync beside the steps and the
// remembered policies.

// Between ordinary daemons: every node writes, while fetches of B and C use and open the
// connections to A, and somebody ends connections and sessions at random moments. All
// frames arrive, no copy gets a conflict, and no reader is left.
func TestReviewPart4DeliveryBesideFetchesAndEnds(t *testing.T) {
	before := bulkWatchers()
	c := newCatchUpWorld(t, 7841)
	c.openAll()
	a := c.w.nodes[roleA].launch
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var fetched, ends atomic.Int32
	for _, m := range []int{roleB, roleC} {
		h := &bulkHolder{c: c.svc[m], peer: a}
		for i := range 3 {
			wg.Go(func() {
				for n := 0; ; n++ {
					select {
					case <-stop:
						return
					default:
					}
					ctx, cancel := context.WithTimeout(context.Background(), time.Duration(1+(n*7+i)%40)*time.Millisecond)
					if _, err := h.Fetch(ctx, manifestRequest()); err == nil {
						fetched.Add(1)
					}
					cancel()
				}
			})
		}
		wg.Go(func() {
			for n := 0; ; n++ {
				select {
				case <-stop:
					return
				case <-time.After(time.Duration(3+n%17) * time.Millisecond):
				}
				if p := c.svc[m].transport.peerTo(a.Node); p != nil {
					_ = p.conn.Close() // as if A had ended it
					ends.Add(1)
				}
			}
		})
	}
	const rounds, each = 12, 5
	for range rounds {
		for m := range c.svc {
			c.write(m, each)
		}
		for range 15 {
			c.tick()
		}
	}
	close(stop)
	wg.Wait()
	want := uint64(rounds * each)
	c.until("every frame everywhere", func() bool {
		for from := range c.svc {
			for to := range c.svc {
				if from != to && c.through(from, to) < want {
					return false
				}
			}
		}
		return true
	})
	if fetched.Load() == 0 || ends.Load() == 0 {
		t.Fatalf("%d fetches, %d ends: nothing was tried", fetched.Load(), ends.Load())
	}
	for m := range c.svc {
		if c.reported(m, "action ") || c.reported(m, "conflict") {
			t.Fatalf("node %d says %q", m, c.reports[m])
		}
		if err := c.svc[m].Close(); err != nil {
			t.Fatal(err)
		}
	}
	c.await("the end of every reader", func() bool { return bulkWatchers() <= before })
}

// A fetch hangs in its dial. The Sender's dial to the same node ends with its own
// deadline, the end of the fetch frees the turn, and the next dial gets a connection.
func TestReviewPart4AHangingDialHoldsNobodyForLong(t *testing.T) {
	n := newCatchUpNet(t, 7842)
	n.open(roleB, roleA)
	attachCatchUp(n, roleA, false)
	attachCatchUp(n, roleB, false)
	tr, to := n.tr[roleB], n.w.nodes[roleA].launch
	dial, hangs := tr.dialer, make(chan struct{})
	var once atomic.Bool
	tr.dialer = func(ctx context.Context, peer fsapi.UUID) (*transport.Conn, error) {
		if once.CompareAndSwap(false, true) {
			close(hangs)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return dial(ctx, peer)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := (&bulkHolder{c: tr.catchUp, peer: to}).Fetch(ctx, manifestRequest())
		done <- err
	}()
	<-hangs
	short, end := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer end()
	if _, err := tr.dial(short, to); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("the Sender's dial: %v", err)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	dialRole(t, n, roleB, roleA)
}

// rootDisk counts the reads of installed artifacts, and fails the next ones.
type rootDisk struct {
	*gcDisk
	fail  atomic.Int32
	reads atomic.Int32
}

func (d *rootDisk) Open(ctx context.Context, name string, flags int, mode fs.FileMode) (vfs.File, error) {
	if flags == os.O_RDONLY && strings.HasPrefix(path.Base(path.Dir(name)), "root-") {
		d.reads.Add(1)
		if d.fail.Add(-1) >= 0 {
			return nil, errInjected
		}
	}
	return d.gcDisk.Open(ctx, name, flags, mode)
}

// readyRootWorld is a B with A's journals and policy, before its first resync.
func readyRootWorld(t *testing.T, seed uint64) (*coveredWorld, *CatchUp, *rootDisk) {
	t.Helper()
	w, b, own, _, _ := review4m5PinWorld(t, seed)
	if err := writePoliciesOnA(t, w); err != nil {
		t.Fatal(err)
	}
	c := readyB(t, w, b, own)
	d := &rootDisk{gcDisk: own}
	stream := originStream(w.authority, b.local.Node, b.roles.cfg.Journal)
	src, err := segment.OpenRollingOriginSource(t.Context(), d, stream, trimLimits)
	if err != nil {
		t.Fatal(err)
	}
	rcv, err := receiver.Open(t.Context(), receiver.Config{Backend: d, Self: b.local, Authority: w.authority, Volume: w.authority.Volumes[0].Volume,
		Own: src, OwnStream: stream, OwnLimits: trimLimits, CopyLimits: trimLimits})
	if err != nil {
		t.Fatal(err)
	}
	c.round.receiver = rcv
	copyJournalsTo(t, w, rcv)
	_, hash, _, _ := b.installedAt()
	c.roles.runs.capacity = replicaCapacity{authority: hash, digest: record.Hash{1}}
	h, _, err := storeHolder(t.Context(), w.disk, w.authority)
	if err != nil || h == nil {
		t.Fatal(h, err)
	}
	c.holders = []receiver.StageSource{h}
	return w, c, d
}

// run is one whole run beside the steps.
func (c *CatchUp) reviewRun(ctx context.Context, a record.NormalAuthority) {
	r := c.round
	c.startResync(ctx, r, a)
	<-r.resync.done
}

// The readback of the installed checkpoint fails once, after ROOT is there. The driver has
// to finish that install in a later run of the same round. It does not: install closed A's
// copy, so policyForSelf finds no policy, and the run ends as a success before it asks for
// the installed checkpoint. (Older than this change: main fails too.)
func TestReviewPart4TheDriverFinishesAnInstallAfterAFailedReadback(t *testing.T) {
	w, c, d := readyRootWorld(t, 7843)
	var last error
	c.o.Report = func(op string, _ record.UUID, err error) { last = err }
	d.fail.Store(1)
	c.reviewRun(t.Context(), w.authority)
	if !errors.Is(last, errInjected) {
		t.Fatalf("the readback did not fail: %v", last)
	}
	for range 5 {
		c.reviewRun(t.Context(), w.authority)
	}
	if last != nil {
		t.Fatal(last)
	}
	cuts, err := receiver.InstalledCuts(t.Context(), d.gcDisk, w.authority)
	if err != nil || len(cuts) == 0 {
		t.Fatalf("no ROOT: %v, %v", cuts, err)
	}
	for _, cut := range cuts {
		if cut.Stream.Origin == c.self.Node || cut.Through == 0 {
			continue
		}
		if _, err := c.round.receiver.Copy(cut.Stream); err != nil {
			t.Errorf("after five more runs without a report nobody can read the copy of %s: %v", cut.Stream.Origin, err)
		}
		if st := c.round.receiver.Status(cut.Stream); st.Through < cut.Through {
			t.Errorf("the copy of %s is at %d, the installed checkpoint at %d", cut.Stream.Origin, st.Through, cut.Through)
		}
	}
}

// Once B has the checkpoint of its policy, how often is it read whole again?
func TestReviewPart4AQuietRunOfBReadsNoArtifact(t *testing.T) {
	w, c, d := readyRootWorld(t, 7844)
	var last error
	c.o.Report = func(_ string, _ record.UUID, err error) { last = err }
	c.reviewRun(t.Context(), w.authority)
	c.reviewRun(t.Context(), w.authority)
	if last != nil {
		t.Fatal(last)
	}
	d.reads.Store(0)
	c.reviewRun(t.Context(), w.authority)
	if n := d.reads.Load(); n != 0 {
		t.Fatalf("a run in which nothing changed opened %d installed artifacts", n)
	}
}

// The first try finds the checkpoint whole, but A's journal has no room for the policy. The
// store then loses its artifacts. The next try, within the minute, must not get as far as
// the append: with room by then it would name a checkpoint that A cannot serve.
func TestReviewPart4ADamageBetweenTheReadAndTheFirstPolicy(t *testing.T) {
	w := newPolicyStepWorld(t, 7845)
	for appendFiller(w.own, w.c.self) == nil {
	}
	if err := w.step(); !errors.Is(err, segment.ErrLimit) || len(w.policies()) != 0 {
		t.Fatalf("a full journal took %d policies, %v", len(w.policies()), err)
	}
	for name := range diskFiles(t, w.disk) {
		if strings.HasPrefix(path.Base(name), "artifact-") {
			if err := w.disk.Rename(t.Context(), name, name+".lost"); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := w.step(); err == nil || errors.Is(err, segment.ErrLimit) {
		t.Fatalf("A tried to write a policy for a checkpoint without artifacts: %v", err)
	}
}

// The end of a round comes after the last chunk, before the install changes a copy: no ROOT
// is written and nothing is reported, and the next run goes on from the stage.
func TestReviewPart4ACancelBeforeTheInstall(t *testing.T) {
	w, c, d := readyRootWorld(t, 7846)
	var last error
	c.o.Report = func(_ string, _ record.UUID, err error) { last = err }
	ready, goes := make(chan struct{}), make(chan struct{})
	asked := 0
	c.o.Space = func(ctx context.Context) (vfs.Space, error) {
		if asked++; asked == 1 {
			close(ready)
			<-goes
		}
		return roomy(ctx)
	}
	r := c.round
	c.startResync(t.Context(), r, w.authority)
	<-ready
	r.resync.cancel()
	close(goes)
	<-r.resync.done
	if cuts, err := receiver.InstalledCuts(t.Context(), d.gcDisk, w.authority); err != nil || len(cuts) != 0 {
		t.Fatalf("a cancelled run wrote ROOT: %v, %v", cuts, err)
	}
	if last != nil {
		t.Fatalf("a cancelled run reported %v", last)
	}
	c.reviewRun(t.Context(), w.authority)
	if cuts, err := receiver.InstalledCuts(t.Context(), d.gcDisk, w.authority); err != nil || len(cuts) == 0 || last != nil {
		t.Fatalf("the next run did not go on: %v, %v, %v", cuts, err, last)
	}
}

// A's copies of B's stream are full, and the connection ends then. A fetch opens the next
// one, on which A knows nothing of the full copy, and the Sender takes it over: with room
// again every frame comes.
func TestReviewPart4AFullCopyBesideAFetchsConnection(t *testing.T) {
	c := newCatchUpWorld(t, 7847)
	c.openAll()
	c.write(roleB, 3)
	c.until("B's first frames at A", func() bool { return c.through(roleB, roleA) >= 3 })
	var free atomic.Uint64
	setRoom(c.svc[roleA], newDiskRoom(func(context.Context) (vfs.Space, error) { return vfs.Space{Free: free.Load()}, nil }, simLimits))
	h := &bulkHolder{c: c.svc[roleB], peer: c.w.nodes[roleA].launch}
	for round := range 4 {
		c.write(roleB, 4)
		free.Store(0)
		for range 10 {
			c.tick()
		}
		if round == 0 && !c.reported(roleA, "not taken after") {
			t.Fatalf("A's copy is not full: %q", c.reports[roleA])
		}
		old := c.svc[roleB].transport.peerTo(h.peer.Node)
		if old != nil {
			_ = old.conn.Close()
		}
		c.await("a fetch", func() bool { _, err := h.Fetch(t.Context(), manifestRequest()); return err == nil })
		if p := c.svc[roleB].transport.peerTo(h.peer.Node); p == old {
			t.Fatal("the fetch opened none")
		}
		if round%2 == 0 {
			c.tick()
		}
		free.Store(1 << 40)
		want := uint64(3 + 4*(round+1))
		c.until("B's frames at A", func() bool { return c.through(roleB, roleA) >= want })
	}
}

// Many runs look for B's policy while A's frames arrive, some of them a newer policy.
func TestReviewPart4PolicyOfBBesideNewFrames(t *testing.T) {
	w := newPolicyReplica(t, 7848)
	a := w.nodes[roleA]
	stream := originStream(w.authority, a.launch.Node, a.r.roles.cfg.Journal)
	journal, err := segment.OpenOriginSource(t.Context(), w.disks[roleA], stream, segment.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	own := &SharedJournal{OriginSource: journal, stream: stream}
	h, m, err := storeHolder(t.Context(), w.disk, w.authority)
	if err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			var before uint64
			for {
				select {
				case <-stop:
					return
				default:
				}
				raw, _, err := w.c.resync.policyForSelf(t.Context(), w.c.round.receiver, w.authority, w.b.local.Node, w.b.roles.cfg.runs.capacity)
				if err != nil || raw == nil {
					t.Error("no policy", err)
					return
				}
				r, err := record.DecodeNormal(raw)
				if err != nil {
					t.Error(err)
					return
				}
				if n := r.Payload.(record.ReplicaPolicy).Serial; n < before {
					t.Errorf("policy %d after %d", n, before)
				} else {
					before = n
				}
			}
		})
	}
	latest := w.policy()
	for range 30 {
		ref, err := record.NormalReference(latest)
		if err != nil {
			t.Fatal(err)
		}
		r, err := record.DecodeNormal(latest)
		if err != nil {
			t.Fatal(err)
		}
		prev := policyAt{raw: latest, ref: ref, p: r.Payload.(record.ReplicaPolicy)}
		if latest, err = encodePolicy(own, a.launch, w.authority, m, h.Checkpoint(), w.b.local.Node, prev, record.Hash{1}); err != nil {
			t.Fatal(err)
		}
		if _, err := own.Append(t.Context(), latest); err != nil {
			t.Fatal(err)
		}
		w.ingests(latest)
		if string(w.policy()) != string(latest) {
			t.Fatal("not the latest policy")
		}
	}
	close(stop)
	wg.Wait()
}

// Second look. A run is cancelled at each place where the driver opens a file to read, with
// the copies closed by an install that stopped at ROOT: while it opens A's copy or C's, reads
// the stage, or reads the installed files back. The same receiver goes on, and nobody takes
// the cut for damage of the disk.
func TestReviewPart4ACancelAtEveryReadOfTheDriver(t *testing.T) {
	cut := 0
	for k := 1; ; k += 3 {
		w := newReadbackWorld(t, 7870)
		w.copyOfA()
		w.d.rename = func(to string) error {
			if path.Base(to) == "ROOT" {
				return errInjected
			}
			return nil
		}
		if err := w.drive(); !errors.Is(err, errInjected) {
			t.Fatal(err)
		}
		w.d.rename = nil
		ctx, cancel := context.WithCancel(t.Context())
		seen := 0
		at := ""
		w.d.open = func(name string) error {
			if seen++; seen == k {
				at = name
				cancel()
			}
			return ctx.Err()
		}
		err := driveReplicaResync(ctx, w.c)
		cancel()
		w.d.open = nil
		if at == "" {
			if err != nil {
				t.Fatal(err)
			}
			break
		}
		cut++
		if err := w.drive(); err != nil {
			t.Fatalf("read %d, %s: %v", k, at, err)
		}
		w.installed()
		w.freed()
		for name := range diskFiles(t, w.d.gcDisk) {
			if strings.HasPrefix(name, receiver.LostRoot+"/") {
				t.Fatalf("read %d, %s: the cut left the note %s", k, at, name)
			}
		}
	}
	if cut < 10 {
		t.Fatalf("only %d reads", cut)
	}
}

// The pin and the runs ask at once while the readback fails now and then. No credit comes
// before a whole readback, none is stale behind an error that lasts, and nothing races.
func TestReviewPart4PinAndRunsShareTheReadback(t *testing.T) {
	w, c, d := readyRootWorld(t, 7871)
	b := c.repl
	c.journals = NewSharedJournals(d, trimLimits)
	b.roles.cfg.Journals = c.journals
	stream := originStream(w.authority, b.local.Node, b.roles.cfg.Journal)
	src, err := segment.OpenRollingOriginSource(t.Context(), d, stream, trimLimits)
	if err != nil {
		t.Fatal(err)
	}
	c.round.receiver, err = receiver.Open(t.Context(), receiver.Config{Backend: d, Self: b.local, Authority: w.authority, Volume: w.authority.Volumes[0].Volume,
		Own: src, OwnStream: stream, OwnLimits: trimLimits, CopyLimits: trimLimits, Readback: &c.journals.installed})
	if err != nil {
		t.Fatal(err)
	}
	c.o.Report = func(string, record.UUID, error) {}
	const lasts = 1 << 20
	as := originStream(w.authority, w.authority.Sequencer.Node, w.nodes[roleA].r.roles.cfg.Journal)
	last := c.round.receiver.Status(as).Through
	d.fail.Store(lasts)
	c.reviewRun(t.Context(), w.authority) // ROOT is there and was never read back
	for round := range 6 {
		var wg sync.WaitGroup
		for range 3 {
			wg.Go(func() {
				for range 20 {
					if pins, err := b.partnerPins(t.Context(), as, last); round%2 == 0 && err == nil {
						t.Errorf("round %d: a credit without a readback: %v", round, pins)
						return
					}
				}
			})
		}
		for range 5 {
			c.reviewRun(t.Context(), w.authority)
		}
		wg.Wait()
		if round%2 == 0 {
			d.fail.Store(1) // one more error, then it reads
		} else {
			if pins, err := b.partnerPins(t.Context(), as, last); err != nil || len(pins) != 0 {
				t.Fatalf("round %d: %v, %v", round, pins, err)
			}
			d.fail.Store(lasts)
			if _, _, err := c.round.receiver.InstalledCheckpoint(t.Context()); err == nil {
				t.Fatal("no error")
			}
		}
	}
}
