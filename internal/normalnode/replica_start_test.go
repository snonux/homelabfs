package normalnode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// startWorld is a viewWorld whose A publishes checkpoints beside its clients and orders resyncs.
// All three nodes are live. By hand are the copies (fedOf), the passes of the producer and the
// replica's part of a resync.
type startWorld struct {
	*viewWorld
	p *checkpointer
	n int
}

func newStartWorld(t *testing.T, seed uint64) *startWorld {
	t.Helper()
	limits := simLimits
	limits.Ledger = 1000
	w, disks := overDisksLimited(t, seed, ClientOptions{ReadTimeout: time.Second, HolderWait: testHolderWait, Retirement: true}, limits)
	for _, n := range w.nodes {
		n.r.roles.cfg.Resync = true
	}
	s := &startWorld{viewWorld: overViews(t, w, disks)}
	s.p = w.producerAt(roleA, disks[roleA], 1)
	t.Cleanup(func() { stopProducer(t, s.p) })
	return s
}

// slots makes a slot for each origin, and notes A's digest at each.
func (w *startWorld) slots(origins ...int) (last uint64) {
	w.t.Helper()
	for _, o := range origins {
		w.n++
		w.writes(o, fmt.Sprint("file ", w.n))
		last = w.seen()
	}
	return last
}

// published lets A publish at its newest slot, and returns the checkpoint.
func (w *startWorld) published() closurestore.Checkpoint {
	w.t.Helper()
	w.net.settle()
	w.mustPass(w.p)
	at, ok, err := closurestore.ReadCurrentManifest(w.t.Context(), w.hook[roleA].Simulator, w.authority.Cluster, w.authority.Closure)
	if err != nil || !ok || len(w.want[at.Manifest.Cut.Slot.Serial]) == 0 {
		w.t.Fatal(ok, err)
	}
	return at
}

// ordered is an operator's request at A for B, which B's copy of A's journal has then. B can
// fetch A's checkpoint.
func (w *startWorld) ordered() policyAt {
	w.t.Helper()
	ctx, b := w.t.Context(), w.svc[roleB]
	if _, err := w.svc[roleA].RequestResync(ctx, w.volume(), w.nodes[roleB].launch.Node); err != nil {
		w.t.Fatal(err)
	}
	w.fedOf(roleB, roleA)
	at, ok, err := b.resync.newestForSelf(ctx, b.current().receiver, w.authority, b.self.Node)
	if err != nil || !ok || at.p.Policy != record.PolicyBaselineRequired {
		w.t.Fatal(ok, at.p, err)
	}
	h, err := localSource(ctx, w.hook[roleA].Simulator, w.authority)
	if err != nil {
		w.t.Fatal(err)
	}
	b.holders = []receiver.StageSource{h}
	return at
}

func (w *startWorld) installs(ctx context.Context, at policyAt) error {
	b := w.svc[roleB]
	return b.installFrom(ctx, b.current(), w.authority, at.raw, *at.p.Checkpoint)
}

// resynced has B fetch A's checkpoint, in place of what it lacks of C's journal, and A end that.
func (w *startWorld) resynced(at closurestore.Checkpoint) {
	w.t.Helper()
	if err := w.installs(w.t.Context(), w.ordered()); err != nil {
		w.t.Fatal(err)
	}
	c := w.own(roleC)
	if base := suffixBase(w.copyAtB(roleC).OriginSource); base <= 1 {
		w.t.Fatal("B's copy of C's journal still begins with its first frame")
	}
	for _, sc := range at.Manifest.Sources {
		if sc.Stream == c.Stream() {
			cur, err := c.Cursor(w.t.Context(), sc.Last)
			if err != nil {
				w.t.Fatal(err)
			}
			w.read[[2]int{roleB, roleC}] = cur
		}
	}
	w.completes()
}

// completes writes RESYNC_COMPLETE at A.
func (w *startWorld) completes() {
	w.t.Helper()
	a := w.svc[roleA]
	q, err := a.resyncAsk(w.volume(), w.nodes[roleB].launch.Node)
	if err == nil {
		_, err = a.appendPolicy(w.t.Context(), q, func(prev policyAt) (record.ReplicaPolicy, error) {
			p := nextPolicy(q, prev)
			p.Policy, p.Reason = record.PolicyIncremental, record.PolicyReasonResyncComplete
			p.Approval = resyncApproval(completeApproval, q.a, q.hash, q.replica, prev.ref.SHA256, p.Serial)
			return p, nil
		})
	}
	if err != nil {
		w.t.Fatal(err)
	}
}

func (w *startWorld) own(i int) *SharedJournal { return w.svc[i].current().own }

// copyAtB is B's copy of the journal of node i.
func (w *startWorld) copyAtB(i int) *SharedJournal {
	w.t.Helper()
	src, err := w.svc[roleB].current().receiver.Copy(w.own(i).Stream())
	if err != nil {
		w.t.Fatal(err)
	}
	return &SharedJournal{OriginSource: src}
}

// begun wants the inspection of node i at slot to have A's digest, and to say that it began at the
// checkpoint at, or nil for the empty volume.
func (w *startWorld) begun(i int, slot uint64, at *closurestore.Checkpoint) {
	w.t.Helper()
	time.Sleep(2 * time.Millisecond) // the interval of the receiver checkpoints
	if err := w.svc[i].current().flush(w.t.Context()); err != nil {
		w.t.Fatal(err)
	}
	got := w.inspects(i, slot, fmt.Sprintf("node %d, slot %d", i, slot))
	var want ReplicaInspection
	if at != nil {
		want.Checkpoint, want.CheckpointSlot = at.Digest, at.Manifest.Cut.Slot.Serial
	}
	if got.Checkpoint != want.Checkpoint || got.CheckpointSlot != want.CheckpointSlot || got.JournalReceived < got.Certificate.Sequence {
		w.t.Fatalf("node %d, slot %d: %+v, want the start %x at %d", i, slot, got, want.Checkpoint[:4], want.CheckpointSlot)
	}
	w.unused(i)
}

// again closes the service of B and starts it over its disk.
func (w *startWorld) again() {
	w.t.Helper()
	if err := w.svc[roleB].end(); err != nil {
		w.t.Fatal(err)
	}
	w.svc[roleB].journals.installed = receiver.InstalledReadback{}
	w.begins(roleB)
}

// B gave up frames of C for a checkpoint. It rebuilds each slot from that on, also behind what A
// wrote since, and says what it began with. A does the same from its own, and shows older slots
// from the empty volume. So does C, which has all frames.
func TestReplicaViewFromACheckpoint(t *testing.T) {
	w := newStartWorld(t, 7701)
	w.slots(roleC, roleB, roleC)
	first := w.published()
	w.resynced(first)
	w.begun(roleB, 3, &first) // the cut itself, whose certificate is before the policy
	w.slots(roleB, roleC)
	w.fed(roleB)
	w.fed(roleA)
	w.fed(roleC)
	for slot := uint64(3); slot <= 5; slot++ {
		w.begun(roleB, slot, &first)
		w.begun(roleA, slot, &first)
		w.begun(roleC, slot, nil)
	}
	w.begun(roleA, 2, nil)
	w.refuses(roleB, 2, errViewStart, "slot 2 is below the cut of the checkpoint that this node installed, slot 3")
	w.refuses(roleB, 6, errViewBehind, "")

	w.again()
	w.begun(roleB, 5, &first)

	// A second one, while B lacks frames of C again.
	w.slots(roleC, roleB)
	second := w.published()
	w.resynced(second)
	w.slots(roleC)
	w.fed(roleB)
	w.begun(roleB, 7, &second)
	w.begun(roleB, 8, &second)
	w.refuses(roleB, 5, errViewStart, "slot 7")

	// A drops the manifest of the one before it. B needs nobody for it.
	for range 3 {
		w.slots(roleB, roleC)
		w.published()
	}
	w.fed(roleB)
	w.svc[roleB].holders = nil
	w.begun(roleB, 14, &second)
	w.again()
	w.begun(roleB, 14, &second)
}

// flipped changes a byte of the file and returns what puts it back.
func (w *startWorld) flipped(i int, name string) func() {
	w.t.Helper()
	raw := diskFiles(w.t, w.hook[i].Simulator)[name]
	write := func(b byte) {
		f, err := w.hook[i].Simulator.Open(w.t.Context(), name, os.O_WRONLY, 0)
		if err == nil {
			_, err = f.WriteAt(w.t.Context(), []byte{b}, int64(len(raw)/2))
			err = errors.Join(err, f.Close())
		}
		if err != nil {
			w.t.Fatal(err)
		}
	}
	write(raw[len(raw)/2] ^ 1)
	return func() { write(raw[len(raw)/2]) }
}

// Each file that the view of B begins with, and each frame behind it, is damaged once. Then there
// is no digest, and afterwards there is one again.
func TestReplicaViewFromADamagedCheckpoint(t *testing.T) {
	w := newStartWorld(t, 7702)
	w.slots(roleC, roleB, roleC)
	first := w.published()
	w.resynced(first)
	w.slots(roleC, roleB)
	w.fed(roleB)
	w.begun(roleB, 5, &first)
	stage := fmt.Sprintf("/%x/", first.Digest)
	tried := map[string]int{}
	for name := range diskFiles(t, w.hook[roleB].Simulator) {
		var kind string
		switch {
		case strings.HasSuffix(name, "/"):
			continue
		case strings.Contains(name, "/root-"):
			kind = "installed"
		case strings.HasSuffix(name, "/ROOT"):
			kind = "pointer"
		case strings.HasSuffix(name, stage+"manifest"):
			kind = "manifest"
		case strings.HasPrefix(name, "replica-v3/") && strings.HasSuffix(name, ".hfsn"):
			kind = "frame"
		default:
			continue
		}
		tried[kind]++
		back := w.flipped(roleB, name)
		got, err := w.svc[roleB].InspectReplica(t.Context(), w.volume(), 5)
		if err == nil || got != (ReplicaInspection{}) {
			t.Errorf("%s was damaged: %+v, %v", name, got, err)
		}
		w.unused(roleB)
		back()
	}
	if tried["installed"] < 2 || tried["pointer"] != 1 || tried["manifest"] != 1 || tried["frame"] < 8 {
		t.Fatal("not everything was tried", tried)
	}
	w.begun(roleB, 5, &first)
	if err := receiver.MarkDoubt(t.Context(), w.hook[roleB].Simulator, "a test\n"); err != nil {
		t.Fatal(err)
	}
	w.refuses(roleB, 5, fsapi.Unavailable, "lost frames once")
}

// An install waits for a rebuild that began at the checkpoint before it, and that one shows what it
// began with. A run that waits ends with its context, so the end of a round does not wait for both.
func TestReplicaViewHoldsBackAnInstall(t *testing.T) {
	w := newStartWorld(t, 7703)
	w.slots(roleC, roleB, roleC)
	first := w.published()
	w.resynced(first)
	last := w.slots(roleC)
	w.fed(roleB)
	w.slots(roleC)
	second := w.published()
	order := w.ordered()

	reading, goOn := make(chan struct{}), make(chan struct{})
	var once sync.Once
	w.hook[roleB].checkpoints.set(func(name string) {
		if strings.Contains(name, "/root-") {
			once.Do(func() { close(reading); <-goOn })
		}
	})
	type answer struct {
		digest record.Hash
		cut    record.SelectedRef
		err    error
	}
	got := make(chan answer, 1)
	go func() {
		s, cut, from, err := w.svc[roleB].replicaViewFrom(t.Context(), last)
		if err != nil {
			got <- answer{err: err}
			return
		}
		got <- answer{from.digest, cut, s.Close()}
	}()
	<-reading
	short, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if err := w.installs(short, order); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("an install beside a rebuild", err)
	}
	installed := make(chan error, 1)
	go func() { installed <- w.installs(t.Context(), order) }()
	select {
	case err := <-installed:
		t.Fatal("an install did not wait for the rebuild", err)
	case <-time.After(20 * time.Millisecond):
	}
	close(goOn)
	// The install may come between the restore and the last look of the rebuild.
	if a := <-got; a.err == nil && (a.digest != first.Digest || a.cut.Slot.Serial != last) || a.err != nil && !errors.Is(a.err, ErrNotReady) {
		t.Fatalf("%+v", a)
	}
	if err := <-installed; err != nil {
		t.Fatal(err)
	}
	w.unused(roleB)
	w.hook[roleB].checkpoints.set(nil)
	w.begun(roleB, 5, &second)
}

// B has all frames and rebuilds from the empty volume. A checkpoint that is installed meanwhile
// ends that.
func TestReplicaViewFromTheEmptyVolumeEndsWithAnInstall(t *testing.T) {
	w := newStartWorld(t, 7704)
	w.slots(roleC, roleB, roleC)
	first := w.published()
	order := w.ordered()
	w.fed(roleB)
	w.begun(roleB, 3, nil)
	var once sync.Once
	w.hook[roleB].reads.set(func() {
		once.Do(func() {
			w.hook[roleB].reads.set(nil)
			if err := w.installs(t.Context(), order); err != nil {
				t.Error(err)
			}
		})
	})
	if s, _, err := w.svc[roleB].replicaView(t.Context(), 3); s != nil || !errors.Is(err, ErrNotReady) {
		t.Fatal("a view across an install", err)
	}
	w.unused(roleB)
	w.begun(roleB, 3, &first)
}

// A checkpoint is installed behind the rebuild, before the look at the journals, and cuts B's copy
// of C's. That is no fault of the disk: B is not ready, and the next try has the new start.
func TestReplicaViewReplacedBeforeTheJournalsAreRead(t *testing.T) {
	for _, before := range []bool{false, true} { // B began at a checkpoint, or at the empty volume
		w := newStartWorld(t, 7706)
		w.slots(roleC, roleB, roleC)
		if before {
			w.resynced(w.published())
		}
		w.fed(roleB)
		w.slots(roleC, roleB)
		second := w.published()
		order := w.ordered()
		b := w.svc[roleB]
		s, cut, from, err := b.replicaViewFrom(t.Context(), 3)
		if err != nil || (from != nil) != before {
			t.Fatal(from, err)
		}
		// Without an install the same error stays what it is.
		if err := b.unlessReplaced(t.Context(), b.current(), from, errViewStart); !errors.Is(err, errViewStart) {
			t.Error(err)
		}
		if err := w.installs(t.Context(), order); err != nil {
			t.Fatal(err)
		}
		if _, _, err := b.certified(t.Context(), b.current(), cut, from); !errors.Is(err, ErrNotReady) || errors.Is(err, errViewStart) || !strings.Contains(err.Error(), "another checkpoint was installed") {
			t.Errorf("before %v: %v", before, err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		w.unused(roleB)
		w.begun(roleB, 5, &second)
	}
}

// A publishes another checkpoint while it reads the one before, and the files of that one go. It
// begins again once, at the newer one, and then gives up.
func TestReplicaViewAtAWhileItPublishes(t *testing.T) {
	for moves := range 3 {
		w := newStartWorld(t, 7705)
		w.slots(roleC, roleB, roleC)
		first := w.published()
		last := w.slots(roleB)
		w.fed(roleA)
		left := moves
		var moved func(name string)
		moved = func(name string) {
			if left == 0 || !strings.Contains(name, "/artifact-") {
				return
			}
			left--
			w.hook[roleA].checkpoints.set(nil)
			if left == 0 && moves == 2 {
				w.slots(roleB)
			}
			w.published()
			if err := w.hook[roleA].Unlink(t.Context(), name); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Error(err)
			}
			w.hook[roleA].checkpoints.set(moved)
		}
		w.hook[roleA].checkpoints.set(moved)
		s, cut, from, err := w.svc[roleA].replicaViewFrom(t.Context(), last)
		w.hook[roleA].checkpoints.set(nil)
		if left != 0 {
			t.Fatal("no checkpoint was read")
		}
		if moves == 2 {
			if s != nil || !errors.Is(err, errViewMoved) || !errors.Is(err, fsapi.Unavailable) {
				t.Fatal(err)
			}
			w.unused(roleA)
			continue
		}
		if err != nil || cut.Slot.Serial != last || (from.digest == first.Digest) != (moves == 0) || from.digest != w.current() {
			t.Fatalf("%d moves: %+v, %v", moves, from, err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		w.unused(roleA)
	}
}

func (w *startWorld) current() record.Hash {
	at, _, err := closurestore.ReadCurrentManifest(w.t.Context(), w.hook[roleA].Simulator, w.authority.Cluster, w.authority.Closure)
	if err != nil {
		w.t.Fatal(err)
	}
	return at.Digest
}

// A view takes only so many writes behind its start, and the error says how many. The files of the
// start have a bound too.
func TestReplicaViewTooFarBehindItsStart(t *testing.T) {
	w := newStartWorld(t, 7706)
	w.slots(roleC, roleB, roleC)
	first := w.published()
	w.resynced(first)
	w.slots(roleC, roleB, roleC)
	w.fed(roleB)
	w.fed(roleC)
	for _, i := range []int{roleB, roleC} {
		w.nodes[i].r.roles.cfg.Limits.Claims = 2
		w.svc[i].views.budget = nil
	}
	w.refuses(roleB, 6, logicalview.ErrFull, "slot 6 is 3 writes behind the start of the view, the checkpoint at slot 3, and a view of this node takes 2")
	w.refuses(roleC, 6, logicalview.ErrFull, "slot 6 is 6 writes behind the start of the view, the empty volume")
	w.begun(roleB, 5, &first)
	w.nodes[roleB].r.roles.cfg.Limits = logicalview.Limits{MaxSnapshotBytes: 1, MaxClaimBytes: 1, Versions: 2, Claims: 1, Handles: 1, Readers: 1, Dependencies: 1, Identities: 1, Ledger: 1}
	w.refuses(roleB, 3, receiver.ErrStagingBlocked, "a file of the checkpoint has")
	if used := w.svc[roleB].views.budget.Usage().Used; used != (admission.Resources{}) {
		t.Fatal(used)
	}
}
