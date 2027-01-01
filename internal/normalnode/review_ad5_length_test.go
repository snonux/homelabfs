package normalnode

// Attacks of the independent review of "Decode a journal once in a takeover" (docs/reviews/REVIEW-ad5-length.md).

import (
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"os"
	"path"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/workstats"
)

// reviewAd5Both asks node r twice for the survey, from memory and with a new look, and wants the same of both.
func reviewAd5Both(t *testing.T, what string, r *nodeReport, agreed record.Hash) error {
	t.Helper()
	kept, err1 := r.pair(t.Context(), agreed)
	had := r.memory().disk
	r.memory().disk = nil
	fresh, err2 := r.pair(t.Context(), agreed)
	if (err1 == nil) != (err2 == nil) || err1 != nil && err1.Error() != err2.Error() {
		t.Errorf("%s:\n from memory %v\n a new look  %v", what, err1, err2)
		return err2
	}
	if err1 == nil && !reflect.DeepEqual(kept, fresh) {
		t.Errorf("%s: another survey from memory", what)
	}
	if err1 == nil && !reflect.DeepEqual(had.seals.both.Both, fresh.Both) {
		t.Errorf("%s: what is kept of the survey is not what the disk says: somebody changed it", what)
	}
	return err2
}

// From S5 to I5 the memory gives what a new look gives, in every field, and nobody changed what it shares with its readers.
func TestReviewAd5MemoryIsAFreshLook(t *testing.T) {
	x := aWorld(t, 9801)
	all := func(what string) {
		t.Helper()
		for i := range 2 {
			if err := reviewAd5Both(t, what, x.at(i), x.q.Survey); err != nil {
				t.Fatal(what, err)
			}
		}
	}
	all("S5")
	if err := x.toM4(); err != nil {
		t.Fatal(err)
	}
	all("M4")
	y := x.installing()
	if err := y.toI3(); err != nil {
		t.Fatal(err)
	}
	all("I3")
	z := y.activating()
	for i := range 2 {
		if _, err := z.active(record.ReportActivated, i); err != nil {
			t.Fatal(err)
		}
	}
	all("I5")
}

func reviewAd5Files(t *testing.T, disk *vfs.Simulator, dir string) (out []string) {
	t.Helper()
	d, err := disk.OpenDir(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	for {
		entries, err := d.ReadDir(t.Context(), 64)
		for _, e := range entries {
			if name := path.Join(dir, e.Name); e.Info.Mode.IsDir() {
				out = append(out, reviewAd5Files(t, disk, name)...)
			} else {
				out = append(out, name)
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	return out
}

func reviewAd5Write(t *testing.T, disk *vfs.Simulator, name string, raw []byte) {
	t.Helper()
	for at := 1; at < len(name); at++ {
		if name[at] == '/' {
			_ = disk.Mkdir(t.Context(), name[:at], 0o700)
		}
	}
	f, err := disk.Open(t.Context(), name, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(name, err)
	}
	_, err = f.WriteAt(t.Context(), raw, 0)
	if err = errors.Join(err, f.Sync(t.Context()), f.Close()); err != nil {
		t.Fatal(name, err)
	}
}

func reviewAd5Read(t *testing.T, disk *vfs.Simulator, name string) []byte {
	t.Helper()
	info, err := disk.Stat(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	f, err := disk.Open(t.Context(), name, os.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	raw := make([]byte, info.Size)
	if _, err = f.ReadAt(t.Context(), raw, 0); err != nil && !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return raw
}

// Every file of the data disk and of the control disk in turn rots, goes, gets longer, is cut, and is another file; new files come. The ask from memory
// says what a new look says, word for word. Then the old bytes come back, and so does the survey.
func TestReviewAd5EveryFileChanges(t *testing.T) {
	x := aWorld(t, 9802)
	reviewAd5Changes(t, x.at(1), x.q.Survey, x.nodes[1].disk, x.nodes[1].control)
}

// The same over an own journal with a cut end.
func TestReviewAd5EveryFileChangesBehindACut(t *testing.T) {
	w := newLastWorld(t, 9804)
	w.works(2)
	b, c := w.reported()
	if b.cuts, c.cuts = true, true; !c.beganAnother(4) {
		t.Fatal("no journal")
	}
	x, ok := w.chooses(b, c, 1)
	if !ok {
		t.Fatal("A selected nothing")
	}
	if d, err := x.at(1).read(t.Context()); err != nil || len(d.torn) != 1 {
		t.Fatal(d, err)
	}
	reviewAd5Counts(t, "the cut end", x.at(1), x.q.Survey)
	reviewAd5Changes(t, x.at(1), x.q.Survey, c.disk, c.control)
}

// The same over sealed instances, at a node that trimmed below an agreed start and at one that did not.
func TestReviewAd5EveryFileChangesOfInstances(t *testing.T) {
	rng := rand.New(rand.NewPCG(11401, 1))
	world := newStarted(t, 11401, [2]int{0, 1}, 2, false, rng)
	x := world.stands(rng)
	if err := x.toS5(); err != nil {
		t.Fatal(err)
	}
	for i, role := range []int{roleB, roleC} {
		r := x.node[i]
		reviewAd5Counts(t, "node "+strconv.Itoa(i), r, x.q.Survey)
		reviewAd5Changes(t, r, x.q.Survey, world.disks[role], nil)
	}
}

// reviewAd5Counts logs what the same ask costs the second time.
func reviewAd5Counts(t *testing.T, what string, r *nodeReport, survey record.Hash) {
	t.Helper()
	var did workstats.Snapshot
	frames := 0
	for range 2 {
		before := workstats.Read()
		b, err := r.pair(t.Context(), survey)
		if err != nil {
			t.Fatal(err)
		}
		did, frames = workstats.Read().Sub(before), 0
		for _, j := range b.disk.disk.Journals {
			frames += len(j.Frames)
		}
	}
	t.Logf("%s: %d frames on the disk, %d read, %d decoded", what, frames, did.FramesRead, did.FramesDecoded)
}

func reviewAd5Changes(t *testing.T, r *nodeReport, survey record.Hash, data, control *vfs.Simulator) {
	t.Helper()
	disks := map[string]*vfs.Simulator{"data": data}
	if control != nil {
		disks["control"] = control
	}
	tried, refused := 0, 0
	try := func(what string, change, back func()) {
		t.Helper()
		if _, err := r.pair(t.Context(), survey); err != nil || r.memory().disk.seals == nil {
			t.Fatalf("before %s: %v", what, err)
		}
		change()
		if reviewAd5Both(t, what, r, survey) != nil {
			refused++
		}
		tried++
		back()
		r.memory().disk = nil
	}
	for of, disk := range disks {
		files := reviewAd5Files(t, disk, ".")
		for i, name := range files {
			if len(files) > 150 && i%23 != 0 && !strings.Contains(name, ".anchor") && !strings.HasSuffix(name, "0.seal") { // the anchors, the first seals, and some frames
				continue
			}
			raw := reviewAd5Read(t, disk, name)
			if len(raw) == 0 {
				continue
			}
			back := func() { reviewAd5Write(t, disk, name, raw) }
			flipped := append([]byte(nil), raw...)
			flipped[len(raw)/2] ^= 1
			try(of+" rots "+name, func() { reviewAd5Write(t, disk, name, flipped) }, back)
			try(of+" is cut "+name, func() { reviewAd5Write(t, disk, name, raw[:len(raw)/2]) }, back)
			try(of+" is longer "+name, func() { reviewAd5Write(t, disk, name, append(append([]byte(nil), raw...), 0)) }, back)
			try(of+" is gone "+name, func() {
				if err := disk.Unlink(t.Context(), name); err != nil {
					t.Fatal(err)
				}
			}, back)
			try(of+" is a new file with its bytes "+name, func() {
				if err := disk.Unlink(t.Context(), name); err != nil {
					t.Fatal(err)
				}
				back()
			}, back)
		}
	}
	d, err := r.read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range d.disk.Journals {
		dir, own := segment.OriginDirectory(j.Stream), j.Stream.Origin == r.self.Node
		if !own {
			dir = receiver.CopyDirectory(j.Stream)
		}
		if len(j.Frames) == 0 {
			continue
		}
		at, err := record.PlaceOf(j.Frames[len(j.Frames)-1])
		if err != nil {
			t.Fatal(err)
		}
		next := at.Sequence + 1
		names := []string{dir + "/" + segment.FrameName(next), dir + "/" + segment.FrameName(next+1), dir + "/foreign",
			segment.TornEvidenceDirectory(j.Stream) + "/" + segment.FrameName(2), segment.SuffixEvidenceDirectory(j.Stream) + "/x", strings.Replace(dir, "replica-v3", "replica-quarantine-v3", 1) + "/x"}
		for _, name := range names {
			had := []byte(nil)
			if _, err := data.Stat(t.Context(), name); err == nil { // a cut end
				had = reviewAd5Read(t, data, name)
			}
			for _, raw := range [][]byte{j.Frames[0], j.Frames[0][:60], {}} {
				try("comes "+name, func() { reviewAd5Write(t, data, name, raw) }, func() {
					if had != nil {
						reviewAd5Write(t, data, name, had)
						return
					}
					if err := data.Unlink(t.Context(), name); err != nil {
						t.Fatal(err)
					}
				})
			}
		}
	}
	t.Logf("%d changes, %d refused", tried, refused)
}

// An ask whose time ends at any open gives nothing, and the next one all.
func TestReviewAd5TimeEndsInTheCompare(t *testing.T) {
	var opens, stop int
	var cancel context.CancelFunc
	x := aWorld(t, 9803, func(x *choosing) {
		n := x.nodes[1]
		x.pairOf.nodes[n.starts[0].Node] = n.launch(func(d *vfs.Simulator) segment.Backend {
			if d != n.disk {
				return d
			}
			return &reviewAd5Stops{d, func() {
				if opens++; stop > 0 && opens == stop {
					cancel()
				}
			}}
		})
	})
	r := x.at(1)
	opens = 0
	if _, err := r.pair(t.Context(), x.q.Survey); err != nil {
		t.Fatal(err)
	}
	ends := 0
	for all, n := opens, 1; n < all; n += 1 + all/40 {
		var ctx context.Context
		ctx, cancel = context.WithCancel(t.Context())
		opens, stop = 0, n
		if _, err := r.pair(ctx, x.q.Survey); err != nil {
			ends++
		}
		cancel()
		stop = 0
		if err := reviewAd5Both(t, "behind stop "+strconv.Itoa(n), r, x.q.Survey); err != nil {
			t.Fatal(err)
		}
	}
	if ends < 10 {
		t.Fatalf("%d asks ended", ends)
	}
}

type reviewAd5Stops struct {
	*vfs.Simulator
	opened func()
}

func (s *reviewAd5Stops) Open(ctx context.Context, name string, flag int, perm os.FileMode) (vfs.File, error) {
	s.opened()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s.Simulator.Open(ctx, name, flag, perm)
}

// The start of a survey is not asked for again: a store that gives it no more ends an ask with a new look, and not one from memory.
func TestReviewAd5TheStartIsAskedForAgain(t *testing.T) {
	rng := rand.New(rand.NewPCG(11401, 1))
	world := newStarted(t, 11401, [2]int{0, 1}, 6, false, rng)
	x := world.stands(rng)
	if err := x.toS5(); err != nil {
		t.Fatal(err)
	}
	r := x.node[0]
	ask := func() (workstats.Snapshot, error) {
		before := workstats.Read()
		_, err := r.pair(t.Context(), x.q.Survey)
		return workstats.Read().Sub(before), err
	}
	for range 2 {
		did, err := ask()
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("a pair that trimmed: %d frames read, %d decoded", did.FramesRead, did.FramesDecoded)
	}
	cfg := world.nodes[roleB].r.roles.cfg.runs
	had := cfg.starts
	cfg.starts = nil
	defer func() { cfg.starts = had }()
	_ = reviewAd5Both(t, "no store of starts", r, x.q.Survey)
}

// A look verified a sealed copy, and its time ended before all of it was read. Then a frame that no look kept is another whole one. A new look finds
// that the seal is not of it, and so must one that goes on. No span is the other way to such a frame: settle drops a span with more than keptMost names.
func TestReviewAd5AFrameNobodyKept(t *testing.T) {
	had := trimLimits
	trimLimits.Instance.Segments = 2
	defer func() { trimLimits = had }()
	u := newUnopened(t)
	raw := ownFrameOf(t, u.a, 1, u.auth.Sequencer)
	other := ownFrameOf(t, u.a, 1, record.Launch{Node: u.a.Origin, Incarnation: id(97)})
	goesOn := func(what string, kept *planKept) bool {
		u.write(u.at(u.a, 1), other)
		defer u.write(u.at(u.a, 1), raw)
		anew := u.n.planDiskFrom(t.Context(), u.auth, u.hash(), &planKept{})
		if anew.all() {
			t.Fatal("a new look does not see it either")
		}
		if !kept.unchanged(t.Context()) {
			return false
		}
		if d := u.n.planDiskFrom(t.Context(), u.auth, u.hash(), kept); d.all() {
			t.Errorf("%s: an ask that goes on takes it, and a new look says: %v", what, anew.doubt())
		}
		return true
	}
	kept := planKept{most: 1 << 20}
	if d := u.n.planDiskFrom(t.Context(), u.auth, u.hash(), &kept); !d.all() {
		t.Fatal(d.doubt())
	}
	if goesOn("all is kept", &kept) {
		t.Error("a frame that is kept is another one, and nobody sees it")
	}
	kept.streams[u.a].spans = nil
	goesOn("no span of it", &kept)
	for n := 1; n < 60; n++ {
		ctx, cancel := context.WithCancel(t.Context())
		opened := 0
		u.disk.look = func(string) error {
			if opened++; opened > n {
				cancel()
			}
			return ctx.Err()
		}
		kept := planKept{most: 1 << 20}
		d := u.n.planDiskFrom(ctx, u.auth, u.hash(), &kept)
		u.disk.look = nil
		cancel()
		if d.all() {
			t.Logf("%d opens are enough", n)
			break
		}
		if kept.looks.StillSealed(t.Context()) && len(kept.streams) > 0 {
			goesOn("the time ended after "+strconv.Itoa(n)+" opens", &kept)
		}
	}
}

// What is in memory between two asks, and the most while one runs, above what the world itself has.
func TestReviewAd5Heap(t *testing.T) {
	slots, _ := strconv.Atoi(os.Getenv("HOMELABFS_CHOICE_SLOTS"))
	size, _ := strconv.Atoi(os.Getenv("HOMELABFS_CHOICE_BYTES"))
	if slots == 0 {
		slots, size = 300, 12
	}
	w := newLastWorld(t, 971, func(rc *RoleConfig) { rc.Limits = ledgerLimits(1024) })
	w.whole = true
	w.overwrites(min(slots, 40), size)
	_ = w.p.closeStore()
	w.grow(slots)
	b, c := w.reported()
	x, ok := w.chooses(b, c, 1)
	if !ok {
		t.Fatal("nothing was selected")
	}
	r := x.at(0)
	r.settings.limits = ledgerLimits(32768)
	for i := range 2 {
		x.at(i).memory().disk, x.at(i).memory().look = nil, nil
	}
	runtime.GC()
	world := live()
	now := func() int64 { runtime.GC(); return int64(live()-world) >> 20 } //nolint:gosec // MiB
	for _, ask := range []struct {
		name string
		do   func() error
	}{
		{"survey, a new look", func() error { _, err := r.pair(t.Context(), x.q.Survey); return err }},
		{"survey again", func() error { _, err := r.pair(t.Context(), x.q.Survey); return err }},
		{"L1", func() error { _, err := x.says(record.ReportSelect, 0); return err }},
		{"L1 again", func() error { _, err := x.says(record.ReportSelect, 0); return err }},
		{"a copy has a new file", func() error { // as behind S2: the look reads that copy anew, beside what is kept of it
			d, err := r.read(t.Context())
			if err != nil {
				return err
			}
			for _, j := range d.disk.Journals {
				if n := len(j.Frames); n > 0 && j.Stream.Origin != r.self.Node {
					name := receiver.CopyDirectory(j.Stream) + "/" + segment.FrameName(uint64(n))
					if err := b.disk.Unlink(t.Context(), name); err != nil {
						return err
					}
					reviewAd5Write(t, b.disk, name, j.Frames[n-1])
				}
			}
			_, err = r.pair(t.Context(), x.q.Survey)
			return err
		}},
		{"survey, memory too old", func() error {
			r.memory().disk.since = r.memory().disk.since.Add(-keptFor)
			_, err := r.pair(t.Context(), x.q.Survey)
			return err
		}},
	} {
		had := now()
		var err error
		took, most := costs(func() { err = ask.do() })
		if err != nil {
			t.Fatal(ask.name, err)
		}
		t.Logf("%-24s %8v  before %4d MiB, most %4d MiB, behind it %4d MiB", ask.name, took.Round(1e6), had, had+int64(most>>20), now()) //nolint:gosec // MiB
	}
	t.Logf("%d MiB of frames are kept", r.memory().disk.kept.took>>20)
}
