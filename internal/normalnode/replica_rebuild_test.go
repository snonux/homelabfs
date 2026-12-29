package normalnode

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// rebuildWorld is a B that fell behind: A has a checkpoint, and B gets the
// frames of all journals and the policy, but no claim and no cut by hand.
type rebuildWorld struct {
	*coveredWorld
	b   *Replication
	own *gcDisk
	c   *CatchUp
}

func newRebuildWorld(t *testing.T, seed uint64, edit ...func(*RoleConfig)) *rebuildWorld {
	t.Helper()
	w := newCoveredWorld(t, seed, edit...)
	return &rebuildWorld{coveredWorld: w, b: w.nodes[roleB].r, own: newStoreDisk(t, vfs.Config{})}
}

// meets gives A and the node that rebuilds a new session, so that A's manifest names its cut now.
func (w *rebuildWorld) meets() {
	w.t.Helper()
	w.net.settle()
	for id, s := range w.b.sessions {
		if s.peer == w.authority.Sequencer {
			w.nodes[roleA].r.CloseSession(id)
			w.b.CloseSession(id)
		}
	}
	w.net.settle()
	w.net.open(roleA, w.role())
}

// role is the node that rebuilds: B, unless a test chose another.
func (w *rebuildWorld) role() int {
	return slices.IndexFunc(w.nodes[:], func(n *simNode) bool { return n.r == w.b })
}

// catchesUp brings B's disk to where the driver of a running catch-up brings
// it. Its writes are done: they are on the disk that it had until now, and the
// round reads them there. A appends no more behind the policy (writePoliciesOnA).
func (w *rebuildWorld) catchesUp(ended ...endedJournal) {
	t := w.t
	t.Helper()
	w.net.settle()
	if err := writePoliciesOnA(t, w.coveredWorld); err != nil {
		t.Fatal(err)
	}
	w.c = readyB(t, w.coveredWorld, w.b, w.own)
	stream := originStream(w.authority, w.b.local.Node, w.b.roles.cfg.Journal)
	src, err := segment.OpenOriginSource(t.Context(), w.disks[w.role()], stream, segment.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	w.c.round.own = &SharedJournal{OriginSource: src, stream: stream}
	for _, j := range ended {
		for _, frame := range j.frames {
			if _, err := w.c.round.receiver.Ingest(t.Context(), j.launch.Node, frame); err != nil {
				t.Fatal(err)
			}
		}
	}
	copyJournalsFor(t, w.coveredWorld, w.role(), w.c.round.receiver)
	_, hash, _, _ := w.b.installedAt()
	if w.b.roles.cfg.runs == nil {
		w.b.roles.cfg.runs = &runsConfig{}
	}
	w.b.roles.cfg.runs.capacity = replicaCapacity{authority: hash, digest: record.Hash{1}}
	h, _, err := storeHolder(t.Context(), w.disk, w.authority)
	if err != nil || h == nil {
		t.Fatal(h, err)
	}
	w.c.holders = []receiver.StageSource{h}
	if err := driveReplicaResync(t.Context(), w.c); err != nil {
		t.Fatal(err)
	}
}

func (w *rebuildWorld) settings() logicalview.Config {
	cfg := w.b.roles.cfg
	return logicalview.Config{Budget: viewBudget(w.t), Verifier: allowChecks{}, Limits: cfg.Limits, NamelessEnd: cfg.NamelessEnd}
}

// rebuilt wants B's view to have A's files and the claims of the slots from
// first through A's newest, each A's own but for the private intent.
func (w *rebuildWorld) rebuilt(first uint64) {
	t := w.t
	t.Helper()
	s, err := w.c.rebuildReplica(t.Context(), w.settings())
	if err != nil {
		t.Fatal(err)
	}
	w.sameAsA(s)
	want := bySlot(w.everyClaim())[first-1:]
	got := bySlot(s.Claims())
	if len(got) != len(want) || len(want) == 0 {
		t.Fatalf("%d claims, want %d", len(got), len(want))
	}
	for i := range got {
		x, y := got[i], want[i]
		if string(x.Stage.Intent) == string(y.Stage.Intent) || x.Digest == y.Digest {
			t.Fatal("wanted another intent than A's private one")
		}
		x.Stage.Intent, y.Stage.Intent = nil, nil
		if !reflect.DeepEqual(x.Stage, y.Stage) {
			t.Fatalf("stage of slot %d differs from A's:\n%+v\n%+v", y.Stage.Slot.Serial, x.Stage, y.Stage)
		}
		ex, ey := *x.Evidence, *y.Evidence
		ex.Digest, ey.Digest = record.Hash{}, record.Hash{}
		if !reflect.DeepEqual(ex, ey) {
			t.Fatalf("evidence of slot %d differs from A's:\n%+v\n%+v", y.Stage.Slot.Serial, ex, ey)
		}
	}
}

func (w *rebuildWorld) refuses(why string, want error) {
	w.t.Helper()
	view := w.settings()
	before := view.Budget.Usage()
	s, err := w.c.rebuildReplica(w.t.Context(), view)
	if s != nil || !errors.Is(err, want) || !strings.Contains(err.Error(), why) || view.Budget.Usage() != before {
		w.t.Fatalf("want %v (%s): %v", want, why, err)
	}
}

func TestRebuildReplicaFromItsOwnCopies(t *testing.T) {
	w := newRebuildWorld(t, 6801)
	w.writes(roleC, "after1")
	w.writes(roleB, "after2") // from B's own journal
	w.writes(roleC, "after3")
	w.meets()
	w.catchesUp()
	w.rebuilt(4)
}

func TestRebuildReplicaAcrossARestartOfC(t *testing.T) {
	w := newRebuildWorld(t, 6802)
	w.writes(roleC, "after1")
	was := w.restartsC(171)
	w.writes(roleC, "after2")
	w.meets()
	w.catchesUp(was)
	w.rebuilt(4)
}

// The session is older than the writes. B goes only as far as A told it,
// although its copies have more, and a write of B's own brings A's word.
func TestRebuildReplicaGoesNoFurtherThanAsWord(t *testing.T) {
	w := newRebuildWorld(t, 6803)
	w.meets()
	w.writes(roleC, "after1")
	w.catchesUp()
	s, err := w.c.rebuildReplica(t.Context(), w.settings())
	if err != nil {
		t.Fatal(err)
	}
	if end := s.Frontiers().Visible; end == nil || end.Slot.Serial != 3 || len(s.Claims()) != 0 {
		t.Fatal("B took a write as published without A's word", end)
	}
}

func TestRebuildReplicaTakesTheAnswerToItsOwnWrite(t *testing.T) {
	w := newRebuildWorld(t, 6804)
	w.meets()
	w.writes(roleC, "after1")
	w.writes(roleB, "after2")
	w.catchesUp()
	w.rebuilt(4)
}

func TestRebuildReplicaRefuses(t *testing.T) {
	w := newRebuildWorld(t, 6805)
	w.writes(roleC, "after1")
	w.writes(roleC, "after2")
	w.meets()
	w.catchesUp()
	capacity := w.b.roles.cfg.runs.capacity
	w.b.roles.cfg.runs.capacity = replicaCapacity{}
	w.refuses("no capacity policy", ErrNotReady)
	w.b.roles.cfg.runs.capacity = capacity
	view := w.settings()
	view.Limits.Claims = 1
	if s, err := w.c.rebuildReplica(t.Context(), view); s != nil || !errors.Is(err, logicalview.ErrFull) {
		t.Fatal("more publications than the view takes", err)
	}
	for id, s := range w.b.sessions {
		if s.peer == w.authority.Sequencer {
			w.b.CloseSession(id)
		}
	}
	w.refuses("no READY session with A", ErrNotReady)
}

// B's copy of C's journal ends before the last result.
func TestRebuildReplicaRefusesAShortCopy(t *testing.T) {
	w := newRebuildWorld(t, 6806)
	w.writes(roleC, "after1")
	w.meets()
	w.catchesUp()
	copies := w.c.round.receiver.Copies()
	h, err := newReplicaHistory(t.Context(), func(s record.OriginStream) (*segment.OriginSource, error) {
		if s.Origin == w.nodes[roleC].launch.Node {
			return nil, receiver.ErrCopyUnusable
		}
		return w.c.round.receiver.Copy(s)
	}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(copies) != 2 {
		t.Fatal("want the copies of A and C")
	}
	_, hash, _, _ := w.b.installedAt()
	_, m, _, err := receiver.InstalledManifest(t.Context(), w.own, w.authority)
	if err != nil {
		t.Fatal(err)
	}
	through, err := w.b.publishedBehind(hash, m.Cut)
	if err != nil {
		t.Fatal(err)
	}
	suffix, err := fsservice.ReplicaSuffix(m.Cut, through, 8, h)
	if err != nil {
		t.Fatal(err) // the certificates are in A's journal
	}
	policy, _, err := policyForSelf(t.Context(), w.c.round.receiver, w.authority, w.b.local.Node, w.b.roles.cfg.runs.capacity)
	if err != nil {
		t.Fatal(err)
	}
	view := w.settings()
	view.Authority = w.authority
	s, err := BootstrapReplica(t.Context(), w.c.round.receiver, receiver.RestoreInput{Policy: policy, View: view, Published: &suffix, Frames: h})
	if s != nil || !errors.Is(err, fsapi.Unavailable) || !errors.Is(h.failed, receiver.ErrCopyUnusable) {
		t.Fatal("rebuilt without C's journal", err, h.failed)
	}
}

// A B that missed A's first checkpoint takes the second one. Its manifest
// names the first, which only A still has.
func TestRebuildReplicaThatMissedACheckpoint(t *testing.T) {
	w := newRebuildWorld(t, 6807)
	w.again()
	w.fed(3)
	w.mustPass(w.p)
	stopProducer(t, w.p)
	w.writes(roleC, "after1")
	w.meets()
	_, m, err := storeHolder(t.Context(), w.disk, w.authority)
	if err != nil || m.Predecessor == nil || m.Cut.Slot.Serial != 6 {
		t.Fatal("want a second checkpoint", err)
	}
	w.catchesUp()
	w.rebuilt(7)
}

// The holder serves the predecessor's manifest and nothing else of it, and
// B refuses the checkpoint when no holder has that manifest.
func TestStageHolderServesOnlyTheNamedPredecessor(t *testing.T) {
	w := newRebuildWorld(t, 6808)
	first, _, err := storeHolder(t.Context(), w.disk, w.authority)
	if err != nil {
		t.Fatal(err)
	}
	w.again()
	w.fed(3)
	w.mustPass(w.p)
	stopProducer(t, w.p)
	h, m, err := storeHolder(t.Context(), w.disk, w.authority)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := receiver.FetchManifest(t.Context(), h, first.Checkpoint())
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []receiver.StagePart{receiver.PartTable, receiver.PartChunk} {
		got, err := h.Fetch(t.Context(), receiver.StageRequest{Checkpoint: first.Checkpoint(), Part: part, Artifact: m.Baseline.Name, Count: 1})
		if err != nil || len(got) != 1 || got[0].Code != receiver.StageNotHeld || len(got[0].Data) != 0 {
			t.Fatal("served an artifact of the predecessor", err)
		}
	}
	if err := first.KeepPredecessor(raw); err == nil {
		t.Fatal("a first checkpoint took a predecessor")
	}
	current, err := receiver.FetchManifest(t.Context(), h, h.Checkpoint())
	if err != nil {
		t.Fatal(err)
	}
	if err := h.KeepPredecessor(current); err == nil {
		t.Fatal("took a manifest that is not the named predecessor")
	}
	if got, err := receiver.FetchManifest(t.Context(), h, first.Checkpoint()); err != nil || !bytes.Equal(got, raw) {
		t.Fatal("a refused manifest replaced the predecessor", err)
	}
	without := &withoutManifest{h, first.Checkpoint()}
	empty := newStoreDisk(t, vfs.Config{})
	if _, err := predecessorFor(t.Context(), empty, w.authority, h.Checkpoint(), []receiver.StageSource{without}); !errors.Is(err, errNeedPredecessor) {
		t.Fatal(err)
	}
	if got, err := predecessorFor(t.Context(), empty, w.authority, h.Checkpoint(), []receiver.StageSource{without, h}); err != nil || got == nil {
		t.Fatal(got, err)
	}
}

type withoutManifest struct {
	receiver.StageSource
	d record.Hash
}

func (h *withoutManifest) Fetch(ctx context.Context, req receiver.StageRequest) ([]receiver.StageChunk, error) {
	if req.Checkpoint == h.d {
		return []receiver.StageChunk{{Checkpoint: req.Checkpoint, Part: req.Part, Artifact: req.Artifact, Index: req.Index, Code: receiver.StageNotHeld}}, nil
	}
	return h.StageSource.Fetch(ctx, req)
}

// withoutReceipt has every frame but the receipt of a result.
type withoutReceipt struct{ *replicaHistory }

func (h withoutReceipt) After(ref record.NormalRef, match func(record.NormalRecord) bool) ([]byte, bool) {
	if ref.Kind == record.NormalAcceptanceKind {
		return nil, false
	}
	return h.replicaHistory.After(ref, match)
}

func TestReplicaSuffixRefusesWhatDoesNotLeadToTheCut(t *testing.T) {
	w := newRebuildWorld(t, 6809)
	w.writes(roleC, "after1")
	w.writes(roleC, "after2")
	w.meets()
	w.catchesUp()
	h, err := newReplicaHistory(t.Context(), w.c.round.receiver.Copy, w.c.round.own, nil)
	if err != nil {
		t.Fatal(err)
	}
	claims := w.everyClaim()
	cut, through := claims[2].Evidence.Selected, claims[4].Evidence.Selected
	if _, err := fsservice.ReplicaSuffix(cut, through, 2, h); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(cut, through *record.SelectedRef){
		"another checkpoint":     func(cut, _ *record.SelectedRef) { cut.Certificate.SHA256[0] ^= 1 },
		"before the checkpoint":  func(cut, through *record.SelectedRef) { *cut, *through = *through, *cut },
		"another sequencer":      func(_, through *record.SelectedRef) { through.Slot.Sequencer.Incarnation[0] ^= 1 },
		"a slot of another cert": func(_, through *record.SelectedRef) { through.Certificate = claims[3].Evidence.Selected.Certificate },
	} {
		t.Run(name, func(t *testing.T) {
			x, y := cut, through
			change(&x, &y)
			if _, err := fsservice.ReplicaSuffix(x, y, 2, h); !errors.Is(err, fsapi.Stale) {
				t.Fatal(err)
			}
		})
	}
	unknown := through
	unknown.Certificate.SHA256[0] ^= 1
	if _, err := fsservice.ReplicaSuffix(cut, unknown, 2, h); !errors.Is(err, fsapi.Unavailable) {
		t.Fatal("a certificate that this node does not hold", err)
	}
	suffix, err := fsservice.ReplicaSuffix(cut, through, 2, withoutReceipt{h})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := suffix.Next(t.Context(), 0, w.closureImage()); !errors.Is(err, fsapi.Unavailable) {
		t.Fatal("a result without its receipt", err)
	}
}

func (w *rebuildWorld) closureImage() storage.Image {
	w.t.Helper()
	view := w.closureOfA().view
	state, err := view.CheckpointState(w.t.Context(), *view.Frontiers().Visible)
	if err != nil {
		w.t.Fatal(err)
	}
	return state.Versions[0].Images[0].Image
}

// A replica that has the predecessor's stage asks nobody for it.
func TestPredecessorFromThisDisk(t *testing.T) {
	w := newRebuildWorld(t, 6810)
	w.meets()
	w.catchesUp()
	_, first, _, err := receiver.InstalledManifest(t.Context(), w.own, w.authority)
	if err != nil {
		t.Fatal(err)
	}
	d, err := record.ClosureCheckpointDigest(first)
	if err != nil {
		t.Fatal(err)
	}
	next := first
	next.Predecessor = &d
	got, err := predecessorOf(t.Context(), w.own, w.authority, next, nil)
	if err != nil || got == nil || !reflect.DeepEqual(*got, first) {
		t.Fatal(got, err)
	}
	if _, err := predecessorOf(t.Context(), newStoreDisk(t, vfs.Config{}), w.authority, next, nil); !errors.Is(err, errNeedPredecessor) {
		t.Fatal(err)
	}
	w.c.self = w.authority.Sequencer
	w.refuses("no replica of another node", ErrNotReady)
}
