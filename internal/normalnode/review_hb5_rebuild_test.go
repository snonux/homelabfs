package normalnode

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Independent review of the change that lets a lagging replica rebuild its view
// (rebuildReplica).

// reviewRebuildWorld is newRebuildWorld with other settings of the nodes.
func reviewRebuildWorld(t *testing.T, seed uint64, edit ...func(*RoleConfig)) *rebuildWorld {
	t.Helper()
	w := &coveredWorld{retireWorld: newRetireWorld(t, seed, 3, edit...)}
	w.disk = w.copies.disk
	w.again()
	w.c = w.copies.lifetime(151)
	w.fed(3)
	w.mustPass(w.p)
	stopProducer(t, w.p)
	w.root = closurestore.Root + "/" + w.authority.Cluster.String() + "/" + w.authority.Closure.String() + "/"
	return &rebuildWorld{coveredWorld: w, b: w.nodes[roleB].r, own: newStoreDisk(t, vfs.Config{})}
}

// F1. A's manifest names the newest cut of its published log, and the log has
// the cut before the view shows it (R20-2). So A can tell B of a slot that A
// does not show, and whose publication then fails and is taken back.
// toldPublished calls that cut published and says that it is never newer than
// A's; the rebuilt view is ahead of A's own.
//
// The slot has its certificate, so it cannot become another one. But a reader
// at B would see what A does not show yet.
func TestReviewRebuildFrontierAheadOfA(t *testing.T) {
	w := reviewRebuildWorld(t, 6901)
	cl := w.closureOfA()
	w.net.settle()
	for id, s := range w.b.sessions {
		if s.peer == w.authority.Sequencer {
			w.nodes[roleA].r.CloseSession(id)
			w.b.CloseSession(id)
		}
	}
	w.net.settle()
	read, err := cl.view.Begin(t.Context()) // A's publication waits for this reader
	if err != nil {
		t.Fatal(err)
	}
	r, err := w.create(roleC, "after1")
	if err != nil {
		t.Fatal(err)
	}
	session := w.ac
	w.until("A notes the cut", func() bool { cut, ok := cl.published.Newest(); return ok && cut.Slot.Serial == 4 })
	// B meets A now, while A's worker for C waits in the publication.
	w.net.open(roleA, roleB) // it settles, so the publication has failed by its end
	w.until("the failed publication", func() bool { return !w.nodes[roleA].r.SessionReady(session) })
	_, hash, _, _ := w.b.installedAt()
	told, err := w.b.toldPublished(hash)
	if err != nil {
		t.Fatal(err)
	}
	shown := cl.view.Frontiers().Visible
	if _, ok := cl.published.PublishedAt(4); ok || shown.Slot.Serial != 3 {
		t.Fatal("A published slot 4 after all")
	}
	if told == nil {
		t.Fatal("A named no cut")
	}
	if told.Slot.Serial > shown.Slot.Serial {
		t.Errorf("A told B that slot %d is published; A shows slot %d and its log took the other back", told.Slot.Serial, shown.Slot.Serial)
	}
	w.catchesUp()
	s, err := w.c.rebuildReplica(t.Context(), w.settings())
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Frontiers().Visible.Slot.Serial; got > shown.Slot.Serial {
		t.Errorf("B's view shows slot %d, A's slot %d", got, shown.Slot.Serial)
	}
	if err := read.Close(); err != nil {
		t.Fatal(err)
	}
	w.nodes[roleC].r.CloseSession(session)
	_ = w.code(r)
}

// Every kind of operation, by two nodes, and a DECLINE in between: each stage
// that B derives must be A's, though no digest of A is compared any more.
func TestReviewRebuildEveryOperation(t *testing.T) {
	bothEnds(t, func(t *testing.T, edit ...func(*RoleConfig)) {
		for seed := range uint64(6) {
			w := reviewRebuildWorld(t, 6910+seed, edit...)
			rng := rand.New(rand.NewPCG(seed, 7))
			root := w.rootOf(roleC)
			w.mkdir(roleC, root, "d")
			file := w.file(roleB, "f")
			w.does(roleC, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("hello")})
			w.does(roleB, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 2})
			w.does(roleC, fsapi.Command{Operation: fsapi.SymlinkOp, Parent: root, Name: "s", Data: []byte("f")})
			w.does(roleB, fsapi.Command{Operation: fsapi.LinkOp, Object: file, Destination: root, DestinationMount: w.authority.Volumes[0].Volume, NewName: "a"})
			w.does(roleC, w.renameOf(root, "s", root, "s2"))
			w.declines()
			for range 12 {
				i := []int{roleB, roleC}[rng.IntN(2)]
				w.callsAs(i, fsapi.Cred{}, w.rtg5bStep(rng, i, root))
			}
			w.does(roleB, unlinkOf(root, "s2"))
			w.meets()
			w.catchesUp()
			w.rebuilt(4)
		}
	})
}

// declines lets C withdraw a write whose grant is on its way.
func (w *rebuildWorld) declines() {
	w.t.Helper()
	r, resume := w.pausedWrite(roleC)
	o, _ := w.ofC()
	if _, err := o.Cancel(w.t.Context(), w.lastRequest(roleC).Operation); err != nil {
		w.t.Fatal(err)
	}
	resume()
	_ = w.code(r)
	w.net.settle()
	w.net.lose.set(nil)
	w.until("the slot ends", w.quiescent)
	claims := w.everyClaim()
	if last := claims[len(claims)-1]; !last.Evidence.NoEffect {
		w.t.Fatal("wanted a DECLINE")
	}
}

// F2. The predecessor's manifest is only an extra for a replica that missed a
// checkpoint. If its file is bad, A must still serve the current checkpoint to
// everybody else, and name it in its policies, as before the change.
func TestReviewRebuildBadPredecessorStopsTheHolder(t *testing.T) {
	w := reviewRebuildWorld(t, 6930)
	first, _, err := storeHolder(t.Context(), w.disk, w.authority)
	if err != nil {
		t.Fatal(err)
	}
	w.again()
	w.fed(3)
	w.mustPass(w.p)
	stopProducer(t, w.p)
	d := first.Checkpoint()
	f, err := w.disk.Open(t.Context(), w.root+"manifest-"+hex.EncodeToString(d[:]), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 1)
	if _, err := f.ReadAt(t.Context(), b, 100); err != nil && !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	b[0] ^= 1
	if _, err := f.WriteAt(t.Context(), b, 100); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	h, m, err := storeHolder(t.Context(), w.disk, w.authority)
	if err != nil || h == nil {
		t.Fatalf("one bad byte in the manifest of the checkpoint before: the current one, at slot %d, is not served: %v", m.Cut.Slot.Serial, err)
	}
}

// B asks for a checkpoint that its holder has replaced since. The holder still
// has its manifest, as a predecessor, but no artifact. Nothing of a stage may
// stay on B's disk.
func TestReviewRebuildHolderMovedOn(t *testing.T) {
	w := reviewRebuildWorld(t, 6940)
	first, m, err := storeHolder(t.Context(), w.disk, w.authority)
	if err != nil {
		t.Fatal(err)
	}
	w.again()
	w.fed(3)
	w.mustPass(w.p)
	stopProducer(t, w.p)
	w.net.settle()
	a := w.nodes[roleA]
	stream := originStream(w.authority, a.launch.Node, a.r.roles.cfg.Journal)
	src, err := segment.OpenOriginSource(t.Context(), w.disks[roleA], stream, segment.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if err := appendMissingPolicies(t.Context(), &SharedJournal{OriginSource: src, stream: stream}, new(policyScan), a.launch, w.authority, m, first.Checkpoint(),
		replicaCapacity{authority: m.Authority, digest: record.Hash{1}}); err != nil {
		t.Fatal(err)
	}
	w.c = readyB(t, w.coveredWorld, w.b, w.own)
	copyJournalsTo(t, w.coveredWorld, w.c.round.receiver)
	_, hash, _, _ := w.b.installedAt()
	w.b.roles.cfg.runs = &runsConfig{capacity: replicaCapacity{authority: hash, digest: record.Hash{1}}}
	h, _, err := storeHolder(t.Context(), w.disk, w.authority)
	if err != nil {
		t.Fatal(err)
	}
	w.c.holders = []receiver.StageSource{h}
	before := diskFiles(t, w.own)
	if err := driveReplicaResync(t.Context(), w.c); !errors.Is(err, receiver.ErrNoHolder) {
		t.Fatal(err)
	}
	for name := range diskFiles(t, w.own) {
		if _, ok := before[name]; !ok && !strings.Contains(name, "replica-v3") {
			t.Errorf("left %s", name)
		}
	}
}

// B asks for its own receipts and for A's word while writes run and B releases.
func TestReviewRebuildReadsBesideWrites(t *testing.T) {
	w := newReleasedWorld(t, 6950)
	b := w.nodes[roleB].r
	ctx, stop := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			for ctx.Err() == nil {
				for _, raw := range b.receiptsGiven(b.hash) {
					if _, err := record.NormalReference(raw); err != nil {
						t.Error(err)
					}
				}
				if _, err := b.toldPublished(b.hash); err != nil && !errors.Is(err, ErrNotReady) {
					t.Error(err)
				}
			}
		})
	}
	n := 0
	for i := range 4 {
		if s := w.asks(fmt.Sprint("own", i)).status(); !effect(s) {
			t.Fatalf("the write: %+v", s)
		}
		w.release()
		if got := len(b.receiptsGiven(b.hash)); got != n+3 {
			t.Fatalf("%d receipts behind write %d, want %d", got, i, n+3)
		}
		n += 3
	}
	stop()
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("a reader hangs")
	}
}

// A cancelled restore ends, frees its budget and gives nothing out.
func TestReviewRebuildCancelled(t *testing.T) {
	w := reviewRebuildWorld(t, 6960)
	w.writes(roleC, "after1")
	w.writes(roleC, "after2")
	w.meets()
	w.catchesUp()
	for n := 1; n < 400; n += 7 {
		view := w.settings()
		before := view.Budget.Usage()
		ctx := &countedContext{Context: t.Context(), left: n}
		s, err := w.c.rebuildReplica(ctx, view)
		if s != nil && err == nil && ctx.left > 0 {
			return
		}
		if s != nil || err == nil || view.Budget.Usage() != before {
			t.Fatalf("after %d looks: %v, %v", n, s != nil, err)
		}
	}
}

// countedContext is cancelled after left looks.
type countedContext struct {
	context.Context
	left int
}

func (c *countedContext) Err() error {
	if c.left--; c.left <= 0 {
		return context.Canceled
	}
	return nil
}
