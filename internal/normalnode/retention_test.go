package normalnode

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/retention"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Fixture for the retention GC (task 105, W3) on top of the R21 delivery
// fixture: node id(2)'s own stream rolls every three frames, id(3) and id(4)
// are real R15 receivers, and a fake lease holder publishes a checkpoint that
// covers and archives the stream through cover. No daemon producer of such a
// lease exists yet.

const gcIntents = "gc-intents"

// gcWait only bounds a wait that fails; no result depends on it.
var gcWait = 2 * time.Minute

// gcDisk fails unlinks while failUnlink is set, after allow more of them.
type gcDisk struct {
	*faultDisk
	failUnlink atomic.Bool
	allow      atomic.Int64
	unlinks    atomic.Int64
	// failSpoolUnlink fails every unlink in the spool.
	failAnchorUnlink atomic.Bool
	failSpoolUnlink  atomic.Bool
	inTrim           atomic.Bool                           // set while Exclusive runs
	step             atomic.Pointer[func(op string) error] // runs before each mutating step of a trim
	noEvidence       atomic.Bool                           // torn-evidence cannot be listed
}

func (d *gcDisk) OpenDir(ctx context.Context, name string) (vfs.Dir, error) {
	if d.noEvidence.Load() && strings.Contains(name, "torn-evidence") {
		return nil, errInjected
	}
	return d.faultDisk.OpenDir(ctx, name)
}

func (d *gcDisk) mutate(op string) error {
	if f := d.step.Load(); f != nil && d.inTrim.Load() {
		return (*f)(op)
	}
	return nil
}

func (d *gcDisk) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if flag&os.O_CREATE != 0 {
		if err := d.mutate("create " + name); err != nil {
			return nil, err
		}
	}
	f, err := d.faultDisk.Open(ctx, name, flag, mode)
	if err != nil {
		return nil, err
	}
	return gcFile{f, d}, nil
}

func (d *gcDisk) Rename(ctx context.Context, from, to string) error {
	if err := d.mutate("rename " + to); err != nil {
		return err
	}
	return d.faultDisk.Rename(ctx, from, to)
}

func (d *gcDisk) SyncDir(ctx context.Context, name string) error {
	if err := d.mutate("syncdir " + name); err != nil {
		return err
	}
	return d.faultDisk.SyncDir(ctx, name)
}

// gcFile fails writes halfway and syncs.
type gcFile struct {
	vfs.File
	d *gcDisk
}

func (f gcFile) Stat(ctx context.Context) (vfs.Info, error) { return f.File.(vfs.Statter).Stat(ctx) }

func (f gcFile) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	if err := f.d.mutate("write"); err != nil {
		n, _ := f.File.WriteAt(ctx, p[:len(p)/2], off)
		return n, err
	}
	return f.File.WriteAt(ctx, p, off)
}

func (f gcFile) Sync(ctx context.Context) error {
	if err := f.d.mutate("sync"); err != nil {
		return err
	}
	return f.File.Sync(ctx)
}

func (d *gcDisk) Unlink(ctx context.Context, name string) error {
	if err := d.mutate("unlink " + name); err != nil {
		return err
	}
	if d.failUnlink.Load() && d.allow.Add(-1) < 0 {
		return errInjected
	}
	if strings.HasSuffix(name, ".anchor") && d.failAnchorUnlink.Load() {
		return errInjected
	}
	if strings.HasPrefix(name, segment.OriginSpool+"/") {
		if d.failSpoolUnlink.Load() {
			return errInjected
		}
	} else if !strings.HasPrefix(name, gcIntents+"/") {
		d.unlinks.Add(1)
	}
	return d.faultDisk.Unlink(ctx, name)
}

type gcFixture struct {
	*deliveryFixture
	t       *testing.T
	disk    *gcDisk
	src     *segment.OriginSource
	append  sync.Mutex // every append to src
	frames  map[uint64][]byte
	leases  *gcLeases
	trimCtx atomic.Pointer[context.Context] // the running pass's
}

var gcLimits = segment.OriginLimits{Instance: segment.Limits{Segments: 3, Bytes: 64 << 10}, Instances: 32}

func openGCSource(t *testing.T, disk segment.Backend) *segment.OriginSource {
	t.Helper()
	return openGCSourceLimits(t, disk, gcLimits)
}

func openGCSourceLimits(t *testing.T, disk segment.Backend, limit segment.OriginLimits) *segment.OriginSource {
	t.Helper()
	src, err := segment.OpenRollingOriginSource(context.Background(), disk, deliveryStream(id(2)), limit)
	if err != nil {
		t.Fatal(err)
	}
	return src
}

func newGCFixture(t *testing.T, frames int, cover uint64) *gcFixture {
	t.Helper()
	return newGCFixtureLimits(t, frames, cover, gcLimits)
}

func newGCFixtureLimits(t *testing.T, frames int, cover uint64, limit segment.OriginLimits) *gcFixture {
	t.Helper()
	d := newDeliveryFixture(t)
	f := &gcFixture{deliveryFixture: d, t: t, disk: &gcDisk{faultDisk: d.disk}, frames: map[uint64][]byte{}}
	for _, dir := range []string{gcIntents} {
		if err := d.disk.Mkdir(context.Background(), dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.disk.SyncDir(context.Background(), "."); err != nil {
		t.Fatal(err)
	}
	f.src = openGCSourceLimits(t, f.disk, limit)
	f.write(frames)
	f.leases = &gcLeases{f: f, cover: cover, archiveFrom: 1, surveyed: allSurveyed()}
	return f
}

func allSurveyed() []retention.Category {
	return append([]retention.Category{retention.CategoryReplica, retention.CategoryCheckpoint, retention.CategoryMembership}, retention.PinCategories...)
}

func nextSeq(src *segment.OriginSource) uint64 {
	if ins := src.Instances(); len(ins) > 0 {
		return ins[len(ins)-1].Last + 1
	}
	return 1
}

// write appends k owed frames as the creator, excluded against the GC.
func (f *gcFixture) write(k int) {
	f.t.Helper()
	f.append.Lock()
	defer f.append.Unlock()
	for range k {
		if err := f.appendOne(); err != nil {
			f.t.Fatal(err)
		}
	}
}

// appendOne needs f.append held.
func (f *gcFixture) appendOne() error {
	n := nextSeq(f.src)
	r := record.NormalRecord{Stream: deliveryStream(id(2)), Sequence: n, Operation: id(byte(80 + n)),
		Creator: record.Launch{Node: id(2), Incarnation: id(99)}, Payload: record.OriginOpen{Segment: id(70), MaximumBytes: 1024}}
	if n > 1 { // any owed kind that may follow any frame
		r.Payload = record.OriginSeal{Segment: id(70), First: n - 1, Last: n - 1, Bytes: 1, SHA256: record.Hash{1}}
	}
	b, err := record.EncodeNormal(r)
	if err != nil {
		return err
	}
	if _, err := f.src.Append(context.Background(), b); err != nil {
		return err
	}
	f.frames[n] = b
	return nil
}

func (f *gcFixture) config(t *testing.T) ReplicationConfig {
	opts := f.options(t)
	opts.Held = []delivery.Held{{Stream: deliveryStream(id(2)), Source: f.src}}
	return ReplicationConfig{Enabled: true, Delivery: opts, Promises: &PromiseOptions{Generation: id(11), Grants: &noGrant{}}, Retention: &RetentionOptions{Stream: deliveryStream(id(2)), Journal: id(50), Backend: f.disk, Intents: f.disk,
		IntentDir: gcIntents, Leases: f.leases, Interval: 2 * time.Millisecond,
		Exclusive: func(ctx context.Context, trim func() error) error {
			f.append.Lock()
			defer f.append.Unlock()
			f.trimCtx.Store(&ctx)
			f.disk.inTrim.Store(true)
			defer f.disk.inTrim.Store(false)
			return trim()
		}}}
}

func (f *gcFixture) start(t *testing.T) *Node {
	t.Helper()
	cfg, _ := setup(t)
	cfg.Replication = f.config(t)
	cfg.Replication.AuthorityFile = writeAuthority(t, cfg, id(1), 0o600)
	n, err := Start(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	return n
}

func waitGC(t *testing.T, n *Node, ok func(RetentionObservation) bool) RetentionObservation {
	t.Helper()
	deadline := time.Now().Add(gcWait)
	for {
		o, on := n.RetentionObservation()
		if !on {
			t.Fatal("retention is off")
		}
		if ok(o) {
			return o
		}
		if time.Now().After(deadline) {
			t.Fatalf("retention observation never matched: %+v", o)
		}
		time.Sleep(time.Millisecond)
	}
}

// morePasses waits for at least k further passes and returns the last.
func morePasses(t *testing.T, n *Node, k uint64) RetentionObservation {
	t.Helper()
	start, _ := n.RetentionObservation()
	return waitGC(t, n, func(o RetentionObservation) bool { return o.Passes >= start.Passes+k })
}

// wantIntact fails when anything was unlinked or anchored.
func (f *gcFixture) wantIntact(why string) {
	f.t.Helper()
	if n := f.disk.unlinks.Load(); n != 0 || len(f.src.Anchors()) != 0 {
		f.t.Fatalf("%s: %d unlinks, %d anchors", why, n, len(f.src.Anchors()))
	}
}

// gcLeases is the fake lease holder. edit may damage the evidence.
type gcLeases struct {
	f           *gcFixture
	mu          sync.Mutex
	cover       uint64
	archiveFrom uint64
	surveyed    []retention.Category
	pins        []retention.Pin
	edit        func(*record.ClosureCheckpoint, *RetentionEvidence)
	archiveErr  error
	onAcquire   func(ctx context.Context)
	onVerify    func()
	onRelease   func(ctx context.Context) error // set before the node starts
	taken, held int
}

type gcLease struct {
	l  *gcLeases
	ev RetentionEvidence
}

type gcNoHolds struct{}

func (gcNoHolds) RecoveryHolds(record.UUID) ([]retention.Pin, error) { return nil, nil }

func (l *gcLeases) set(edit func(l *gcLeases)) { l.mu.Lock(); defer l.mu.Unlock(); edit(l) }

func (l *gcLeases) Acquire(ctx context.Context, _ record.UUID) (RetentionLease, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.held != 0 {
		return nil, errors.New("lease already held")
	}
	l.taken++
	l.held++
	if l.onAcquire != nil {
		l.onAcquire(ctx)
	}
	var lease record.UUID
	sum := sha256.Sum256([]byte{byte(l.taken), byte(l.taken >> 8), byte(l.taken >> 16), 7})
	copy(lease[:], sum[:])
	lease[6], lease[8] = lease[6]&0x0f|0x40, lease[8]&0x3f|0x80
	ev := RetentionEvidence{Lease: lease, Surveyed: l.surveyed, Pins: l.pins, Holds: gcNoHolds{}}
	m := l.manifest()
	if l.edit != nil {
		l.edit(&m, &ev)
	}
	raw, err := record.EncodeClosureCheckpoint(m)
	if err != nil {
		return nil, err
	}
	d, err := record.ClosureCheckpointDigest(m)
	if err != nil {
		return nil, err
	}
	ev.Manifest = raw
	if ev.Checkpoint == (record.Hash{}) {
		ev.Checkpoint = d
	}
	return &gcLease{l: l, ev: ev}, nil
}

func (l *gcLease) Evidence() RetentionEvidence { return l.ev }

// VerifyArchive also holds the caller to its range: from must reach the lowest
// frame on the disk, or the end of its instance when that is partly unlinked.
func (l *gcLease) VerifyArchive(_ context.Context, stream record.OriginStream, from, through uint64) error {
	l.l.mu.Lock()
	defer l.l.mu.Unlock()
	lowest := uint64(1)
	for lowest < through && !exists(l.l.f.disk, fmt.Sprintf("%s/s%020d.hfsn", segment.OriginDirectory(stream), lowest)) {
		lowest++
	}
	if l.l.f.src.Remnant() {
		lowest += uint64(gcLimits.Instance.Segments) - 1
	}
	if from == 0 || from > lowest || from > through {
		l.l.f.t.Errorf("archive proof of frames %d to %d, but the trim can unlink from %d", from, through, lowest)
	}
	if l.l.onVerify != nil {
		l.l.onVerify()
	}
	return l.l.archiveErr
}

func (l *gcLease) Release(ctx context.Context) error {
	if l.l.onRelease != nil {
		if err := l.l.onRelease(ctx); err != nil {
			return err // still held
		}
	}
	l.l.mu.Lock()
	defer l.l.mu.Unlock()
	l.l.held--
	return nil
}

// manifest is a valid checkpoint of the fixture authority: one slot of the
// sequencer id(3), and id(2)'s stream covered and archived through cover.
func (l *gcLeases) manifest() record.ClosureCheckpoint {
	t := l.f.t
	a := testAuthorityValue()
	h, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	ref := func(seq uint64, kind uint16) record.NormalRef {
		return record.NormalRef{Stream: deliveryStream(id(3)), Sequence: seq, Creator: a.Sequencer, Kind: kind, SHA256: sha256.Sum256([]byte{byte(seq)})}
	}
	l.f.append.Lock()
	covered := l.f.frames[l.cover]
	l.f.append.Unlock()
	last, err := record.NormalReference(covered)
	if err != nil {
		t.Fatal(err)
	}
	artifact := func(name string) record.ArtifactRef {
		return record.ArtifactRef{Name: name, Length: 1, SHA256: record.Hash{1}, ChunkSize: record.ClosureChunkSize, ChunkRoot: record.Hash{2}}
	}
	k := record.SelectedRef{Slot: record.OrderedSlot{Authority: h, Sequencer: a.Sequencer, Serial: 1}, Certificate: ref(4, record.NormalSelectionKind)}
	seqLast := ref(4, record.NormalSelectionKind)
	return record.ClosureCheckpoint{Checkpoint: id(200), Cluster: a.Cluster, Closure: a.Closure, Authority: h, Cut: k,
		Volumes: []record.VolumeCut{{Volume: id(13), Generation: id(14), Cut: k}},
		Sources: []record.SourceCut{{Stream: deliveryStream(id(2)), Anchor: 1, Through: l.cover, Last: &last}, {Stream: deliveryStream(id(3)), Anchor: 1, Through: 4, Last: &seqLast}},
		Slots: []record.SlotMapping{{Serial: 1, Selection: ref(4, record.NormalSelectionKind), Grant: ref(1, record.NormalGrantKind),
			Fragment: ref(2, record.NormalFragmentKind), Choice: ref(3, record.NormalChoiceKind)}},
		IssuedThrough: 1, Baseline: artifact("baseline"), Catalog: record.Hash{3}, Payload: record.Hash{4}, Ledgers: record.Hash{5},
		Archive: []record.ArchiveRef{{Stream: deliveryStream(id(2)), FirstIndex: 0, LastIndex: 0, First: l.archiveFrom, Last: l.cover, Artifact: artifact("archive-0")}},
	}
}

func testAuthorityValue() record.NormalAuthority {
	ids := []record.UUID{id(2), id(3), id(4)}
	return record.NormalAuthority{Cluster: id(1), Registry: id(10), RegistryRevision: 1, RecoveryGeneration: id(11), Closure: id(12), ManifestVersion: 1, Admitted: ids,
		Volumes:   []record.NormalVolume{{Volume: id(13), Generation: id(14), Configuration: id(15), Epoch: 1, Replicas: ids}},
		Sequencer: record.Launch{Node: id(3), Incarnation: id(30)}, OwnerPartner: record.Launch{Node: id(4), Incarnation: id(40)}, FenceLineage: []record.Hash{{1}}}
}

func exists(disk vfs.FS, name string) bool {
	f, err := disk.Open(context.Background(), name, os.O_RDONLY, 0)
	if err == nil {
		_ = f.Close()
	}
	return err == nil
}

// The GC releases the archived sealed prefix once both replicas discharged
// the release frame, while the creator keeps appending to the same source;
// delivery then converges across the new base, and the retained files reopen.
func TestRetentionTrimsDischargedPrefix(t *testing.T) {
	f := newGCFixture(t, 8, 7)
	n := f.start(t)
	o := waitGC(t, n, func(o RetentionObservation) bool { return o.Trims == 1 })
	if o.Through != 6 || o.Reclaimed != 2 {
		t.Fatalf("observation: %+v", o)
	}
	f.write(5)
	waitObservation(t, n, func(o DeliveryObservation) bool {
		return o.Converged && len(o.Lag) == 2 && o.Lag[0].Through == nextSeq(f.src)-1
	})
	if o := morePasses(t, n, 2); o.Trims != 1 || o.Err != nil {
		t.Fatalf("idle passes: %+v", o)
	}
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	src := openGCSource(t, f.disk)
	as := src.Anchors()
	if len(as) != 1 || as[0].First != 7 || len(src.LowerInstances()) != 0 || nextSeq(src) != nextSeq(f.src) {
		t.Fatalf("reopened: anchors %+v lower %v", as, src.LowerInstances())
	}
	if f.leases.held != 0 {
		t.Fatal("lease not released")
	}
}

// The delivery loop shares the trimmed source: a replica that comes back
// empty after a trim needs frames that are gone. Delivery reports that as
// Released and keeps running (a sender with its old view would read a missing
// file and stop for good), and the new lifetime blocks further releases.
func TestRetentionEmptyReplicaAfterTrim(t *testing.T) {
	f := newGCFixture(t, 8, 7)
	n := f.start(t)
	waitGC(t, n, func(o RetentionObservation) bool { return o.Trims == 1 })
	fresh := openTestReplica(t, newDisk(t, id(4)), record.Launch{Node: id(4), Incarnation: id(66)})
	f.setReplica(id(4), fresh)
	if err := n.SetDeliveryReplicas([]record.Launch{f.replicas[id(3)].launch, fresh.launch}); err != nil {
		t.Fatal(err)
	}
	waitObservation(t, n, func(o DeliveryObservation) bool {
		if o.Stopped != nil {
			t.Fatalf("delivery stopped: %v", o.Stopped)
		}
		return o.Released == 1 && !o.Converged
	})
	unlinks := f.disk.unlinks.Load()
	f.leases.set(func(l *gcLeases) { l.cover = 8 })
	f.write(5)
	if o := morePasses(t, n, 4); len(o.Blocked) == 0 || o.Trims != 1 || f.disk.unlinks.Load() != unlinks {
		t.Fatalf("released past an empty replica: %+v", o)
	}
}

// WindowFrames keeps an instance that every category would let go, and the
// creator may append from another goroutine all the while.
func TestRetentionWindowAndConcurrentAppends(t *testing.T) {
	f := newGCFixture(t, 8, 7)
	cfg, _ := setup(t)
	cfg.Replication = f.config(t)
	cfg.Replication.AuthorityFile = writeAuthority(t, cfg, id(1), 0o600)
	cfg.Replication.Retention.WindowFrames = 2 // Keep is 8: 6+2 is inside, 3+2 is not
	n, err := Start(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	for range 30 {
		f.write(1)
	}
	waitGC(t, n, func(o RetentionObservation) bool { return o.Trims == 1 })
	f.write(3)
	waitObservation(t, n, func(o DeliveryObservation) bool { return o.Converged })
	if o := morePasses(t, n, 3); o.Through != 3 || o.Trims != 1 || o.Err != nil {
		t.Fatalf("window: %+v", o)
	}
}

// An offline INCREMENTAL replica blocks deletion for as long as it is away
// and no release frame is written; it is served and released after return.
func TestRetentionOfflineReplicaBlocks(t *testing.T) {
	f := newGCFixture(t, 8, 7)
	f.replicas[id(4)].offline.Store(true)
	n := f.start(t)
	o := morePasses(t, n, 5)
	f.wantIntact("offline replica")
	if len(o.Blocked) == 0 || nextSeq(f.src) != 9 {
		t.Fatalf("blocked: %+v, next %d", o, nextSeq(f.src))
	}
	f.replicas[id(4)].offline.Store(false)
	waitGC(t, n, func(o RetentionObservation) bool { return o.Trims == 1 })
}

// A replica that goes away after the release frame was written keeps every
// instance: the trim is not discharged, and retries reuse that one frame.
func TestRetentionUndischargedReleaseKeeps(t *testing.T) {
	f := newGCFixture(t, 8, 7)
	// Only a pass about to write the release frame asks for the archive.
	f.leases.onVerify = func() { f.replicas[id(4)].offline.Store(true) }
	n := f.start(t)
	waitGC(t, n, func(o RetentionObservation) bool { return len(o.Undischarged) > 0 })
	o := morePasses(t, n, 5)
	f.wantIntact("undischarged release")
	if len(o.Undischarged) != 1 || o.Undischarged[0].Node != id(4) || nextSeq(f.src) != 10 {
		t.Fatalf("undischarged %+v, next %d", o, nextSeq(f.src))
	}
	f.leases.set(func(l *gcLeases) { l.onVerify = nil })
	f.replicas[id(4)].offline.Store(false)
	waitGC(t, n, func(o RetentionObservation) bool { return o.Trims == 1 })
}

// Every missing or contradicting piece of evidence retains everything, and
// the same loop trims once the evidence is whole.
func TestRetentionMissingEvidenceRetains(t *testing.T) {
	without := func(c retention.Category) func(*gcLeases) {
		return func(l *gcLeases) {
			l.surveyed = nil
			for _, s := range allSurveyed() {
				if s != c {
					l.surveyed = append(l.surveyed, s)
				}
			}
		}
	}
	edit := func(e func(*record.ClosureCheckpoint, *RetentionEvidence)) func(*gcLeases) {
		return func(l *gcLeases) { l.edit = e }
	}
	cases := map[string]func(*gcLeases){
		"removed replicas not surveyed": without(retention.CategoryReplica),
		"checkpoint not surveyed":       without(retention.CategoryCheckpoint),
		"membership not surveyed":       without(retention.CategoryMembership),
		"backup not surveyed":           without(retention.CategoryBackup),
		"no recovery holds source":      edit(func(_ *record.ClosureCheckpoint, ev *RetentionEvidence) { ev.Holds = nil }),
		"another digest":                edit(func(_ *record.ClosureCheckpoint, ev *RetentionEvidence) { ev.Checkpoint = record.Hash{9} }),
		"another authority":             edit(func(m *record.ClosureCheckpoint, _ *RetentionEvidence) { m.Closure = id(77) }),
		"last frame differs": edit(func(m *record.ClosureCheckpoint, _ *RetentionEvidence) {
			last := *m.Sources[0].Last
			last.SHA256[0] ^= 1
			m.Sources[0].Last = &last
		}),
		"unresolved grant": edit(func(m *record.ClosureCheckpoint, _ *RetentionEvidence) {
			g := *m.Sources[1].Last
			g.Sequence, g.Kind = 5, record.NormalGrantKind
			m.Sources[1].Through, m.Sources[1].Last = 5, &g
			m.IssuedThrough, m.Unresolved = 2, []record.NormalRef{g}
			m.Results, m.Graph = []record.ResultObservation{{Grant: g, State: 1}}, []record.RecoveryNode{{Frame: g}}
		}),
		"no archive":              edit(func(m *record.ClosureCheckpoint, _ *RetentionEvidence) { m.Archive = nil }),
		"archive starts later":    func(l *gcLeases) { l.archiveFrom = 2 },
		"archive does not verify": func(l *gcLeases) { l.archiveErr = errInjected },
		"pin at the first frame": func(l *gcLeases) {
			l.pins = []retention.Pin{{Category: retention.CategoryBackup, Stream: deliveryStream(id(2)), From: 1}}
		},
		"manifest pin": edit(func(m *record.ClosureCheckpoint, _ *RetentionEvidence) {
			m.Pins = []record.RetentionPin{{Category: record.CategoryResult, Stream: deliveryStream(id(2)), From: 2}}
		}),
	}
	for name, damage := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newGCFixture(t, 8, 7)
			damage(f.leases)
			n := f.start(t)
			waitObservation(t, n, func(o DeliveryObservation) bool { return o.Converged })
			o := morePasses(t, n, 4)
			f.wantIntact(name)
			if o.Err == nil && len(o.Blocked) == 0 {
				t.Fatalf("no reason given: %+v", o)
			}
			if nextSeq(f.src) != 9 {
				t.Fatal("release frame written")
			}
			f.leases.set(func(l *gcLeases) {
				l.surveyed, l.edit, l.archiveFrom, l.archiveErr, l.pins = allSurveyed(), nil, 1, nil, nil
			})
			waitGC(t, n, func(o RetentionObservation) bool { return o.Trims == 1 })
		})
	}
}

// R(v) comes from the installed authority: a replica the delivery loop was
// not given blocks, and so does the absence of an authority.
func TestRetentionReplicaSetAndAuthority(t *testing.T) {
	f := newGCFixture(t, 8, 7)
	cfg, _ := setup(t)
	cfg.Replication = f.config(t)
	cfg.Replication.Delivery.Replicas = cfg.Replication.Delivery.Replicas[:1]
	cfg.Replication.AuthorityFile = writeAuthority(t, cfg, id(1), 0o600)
	n, err := Start(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	waitObservation(t, n, func(o DeliveryObservation) bool { return o.Converged })
	if o := morePasses(t, n, 4); o.Err == nil {
		t.Fatalf("unlisted replica: %+v", o)
	}
	f.wantIntact("unlisted replica")
	if err := n.SetDeliveryReplicas([]record.Launch{f.replicas[id(3)].launch, f.replicas[id(4)].launch}); err != nil {
		t.Fatal(err)
	}
	waitGC(t, n, func(o RetentionObservation) bool { return o.Trims == 1 })
	if err := n.Close(); err != nil { // the cleanup above will see the next node
		t.Fatal(err)
	}

	f = newGCFixture(t, 8, 7)
	cfg, _ = setup(t)
	cfg.Replication = f.config(t)
	cfg.Replication.AuthorityFile = path.Join(t.TempDir(), "absent")
	if n, err = Start(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	waitObservation(t, n, func(o DeliveryObservation) bool { return o.Converged })
	if o := morePasses(t, n, 4); o.Err == nil || f.leases.taken != 0 {
		t.Fatalf("no authority: %+v, %d leases", o, f.leases.taken)
	}
	f.wantIntact("no authority")
}

// The last check before the first unlink: an install generation that moved
// during the pass refuses it. Every install waits for the pass (task fb5), so
// the test moves the generation itself.
func TestRetentionReinstallRefusesPass(t *testing.T) {
	f := newGCFixture(t, 8, 7)
	var node atomic.Pointer[Node]
	f.leases.onAcquire = func(context.Context) {
		if n := node.Load(); n != nil {
			n.repl.mu.Lock()
			n.repl.generation++
			n.repl.serving.Store(n.repl.generation) // as each install does at its end
			n.repl.mu.Unlock()
		}
	}
	f.replicas[id(4)].offline.Store(true) // blocks until node is set
	n := f.start(t)
	node.Store(n)
	f.replicas[id(4)].offline.Store(false)
	waitGC(t, n, func(o RetentionObservation) bool { return errors.Is(o.Err, errRetentionReinstalled) })
	morePasses(t, n, 5)
	f.wantIntact("reinstalled authority")
	f.leases.set(func(l *gcLeases) { l.onAcquire = nil })
	waitGC(t, n, func(o RetentionObservation) bool { return o.Trims == 1 })
}

// A trim that fails part way leaves a source that still takes appends, and
// the next pass finishes the same release.
func TestRetentionFinishesInterruptedTrim(t *testing.T) {
	for _, allow := range []int64{0, 1, 3, 4, 5, 7} {
		f := newGCFixture(t, 8, 7)
		f.disk.allow.Store(allow)
		f.disk.failUnlink.Store(true)
		n := f.start(t)
		waitGC(t, n, func(o RetentionObservation) bool { return errors.Is(o.Err, errInjected) })
		f.write(2)
		f.disk.failUnlink.Store(false)
		waitGC(t, n, func(o RetentionObservation) bool { return o.Trims > 0 && len(f.src.LowerInstances()) == 0 })
		if o := morePasses(t, n, 2); o.Stopped != nil || o.Err != nil || len(f.src.Anchors()) != 1 {
			t.Fatalf("allow %d: %+v", allow, o)
		}
		f.wantReleasedGone(allow)
		if err := n.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func (f *gcFixture) wantReleasedGone(allow int64) {
	f.t.Helper()
	dir := segment.OriginDirectory(deliveryStream(id(2)))
	for _, name := range []string{"/s00000000000000000001.hfsn", "/s00000000000000000006.hfsn", "/x00000000000000000000.seal", "/x00000000000000000001.seal"} {
		if exists(f.disk, dir+name) {
			f.t.Fatalf("allow %d: %s left", allow, strings.TrimPrefix(name, "/"))
		}
	}
}

// A crash in the middle of a trim: the next node lifetime opens the anchored
// stream and finishes it.
func TestRetentionNextLifetimeFinishesCrashedTrim(t *testing.T) {
	for _, allow := range []int64{0, 2, 3, 4, 6} {
		f := newGCFixture(t, 8, 7)
		f.disk.allow.Store(allow)
		f.disk.failUnlink.Store(true)
		n := f.start(t)
		waitGC(t, n, func(o RetentionObservation) bool { return errors.Is(o.Err, errInjected) })
		if err := n.Close(); err != nil {
			t.Fatal(err)
		}
		f.disk.Crash()
		f.disk.failUnlink.Store(false)
		f.src = openGCSource(t, f.disk)
		n = f.start(t)
		waitGC(t, n, func(o RetentionObservation) bool { return o.Trims > 0 })
		morePasses(t, n, 2)
		f.wantReleasedGone(allow)
		if err := n.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// Off by default, and refused without the wiring it needs.
func TestRetentionOffByDefaultAndRefusals(t *testing.T) {
	f := newGCFixture(t, 1, 1)
	cfg, _ := setup(t)
	rc := f.config(t)
	rc.Retention, rc.Promises = nil, nil
	rc.AuthorityFile = writeAuthority(t, cfg, id(1), 0o600)
	cfg.Replication = rc
	n, err := Start(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, on := n.RetentionObservation(); on || len(n.services) != 2 { // replication, delivery
		t.Fatalf("retention built without its option: %d services", len(n.services))
	}
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*ReplicationConfig){
		"wiring off":    func(c *ReplicationConfig) { *c = ReplicationConfig{Retention: c.Retention} },
		"no delivery":   func(c *ReplicationConfig) { c.Delivery = nil },
		"stream unheld": func(c *ReplicationConfig) { c.Retention.Stream.Journal = id(51) },
		"foreign stream": func(c *ReplicationConfig) {
			c.Retention.Stream = deliveryStream(id(3))
			c.Delivery.Held = append(c.Delivery.Held, delivery.Held{Stream: deliveryStream(id(3)), Source: f.src})
		},
		"no exclusion": func(c *ReplicationConfig) { c.Retention.Exclusive = nil },
		"no leases":    func(c *ReplicationConfig) { c.Retention.Leases = nil },
		"no backend":   func(c *ReplicationConfig) { c.Retention.Backend = nil },
		"no journal":   func(c *ReplicationConfig) { c.Retention.Journal = record.UUID{} },
		"no intents":   func(c *ReplicationConfig) { c.Retention.IntentDir = "" },
		"negative":     func(c *ReplicationConfig) { c.Retention.Interval = -1 },
		"no promises":  func(c *ReplicationConfig) { c.Promises = nil },
		"no release":   func(c *ReplicationConfig) { c.Retention.ReleaseTimeout = -1 },
	} {
		cfg, _ := setup(t)
		cfg.Replication = f.config(t)
		cfg.Replication.AuthorityFile = writeAuthority(t, cfg, id(1), 0o600)
		edit(&cfg.Replication)
		if n, err := Start(context.Background(), cfg); err == nil {
			_ = n.Close()
			t.Fatalf("%s: started", name)
		}
	}
}
