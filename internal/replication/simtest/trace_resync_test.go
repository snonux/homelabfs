package simtest

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/vfs"
)

// D04 (docs/spec/Checkpoints.md "D04 and D05 simulation step lists", RC21):
// a replica r = B whose copies fell behind retention resynchronizes from a
// pinned closure checkpoint D captured from the world's committed view. r
// stages D in chunks from holders, is crashed at every staging and install
// boundary under each loss mode, resumes, installs (install-time seals,
// RESYNC anchors, root pointer) and replays the suffix through the ordinary
// receiver. Harness glue (no runtime exists yet): r runs on its own crashable
// simulator disk; frames reach r by direct Ingest instead of delivery; the
// policy frame is encoded at A's next position but not appended to A's
// ledger; the baseline artifact is synthetic bytes (no baseline producer
// exists, RC22 Meta). Steps 3-5, the old-run release of step 8, step 9's
// promotion and step 11 need RC20/W tasks; see Checkpoints.md "RC21
// implementation decisions".

var errCrash = errors.New("simtest: crash point")

// resyncFixture is one world, one receiver r = B on its own disk, and the
// pinned checkpoint(s) r resynchronizes from.
type resyncFixture struct {
	t     *testing.T
	w     *World
	ctx   context.Context
	disk  *vfs.Simulator
	r     *receiver.Receiver
	limit segment.OriginLimits
	// frames is every foreign stream's complete frame list at the last refresh.
	frames map[record.OriginStream][][]byte
	// pre is every copy's status before the install under test started.
	pre map[record.OriginStream]receiver.Status
}

// snapshot records every copy's status as the pre-install state.
func (f *resyncFixture) snapshot() {
	if err := f.r.Flush(f.ctx); err != nil {
		f.t.Fatal(err)
	}
	f.pre = map[record.OriginStream]receiver.Status{}
	for s := range f.frames {
		f.pre[s] = f.r.Status(s)
	}
}

// checkPreInstall: before the root pointer names D, no copy reports more
// than its pre-install Through or checkpoint, and the first suffix frame
// above D's cut is never appended.
func (f *resyncFixture) checkPreInstall(p *pinned) {
	f.t.Helper()
	for _, sc := range p.m.Sources {
		pre, ok := f.pre[sc.Stream]
		if !ok || sc.Through >= uint64(len(f.frames[sc.Stream])) {
			continue
		}
		rep, err := f.r.Ingest(f.ctx, sc.Stream.Origin, f.frames[sc.Stream][sc.Through])
		if err == nil && rep.Action == receiver.Appended {
			f.t.Fatalf("copy %s appended frame %d before the pointer names D", sc.Stream.Origin, sc.Through+1)
		}
		if err := f.r.Flush(f.ctx); err != nil {
			f.t.Fatal(err)
		}
		st := f.r.Status(sc.Stream)
		if st.Through != pre.Through || st.CheckpointThrough != pre.CheckpointThrough {
			f.t.Fatalf("copy %s status %+v before the pointer names D, pre-install %+v", sc.Stream.Origin, st, pre)
		}
	}
}

func newResyncFixture(t *testing.T, seed uint64, mode vfs.LossMode) *resyncFixture {
	t.Helper()
	ns := vfs.Lose
	if mode == vfs.Keep {
		ns = vfs.Keep
	}
	disk, err := vfs.NewSimulator(vfs.Config{Seed: seed, DataLoss: mode, NamespaceLoss: ns})
	if err != nil {
		t.Fatal(err)
	}
	f := &resyncFixture{t: t, w: New(t, seed), ctx: t.Context(), disk: disk, limit: segment.OriginLimits{Instance: segment.Limits{Segments: 3, Bytes: 1 << 20}, Instances: 256}}
	dir := "."
	for _, part := range strings.Split(segment.OriginDirectory(f.w.Stream(NodeB)), "/") {
		next := path.Join(dir, part)
		if err := disk.Mkdir(f.ctx, next, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			t.Fatal(err)
		}
		if err := disk.SyncDir(f.ctx, dir); err != nil {
			t.Fatal(err)
		}
		dir = next
	}
	f.open()
	return f
}

// open (re)opens r from durable state alone; a copy that fails to reopen
// fails the test.
func (f *resyncFixture) open() {
	f.t.Helper()
	f.openOn(f.disk)
}

// openOn opens r with its receiver on b, a view of the same disk.
func (f *resyncFixture) openOn(b segment.Backend) {
	f.t.Helper()
	own, err := segment.OpenRollingOriginSource(f.ctx, f.disk, f.w.Stream(NodeB), segment.OriginLimits{})
	if err != nil {
		f.t.Fatalf("own stream reopen: %v", err)
	}
	f.r, err = receiver.Open(f.ctx, receiver.Config{Backend: b, Self: f.w.Launch(NodeB), Authority: f.w.Authority, Volume: f.w.volume,
		Own: own, OwnStream: f.w.Stream(NodeB), CopyLimits: f.limit, Interval: time.Nanosecond, Now: time.Now})
	if err != nil {
		f.t.Fatalf("receiver reopen: %v", err)
	}
	for s := range f.frames {
		if st := f.r.Status(s); st.State != receiver.StateOK && st.State != 0 {
			f.t.Fatalf("copy %s reopened in state %d", s.Origin, st.State)
		}
	}
}

func (f *resyncFixture) crash() {
	f.disk.Crash()
	f.open()
}

func (f *resyncFixture) write(n Node, label string) {
	f.w.Submit(n, label, Intent{Kind: "write", Name: "f", Offset: 1, Data: []byte(label[:2])})
	f.w.Run()
}

// refresh reads every foreign stream's durable frames: A's synced ledger and
// each origin's source.
func (f *resyncFixture) refresh() {
	f.frames = map[record.OriginStream][][]byte{f.w.Stream(NodeA): f.w.A.Ledger.Frames()[:f.w.A.Ledger.Durable()]}
	for _, n := range []Node{NodeC, NodeD, NodeE} {
		cursor, err := f.w.O[n].Source.Cursor(f.ctx, nil)
		if err != nil {
			f.t.Fatal(err)
		}
		var out [][]byte
		for {
			raw, _, err := cursor.Next(f.ctx)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				f.t.Fatal(err)
			}
			out = append(out, raw)
		}
		f.frames[f.w.Stream(n)] = out
	}
}

// ingest feeds r frames from..to (1-based, inclusive) of s, forwarded by
// the origin itself.
func (f *resyncFixture) ingest(s record.OriginStream, from, to uint64) {
	f.t.Helper()
	for n := from; n <= to; n++ {
		rep, err := f.r.Ingest(f.ctx, s.Origin, f.frames[s][n-1])
		if err != nil || rep.Action != receiver.Appended {
			f.t.Fatalf("ingest %s/%d: %+v %v", s.Origin, n, rep, err)
		}
	}
	if err := f.r.Flush(f.ctx); err != nil {
		f.t.Fatal(err)
	}
}

// pinned is one captured closure checkpoint, its artifacts and the
// BASELINE_REQUIRED policy for r naming it.
type pinned struct {
	m        record.ClosureCheckpoint
	raw      []byte
	d        record.Hash
	baseline []byte
	policy   []byte
	ref      record.NormalRef
	inputs   closure.Inputs
}

// capture pins the committed view: K is A's selected cut, every stream its
// durable prefix; the baseline is two chunks of synthetic bytes.
func (f *resyncFixture) capture(label string) *pinned {
	f.t.Helper()
	f.refresh()
	sel := f.w.A.Store.Frontiers().Selected
	if sel == nil {
		f.t.Fatal("nothing selected")
	}
	v := closure.View{Authority: f.w.Authority, Cut: *sel}
	for _, n := range []Node{NodeA, NodeC, NodeD, NodeE} {
		v.Streams = append(v.Streams, closure.Stream{Stream: f.w.Stream(n), Anchor: 1, Frames: f.frames[f.w.Stream(n)]})
	}
	p := &pinned{baseline: make([]byte, int(record.ClosureChunkSize)+4096)}
	for i := range p.baseline {
		p.baseline[i] = byte(i*7) ^ label[0]
	}
	var table []byte
	for off := 0; off < len(p.baseline); off += int(record.ClosureChunkSize) {
		sum := sha256.Sum256(p.baseline[off:min(off+int(record.ClosureChunkSize), len(p.baseline))])
		table = append(table, sum[:]...)
	}
	base := record.ArtifactRef{Name: "baseline", Length: uint64(len(p.baseline)), SHA256: sha256.Sum256(p.baseline), ChunkSize: record.ClosureChunkSize, ChunkRoot: sha256.Sum256(table)}
	h := sha256.Sum256([]byte(label))
	meta := closure.Meta{Checkpoint: sim.UUID(f.w.Seed, "checkpoint/"+label), Baseline: base, Catalog: h, Payload: h, Ledgers: h}
	p.inputs = closure.Inputs{Authority: f.w.Authority, Required: []record.OriginStream{f.w.Stream(NodeD), f.w.Stream(NodeE)}}
	var err error
	if p.m, err = closure.Capture(v, meta); err != nil {
		f.t.Fatal(err)
	}
	if p.raw, err = record.EncodeClosureCheckpoint(p.m); err != nil {
		f.t.Fatal(err)
	}
	if p.d, err = record.ClosureCheckpointDigest(p.m); err != nil {
		f.t.Fatal(err)
	}
	return p
}

// policyFrame encodes a ReplicaPolicy at A's next position for replica.
func (f *resyncFixture) policyFrame(p *pinned, replica record.UUID, serial uint64, reason uint8, previous *record.NormalRef, creator record.Launch) ([]byte, record.NormalRef) {
	f.t.Helper()
	ahash, err := record.NormalAuthorityHash(f.w.Authority)
	if err != nil {
		f.t.Fatal(err)
	}
	pol := record.ReplicaPolicy{Authority: ahash, Volume: f.w.volume, Replica: replica, Serial: serial, Previous: previous, Policy: record.PolicyBaselineRequired,
		Reason: reason, Approval: sha256.Sum256([]byte("operator approval")), Checkpoint: &p.d}
	for _, sc := range p.m.Sources {
		if sc.Stream.Origin != f.w.machines[NodeB].id {
			pol.Suffix = append(pol.Suffix, record.StreamStart{Stream: sc.Stream, Start: sc.Through + 1})
		}
	}
	seq := f.w.A.Ledger.Next() + serial
	rec := record.NormalRecord{Stream: f.w.Stream(NodeA), Sequence: seq, Operation: sim.UUID(f.w.Seed, fmt.Sprintf("policy/%d/%d", serial, reason)), Creator: creator, Payload: pol}
	raw, err := record.EncodeNormal(rec)
	if err != nil {
		f.t.Fatal(err)
	}
	ref, err := record.NormalReference(raw)
	if err != nil {
		f.t.Fatal(err)
	}
	return raw, ref
}

func (f *resyncFixture) pin(label string) *pinned {
	p := f.capture(label)
	p.policy, p.ref = f.policyFrame(p, f.w.machines[NodeB].id, 1, record.PolicyReasonOperator, nil, f.w.Launch(NodeA))
	return p
}

// countingHolder serves D and fails the test if a chunk that was final and
// valid at the last restart is requested again. crashAt makes the holder
// fail mid-reply once at that chunk index.
type countingHolder struct {
	t         *testing.T
	h         *receiver.StageHolder
	forbidden map[string]bool
	crashAt   int
	fetched   int
}

func (c *countingHolder) Fetch(ctx context.Context, req receiver.StageRequest) ([]receiver.StageChunk, error) {
	if req.Part == receiver.PartChunk {
		key := fmt.Sprintf("%s/%d", req.Artifact, req.Index)
		if c.forbidden[key] {
			c.t.Fatalf("final valid chunk %s fetched again", key)
		}
		c.fetched++
		if c.crashAt >= 0 && int(req.Index) == c.crashAt {
			c.crashAt = -1
			return nil, errors.New("simtest: holder crashed mid-chunk")
		}
	}
	return c.h.Fetch(ctx, req)
}

func (f *resyncFixture) holders(p *pinned, crashAt int) (*countingHolder, *countingHolder) {
	f.t.Helper()
	h, err := receiver.NewStageHolder(p.raw, map[string][]byte{"baseline": p.baseline})
	if err != nil {
		f.t.Fatal(err)
	}
	flaky := &countingHolder{t: f.t, h: h, forbidden: map[string]bool{}, crashAt: crashAt}
	good := &countingHolder{t: f.t, h: h, forbidden: map[string]bool{}, crashAt: -1}
	return flaky, good
}

func (f *resyncFixture) stageDir(p *pinned) string {
	return receiver.StageDirectory(f.w.Authority.Cluster, f.w.volume, f.w.position().Generation, p.d)
}

// finals lists the final chunks present and valid-by-construction (a final
// name exists only with verified, synced bytes) in p's stage.
func (f *resyncFixture) finals(p *pinned) map[string]bool {
	out := map[string]bool{}
	for i := range 2 {
		name := fmt.Sprintf("%s/baseline/%020d.chunk", f.stageDir(p), i)
		if _, err := f.disk.Stat(f.ctx, name); err == nil {
			out[fmt.Sprintf("baseline/%d", i)] = true
		}
	}
	return out
}

func (f *resyncFixture) resync(p *pinned, holders ...receiver.StageSource) receiver.Resync {
	return receiver.Resync{Policy: p.policy, Inputs: p.inputs, Holders: holders}
}

// owed is every foreign stream's current tail.
func (f *resyncFixture) owed() map[record.OriginStream]uint64 {
	out := map[record.OriginStream]uint64{}
	for s, frames := range f.frames {
		out[s] = uint64(len(frames))
	}
	return out
}

func (f *resyncFixture) phase(p *pinned) receiver.Phase {
	f.t.Helper()
	ph, err := f.r.ResyncPhase(f.ctx, f.resync(p), f.owed())
	if err != nil && !errors.Is(err, receiver.ErrStagingBlocked) {
		f.t.Fatalf("phase: %v", err)
	}
	return ph
}

// behind runs the D04 step 1-2 workload: r holds a prefix of every foreign
// stream, then is partitioned while the workload continues; D is captured
// and the workload continues after it, so a suffix is owed above D.
func (f *resyncFixture) behind() *pinned {
	f.t.Helper()
	for i, n := range []Node{NodeC, NodeD, NodeE, NodeC, NodeD} {
		f.write(n, fmt.Sprintf("a%d", i))
	}
	f.refresh()
	for s, frames := range f.frames {
		f.ingest(s, 1, uint64(len(frames)/2))
	}
	for i, n := range []Node{NodeE, NodeC, NodeD} {
		f.write(n, fmt.Sprintf("b%d", i))
	}
	p := f.pin("D2")
	for i, n := range []Node{NodeD, NodeC} {
		f.write(n, fmt.Sprintf("c%d", i))
	}
	f.refresh()
	return p
}

// crashEverywhere drives AdvanceResync, crashing r at the first durable step
// it has not crashed at yet, until a run completes, so every staging and
// install boundary is crashed exactly once; it checks the D04 step 7
// invariants after every restart.
func (f *resyncFixture) crashEverywhere(p *pinned, flaky, good *countingHolder) int {
	f.t.Helper()
	stops := 0
	crashed := map[string]bool{}
	f.snapshot()
	for stop := 1; ; stop++ {
		rs := f.resync(p, flaky, good)
		rs.Failpoint = func(point string) error {
			if !crashed[point] {
				crashed[point] = true
				return errCrash
			}
			return nil
		}
		ph, err := f.r.AdvanceResync(f.ctx, rs)
		if err == nil {
			if ph != receiver.PhaseReplaying {
				f.t.Fatalf("completed install in phase %s", ph)
			}
			return stops
		}
		if !errors.Is(err, errCrash) && !errors.Is(err, receiver.ErrNoHolder) {
			f.t.Fatalf("stop %d: %s: %v", stop, ph, err)
		}
		stops++
		f.crash()
		f.checkRestart(p, flaky, good)
	}
}

// checkRestart: no partial stage visible, lag never CURRENT, every copy
// reopened (in open), and every final chunk becomes forbidden to re-fetch.
func (f *resyncFixture) checkRestart(p *pinned, holders ...*countingHolder) {
	f.t.Helper()
	ph := f.phase(p)
	d, installed, err := f.r.InstalledCheckpoint(f.ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	if installed && d == p.d && ph != receiver.PhaseReplaying {
		f.t.Fatalf("pointer names D in phase %s", ph)
	}
	if (!installed || d != p.d) && (ph == receiver.PhaseReplaying || ph == receiver.PhaseCurrent) {
		f.t.Fatalf("phase %s before the root pointer names D", ph)
	}
	if ph == receiver.PhaseCurrent || ph == receiver.PhaseStagingBlocked {
		f.t.Fatalf("phase %s during staging", ph)
	}
	if !installed || d != p.d {
		f.checkPreInstall(p)
	}
	for _, h := range holders {
		h.forbidden = f.finals(p)
	}
}

// replay ingests every foreign stream from r's anchored base to its tail and
// checks the phase stays REPLAYING until the last frame.
func (f *resyncFixture) replay(p *pinned) {
	f.t.Helper()
	if ph := f.phase(p); ph != receiver.PhaseReplaying {
		f.t.Fatalf("phase %s before replay", ph)
	}
	for s := range f.frames {
		f.ingest(s, f.r.Status(s).Through+1, uint64(len(f.frames[s])))
	}
	if ph := f.phase(p); ph != receiver.PhaseCurrent {
		f.t.Fatalf("phase %s after replay", ph)
	}
}

// final reads the committed view once and requires the last write's data
// and an oracle-legal history.
func (f *resyncFixture) final(last string) {
	f.t.Helper()
	if got := content(f.w.History.Read("final"), f.w.File()); !strings.HasPrefix(got[1:], last[:2]) {
		f.t.Fatalf("final file %q, want the last write %q at offset 1", got, last[:2])
	}
	linearizable(f.t, f.w)
}

// copyBackend maps origin-v3/ onto replica-v3/ to open r's copies directly.
type copyBackend struct{ segment.Backend }

func (b copyBackend) n(name string) string {
	if strings.HasPrefix(name, "origin-v3") {
		return "replica-v3" + strings.TrimPrefix(name, "origin-v3")
	}
	return name
}
func (b copyBackend) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	return b.Backend.Open(ctx, b.n(name), flag, perm)
}
func (b copyBackend) Stat(ctx context.Context, name string) (vfs.Info, error) {
	return b.Backend.Stat(ctx, b.n(name))
}
func (b copyBackend) OpenDir(ctx context.Context, name string) (vfs.Dir, error) {
	return b.Backend.OpenDir(ctx, b.n(name))
}
func (b copyBackend) SyncDir(ctx context.Context, name string) error {
	return b.Backend.SyncDir(ctx, b.n(name))
}

// anchors opens r's copy of s read-only and returns its anchors.
func (f *resyncFixture) anchors(s record.OriginStream) []segment.OriginAnchor {
	f.t.Helper()
	a, _ := f.anchorsAndLower(s)
	return a
}

// anchorsAndLower also returns the copy's sealed instances below the
// authoritative anchor.
func (f *resyncFixture) anchorsAndLower(s record.OriginStream) ([]segment.OriginAnchor, []segment.OriginInstance) {
	f.t.Helper()
	src, err := segment.OpenRollingOriginSource(f.ctx, copyBackend{f.disk}, s, f.limit)
	if err != nil {
		f.t.Fatalf("copy %s: %v", s.Origin, err)
	}
	return src.Anchors(), src.LowerInstances()
}

// checkAnchored: every copy that was behind D opens anchored at D's cut with
// the INTENT policy as basis.
func (f *resyncFixture) checkAnchored(p *pinned, basis record.NormalRef, behind map[record.OriginStream]uint64) {
	f.t.Helper()
	for _, sc := range p.m.Sources {
		if _, ok := f.frames[sc.Stream]; !ok {
			continue
		}
		a := f.anchors(sc.Stream)
		if behind[sc.Stream] >= sc.Through {
			continue
		}
		if len(a) == 0 {
			f.t.Fatalf("copy %s has no anchor: behind %d through %d status %+v", sc.Stream.Origin, behind[sc.Stream], sc.Through, f.r.Status(sc.Stream))
		}
		top := a[len(a)-1]
		if top.Basis != segment.AnchorResync || top.First != sc.Through+1 || top.Ref != basis || top.Checkpoint != p.d {
			f.t.Fatalf("copy %s anchors %+v, want RESYNC at %d", sc.Stream.Origin, a, sc.Through+1)
		}
	}
}

// checkBaseCheckpoints: after the pointer names D, every copy that was
// behind has its pre-install checkpoint replaced by one at D's cut naming
// the manifest's exact Last (Checkpoints.md "Receiver base").
func (f *resyncFixture) checkBaseCheckpoints(p *pinned, behind map[record.OriginStream]uint64) {
	f.t.Helper()
	for _, sc := range p.m.Sources {
		if _, ok := f.frames[sc.Stream]; !ok || behind[sc.Stream] >= sc.Through {
			continue
		}
		if st := f.r.Status(sc.Stream); !st.Pending || st.CheckpointThrough != behind[sc.Stream] {
			f.t.Fatalf("copy %s before re-assertion: %+v", sc.Stream.Origin, st)
		}
	}
	if err := f.r.Flush(f.ctx); err != nil {
		f.t.Fatal(err)
	}
	for _, sc := range p.m.Sources {
		if _, ok := f.frames[sc.Stream]; !ok || behind[sc.Stream] >= sc.Through {
			continue
		}
		rep, err := f.r.Need(f.ctx, sc.Stream)
		if err != nil {
			f.t.Fatal(err)
		}
		rec, err := record.DecodeNormal(rep.Checkpoint)
		if err != nil {
			f.t.Fatal(err)
		}
		fr := rec.Payload.(record.NormalFrontier)
		if fr.Durable != sc.Through || len(fr.Sources) != 1 || fr.Sources[0].Last != *sc.Last {
			f.t.Fatalf("copy %s checkpoint %+v, want %d at %+v", sc.Stream.Origin, fr, sc.Through, *sc.Last)
		}
	}
}

func (f *resyncFixture) throughs() map[record.OriginStream]uint64 {
	out := map[record.OriginStream]uint64{}
	for s := range f.frames {
		out[s] = f.r.Status(s).Through
	}
	return out
}

// TestTraceResyncD04 runs D04 steps 1, 2, 6, 7 and 8 (first half): crash r
// at every staging and install boundary under Lose, Keep and Tear, with a
// holder crashing mid-chunk, then replay to CURRENT. The world's history
// passes the concurrent oracle.
func TestTraceResyncD04(t *testing.T) {
	t.Parallel()
	for _, mode := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear} {
		t.Run(fmt.Sprintf("mode%d", mode), func(t *testing.T) {
			f := newResyncFixture(t, 3, mode)
			p := f.behind()
			before := f.throughs()
			if ph := f.phase(p); ph != receiver.PhaseResyncRequired {
				t.Fatalf("phase %s before staging", ph)
			}
			flaky, good := f.holders(p, 1)
			stops := f.crashEverywhere(p, flaky, good)
			t.Logf("crash points: %d", stops)
			if stops < 20 {
				t.Fatalf("only %d crash points exercised", stops)
			}
			if flaky.crashAt != -1 {
				t.Fatal("holder crash mid-chunk never exercised")
			}
			f.checkAnchored(p, p.ref, before)
			f.crash()
			f.checkBaseCheckpoints(p, before)
			f.replay(p)
			f.crash()
			if ph := f.phase(p); ph != receiver.PhaseCurrent {
				t.Fatalf("phase %s after replay and restart", ph)
			}
			for s, frames := range f.frames {
				if st := f.r.Status(s); st.Through != uint64(len(frames)) || st.State != receiver.StateOK {
					t.Fatalf("copy %s status %+v, tail %d", s.Origin, st, len(frames))
				}
			}
			f.checkAnchored(p, p.ref, before)
			f.final("c1")
		})
	}
}

// TestTraceResyncCorruptChunkBlocks: a present final chunk that no longer
// verifies blocks the stage (STAGING_BLOCKED); the file is preserved, never
// overwritten, and nothing is installed.
func TestTraceResyncCorruptChunkBlocks(t *testing.T) {
	t.Parallel()
	f := newResyncFixture(t, 5, vfs.Lose)
	p := f.behind()
	flaky, good := f.holders(p, -1)
	rs := f.resync(p, flaky, good)
	rs.Failpoint = func(point string) error {
		if point == "sync:"+fmt.Sprintf("%020d.chunk", 1) {
			return errCrash
		}
		return nil
	}
	if _, err := f.r.AdvanceResync(f.ctx, rs); !errors.Is(err, errCrash) {
		t.Fatalf("staging did not stop at chunk 1: %v", err)
	}
	name := fmt.Sprintf("%s/baseline/%020d.chunk", f.stageDir(p), 0)
	file, err := f.disk.Open(f.ctx, name, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteAt(f.ctx, []byte("rot"), 10); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(file.Sync(f.ctx), file.Close()); err != nil {
		t.Fatal(err)
	}
	ph, err := f.r.AdvanceResync(f.ctx, f.resync(p, good))
	if ph != receiver.PhaseStagingBlocked || !errors.Is(err, receiver.ErrStagingBlocked) {
		t.Fatalf("corrupt chunk: %s %v", ph, err)
	}
	if ph := f.phase(p); ph != receiver.PhaseStagingBlocked {
		t.Fatalf("derived phase %s", ph)
	}
	f.crash()
	if _, err := f.r.AdvanceResync(f.ctx, f.resync(p, good)); !errors.Is(err, receiver.ErrStagingBlocked) {
		t.Fatalf("blocked stage resumed: %v", err)
	}
	if _, ok, _ := f.r.InstalledCheckpoint(f.ctx); ok {
		t.Fatal("blocked stage installed")
	}
	got, err := f.disk.Stat(f.ctx, name)
	if err != nil || got.Size != int64(record.ClosureChunkSize) {
		t.Fatalf("corrupt chunk not preserved: %+v %v", got, err)
	}
}

// TestTraceResyncRefusals: policies that do not name r under the installed
// sequencer, a suffix that differs from the manifest, and a holder serving
// bytes that do not hash to D are refused before anything is staged.
func TestTraceResyncRefusals(t *testing.T) {
	t.Parallel()
	f := newResyncFixture(t, 8, vfs.Lose)
	p := f.behind()
	_, good := f.holders(p, -1)
	other, _ := f.policyFrame(p, f.w.machines[NodeC].id, 1, record.PolicyReasonOperator, nil, f.w.Launch(NodeA))
	stale := f.w.Launch(NodeA)
	stale.Incarnation = sim.UUID(f.w.Seed, "stale incarnation")
	notSeq, _ := f.policyFrame(p, f.w.machines[NodeB].id, 1, record.PolicyReasonOperator, nil, stale)
	for name, raw := range map[string][]byte{"other replica": other, "stale sequencer launch": notSeq} {
		rs := f.resync(p, good)
		rs.Policy = raw
		if _, err := f.r.AdvanceResync(f.ctx, rs); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	// A holder of another checkpoint serves a manifest that does not hash to D.
	q := f.pin("Dx")
	_, wrong := f.holders(q, -1)
	if _, err := f.r.AdvanceResync(f.ctx, f.resync(p, wrong)); !errors.Is(err, receiver.ErrNoHolder) {
		t.Fatalf("foreign manifest accepted: %v", err)
	}
	if _, err := f.disk.Stat(f.ctx, f.stageDir(p)+"/manifest"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("unverified manifest staged: %v", err)
	}
	// A suffix that differs from the manifest's cuts is refused (fresh r).
	f2 := newResyncFixture(t, 8, vfs.Lose)
	p2 := f2.behind()
	_, good2 := f2.holders(p2, -1)
	bad := *p2
	bad.m.Sources = append([]record.SourceCut(nil), p2.m.Sources...)
	for i := range bad.m.Sources {
		bad.m.Sources[i].Through++
	}
	bad.policy, _ = f2.policyFrame(&bad, f2.w.machines[NodeB].id, 1, record.PolicyReasonOperator, nil, f2.w.Launch(NodeA))
	if _, err := f2.r.AdvanceResync(f2.ctx, f2.resync(&bad, good2)); err == nil {
		t.Fatal("suffix mismatch accepted")
	}
	if _, ok, _ := f2.r.InstalledCheckpoint(f2.ctx); ok {
		t.Fatal("suffix mismatch installed")
	}
}

// TestTraceResyncReassertContinues (D04 step 9, receiver side): a new A's
// REASSERT of the policy (same serial and fields, naming the old frame)
// continues the stage; the RESYNC anchors keep the INTENT policy as basis.
func TestTraceResyncReassertContinues(t *testing.T) {
	t.Parallel()
	f := newResyncFixture(t, 13, vfs.Lose)
	p := f.behind()
	before := f.throughs()
	flaky, good := f.holders(p, -1)
	rs := f.resync(p, flaky, good)
	rs.Failpoint = func(point string) error {
		if point == "table:baseline" {
			return errCrash
		}
		return nil
	}
	if _, err := f.r.AdvanceResync(f.ctx, rs); !errors.Is(err, errCrash) {
		t.Fatalf("stop: %v", err)
	}
	f.crash()
	reassert := *p
	reassert.policy, _ = f.policyFrame(p, f.w.machines[NodeB].id, 1, record.PolicyReasonReassert, &p.ref, f.w.Launch(NodeA))
	if ph, err := f.r.AdvanceResync(f.ctx, f.resync(&reassert, good)); err != nil || ph != receiver.PhaseReplaying {
		t.Fatalf("reassert: %s %v", ph, err)
	}
	f.checkAnchored(p, p.ref, before)
	f.replay(&reassert)
}

// TestTraceResyncSuperseded (D04 step 10, first seed): after the install at
// D2 and before any frame above its anchors, a policy naming D3 installs
// again, crashing at every step; each new anchor is higher in index and
// first sequence, retries write no duplicate, and replay completes.
func TestTraceResyncSuperseded(t *testing.T) {
	t.Parallel()
	f := newResyncFixture(t, 21, vfs.Tear)
	p2 := f.behind()
	before := f.throughs()
	flaky, good := f.holders(p2, -1)
	if ph, err := f.r.AdvanceResync(f.ctx, f.resync(p2, flaky, good)); err != nil || ph != receiver.PhaseReplaying {
		t.Fatalf("install D2: %s %v", ph, err)
	}
	for i, n := range []Node{NodeC, NodeE} {
		f.write(n, fmt.Sprintf("d%d", i))
	}
	p3 := f.capture("D3")
	p3.policy, p3.ref = f.policyFrame(p3, f.w.machines[NodeB].id, 2, record.PolicyReasonOperator, &p2.ref, f.w.Launch(NodeA))
	f.write(NodeD, "e0")
	f.refresh()
	if ph := f.phase(p3); ph != receiver.PhaseResyncRequired {
		t.Fatalf("phase %s for D3", ph)
	}
	flaky3, good3 := f.holders(p3, 0)
	f.crashEverywhere(p3, flaky3, good3)
	f.checkAnchored(p3, p3.ref, before)
	for _, sc := range p3.m.Sources {
		if _, ok := f.frames[sc.Stream]; !ok {
			continue
		}
		a, lower := f.anchorsAndLower(sc.Stream)
		for i := 1; i < len(a); i++ {
			if a[i].Index <= a[i-1].Index || a[i].First <= a[i-1].First {
				t.Fatalf("copy %s anchors do not increase: %+v", sc.Stream.Origin, a)
			}
			// Step 10: index is exactly 1 + max(instance, anchor index) below it.
			top := a[i-1].Index
			for _, in := range lower {
				if uint64(in.Index) < a[i].Index {
					top = max(top, uint64(in.Index))
				}
			}
			if a[i].Index != top+1 {
				t.Fatalf("copy %s anchor %d index %d, want %d", sc.Stream.Origin, i, a[i].Index, top+1)
			}
		}
	}
	f.crash()
	f.replay(p3)
	f.final("e0")
}

// TestTraceResyncNoCoverageBeforePointer (review tz4 round 1, BLOCKING 1):
// crash after every copy has its RESYNC anchor but before the root pointer
// names D. Ingest of the first suffix frame is refused, Through and the
// receiver checkpoint stay at the pre-install state across a crash, and the
// phase stays INSTALLING; once the pointer names D the same frame appends.
func TestTraceResyncNoCoverageBeforePointer(t *testing.T) {
	t.Parallel()
	f := newResyncFixture(t, 34, vfs.Lose)
	p := f.behind()
	f.snapshot()
	flaky, good := f.holders(p, -1)
	rs := f.resync(p, flaky, good)
	rs.Failpoint = func(point string) error {
		if point == "tmp:ROOT" {
			return errCrash
		}
		return nil
	}
	if _, err := f.r.AdvanceResync(f.ctx, rs); !errors.Is(err, errCrash) {
		t.Fatalf("install did not stop before the pointer: %v", err)
	}
	f.crash()
	s := f.w.Stream(NodeC)
	var cut uint64
	for _, sc := range p.m.Sources {
		if sc.Stream == s {
			cut = sc.Through
		}
	}
	if _, err := f.r.Ingest(f.ctx, s.Origin, f.frames[s][cut]); !errors.Is(err, receiver.ErrResyncPending) {
		t.Fatalf("suffix frame %d before the pointer: %v", cut+1, err)
	}
	if err := f.r.Flush(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.crash()
	if st, pre := f.r.Status(s), f.pre[s]; st.Through != pre.Through || st.CheckpointThrough != pre.CheckpointThrough {
		t.Fatalf("status %+v before the pointer, pre-install %+v", st, pre)
	}
	if ph := f.phase(p); ph != receiver.PhaseInstalling {
		t.Fatalf("phase %s", ph)
	}
	if ph, err := f.r.AdvanceResync(f.ctx, f.resync(p, good)); err != nil || ph != receiver.PhaseReplaying {
		t.Fatalf("finish install: %s %v", ph, err)
	}
	if rep, err := f.r.Ingest(f.ctx, s.Origin, f.frames[s][cut]); err != nil || rep.Action != receiver.Appended {
		t.Fatalf("suffix frame after the pointer: %+v %v", rep, err)
	}
}
