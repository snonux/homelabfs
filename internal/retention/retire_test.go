package retention

import (
	"context"
	"crypto/sha256"
	"errors"
	"io/fs"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

func (f *trimFixture) mustTrim(through uint64) {
	f.t.Helper()
	if res, err := f.trim(); err != nil || res.Through != through {
		f.t.Fatalf("trim: %+v %v", res, err)
	}
	f.src = f.open(f.sim)
}

func (f *trimFixture) appendThrough(last uint64) {
	f.t.Helper()
	for n := nextSequence(f.src); n <= last; n++ {
		if _, err := f.src.Append(f.ctx, trimFrame(f.t, n)); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *trimFixture) retire(want int) {
	f.t.Helper()
	if n, err := RetireIntents(f.ctx, f.sim, trimIntentDir, trimStream, f.src); n != want || err != nil {
		f.t.Fatalf("retired %d intents, want %d: %v", n, want, err)
	}
}

func intentName(lease byte) string { return "reclaim-" + uid(lease).String() }

// Once a later release is complete, the intents of earlier ones go; those of
// the authoritative anchor's release stay as evidence, whatever their number
// (task ib5).
func TestRetireIntentsKeepsCurrentRelease(t *testing.T) {
	f := newTrimFixture(t, vfs.Lose)
	f.retire(0) // no anchor
	faulty := newFaultFS(f.sim, -1)
	faulty.once = true
	faulty.before = func() {
		if n := len(*faulty.ops); n > 0 && (*faulty.ops)[n-1] == "rename "+segment.OriginDirectory(trimStream)+"/"+segment.OriginAnchorName(2) {
			*faulty.left = 0
		}
	}
	if _, err := Trim(f.ctx, f.config(faulty)); !errors.Is(err, errInjected) { // lease 0x91
		t.Fatal(err)
	}
	f.src = f.open(f.sim)
	f.retire(0)
	f.mustTrim(6) // lease 0x92 finishes the release of 0x91
	f.retire(0)
	f.appendThrough(13)
	f.leases.floors, f.leases.cover = floors(nil), 13
	f.mustTrim(12) // lease 0x93
	f.retire(2)
	if got := f.intents(); !slices.Equal(got, []string{intentName(0x93)}) {
		t.Fatalf("intents left: %v", got)
	}
	f.retire(0)
	f.sim.Crash()
	if got := f.intents(); !slices.Equal(got, []string{intentName(0x93)}) {
		t.Fatalf("intents after a crash: %v", got)
	}
}

// While a release is unfinished nothing is retired, also not older intents.
func TestRetireIntentsWaitsForReclaim(t *testing.T) {
	for _, unlinks := range []int{0, 1, 6, 7} { // whole run, remnant and an instance, an instance, a remnant only
		f := newTrimFixture(t, vfs.Lose)
		f.mustTrim(6)
		f.appendThrough(13)
		f.leases.floors, f.leases.cover = floors(nil), 13
		faulty := newFaultFS(f.sim, -1)
		seen := 0
		faulty.before = func() {
			if n := len(*faulty.ops); n > 0 && (*faulty.ops)[n-1] == "syncdir "+trimSpool && len(f.src.Anchors()) == 1 {
				if _, err := f.sim.Stat(f.ctx, segment.OriginDirectory(trimStream)+"/"+segment.OriginAnchorName(4)); err == nil && seen == 0 {
					seen, *faulty.left = 1, unlinks
				}
			}
		}
		if _, err := Trim(f.ctx, f.config(faulty)); !errors.Is(err, errInjected) || seen == 0 {
			t.Fatal(err)
		}
		f.src = f.open(f.sim)
		if len(f.src.LowerInstances()) == 0 && !f.src.Remnant() {
			t.Fatalf("%d unlinks: nothing left to reclaim", unlinks)
		}
		f.retire(0)
		if got := f.intents(); len(got) != 2 {
			t.Fatalf("intents %v", got)
		}
		f.mustTrim(12)
		f.retire(1)
	}
}

// Only whole intents of this stream under their own lease's name are retired:
// torn, renamed and foreign files are not ours to judge.
func TestRetireIntentsKeepsWhatItCannotJudge(t *testing.T) {
	f := newTrimFixture(t, vfs.Lose)
	f.mustTrim(6)
	first := readSim(t, f.sim, trimIntentDir+"/"+intentName(0x91))
	in, err := DecodeReclaimIntent(first)
	if err != nil {
		t.Fatal(err)
	}
	foreign := in
	foreign.Lease, foreign.Last.Stream.Journal, foreign.Anchor = uid(0x71), uid(0x72), nil
	own := in // the release frame of another own journal
	own.Lease, own.Release.Stream.Journal, own.Anchor = uid(0x73), uid(0x72), nil
	keep := []string{intentName(0x71), intentName(0x73), intentName(0x74), intentName(0x75), "note"}
	for i, data := range [][]byte{encodeIntent(t, foreign), encodeIntent(t, own), first[:len(first)/2], first, first} {
		if err := writeExclusive(f.ctx, f.sim, trimIntentDir, keep[i], data); err != nil {
			t.Fatal(err)
		}
	}
	f.appendThrough(13)
	f.leases.floors, f.leases.cover = floors(nil), 13
	f.mustTrim(12)
	f.retire(1)
	got := f.intents()
	slices.Sort(got)
	want := append(slices.Clone(keep), intentName(0x92))
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("left %v, want %v", got, want)
	}
}

func encodeIntent(t *testing.T, in ReclaimIntent) []byte {
	t.Helper()
	b, err := EncodeReclaimIntent(in)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A failed or interrupted retirement reports the error, and the next one
// finishes it; the stream is never touched.
func TestRetireFailuresAreRetried(t *testing.T) {
	for k := range 4 {
		f := newTrimFixture(t, vfs.Lose)
		f.mustTrim(6)
		f.appendThrough(13)
		f.leases.floors, f.leases.cover = floors(nil), 13
		f.mustTrim(12)
		if err := writeExclusive(f.ctx, f.sim, trimSpool, "tmp-"+uid(0x70).String()+"-anchor", []byte("x")); err != nil {
			t.Fatal(err)
		}
		faulty := newFaultFS(f.sim, k)
		_, ierr := RetireIntents(f.ctx, faulty, trimIntentDir, trimStream, f.src)
		_, serr := RetireSpooled(f.ctx, faulty)
		if err := errors.Join(ierr, serr); !errors.Is(err, errInjected) {
			t.Fatalf("step %d: %v", k, err)
		}
		f.sim.Crash()
		f.src = f.open(f.sim)
		if _, err := RetireIntents(f.ctx, f.sim, trimIntentDir, trimStream, f.src); err != nil {
			t.Fatal(err)
		}
		if _, err := RetireSpooled(f.ctx, f.sim); err != nil {
			t.Fatal(err)
		}
		if in, sp := f.intents(), f.list(trimSpool); len(in) != 1 || len(sp) != 0 {
			t.Fatalf("step %d: intents %v spool %v", k, in, sp)
		}
	}
	f := newTrimFixture(t, vfs.Lose)
	f.mustTrim(6)
	ctx, stop := context.WithCancel(f.ctx)
	stop()
	if _, err := RetireIntents(ctx, f.sim, trimIntentDir, trimStream, f.src); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: %v", err)
	}
}

// Crashed publications of a trim leave spool files; those go, files of a
// resync install or of anybody else stay. No spool is no error.
func TestRetireSpooled(t *testing.T) {
	f := newTrimFixture(t, vfs.Lose)
	if n, err := RetireSpooled(f.ctx, f.sim); n != 0 || err != nil {
		t.Fatalf("no spool: %d %v", n, err)
	}
	mkdirAll(t, f.sim, trimSpool)
	lease := uid(0x70).String()
	keep := []string{"note", "tmp-" + lease, "tmp-" + lease + "-other", "tmp-x-anchor", "tmp-" + lease + "x-anchor"}
	for _, name := range append([]string{"tmp-" + lease + "-release", "tmp-" + lease + "-anchor"}, keep...) {
		if err := writeExclusive(f.ctx, f.sim, trimSpool, name, []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := RetireSpooled(f.ctx, f.sim); n != 2 || err != nil {
		t.Fatalf("retired %d: %v", n, err)
	}
	f.sim.Crash()
	got := f.list(trimSpool)
	slices.Sort(got)
	slices.Sort(keep)
	if !slices.Equal(got, keep) {
		t.Fatalf("spool holds %v, want %v", got, keep)
	}
}

// An intent that could not be written whole is removed again: the trim it
// was for did nothing, and retries on a full disk must not pile up.
func TestTrimDropsFailedIntent(t *testing.T) {
	for _, step := range []string{"write ", "sync ", "syncdir "} {
		f := newTrimFixture(t, vfs.Lose)
		faulty := newFaultFS(f.sim, -1)
		faulty.once = true
		fired := false
		prev := map[string]string{"write ": "create ", "sync ": "write ", "syncdir ": "sync "}[step]
		faulty.before = func() {
			if n := len(*faulty.ops); n > 0 && !fired && (*faulty.ops)[n-1] == prev+trimIntentDir+"/"+intentName(0x91) {
				fired, *faulty.left = true, 0
			}
		}
		if res, err := Trim(f.ctx, f.config(faulty)); !errors.Is(err, errInjected) || res.Anchor != nil {
			t.Fatalf("%s: %+v %v", step, res, err)
		}
		if got := f.intents(); len(got) != 0 {
			t.Fatalf("%s: left %v", step, got)
		}
	}
}

// While the newest release frame is undischarged no other one is written,
// whatever checkpoint or prefix the next grant names: the replicas that miss
// the old frame would miss the new one too (task ib5).
func TestTrimWritesNoSecondUndischargedRelease(t *testing.T) {
	f := newTrimFixture(t, vfs.Lose)
	f.blockers = []record.Launch{trimReplica}
	if _, err := f.trim(); !errors.Is(err, ErrNotDischarged) {
		t.Fatal(err)
	}
	next := record.Hash(sha256.Sum256([]byte("closure checkpoint D2")))
	f.leases.checkpoint = &next
	for _, floor := range []uint64{7, 4} {
		f.leases.floors = floors(map[uint16]uint64{2: floor})
		res, err := f.trim()
		if !errors.Is(err, ErrNotDischarged) || !slices.Equal(res.Undischarged, f.blockers) || res.Release.Sequence != 9 || res.Changed {
			t.Fatalf("floor %d: %+v %v", floor, res, err)
		}
	}
	if n := len(f.releases(f.src)); n != 1 {
		t.Fatalf("%d release frames", n)
	}
	f.blockers = nil
	f.leases.floors = floors(map[uint16]uint64{2: 7})
	res, err := f.trim()
	if err != nil || res.Reused || res.Release.Sequence != 10 || res.Anchor == nil || res.Anchor.Checkpoint != next {
		t.Fatalf("discharged: %+v %v", res, err)
	}
	f.open(f.sim)
}

// A stream that ordinary appends filled up to the reserve still takes its
// release frame and is trimmed, after which it takes appends again; without
// the reserve it never could (task ib5).
func TestTrimFullStreamWithReserve(t *testing.T) {
	for _, reserve := range []bool{false, true} {
		f := newTrimFixture(t, vfs.Lose)
		f.limit.Instances = 4
		f.src = f.open(f.sim)
		if reserve {
			if err := f.src.ReserveRelease(f.ctx, []record.UUID{}); err != nil {
				t.Fatal(err)
			}
		}
		var err error
		for n := uint64(9); err == nil; n++ {
			_, err = f.src.Append(f.ctx, trimFrame(t, n))
		}
		if !errors.Is(err, segment.ErrLimit) {
			t.Fatal(err)
		}
		res, err := f.trim()
		if !reserve {
			if !errors.Is(err, segment.ErrLimit) || res.Changed {
				t.Fatalf("without the reserve: %+v %v", res, err)
			}
			continue
		}
		if err != nil || res.Through != 6 {
			t.Fatalf("%+v %v", res, err)
		}
		if err := f.src.Reopen(f.ctx); err != nil {
			t.Fatal(err)
		}
		f.appendThrough(12)
	}
}

// The reserve is counted in frames of at most this many bytes.
func TestReleaseFrameFitsReservedSize(t *testing.T) {
	f := newTrimFixture(t, vfs.Lose)
	f.leases.floors = floors(map[uint16]uint64{1: 7, 2: 7, 3: 7, 4: 7, 5: 7, 6: 7, 7: 7, 8: 7, 9: 7, 10: 7, 11: 7})
	res, err := f.trim()
	if err != nil {
		t.Fatal(err)
	}
	b := readSim(t, f.sim, segment.OriginDirectory(trimStream)+"/"+segmentFrameName(res.Release.Sequence))
	if len(b) > segment.ReleaseRoomBytes {
		t.Fatalf("release frame of %d bytes, %d reserved", len(b), segment.ReleaseRoomBytes)
	}
}

// A lease that was used before has an intent that is another trim's evidence:
// the trim is refused and that file stays as it is (review ib5, N1).
func TestTrimKeepsIntentOfReusedLease(t *testing.T) {
	f := newTrimFixture(t, vfs.Lose)
	f.mustTrim(6)
	name := trimIntentDir + "/" + intentName(0x91)
	before := readSim(t, f.sim, name)
	f.appendThrough(13)
	f.leases.floors, f.leases.cover, f.leases.next = floors(nil), 13, 0
	if res, err := f.trim(); !errors.Is(err, ErrGrant) || res.Anchor != nil {
		t.Fatalf("%+v %v", res, err)
	}
	if got := f.intents(); !slices.Equal(got, []string{intentName(0x91)}) || !slices.Equal(readSim(t, f.sim, name), before) {
		t.Fatalf("intents %v", got)
	}
}

// A trim that is cancelled while it writes its intent removes it all the same.
func TestTrimDropsCancelledIntent(t *testing.T) {
	f := newTrimFixture(t, vfs.Lose)
	ctx, cancel := context.WithCancel(f.ctx)
	faulty := newFaultFS(f.sim, -1)
	faulty.before = func() {
		if n := len(*faulty.ops); n > 0 && (*faulty.ops)[n-1] == "create "+trimIntentDir+"/"+intentName(0x91) {
			cancel()
		}
	}
	if res, err := Trim(ctx, f.config(faulty)); !errors.Is(err, context.Canceled) || res.Anchor != nil {
		t.Fatalf("%+v %v", res, err)
	}
	if got := f.intents(); len(got) != 0 {
		t.Fatalf("left %v", got)
	}
}

// Only a RELEASE anchor finishes a release: under a RESYNC anchor intents
// stay, whatever they name.
func TestRetireIntentsNeedsReleaseBasis(t *testing.T) {
	f := newTrimFixture(t, vfs.Lose)
	f.mustTrim(6)
	in, err := DecodeReclaimIntent(readSim(t, f.sim, trimIntentDir+"/"+intentName(0x91)))
	if err != nil {
		t.Fatal(err)
	}
	mkdirAll(t, f.sim, segment.OriginDirectory(copyStream))
	cp, err := segment.OpenRollingOriginSource(f.ctx, f.sim, copyStream, f.limit)
	if err != nil {
		t.Fatal(err)
	}
	policy := in.Release
	policy.Sequence, policy.Kind = in.Release.Sequence+1, record.NormalReplicaPolicyKind
	if done, err := cp.InstallResync(f.ctx, segment.ResyncInstall{Policy: policy, Checkpoint: trimCP, Through: 20, LastHash: record.Hash{1},
		TempName: func() string { return "tmp-resync" }}); !done || err != nil {
		t.Fatalf("install: %v %v", done, err)
	}
	if cp, err = segment.OpenRollingOriginSource(f.ctx, f.sim, copyStream, f.limit); err != nil {
		t.Fatal(err)
	}
	in.Lease, in.Last.Stream, in.Last.Creator.Node, in.Anchor = uid(0x71), copyStream, copyStream.Origin, nil
	if err := writeExclusive(f.ctx, f.sim, trimIntentDir, intentName(0x71), encodeIntent(t, in)); err != nil {
		t.Fatal(err)
	}
	if n, err := RetireIntents(f.ctx, f.sim, trimIntentDir, copyStream, cp); n != 0 || err != nil {
		t.Fatalf("retired %d: %v", n, err)
	}
}

// brokenFS fails to open one file and lets only some unlinks through.
type brokenFS struct {
	segment.Backend
	unreadable string
	unlinks    int
}

func (b *brokenFS) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	if name == b.unreadable {
		return nil, errInjected
	}
	return b.Backend.Open(ctx, name, flag, perm)
}

func (b *brokenFS) Unlink(ctx context.Context, name string) error {
	if b.unlinks == 0 {
		return fs.ErrNotExist
	}
	b.unlinks--
	return b.Backend.Unlink(ctx, name)
}

// An intent that cannot be read is reported and does not hold up the others.
func TestRetireIntentsPassesUnreadable(t *testing.T) {
	for _, lease := range []byte{0x91, 0x92} {
		f := newTrimFixture(t, vfs.Lose)
		for through := uint64(6); through <= 18; through += 6 {
			f.appendThrough(through + 1)
			f.leases.floors, f.leases.cover = floors(nil), through+1
			f.mustTrim(through)
		}
		broken := &brokenFS{Backend: f.sim, unreadable: trimIntentDir + "/" + intentName(lease), unlinks: -1}
		if n, err := RetireIntents(f.ctx, broken, trimIntentDir, trimStream, f.src); n != 1 || !errors.Is(err, errInjected) {
			t.Fatalf("retired %d: %v", n, err)
		}
		got := f.intents()
		slices.Sort(got)
		if !slices.Equal(got, []string{intentName(lease), intentName(0x93)}) {
			t.Fatalf("left %v", got)
		}
	}
}

// Only an absent spool means that nothing was published: a file that is gone
// after others were removed is another trimmer's work and is reported.
func TestRetireSpooledReportsMissingFile(t *testing.T) {
	f := newTrimFixture(t, vfs.Lose)
	mkdirAll(t, f.sim, trimSpool)
	for _, suffix := range []string{releaseSuffix, anchorSuffix} {
		if err := writeExclusive(f.ctx, f.sim, trimSpool, spoolPrefix+uid(0x70).String()+suffix, []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := RetireSpooled(f.ctx, &brokenFS{Backend: f.sim, unlinks: 1}); n != 1 || !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("retired %d: %v", n, err)
	}
}
