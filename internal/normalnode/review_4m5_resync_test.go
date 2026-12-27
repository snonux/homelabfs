package normalnode

import (
	"context"
	"os"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

const daemonMessageLimit = 1 << 20

// Pin release must wait for a durable gated root on B's disk. A policy on
// B's copy of A's stream, without the checkpoint bytes, frees nothing.
func TestReview4m5PinStaysUntilTheCheckpointIsOnBsDisk(t *testing.T) {
	w, b, own, stream, covered := review4m5PinWorld(t, 4501)
	if err := writePoliciesOnA(t, w); err != nil {
		t.Fatal(err)
	}
	c := readyB(t, w, b, own)
	copyJournalsTo(t, w, c.round.receiver)
	requireResyncPolicy(t, c, stream, covered)
	if err := driveReplicaResync(t.Context(), c); err == nil {
		cuts, _ := closureCuts(t.Context(), own, w.authority)
		if len(cuts) != 0 {
			t.Fatalf("without a holder B's disk has cuts %+v", cuts)
		}
	}
	if why, held := pinWhy(t, b, stream, covered); !held {
		t.Fatalf("B's pin ended without the checkpoint on B's disk (%s)", why)
	}
}

// A holder that serves the manifest and then refuses every chunk must not
// publish ROOT, and the pin must stay.
func TestReview4m5PinStaysWhenStagingStopsBeforeInstall(t *testing.T) {
	w, b, own, stream, covered := review4m5PinWorld(t, 4502)
	if err := writePoliciesOnA(t, w); err != nil {
		t.Fatal(err)
	}
	c := readyB(t, w, b, own)
	copyJournalsTo(t, w, c.round.receiver)
	requireResyncPolicy(t, c, stream, covered)
	h, _, err := storeHolder(t.Context(), w.disk, w.authority)
	if err != nil || h == nil {
		t.Fatal(err, h)
	}
	c.holders = []receiver.StageSource{manifestOnlyHolder{h}}
	if err := driveReplicaResync(t.Context(), c); err == nil {
		t.Fatal("staging that never got a chunk reported success")
	}
	cuts, err := closureCuts(t.Context(), own, w.authority)
	if err != nil || len(cuts) != 0 {
		t.Fatalf("ROOT published after a refused chunk: %+v, %v", cuts, err)
	}
	if why, held := pinWhy(t, b, stream, covered); !held {
		t.Fatalf("the pin ended after a refused chunk (%s)", why)
	}
}

func TestReview4m5NilHolderOnAnEmptyDisk(t *testing.T) {
	w := newCoveredWorld(t, 4503)
	empty := newStoreDisk(t, vfs.Config{})
	h, _, err := localHolder(t.Context(), empty, w.authority)
	if err != nil {
		t.Fatal(err)
	}
	if h != nil {
		t.Fatalf("empty disk holder is %#v, want a nil interface", h)
	}
	tr := &catchUpTransport{ctx: t.Context(), catchUp: &CatchUp{roles: RoleConfig{runs: &runsConfig{}}, journals: NewSharedJournals(empty, trimLimits), repl: w.nodes[roleA].r}}
	got := tr.holdStage(t.Context(), record.StageRequest{Checkpoint: record.Hash{1}, Part: 1, Count: 1})
	if len(got) != 1 || got[0].Code != receiver.StageNotHeld {
		t.Fatalf("empty disk served %+v", got)
	}
}

func TestReview4m5WithoutRunsHoldStageReturnsNotHeld(t *testing.T) {
	w := newCoveredWorld(t, 4504)
	h, m, err := storeHolder(t.Context(), w.disk, w.authority)
	if err != nil || h == nil {
		t.Fatal(err, h)
	}
	d, err := record.ClosureCheckpointDigest(m)
	if err != nil {
		t.Fatal(err)
	}
	tr := &catchUpTransport{ctx: t.Context(), catchUp: &CatchUp{roles: RoleConfig{}, journals: NewSharedJournals(w.disk, trimLimits), repl: w.nodes[roleA].r}}
	got := tr.holdStage(t.Context(), record.StageRequest{Checkpoint: d, Part: 1, Count: 1})
	if len(got) != 1 || got[0].Code != receiver.StageNotHeld {
		t.Fatalf("without runs the holder served %+v", got)
	}
}

func TestReview4m5CoveredWorldPartsAgainstTheDaemonLimit(t *testing.T) {
	w := newCoveredWorld(t, 4505)
	h, m, err := storeHolder(t.Context(), w.disk, w.authority)
	if err != nil || h == nil {
		t.Fatal(err, h)
	}
	d, err := record.ClosureCheckpointDigest(m)
	if err != nil {
		t.Fatal(err)
	}
	over := 0
	for _, ref := range append([]record.ArtifactRef{m.Baseline}, archiveArts(m)...) {
		if ref.Length+512 > daemonMessageLimit { // envelope and control header
			over++
			t.Logf("artifact %s length %d does not fit a 1 MiB daemon message", ref.Name, ref.Length)
		}
		n := (ref.Length + uint64(ref.ChunkSize) - 1) / uint64(ref.ChunkSize)
		for i := uint64(0); i < n; i++ {
			replies, err := h.Fetch(t.Context(), receiver.StageRequest{Checkpoint: d, Part: receiver.PartChunk, Artifact: ref.Name, Index: i, Count: 1})
			if err != nil || len(replies) != 1 {
				t.Fatalf("chunk %s/%d: %v %+v", ref.Name, i, err, replies)
			}
			if len(replies[0].Data)+512 > daemonMessageLimit {
				over++
			}
		}
	}
	if over > 0 {
		t.Fatalf("%d pieces of this covered world's checkpoint exceed the daemon's 1 MiB message", over)
	}
}

func TestReview4m5FetchPartRefusesAManifestPastTheStageBound(t *testing.T) {
	h := hugeManifestHolder{length: 64<<20 + 1}
	_, err := fetchPart(t.Context(), h, record.Hash{1})
	if err == nil {
		t.Fatal("fetchPart assembled a manifest larger than the receiver's 64 MiB stage bound")
	}
}

func TestReview4m5CatchUpStepSkipsResyncWhenNotPermitted(t *testing.T) {
	src := catchUpStepSource(t)
	if !strings.Contains(src, "Permitted(c.self) == 0") || !strings.Contains(src, "driveReplicaResync") {
		t.Fatal("catch-up step no longer shows the Permitted gate and the resync drive")
	}
	perm := strings.Index(src, "Permitted(c.self) == 0")
	drive := strings.Index(src, "driveReplicaResync")
	if perm < 0 || drive < 0 || perm > drive {
		t.Fatal("replica resync is not behind the Permitted==0 return")
	}
}

func review4m5PinWorld(t *testing.T, seed uint64) (*coveredWorld, *Replication, *gcDisk, record.OriginStream, uint64) {
	t.Helper()
	w := newCoveredWorld(t, seed)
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
	own := newStoreDisk(t, vfs.Config{})
	b.roles.cfg.runs, b.roles.cfg.Journals = &runsConfig{}, NewSharedJournals(own, trimLimits)
	if why, held := pinWhy(t, b, cuts[at].Stream, cuts[at].Through); !held {
		t.Fatalf("before any transfer B does not pin (%s)", why)
	}
	return w, b, own, cuts[at].Stream, cuts[at].Through
}

type manifestOnlyHolder struct{ inner receiver.StageSource }

func (h manifestOnlyHolder) Fetch(ctx context.Context, req receiver.StageRequest) ([]receiver.StageChunk, error) {
	if req.Part != receiver.PartManifest {
		return []receiver.StageChunk{{Checkpoint: req.Checkpoint, Part: req.Part, Artifact: req.Artifact, Index: req.Index, Code: receiver.StageNotHeld}}, nil
	}
	return h.inner.Fetch(ctx, req)
}

type hugeManifestHolder struct{ length uint64 }

func (h hugeManifestHolder) Fetch(_ context.Context, req receiver.StageRequest) ([]receiver.StageChunk, error) {
	off := req.Index * uint64(receiverChunk())
	if off >= h.length {
		return []receiver.StageChunk{{Checkpoint: req.Checkpoint, Part: req.Part, Index: req.Index, Length: h.length, Code: receiver.StageNotHeld}}, nil
	}
	n := receiverChunk()
	if remain := h.length - off; remain < uint64(n) {
		n = int(remain)
	}
	data := make([]byte, n)
	return []receiver.StageChunk{{Checkpoint: req.Checkpoint, Part: req.Part, Artifact: req.Artifact, Index: req.Index, Length: h.length, Code: receiver.StageOK, Data: data}}, nil
}

func receiverChunk() int { return 4_194_304 }

func catchUpStepSource(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("catchup.go")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
