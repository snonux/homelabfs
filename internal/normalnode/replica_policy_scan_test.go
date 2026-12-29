package normalnode

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/retention"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/vfs"
)

// What a step of driveReplicaResync reads of the disk, by the names of the
// files that it opens to read.
type watchedDisk struct {
	*gcDisk
	mu     sync.Mutex
	opened []string
}

func (d *watchedDisk) Open(ctx context.Context, name string, flags int, mode fs.FileMode) (vfs.File, error) {
	if flags == os.O_RDONLY {
		d.mu.Lock()
		d.opened = append(d.opened, name)
		d.mu.Unlock()
	}
	return d.gcDisk.Open(ctx, name, flags, mode)
}

// during returns what do opened: the artifacts, and the frames of the
// directory dir.
func (d *watchedDisk) during(dir string, do func()) (artifacts, frames []string) {
	d.opened = nil
	do()
	for _, name := range d.opened {
		switch base := path.Base(name); {
		case strings.HasPrefix(base, "artifact-"):
			artifacts = append(artifacts, base)
		case path.Dir(name) == dir && strings.HasPrefix(base, "s"):
			frames = append(frames, base)
		}
	}
	return artifacts, frames
}

var policyLimits = segment.OriginLimits{Instance: segment.Limits{Segments: 4, Bytes: 1 << 20}, Instances: 32}

// policyStepWorld is the driver on A, over the disk with A's checkpoint and an own
// journal that has nothing but the frames of the test.
type policyStepWorld struct {
	*coveredWorld
	watch *watchedDisk
	c     *CatchUp
	own   *SharedJournal
}

func newPolicyStepWorld(t *testing.T, seed uint64) *policyStepWorld {
	t.Helper()
	w := &policyStepWorld{coveredWorld: newCoveredWorld(t, seed)}
	w.watch = &watchedDisk{gcDisk: w.disk}
	a := w.nodes[roleA]
	w.c = &CatchUp{repl: a.r, self: a.launch, journals: NewSharedJournals(w.watch, policyLimits), roles: a.r.roles.cfg}
	w.round(sim.UUID(seed, "policies"))
	return w
}

// round gives A another round, with the own journal of that name.
func (w *policyStepWorld) round(journal record.UUID) {
	w.t.Helper()
	own, err := w.c.journals.Journal(w.t.Context(), originStream(w.authority, w.c.self.Node, journal))
	if err != nil {
		w.t.Fatal(err)
	}
	w.own, w.c.round = own, &catchUpRound{own: own, volume: w.authority.Volumes[0]}
}

// fill appends n frames of another writer.
func (w *policyStepWorld) fill(n int) {
	w.t.Helper()
	for range n {
		if err := appendFiller(w.own, w.c.self); err != nil {
			w.t.Fatal(err)
		}
	}
}

func appendFiller(own *SharedJournal, creator record.Launch) error {
	next := own.Next()
	r := record.NormalRecord{Stream: own.Stream(), Sequence: next, Operation: sim.UUID(next, "op"), Creator: creator,
		Payload: record.OriginOpen{Segment: own.Stream().Journal, MaximumBytes: 1024}}
	if next > 1 {
		r.Payload = record.OriginSeal{Segment: own.Stream().Journal, First: next - 1, Last: next - 1, Bytes: 1, SHA256: record.Hash{1}}
	}
	raw, err := record.EncodeNormal(r)
	if err == nil {
		_, err = own.Append(context.Background(), raw)
	}
	return err
}

// step runs the driver. Only then A has runs: the writes of this world are
// those of an A without them.
func (w *policyStepWorld) step() error {
	w.t.Helper()
	cfg := &w.nodes[roleA].r.roles.cfg
	hash, err := record.NormalAuthorityHash(w.authority)
	if err != nil {
		w.t.Fatal(err)
	}
	cfg.runs = &runsConfig{capacity: replicaCapacity{authority: hash, digest: record.Hash{1}}}
	defer func() { cfg.runs = nil }()
	return driveReplicaResync(w.t.Context(), w.c)
}

func (w *policyStepWorld) mustStep() {
	w.t.Helper()
	if err := w.step(); err != nil {
		w.t.Fatal(err)
	}
}

// policies are those in the own journal, oldest first.
func (w *policyStepWorld) policies() (out []record.ReplicaPolicy) {
	w.t.Helper()
	cur, err := w.own.Cursor(w.t.Context(), nil)
	if err != nil {
		w.t.Fatal(err)
	}
	for {
		raw, _, err := cur.Next(w.t.Context())
		if err != nil {
			return out
		}
		r, err := record.DecodeNormal(raw)
		if err != nil {
			w.t.Fatal(err)
		}
		if p, ok := r.Payload.(record.ReplicaPolicy); ok {
			out = append(out, p)
		}
	}
}

func (w *policyStepWorld) current() record.Hash {
	w.t.Helper()
	h, _, err := storeHolder(w.t.Context(), w.disk, w.authority)
	if err != nil || h == nil {
		w.t.Fatal(h, err)
	}
	return h.Checkpoint()
}

func (w *policyStepWorld) during(do func()) (artifacts, frames []string) {
	return w.watch.during(segment.OriginDirectory(w.own.Stream()), do)
}

// Once every replica has its policy, a step of A reads the pointer and the
// manifest, and of its journal only what is new.
func TestPolicyStepOfAReadsNothingAgain(t *testing.T) {
	w := newPolicyStepWorld(t, 7101)
	w.fill(6)
	artifacts, frames := w.during(w.mustStep)
	if len(artifacts) == 0 || len(frames) != 6 {
		t.Fatalf("the first step read the artifacts %v and the frames %v", artifacts, frames)
	}
	if got := w.policies(); len(got) != 2 || *got[0].Checkpoint != w.current() || *got[1].Checkpoint != w.current() {
		t.Fatalf("policies %+v", got)
	}
	artifacts, frames = w.during(w.mustStep)
	if len(artifacts) != 0 || len(frames) != 2 {
		t.Fatalf("the second step read the artifacts %v and the frames %v, not only the two policies", artifacts, frames)
	}
	if artifacts, frames = w.during(w.mustStep); len(artifacts) != 0 || len(frames) != 0 {
		t.Fatalf("the third step read the artifacts %v and the frames %v", artifacts, frames)
	}
	w.fill(1)
	if artifacts, frames = w.during(w.mustStep); len(artifacts) != 0 || len(frames) != 1 {
		t.Fatalf("after one more frame a step read the artifacts %v and the frames %v", artifacts, frames)
	}
	if got := w.policies(); len(got) != 2 {
		t.Fatalf("policies %+v", got)
	}
}

// sameAsAFullScan compares what the driver remembers of the own journal with
// what a scan from its first frame finds.
func (w *policyStepWorld) sameAsAFullScan() map[record.UUID]policyAt {
	w.t.Helper()
	got, err := w.c.resync.policies.read(w.t.Context(), w.own.OriginSource)
	if err != nil {
		w.t.Fatal(err)
	}
	want, err := new(policyScan).read(w.t.Context(), w.own.OriginSource)
	if err != nil || !reflect.DeepEqual(got, want) {
		w.t.Fatalf("remembered %+v, a full scan finds %+v, %v", got, want, err)
	}
	return got
}

// wantSerials wants each replica to have a policy of that serial for the
// current checkpoint.
func (w *policyStepWorld) wantSerials(serial uint64) {
	w.t.Helper()
	got := w.sameAsAFullScan()
	if len(got) != 2 {
		w.t.Fatalf("%d replicas have a policy", len(got))
	}
	for replica, at := range got {
		if at.p.Serial != serial || *at.p.Checkpoint != w.current() || (at.p.Previous == nil) != (serial == 1) {
			w.t.Fatalf("policy of %s: %+v, want serial %d for %x", replica, at.p, serial, w.current())
		}
	}
}

func (w *policyStepWorld) newCheckpoint() {
	w.t.Helper()
	before := w.current()
	w.again()
	w.fed(3)
	w.mustPass(w.p)
	stopProducer(w.t, w.p)
	if w.current() == before {
		w.t.Fatal("no new checkpoint")
	}
}

func TestPolicyStepVerifiesANewCheckpoint(t *testing.T) {
	w := newPolicyStepWorld(t, 7103)
	first := w.current()
	w.mustStep()
	w.wantSerials(1)
	w.fill(3)
	w.newCheckpoint()
	artifacts, frames := w.during(w.mustStep)
	if len(artifacts) == 0 || slices.Contains(frames, "s00000000000000000001.hfsn") {
		t.Fatalf("read the artifacts %v and the frames %v", artifacts, frames)
	}
	w.wantSerials(2)
	if artifacts, _ = w.during(w.mustStep); len(artifacts) != 0 {
		t.Fatalf("read again %v", artifacts)
	}
	// The step looked at the pointer, and then the checkpoint moved on.
	var k checkedCheckpoint
	if whole, err := k.whole(t.Context(), w.disk, w.authority, first); whole || err != nil {
		t.Fatal("the checkpoint before counts as read", whole, err)
	}
	if whole, err := k.whole(t.Context(), nil, w.authority, w.current()); !whole || err != nil {
		t.Fatal("the current one was read then", whole, err)
	}
}

func TestPolicyStepNeedsAWholeCheckpoint(t *testing.T) {
	w := newPolicyStepWorld(t, 7104)
	_, m, err := storeHolder(t.Context(), w.disk, w.authority)
	if err != nil {
		t.Fatal(err)
	}
	refs := append([]record.ArtifactRef{m.Baseline}, archiveArts(m)...)
	for _, ref := range refs {
		name := w.root + "artifact-" + hexOf(ref.SHA256)
		flipByte(t, w.disk, name)
		if artifacts, _ := w.during(func() { err = w.step() }); err == nil || len(artifacts) == 0 {
			t.Fatalf("damaged %s: %v, read %v", ref.Name, err, artifacts)
		}
		again := err
		if artifacts, _ := w.during(func() { err = w.step() }); !errors.Is(err, again) || len(artifacts) != 0 {
			t.Fatalf("a second later: %v, read %v", err, artifacts)
		}
		flipByte(t, w.disk, name)
		if err := w.step(); err == nil {
			t.Fatal("no pause")
		}
		if n := len(w.policies()); n != 0 {
			t.Fatalf("%d policies for a damaged checkpoint", n)
		}
		w.c.resync.checked.at = time.Now().Add(-policyRecheck)
	}
	w.mustStep()
	w.wantSerials(1)
}

// A policy that finds no room starts the pause too: no step in it reads the checkpoint or tries
// again. Behind it the checkpoint is read before the next try, and once the policies are there
// nothing of that is remembered.
func TestPolicyStepPausesAfterAFailedAppend(t *testing.T) {
	w := newPolicyStepWorld(t, 7117)
	full := w.own
	for appendFiller(full, w.c.self) == nil {
	}
	for range 2 {
		var err error
		if artifacts, _ := w.during(func() { err = w.step() }); !errors.Is(err, segment.ErrLimit) || len(artifacts) == 0 {
			t.Fatalf("a full journal: %v, read %v", err, artifacts)
		}
		if artifacts, _ := w.during(func() { err = w.step() }); !errors.Is(err, errPolicyPause) || errors.Is(err, segment.ErrLimit) || len(artifacts) != 0 {
			t.Fatalf("a second later: %v, read %v", err, artifacts)
		}
		w.c.resync.checked.at = time.Now().Add(-policyRecheck)
	}
	w.round(sim.UUID(7117, "room"))
	if artifacts, _ := w.during(w.mustStep); len(artifacts) == 0 {
		t.Fatal("wrote the policies without another look at the checkpoint")
	}
	w.wantSerials(1)
	if w.c.resync.checked != (checkedCheckpoint{}) {
		t.Fatalf("the readback still counts: %+v", w.c.resync.checked)
	}
}

func flipByte(t *testing.T, disk *gcDisk, name string) {
	t.Helper()
	f, err := disk.Open(t.Context(), name, os.O_RDWR, 0)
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
}

// Another valid manifest of the same artifacts at a later read is no word
// about the checkpoint that the pointer names.
func TestPolicyStepWantsTheSameManifestAgain(t *testing.T) {
	w := newPolicyStepWorld(t, 7105)
	_, m, err := storeHolder(t.Context(), w.disk, w.authority)
	if err != nil {
		t.Fatal(err)
	}
	m.Checkpoint[0] ^= 1
	other, err := record.EncodeClosureCheckpoint(m)
	if err != nil {
		t.Fatal(err)
	}
	for _, later := range []bool{false, true} { // the pointer's second read, and the holder's own
		d := &changedManifest{Backend: w.disk, replacement: other, afterPointerCheck: later}
		w.c.journals.backend = d
		w.c.resync.checked = checkedCheckpoint{}
		if err := w.step(); err == nil || d.opens < 2 {
			t.Fatalf("read %d manifests: %v", d.opens, err)
		}
		if n := len(w.policies()); n != 0 {
			t.Fatalf("%d policies", n)
		}
	}
}

// trims releases the own journal through the frame through, as the retention
// does, which takes no notice of policies here.
func (w *policyStepWorld) trims(through uint64) {
	w.t.Helper()
	ctx := w.t.Context()
	if err := w.disk.Mkdir(ctx, gcIntents, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		w.t.Fatal(err)
	}
	floors := make([]record.CategoryFloor, record.RetentionCategories)
	for i := range floors {
		floors[i] = record.CategoryFloor{Category: uint16(i + 1), State: record.FloorNone}
	}
	stream := w.own.Stream()
	g := retention.Grant{Lease: sim.UUID(through, "lease"), Authority: record.Hash{1}, Checkpoint: w.current(),
		Streams: []retention.StreamGrant{{Stream: stream, Checkpoint: w.own.Next() - 1, Floors: floors}}}
	res, err := retention.Trim(ctx, retention.TrimConfig{Self: w.c.self, Own: w.own.OriginSource, OwnStream: stream, Target: w.own.OriginSource, TargetStream: stream,
		Backend: w.disk, Intents: w.disk, IntentDir: gcIntents, Through: through, Leases: passLease{g},
		Discharge: retention.DischargeFunc(func(context.Context, record.NormalRef) ([]record.Launch, error) { return nil, nil })})
	if err != nil || res.Through != through {
		w.t.Fatalf("trim: %+v, %v", res, err)
	}
	if err := w.own.Reopen(ctx); err != nil {
		w.t.Fatal(err)
	}
}

func TestPolicyScanAfterATrim(t *testing.T) {
	w := newPolicyStepWorld(t, 7106)
	w.fill(6)
	w.mustStep() // frames 7 and 8
	w.fill(5)
	w.trims(4) // below the policies
	_, frames := w.during(w.mustStep)
	if len(frames) == 0 || slices.Contains(frames, "s00000000000000000004.hfsn") {
		t.Fatalf("after the trim a step read %v", frames)
	}
	w.wantSerials(1)
	if n := len(w.policies()); n != 2 {
		t.Fatalf("%d policies", n)
	}
	if _, frames = w.during(w.mustStep); len(frames) != 0 {
		t.Fatalf("and then %v", frames)
	}
	// No trim of a daemon removes a policy (ownEvidencePins). If one is gone,
	// the journal has none, as for a scan from the first frame.
	w.trims(8)
	if got := w.sameAsAFullScan(); len(got) != 0 {
		t.Fatalf("policies below the base: %+v", got)
	}
	w.mustStep()
	w.wantSerials(1)
}

// A trim removes the frames where the scan stands before it looked at them.
func TestPolicyScanBehindATrim(t *testing.T) {
	w := newPolicyStepWorld(t, 7107)
	w.fill(2)
	w.mustStep()
	w.fill(12)
	w.trims(12)
	w.sameAsAFullScan()
	w.mustStep()
	w.wantSerials(1)
}

func TestPolicyScanInAnotherRound(t *testing.T) {
	w := newPolicyStepWorld(t, 7108)
	w.mustStep()
	old := w.own.Stream().Journal
	w.round(sim.UUID(7108, "another"))
	w.fill(1)
	w.mustStep()
	w.wantSerials(1)
	if n := len(w.policies()); n != 2 {
		t.Fatalf("%d policies in the new journal", n)
	}
	w.round(old)
	w.mustStep()
	w.wantSerials(1)
	if n := len(w.policies()); n != 2 {
		t.Fatalf("%d policies in the old journal", n)
	}
}

// A resync install puts a RESYNC anchor behind the frames that a copy had, and
// the copy opens anew.
func TestPolicyScanBehindAResyncAnchor(t *testing.T) {
	w := newPolicyStepWorld(t, 7109)
	w.mustStep()
	w.wantSerials(1)
	var basis record.NormalRef
	for _, at := range w.sameAsAFullScan() {
		basis = at.ref
	}
	if done, err := w.own.InstallResync(t.Context(), segment.ResyncInstall{Through: 9, Policy: basis, Checkpoint: w.current(), TempName: func() string { return "7109" }}); err != nil || !done {
		t.Fatal(done, err)
	}
	w.c.journals = NewSharedJournals(w.watch, policyLimits)
	w.round(w.own.Stream().Journal)
	if got := w.sameAsAFullScan(); len(got) != 0 || w.own.Next() != 10 {
		t.Fatalf("policies %+v, next frame %d", got, w.own.Next())
	}
	w.fill(1)
	w.mustStep()
	w.wantSerials(1)
}

// The scan goes on while others append, and the policies find their place.
func TestPolicyStepBesideAnotherWriter(t *testing.T) {
	w := newPolicyStepWorld(t, 7112)
	var writer sync.WaitGroup
	writer.Go(func() {
		for range 40 {
			if err := w.own.Exclusive(t.Context(), func() error { return appendFiller(w.own, w.c.self) }); err != nil {
				t.Error(err)
				return
			}
		}
	})
	for range 20 {
		if err := w.step(); err != nil {
			t.Error(err)
		}
	}
	writer.Wait()
	w.mustStep()
	w.wantSerials(1)
	if n := len(w.policies()); n != 2 || w.own.Next() != 43 {
		t.Fatalf("%d policies, next frame %d", n, w.own.Next())
	}
}

// A frame that does not read ends the scan, and the next one starts anew.
func TestPolicyScanAfterAReadError(t *testing.T) {
	w := newPolicyStepWorld(t, 7110)
	w.fill(2)
	w.mustStep()
	w.fill(1)
	w.disk.seq.Store(5)
	w.disk.failRead.Store(true)
	if err := w.step(); !errors.Is(err, errInjected) {
		t.Fatal(err)
	}
	w.disk.failRead.Store(false)
	w.mustStep()
	w.wantSerials(1)
}

// policyReplica is a B behind A, whose disk is watched.
type policyReplica struct {
	*rebuildWorld
	watch *watchedDisk
	dir   string // of B's copy of A's journal
}

func newPolicyReplica(t *testing.T, seed uint64) *policyReplica {
	t.Helper()
	w := &policyReplica{rebuildWorld: newRebuildWorld(t, seed)}
	w.catchesUp()
	// The step that installed the checkpoint scanned a source that is no more.
	if src := w.c.resync.policies.src; src == nil || src == copyOf(w.c.round.receiver, w.authority, w.authority.Sequencer.Node) {
		t.Fatal("wanted another source than before the install")
	}
	w.policy()
	w.watch = &watchedDisk{gcDisk: w.own}
	stream := originStream(w.authority, w.authority.Sequencer.Node, w.nodes[roleA].r.roles.cfg.Journal)
	w.dir = strings.Replace(segment.OriginDirectory(stream), "origin-v3", "replica-v3", 1)
	w.reopens()
	return w
}

// reopens gives B another round over its disk.
func (w *policyReplica) reopens() {
	w.t.Helper()
	ctx := w.t.Context()
	stream := originStream(w.authority, w.b.local.Node, w.b.roles.cfg.Journal)
	src, err := segment.OpenRollingOriginSource(ctx, w.watch, stream, trimLimits)
	if err != nil {
		w.t.Fatal(err)
	}
	rcv, err := receiver.Open(ctx, receiver.Config{Backend: w.watch, Self: w.b.local, Authority: w.authority, Volume: w.authority.Volumes[0].Volume,
		Own: src, OwnStream: stream, OwnLimits: trimLimits, CopyLimits: trimLimits})
	if err != nil {
		w.t.Fatal(err)
	}
	round := *w.c.round
	round.receiver = rcv
	w.c.round = &round
}

func (w *policyReplica) mustStep() {
	w.t.Helper()
	if err := driveReplicaResync(w.t.Context(), w.c); err != nil {
		w.t.Fatal(err)
	}
}

// A step of B that has the checkpoint of its policy reads no frame again.
func TestPolicyStepOfBReadsNoFrameAgain(t *testing.T) {
	w := newPolicyReplica(t, 7102)
	_, frames := w.watch.during(w.dir, w.mustStep)
	if len(frames) == 0 {
		t.Fatalf("the first step read no frame of %s: %v", w.dir, slices.Compact(w.watch.opened))
	}
	if _, frames = w.watch.during(w.dir, w.mustStep); len(frames) != 0 {
		t.Fatalf("the second step read %v", frames)
	}
}

// ingests gives B one more frame of A's journal.
func (w *policyReplica) ingests(raw []byte) {
	w.t.Helper()
	if _, err := w.c.round.receiver.Ingest(w.t.Context(), w.authority.Sequencer.Node, raw); err != nil {
		w.t.Fatal(err)
	}
}

func (w *policyReplica) policy() []byte {
	w.t.Helper()
	capacity := w.b.roles.cfg.runs.capacity
	got, _, err := w.c.resync.policyForSelf(w.t.Context(), w.c.round.receiver, w.authority, w.b.local.Node, capacity)
	if err != nil {
		w.t.Fatal(err)
	}
	want, _, err := policyForSelf(w.t.Context(), w.c.round.receiver, w.authority, w.b.local.Node, capacity)
	if err != nil || !bytes.Equal(got, want) || len(got) == 0 {
		w.t.Fatalf("remembered a policy of %d bytes, a full scan finds one of %d, %v", len(got), len(want), err)
	}
	return got
}

func TestPolicyOfBAfterInstallRoundAndNewFrames(t *testing.T) {
	w := newPolicyReplica(t, 7111)
	w.mustStep()
	first := w.policy()
	w.reopens()
	if !bytes.Equal(w.policy(), first) {
		t.Fatal("another policy in the next round")
	}

	a := w.nodes[roleA]
	stream := originStream(w.authority, a.launch.Node, a.r.roles.cfg.Journal)
	journal, err := segment.OpenOriginSource(t.Context(), w.disks[roleA], stream, segment.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	own := &SharedJournal{OriginSource: journal, stream: stream}
	ref, err := record.NormalReference(first)
	if err != nil {
		t.Fatal(err)
	}
	h, m, err := storeHolder(t.Context(), w.disk, w.authority)
	if err != nil {
		t.Fatal(err)
	}
	prev := policyAt{raw: first, ref: ref, p: record.ReplicaPolicy{Serial: 1}}
	next, err := encodePolicy(own, a.launch, w.authority, m, h.Checkpoint(), w.b.local.Node, prev, record.Hash{1})
	if err != nil {
		t.Fatal(err)
	}
	w.ingests(next)
	_, frames := w.watch.during(w.dir, w.mustStep)
	if len(frames) != 1 || !bytes.Equal(w.policy(), next) {
		t.Fatalf("read %v; the newer policy is not found", frames)
	}
}
