package normalnode

import (
	"context"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The driver of E5: A has published a checkpoint of the closure on A's disk.
// B, which is not A, still has none, so B's pin holds. After the driver, B's
// own disk has that checkpoint and the pin of a copy that ends at the covered
// frame ends. Nothing is copied onto B's disk by the test except the frames
// catch-up would already have brought.

func TestTheResyncDriverPutsAsCheckpointOnBsDiskAndEndsThePin(t *testing.T) {
	w := newCoveredWorld(t, 366)
	a, b := w.nodes[roleA], w.nodes[roleB].r
	if b.local != w.authority.OwnerPartner {
		t.Fatal("node 1 is not B")
	}
	cuts, err := closureCuts(t.Context(), w.disk, w.authority)
	if err != nil {
		t.Fatal(err)
	}
	at := -1
	for i, c := range cuts {
		if c.Stream.Origin == a.launch.Node {
			at = i
		}
	}
	if at < 0 || cuts[at].Through == 0 {
		t.Fatalf("A's checkpoint does not cover A's own stream: %+v", cuts)
	}
	stream, covered := cuts[at].Stream, cuts[at].Through
	own := newStoreDisk(t, vfs.Config{})
	b.roles.cfg.runs, b.roles.cfg.Journals = &runsConfig{}, NewSharedJournals(own, trimLimits)
	if why, held := pinWhy(t, b, stream, covered); !held || !strings.Contains(why, "it covers frame 0") {
		t.Fatalf("before the driver B pins %v (%s)", held, why)
	}
	c := readyB(t, w, b, own)
	if err := writePoliciesOnA(t, w); err != nil {
		t.Fatalf("A's policy: %v", err)
	}
	copyJournalsTo(t, w, c.round.receiver)
	h, _, err := storeHolder(t.Context(), w.disk, w.authority)
	if err != nil || h == nil {
		t.Fatalf("A's holder: %v", err)
	}
	c.holders = []receiver.StageSource{h}
	requireResyncPolicy(t, c, stream, covered)
	if err := driveReplicaResync(t.Context(), c); err != nil {
		t.Fatalf("the driver: %v", err)
	}
	got, err := closureCuts(t.Context(), own, w.authority)
	if err != nil || len(got) == 0 {
		t.Fatalf("after the driver B's disk has the checkpoint: %+v, %v", got, err)
	}
	if why, held := pinWhy(t, b, stream, covered+9); held {
		t.Fatalf("B's disk has the checkpoint through frame %d, and the copy that ended there is pinned: %s", covered, why)
	}
}

func requireResyncPolicy(t *testing.T, c *CatchUp, stream record.OriginStream, covered uint64) {
	t.Helper()
	_, hash, _, _ := c.repl.installedAt()
	for _, test := range []struct {
		policy   replicaCapacity
		mismatch bool
	}{
		{replicaCapacity{}, false},
		{replicaCapacity{authority: hash}, false},
		{replicaCapacity{authority: record.Hash{9}, digest: record.Hash{1}}, false},
		{replicaCapacity{authority: hash, digest: record.Hash{2}}, true},
	} {
		c.roles.runs.capacity = test.policy
		err := driveReplicaResync(t.Context(), c)
		if (err != nil) != test.mismatch {
			t.Fatalf("policy %+v: %v", test.policy, err)
		}
		if _, held := pinWhy(t, c.repl, stream, covered); !held {
			t.Fatal("runs without a matching capacity policy released B's pin")
		}
	}
	c.roles.runs.capacity = replicaCapacity{authority: hash, digest: record.Hash{1}}
}

// Negative: without runs the driver writes nothing, and B's pin is unchanged.
func TestTheResyncDriverDoesNothingWithoutRuns(t *testing.T) {
	w := newCoveredWorld(t, 367)
	b := w.nodes[roleB].r
	own := newStoreDisk(t, vfs.Config{})
	b.roles.cfg.Journals = NewSharedJournals(own, trimLimits)
	if err := driveReplicaResync(t.Context(), bCatchUp(t, w, b, own)); err != nil {
		t.Fatal(err)
	}
	cuts, err := closureCuts(t.Context(), own, w.authority)
	if err != nil || len(cuts) != 0 {
		t.Fatalf("without runs B's disk has a checkpoint: %+v, %v", cuts, err)
	}
}

// A first checkpoint names no predecessor, and that round is not refused.
func TestAFirstCheckpointNeedsNoPredecessorOnDisk(t *testing.T) {
	w := newCoveredWorld(t, 369)
	h, m, err := storeHolder(t.Context(), w.disk, w.authority)
	if err != nil || h == nil {
		t.Fatal(err, h)
	}
	if m.Predecessor != nil {
		t.Fatal("the covered world's first checkpoint already names a predecessor")
	}
	d, err := record.ClosureCheckpointDigest(m)
	if err != nil {
		t.Fatal(err)
	}
	pred, err := predecessorFor(t.Context(), newStoreDisk(t, vfs.Config{}), w.authority, d, []receiver.StageSource{h})
	if err != nil || pred != nil {
		t.Fatalf("a first checkpoint has no predecessor: %v, %v", pred, err)
	}
}

// Negative: a named predecessor that this disk does not have refuses the round.
func TestTheResyncDriverRefusesAMissingPredecessor(t *testing.T) {
	w := newCoveredWorld(t, 370)
	_, m, err := storeHolder(t.Context(), w.disk, w.authority)
	if err != nil {
		t.Fatal(err)
	}
	missing := record.Hash{1}
	m.Predecessor = &missing
	raw, err := record.EncodeClosureCheckpoint(m)
	if err != nil {
		t.Fatal(err)
	}
	d, err := record.ClosureCheckpointDigest(m)
	if err != nil {
		t.Fatal(err)
	}
	h := manifestHolder{d: d, raw: raw}
	_, err = predecessorFor(t.Context(), newStoreDisk(t, vfs.Config{}), w.authority, d, []receiver.StageSource{h})
	if err == nil {
		t.Fatal("a named predecessor that this disk does not have was accepted")
	}
}

// manifestHolder serves one manifest and nothing else.
type manifestHolder struct {
	d   record.Hash
	raw []byte
}

func (h manifestHolder) Fetch(_ context.Context, req receiver.StageRequest) ([]receiver.StageChunk, error) {
	c := receiver.StageChunk{Checkpoint: req.Checkpoint, Part: req.Part, Artifact: req.Artifact, Index: req.Index, Code: receiver.StageNotHeld}
	if req.Checkpoint == h.d && req.Part == receiver.PartManifest && req.Artifact == "" && req.Index == 0 {
		c.Code, c.Length, c.Data = receiver.StageOK, uint64(len(h.raw)), h.raw
	}
	return []receiver.StageChunk{c}, nil
}

func pinWhy(t *testing.T, b *Replication, stream record.OriginStream, last uint64) (string, bool) {
	t.Helper()
	pins, err := b.partnerPins(t.Context(), stream, last)
	if err != nil || len(pins) > 1 {
		t.Fatalf("%+v, %v", pins, err)
	}
	if len(pins) == 0 {
		return "", false
	}
	return pins[0].ID, true
}

func bCatchUp(t *testing.T, w *coveredWorld, b *Replication, disk *gcDisk) *CatchUp {
	t.Helper()
	return &CatchUp{repl: b, journals: NewSharedJournals(disk, trimLimits), roles: b.roles.cfg, self: b.local}
}

func readyB(t *testing.T, w *coveredWorld, b *Replication, disk *gcDisk) *CatchUp {
	t.Helper()
	c := bCatchUp(t, w, b, disk)
	c.o.Space = roomy
	ctx := t.Context()
	ownStream := originStream(w.authority, b.local.Node, b.roles.cfg.Journal)
	if err := makeOriginDirectory(ctx, disk, ownStream); err != nil {
		t.Fatal(err)
	}
	src, err := segment.OpenRollingOriginSource(ctx, disk, ownStream, trimLimits)
	if err != nil {
		t.Fatal(err)
	}
	rcv, err := receiver.Open(ctx, receiver.Config{Backend: disk, Self: b.local, Authority: w.authority, Volume: w.authority.Volumes[0].Volume,
		Own: src, OwnStream: ownStream, OwnLimits: trimLimits, CopyLimits: trimLimits, Readback: &c.journals.installed})
	if err != nil {
		t.Fatal(err)
	}
	c.round = &catchUpRound{receiver: rcv, generation: 1, volume: w.authority.Volumes[0]}
	return c
}

func writePoliciesOnA(t *testing.T, w *coveredWorld) error {
	t.Helper()
	a := w.nodes[roleA]
	stream := originStream(w.authority, a.launch.Node, a.r.roles.cfg.Journal)
	src, err := segment.OpenOriginSource(t.Context(), w.disks[roleA], stream, segment.Limits{})
	if err != nil {
		return err
	}
	h, m, err := storeHolder(t.Context(), w.disk, w.authority)
	if err != nil || h == nil {
		return err
	}
	own := &SharedJournal{OriginSource: src, stream: stream}
	if err := appendMissingPolicies(t.Context(), own, new(policyScan), a.launch, w.authority, m, h.Checkpoint(), replicaCapacity{}); err == nil {
		t.Fatal("appended policies with no installed capacity policy")
	}
	return appendMissingPolicies(t.Context(), own, new(policyScan), a.launch, w.authority, m, h.Checkpoint(), replicaCapacity{authority: m.Authority, digest: record.Hash{1}})
}

func copyJournalsTo(t *testing.T, w *coveredWorld, rcv *receiver.Receiver) {
	t.Helper()
	copyJournalsFor(t, w, roleB, rcv)
}

// copyJournalsFor gives the receiver of node self the journals of the others.
func copyJournalsFor(t *testing.T, w *coveredWorld, self int, rcv *receiver.Receiver) {
	t.Helper()
	for i := range w.nodes {
		if i == self {
			continue
		}
		n := w.nodes[i]
		stream := originStream(w.authority, n.launch.Node, n.r.roles.cfg.Journal)
		src, err := segment.OpenOriginSource(t.Context(), w.disks[i], stream, segment.Limits{})
		if err != nil {
			t.Fatal(err)
		}
		cur, err := src.Cursor(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		for {
			frame, _, err := cur.Next(t.Context())
			if err != nil {
				break
			}
			if _, err := rcv.Ingest(t.Context(), n.launch.Node, frame); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestStageHolderServesThePublishedCheckpoint(t *testing.T) {
	w := newCoveredWorld(t, 368)
	h, m, err := storeHolder(t.Context(), w.disk, w.authority)
	if err != nil || h == nil {
		t.Fatal(err, h)
	}
	d, err := record.ClosureCheckpointDigest(m)
	if err != nil {
		t.Fatal(err)
	}
	got, err := fetchPart(context.Background(), h, d)
	if err != nil || len(got) == 0 {
		t.Fatalf("manifest: %d, %v", len(got), err)
	}
}
