package admit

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
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/rejoin"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/replication/simtest"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/vfs"
)

// E03, admission half: the peer stays recovery-only through a partial
// baseline and a partial suffix; an interrupted copy resumes from verified
// durable coverage; divergent old suffixes are quarantined first; staging
// is never published.

func newDisk(t *testing.T, seed uint64) *vfs.Simulator {
	t.Helper()
	disk, err := vfs.NewSimulator(vfs.Config{Seed: seed, DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose})
	if err != nil {
		t.Fatal(err)
	}
	return disk
}

// openPeer admits peerNew and opens its classified session.
func openPeer(t *testing.T, w *world) (*Peer, Admission) {
	t.Helper()
	a := w.admit(0x08, peerNew)
	return reopenPeer(t, w, a), a
}

func reopenPeer(t *testing.T, w *world, a Admission) *Peer {
	t.Helper()
	p, err := OpenPeer(peerConfig(peerNew), w.peerEvidence(), a.Grant.Grant)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Reclassify(t.Context(), nil, nil); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestE03AdmitPartialSuffix: frames arrive in order into the private stage;
// a gap, wrong bytes, zero payload or an unpinned frame is refused; after a
// crash the coverage is what is durable and verified, and the copy resumes
// there.
func TestE03AdmitPartialSuffix(t *testing.T) {
	w := newWorld(t)
	p, a := openPeer(t, w)
	disk := newDisk(t, 7)
	f2, p2 := pin(2)
	f3, p3 := pin(3)
	_, p4 := pin(4)
	ctx := t.Context()
	if _, err := p.OpenSuffix(ctx, disk, []em.RecordRef{p2, p4}); !errors.Is(err, ErrScope) {
		t.Fatalf("unpinned frame: %v", err)
	}
	s, err := p.OpenSuffix(ctx, disk, []em.RecordRef{p2, p3})
	if err != nil || s.Coverage() != 0 {
		t.Fatalf("open: %d %v", s.Coverage(), err)
	}
	wantErr(t, s.Accept(ctx, 1, f3), ErrGap)
	wantErr(t, s.Accept(ctx, 0, f3), ErrMismatch)
	wantErr(t, s.Accept(ctx, 0, nil), ErrMismatch)
	wantErr(t, s.Accept(ctx, 2, f3), ErrScope)
	if err := s.Accept(ctx, 0, f2); err != nil {
		t.Fatal(err)
	}
	if err := s.Accept(ctx, 0, f2); err != nil || s.Coverage() != 1 {
		t.Fatalf("duplicate: %d %v", s.Coverage(), err)
	}
	// Crash with frame 1 written but not yet durable: a torn temporary file.
	tmp := fmt.Sprintf("%s/%020d.frame.tmp", SuffixDirectory(id(1), a.Grant.Staging), 1)
	writeLoose(t, disk, tmp, f3[:2])
	disk.Crash()
	p = reopenPeer(t, w, a)
	s, err = p.OpenSuffix(ctx, disk, []em.RecordRef{p2, p3})
	if err != nil || s.Coverage() != 1 || s.Complete() {
		t.Fatalf("coverage after crash: %d %v", s.Coverage(), err)
	}
	if err := s.Accept(ctx, 1, f3); err != nil || !s.Complete() {
		t.Fatalf("resume: %v", err)
	}
	// The stage is private: nothing exists outside the gated tree.
	for _, root := range []string{"origin-v3", "replica-v3"} {
		if _, err := disk.Stat(ctx, root); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("suffix staging wrote %s: %v", root, err)
		}
	}
}

// TestE03AdmitSuffixAfterRevocation: a revoked session stages nothing
// more; what it staged stays on disk.
func TestE03AdmitSuffixAfterRevocation(t *testing.T) {
	w := newWorld(t)
	p, a := openPeer(t, w)
	disk := newDisk(t, 6)
	f2, p2 := pin(2)
	f3, p3 := pin(3)
	ctx := t.Context()
	s, err := p.OpenSuffix(ctx, disk, []em.RecordRef{p2, p3})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Accept(ctx, 0, f2); err != nil {
		t.Fatal(err)
	}
	if _, err := w.revoke(0x09, peerNew); err != nil {
		t.Fatal(err)
	}
	wantErr(t, p.Refresh(w.peerEvidence()), ErrRevoked)
	wantErr(t, s.Accept(ctx, 1, f3), ErrRevoked)
	_, err = p.OpenSuffix(ctx, disk, []em.RecordRef{p2, p3})
	wantErr(t, err, ErrRevoked)
	name := fmt.Sprintf("%s/%020d.frame", SuffixDirectory(id(1), a.Grant.Staging), 0)
	if _, err := disk.Stat(ctx, name); err != nil {
		t.Fatalf("staged frame gone after revocation: %v", err)
	}
}

// TestE03AdmitSuffixCorruptionBlocks: a present final file that no longer
// matches its pin is preserved and blocks the stage.
func TestE03AdmitSuffixCorruptionBlocks(t *testing.T) {
	w := newWorld(t)
	p, a := openPeer(t, w)
	disk := newDisk(t, 8)
	_, p2 := pin(2)
	if err := mkdirAll(t.Context(), disk, SuffixDirectory(id(1), a.Grant.Staging)); err != nil {
		t.Fatal(err)
	}
	writeLoose(t, disk, fmt.Sprintf("%s/%020d.frame", SuffixDirectory(id(1), a.Grant.Staging), 0), []byte("other"))
	_, err := p.OpenSuffix(t.Context(), disk, []em.RecordRef{p2})
	wantErr(t, err, ErrStagingBlocked)
}

func writeLoose(t *testing.T, disk *vfs.Simulator, name string, data []byte) {
	t.Helper()
	f, err := disk.Open(t.Context(), name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(t.Context(), data, 0); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(f.Sync(t.Context()), f.Close(), disk.SyncDir(t.Context(), path.Dir(name))); err != nil {
		t.Fatal(err)
	}
}

// oldLedger builds the peer's old local stream frame by frame.
type oldLedger struct {
	launch record.Launch
	frames []rejoin.Frame
}

func (l *oldLedger) stream() record.OriginStream {
	s := record.OriginStream{Epoch: 1, Origin: l.launch.Node, Journal: l.launch.Node}
	s.Cluster[0], s.Volume[0] = 0xC, 0xF
	return s
}

func (l *oldLedger) add(kind uint16, payload any) record.NormalRef {
	seq := uint64(len(l.frames)) + 1
	h := sha256.Sum256(fmt.Appendf(nil, "%x/%d/%d", l.launch.Node, seq, kind))
	ref := record.NormalRef{Stream: l.stream(), Sequence: seq, Creator: l.launch, Kind: kind, SHA256: record.Hash(h)}
	l.frames = append(l.frames, rejoin.Frame{Ref: ref, Payload: payload})
	return ref
}

func (l *oldLedger) grant(serial uint64) record.NormalRef {
	return l.add(record.NormalGrantKind, record.NormalGrant{Slot: record.OrderedSlot{Serial: serial}})
}

func (l *oldLedger) accept(g record.NormalRef) {
	l.add(record.NormalAcceptanceKind, record.MemoryAcceptance{Grant: g, Phase: 1})
}

func cutSlot(serial uint64, g record.NormalRef, commit bool) selection.Slot {
	s := selection.Slot{Serial: serial, Grant: g, Outcome: selection.OutcomeNoEffect}
	if commit {
		s.Outcome = selection.OutcomeCommit
	}
	return s
}

// TestE03AdmitDivergentSuffixQuarantinedFirst: the peer's old stream holds
// an acceptance of a slot the selected history resolved NO_EFFECT. The
// suffix is preserved before anything is staged, staging before
// classification is refused, and a CONFLICT quarantines the session.
func TestE03AdmitDivergentSuffixQuarantinedFirst(t *testing.T) {
	w := newWorld(t)
	a := w.admit(0x08, peerNew)
	p, err := OpenPeer(peerConfig(peerNew), w.peerEvidence(), a.Grant.Grant)
	if err != nil {
		t.Fatal(err)
	}
	disk := newDisk(t, 9)
	_, p2 := pin(2)
	_, err = p.OpenSuffix(t.Context(), disk, []em.RecordRef{p2})
	wantErr(t, err, ErrState)
	_, err = p.StageBaseline(t.Context(), nil, receiver.Resync{})
	wantErr(t, err, ErrState)

	l, m, _ := divergentLedger()
	plan := rejoin.Classify(l.stream(), l.frames, nil, m)
	if plan.Quarantined() || plan.From != 4 {
		t.Fatalf("plan from %d quarantined %v", plan.From, plan.Quarantined())
	}
	wantErr(t, p.Reclassify(t.Context(), []rejoin.Plan{plan}, nil), ErrState)
	var preserved []uint64
	failOnce := errInjected
	preserve := func(_ context.Context, pl rejoin.Plan) error {
		if err := failOnce; err != nil {
			failOnce = nil
			return err
		}
		preserved = append(preserved, pl.From)
		return nil
	}
	// A crash inside preservation leaves the session unclassified.
	wantErr(t, p.Reclassify(t.Context(), []rejoin.Plan{plan}, preserve), errInjected)
	_, err = p.OpenSuffix(t.Context(), disk, []em.RecordRef{p2})
	wantErr(t, err, ErrState)
	if err := p.Reclassify(t.Context(), []rejoin.Plan{plan}, preserve); err != nil {
		t.Fatal(err)
	}
	if len(preserved) != 1 || preserved[0] != 4 {
		t.Fatalf("preserved %v", preserved)
	}
	if _, err := p.OpenSuffix(t.Context(), disk, []em.RecordRef{p2}); err != nil {
		t.Fatal(err)
	}
}

// divergentLedger is the peer's old stream: slot 1 committed, slot 2
// resolved NO_EFFECT by the selected history, with the peer's acceptance of
// slot 2 as the divergent suffix (frame 4).
func divergentLedger() (*oldLedger, rejoin.Manifest, record.NormalRef) {
	l := &oldLedger{}
	l.launch.Node[0], l.launch.Incarnation[0] = 2, 1
	g1 := l.grant(1)
	l.accept(g1)
	g2 := l.grant(2)
	l.accept(g2)
	return l, rejoin.Manifest{Cut: []selection.Slot{cutSlot(1, g1, true), cutSlot(2, g2, false)}}, g2
}

// TestE03AdmitConflictQuarantines: the old stream holds a durable COMMIT
// the selected history did not adopt. Nothing is moved and nothing staged;
// the peer can still report evidence.
func TestE03AdmitConflictQuarantines(t *testing.T) {
	w := newWorld(t)
	a := w.admit(0x08, peerNew)
	disk := newDisk(t, 10)
	_, p2 := pin(2)
	l, m, g2 := divergentLedger()
	l.add(record.NormalChoiceKind, record.OriginChoice{Grant: g2, Slot: record.OrderedSlot{Serial: 2}, Choice: 1})
	conflict := rejoin.Classify(l.stream(), l.frames, nil, m)
	if !conflict.Quarantined() {
		t.Fatal("fixture: no conflict")
	}
	q, err := OpenPeer(peerConfig(peerNew), w.peerEvidence(), a.Grant.Grant)
	if err != nil {
		t.Fatal(err)
	}
	moved := 0
	err = q.Reclassify(t.Context(), []rejoin.Plan{conflict}, func(context.Context, rejoin.Plan) error { moved++; return nil })
	wantErr(t, err, ErrQuarantined)
	if moved != 0 {
		t.Fatal("quarantine moved a suffix")
	}
	_, err = q.OpenSuffix(t.Context(), disk, []em.RecordRef{p2})
	wantErr(t, err, ErrQuarantined)
	wantErr(t, q.Authorize(OpReceive), ErrQuarantined)
	if err := q.Authorize(OpReport); err != nil {
		t.Fatalf("quarantined peer cannot report evidence: %v", err)
	}
}

// baselineFixture is one simulated all-origin world whose sequencer A is
// the survivor, the real RC21 receiver of peer B on its own crashable disk,
// and one pinned closure checkpoint D with its BASELINE_REQUIRED policy.
type baselineFixture struct {
	t      *testing.T
	w      *simtest.World
	disk   *vfs.Simulator
	r      *receiver.Receiver
	raw    []byte
	d      record.Hash
	data   []byte
	policy []byte
	inputs closure.Inputs
}

func newBaselineFixture(t *testing.T, seed uint64) *baselineFixture {
	t.Helper()
	f := &baselineFixture{t: t, w: simtest.New(t, seed), disk: newDisk(t, seed)}
	dir := "."
	for _, part := range strings.Split(segment.OriginDirectory(f.w.Stream(simtest.NodeB)), "/") {
		next := path.Join(dir, part)
		if err := f.disk.Mkdir(t.Context(), next, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			t.Fatal(err)
		}
		if err := f.disk.SyncDir(t.Context(), dir); err != nil {
			t.Fatal(err)
		}
		dir = next
	}
	f.open()
	for i, n := range []simtest.Node{simtest.NodeC, simtest.NodeD, simtest.NodeE} {
		f.w.Submit(n, fmt.Sprintf("a%d", i), simtest.Intent{Kind: "write", Name: "f", Offset: 1, Data: []byte{'a', byte('0' + i)}})
		f.w.Run()
	}
	f.capture()
	return f
}

func (f *baselineFixture) open() {
	f.t.Helper()
	ctx := f.t.Context()
	own, err := segment.OpenRollingOriginSource(ctx, f.disk, f.w.Stream(simtest.NodeB), segment.OriginLimits{})
	if err != nil {
		f.t.Fatal(err)
	}
	f.r, err = receiver.Open(ctx, receiver.Config{Backend: f.disk, Self: f.w.Launch(simtest.NodeB), Authority: f.w.Authority,
		Volume: f.w.Stream(simtest.NodeA).Volume, Own: own, OwnStream: f.w.Stream(simtest.NodeB),
		CopyLimits: segment.OriginLimits{Instance: segment.Limits{Segments: 3, Bytes: 1 << 20}, Instances: 256},
		Interval:   time.Nanosecond, Now: time.Now})
	if err != nil {
		f.t.Fatal(err)
	}
}

func (f *baselineFixture) frames(n simtest.Node) [][]byte {
	f.t.Helper()
	if n == simtest.NodeA {
		return f.w.A.Ledger.Frames()[:f.w.A.Ledger.Durable()]
	}
	cursor, err := f.w.O[n].Source.Cursor(f.t.Context(), nil)
	if err != nil {
		f.t.Fatal(err)
	}
	var out [][]byte
	for {
		raw, _, err := cursor.Next(f.t.Context())
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			f.t.Fatal(err)
		}
		out = append(out, raw)
	}
}

// capture pins the committed view as checkpoint D (two baseline chunks of
// synthetic bytes, as in the D04 harness) and encodes the survivor's
// BASELINE_REQUIRED policy naming B.
func (f *baselineFixture) capture() {
	f.t.Helper()
	sel := f.w.A.Store.Frontiers().Selected
	if sel == nil {
		f.t.Fatal("nothing selected")
	}
	v := closure.View{Authority: f.w.Authority, Cut: *sel}
	for _, n := range []simtest.Node{simtest.NodeA, simtest.NodeC, simtest.NodeD, simtest.NodeE} {
		v.Streams = append(v.Streams, closure.Stream{Stream: f.w.Stream(n), Anchor: 1, Frames: f.frames(n)})
	}
	f.data = make([]byte, int(record.ClosureChunkSize)+4096)
	for i := range f.data {
		f.data[i] = byte(i * 7)
	}
	var table []byte
	for off := 0; off < len(f.data); off += int(record.ClosureChunkSize) {
		sum := sha256.Sum256(f.data[off:min(off+int(record.ClosureChunkSize), len(f.data))])
		table = append(table, sum[:]...)
	}
	base := record.ArtifactRef{Name: "baseline", Length: uint64(len(f.data)), SHA256: sha256.Sum256(f.data),
		ChunkSize: record.ClosureChunkSize, ChunkRoot: sha256.Sum256(table)}
	h := sha256.Sum256([]byte("em15"))
	meta := closure.Meta{Checkpoint: sim.UUID(f.w.Seed, "checkpoint/em15"), Baseline: base, Catalog: h, Payload: h, Ledgers: h}
	f.inputs = closure.Inputs{Authority: f.w.Authority, Required: []record.OriginStream{f.w.Stream(simtest.NodeD), f.w.Stream(simtest.NodeE)}}
	m, err := closure.Capture(v, meta)
	if err != nil {
		f.t.Fatal(err)
	}
	if f.raw, err = record.EncodeClosureCheckpoint(m); err != nil {
		f.t.Fatal(err)
	}
	if f.d, err = record.ClosureCheckpointDigest(m); err != nil {
		f.t.Fatal(err)
	}
	f.encodePolicy(m)
}

// encodePolicy encodes the survivor's BASELINE_REQUIRED policy naming B and
// D at A's next stream position.
func (f *baselineFixture) encodePolicy(m record.ClosureCheckpoint) {
	f.t.Helper()
	ahash, err := record.NormalAuthorityHash(f.w.Authority)
	if err != nil {
		f.t.Fatal(err)
	}
	self := f.w.Launch(simtest.NodeB).Node
	pol := record.ReplicaPolicy{Authority: ahash, Volume: f.w.Stream(simtest.NodeA).Volume, Replica: self, Serial: 1,
		Policy: record.PolicyBaselineRequired, Reason: record.PolicyReasonOperator, Approval: sha256.Sum256([]byte("approval")), Checkpoint: &f.d}
	for _, sc := range m.Sources {
		if sc.Stream.Origin != self {
			pol.Suffix = append(pol.Suffix, record.StreamStart{Stream: sc.Stream, Start: sc.Through + 1})
		}
	}
	rec := record.NormalRecord{Stream: f.w.Stream(simtest.NodeA), Sequence: f.w.A.Ledger.Next() + 1,
		Operation: sim.UUID(f.w.Seed, "policy/em15"), Creator: f.w.Launch(simtest.NodeA), Payload: pol}
	if f.policy, err = record.EncodeNormal(rec); err != nil {
		f.t.Fatal(err)
	}
}

// holder serves D. It fails once mid-transfer at chunk crashAt and fails
// the test when a chunk listed in forbidden is fetched again.
type holder struct {
	t         *testing.T
	h         *receiver.StageHolder
	crashAt   int
	forbidden map[uint64]bool
	chunks    int
}

func (c *holder) Fetch(ctx context.Context, req receiver.StageRequest) ([]receiver.StageChunk, error) {
	if req.Part == receiver.PartChunk {
		if c.forbidden[req.Index] {
			c.t.Fatalf("verified durable chunk %d fetched again", req.Index)
		}
		if int(req.Index) == c.crashAt {
			c.crashAt = -1
			return nil, errors.New("holder: connection lost mid-chunk")
		}
		c.chunks++
	}
	return c.h.Fetch(ctx, req)
}

func (f *baselineFixture) published() bool {
	f.t.Helper()
	_, ok, err := f.r.InstalledCheckpoint(f.t.Context())
	if err != nil {
		f.t.Fatal(err)
	}
	return ok
}

// TestE03AdmitPartialBaseline: the real RC21 receiver stages the paired
// baseline for the recovery-only peer. The copy is interrupted mid-chunk,
// the peer crashes, and the reopened session resumes from the verified
// durable chunks without fetching them again. The stage reaches STAGED and
// is never installed or published, however often staging is driven.
func TestE03AdmitPartialBaseline(t *testing.T) {
	f := newBaselineFixture(t, 15)
	f.useVolume()
	w := newWorld(t)
	p, a := openPeer(t, w)
	h, rs := f.source()
	flaky := &holder{t: t, h: h, crashAt: 1}
	ph, err := p.StageBaseline(t.Context(), f.r, rs(flaky))
	if err == nil || ph != receiver.PhaseStaging || flaky.chunks != 1 {
		t.Fatalf("interrupted copy: phase %v chunks %d err %v", ph, flaky.chunks, err)
	}
	if f.published() {
		t.Fatal("partial baseline published")
	}
	// Peer crash and restart in the same launch: a new session revalidates.
	f.disk.Crash()
	f.open()
	p = reopenPeer(t, w, a)
	good := &holder{t: t, h: h, crashAt: -1, forbidden: map[uint64]bool{0: true}}
	ph, err = p.StageBaseline(t.Context(), f.r, rs(good))
	if err != nil || ph != receiver.PhaseStaged || good.chunks != 1 {
		t.Fatalf("resume: phase %v chunks %d err %v", ph, good.chunks, err)
	}
	// Driving staging again changes nothing and still publishes nothing.
	for range 2 {
		ph, err = p.StageBaseline(t.Context(), f.r, rs(&holder{t: t, h: h, crashAt: -1, forbidden: map[uint64]bool{0: true, 1: true}}))
		if err != nil || ph != receiver.PhaseStaged {
			t.Fatalf("repeat: phase %v err %v", ph, err)
		}
	}
	derived, err := f.r.ResyncPhase(t.Context(), rs(good), nil)
	if err != nil || derived != receiver.PhaseStaged || f.published() {
		t.Fatalf("derived phase %v published %v err %v", derived, f.published(), err)
	}
	gated := receiver.GatedDirectory(f.w.Authority.Cluster, f.w.Stream(simtest.NodeA).Volume, f.w.Stream(simtest.NodeA).Generation)
	if _, err := f.disk.Stat(t.Context(), gated+"/ROOT"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("root pointer exists: %v", err)
	}
	// After a crash the stage is still STAGED and unpublished.
	f.disk.Crash()
	f.open()
	if derived, err := f.r.ResyncPhase(t.Context(), rs(good), nil); err != nil || derived != receiver.PhaseStaged || f.published() {
		t.Fatalf("after crash: phase %v err %v", derived, err)
	}
}

// useVolume makes the registry fixture's closure hold the world's volume
// for the rest of the test.
func (f *baselineFixture) useVolume() {
	old := volume
	volume = em.UUID(f.w.Stream(simtest.NodeA).Volume)
	f.t.Cleanup(func() { volume = old })
}

// source returns the holder of D and the Resync input for one source.
func (f *baselineFixture) source() (*receiver.StageHolder, func(receiver.StageSource) receiver.Resync) {
	f.t.Helper()
	h, err := receiver.NewStageHolder(f.raw, map[string][]byte{"baseline": f.data})
	if err != nil {
		f.t.Fatal(err)
	}
	return h, func(src receiver.StageSource) receiver.Resync {
		return receiver.Resync{Policy: f.policy, Inputs: f.inputs, Holders: []receiver.StageSource{src}}
	}
}

// TestE03AdmitBaselineScopeAndRevocation: a volume outside the grant scope
// is refused before any I/O, and a revoked session stages nothing.
func TestE03AdmitBaselineScopeAndRevocation(t *testing.T) {
	f := newBaselineFixture(t, 16)
	h, rs := f.source()
	src := &holder{t: t, h: h, crashAt: -1}
	outside := newWorld(t) // its closure holds volume 11, not the world's
	p, _ := openPeer(t, outside)
	_, err := p.StageBaseline(t.Context(), f.r, rs(src))
	wantErr(t, err, ErrScope)
	f.useVolume()
	w := newWorld(t)
	p, _ = openPeer(t, w)
	if _, err := w.revoke(0x09, peerNew); err != nil {
		t.Fatal(err)
	}
	wantErr(t, p.Refresh(w.peerEvidence()), ErrRevoked)
	_, err = p.StageBaseline(t.Context(), f.r, rs(src))
	wantErr(t, err, ErrRevoked)
	if src.chunks != 0 || f.published() {
		t.Fatalf("refused staging fetched %d chunks", src.chunks)
	}
}

// publishedBaseline reports an installed phase, as a misused backend would.
type publishedBaseline struct{}

func (publishedBaseline) Volume() record.UUID { return record.UUID(volume) }

func (publishedBaseline) StageResync(context.Context, receiver.Resync) (receiver.Phase, error) {
	return receiver.PhaseReplaying, nil
}

// TestE03AdmitStagingNeverPublished: a backend that reports installed
// state is an error, never success.
func TestE03AdmitStagingNeverPublished(t *testing.T) {
	w := newWorld(t)
	p, _ := openPeer(t, w)
	_, err := p.StageBaseline(t.Context(), publishedBaseline{}, receiver.Resync{})
	wantErr(t, err, ErrPublished)
}
