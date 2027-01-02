package retention

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// countFS counts the opens.
type countFS struct {
	segment.Backend
	opens *int
}

func (b countFS) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	*b.opens++
	return b.Backend.Open(ctx, name, flag, perm)
}

// A scan from any moment before the trim gives the trim that no scan gives: before the release that the trim uses was written, behind it, and
// before an earlier trim unlinked releases that the scan saw.
func TestTrimWithAScanFromAnyMomentBefore(t *testing.T) {
	type step struct {
		name string
		do   func(f *trimFixture) error
	}
	trims := func(f *trimFixture) error {
		_, err := f.trim()
		return errors.Join(err, f.src.Reopen(f.ctx)) // as Trim wants it
	}
	steps := []step{
		{"a release that nobody discharged", func(f *trimFixture) error {
			f.blockers = []record.Launch{trimReplica}
			if _, err := f.trim(); !errors.Is(err, ErrNotDischarged) {
				return errors.Join(errors.New("it went on"), err)
			}
			return nil
		}},
		{"more frames", func(f *trimFixture) error {
			f.appendThrough(13)
			f.leases.floors, f.leases.cover = floors(nil), 13
			f.blockers = nil
			return nil
		}},
		{"the release is used", trims},
		{"the release itself goes", trims},
		{"frames behind it", func(f *trimFixture) error {
			n := f.src.Next() + 6
			f.appendThrough(n)
			f.leases.cover = n
			return nil
		}},
	}
	// run does the first n steps, with a scan before step from (-1: none), and then a trim with it.
	run := func(t *testing.T, n, from int) (TrimResult, int, uint64, error) {
		f := newTrimFixture(t, vfs.Lose)
		var scan *ReleaseScan
		for i := 0; i <= n; i++ {
			if i == from {
				var err error
				if scan, err = ScanReleases(f.ctx, f.src, trimStream); err != nil {
					t.Fatal(err)
				}
			}
			if i < n {
				if err := steps[i].do(f); err != nil {
					t.Fatalf("%s: %v", steps[i].name, err)
				}
			}
		}
		saw := 0
		if scan != nil {
			saw = len(scan.found)
		}
		cfg := f.config(f.sim)
		cfg.Scan = scan
		res, err := Trim(f.ctx, cfg)
		return res, saw, f.src.Next(), err
	}
	seen := 0
	for n := range len(steps) + 1 {
		want, _, end, wantErr := run(t, n, -1)
		for from := 0; from <= n; from++ {
			got, saw, at, err := run(t, n, from)
			if !reflect.DeepEqual(got, want) || (err == nil) != (wantErr == nil) || err != nil && err.Error() != wantErr.Error() || at != end {
				t.Errorf("%d steps, the scan before step %d: %+v %v up to %d, and without a scan %+v %v up to %d", n, from, got, err, at, want, wantErr, end)
			}
			seen += saw
		}
	}
	if seen == 0 {
		t.Error("no scan saw a release")
	}
}

// With a scan the trim reads only the frames that came since, however long the stream is.
func TestTrimWithAScanReadsOnlyWhatCameSince(t *testing.T) {
	reads := func(frames uint64, scanned bool) int {
		f := newTrimFixture(t, vfs.Lose)
		f.appendThrough(frames)
		opens := 0
		f.src = f.open(countFS{f.sim, &opens})
		cfg := f.config(f.sim)
		if scanned {
			var err error
			if cfg.Scan, err = ScanReleases(f.ctx, f.src, trimStream); err != nil {
				t.Fatal(err)
			}
		}
		f.appendThrough(frames + 1)
		opens = 0
		if _, err := Trim(f.ctx, cfg); err != nil {
			t.Fatal(err)
		}
		return opens
	}
	short, long, without := reads(10, true), reads(40, true), reads(40, false)
	t.Logf("opens of the own stream's files: %d of 10 frames and %d of 40 with a scan, %d of 40 without", short, long, without)
	if short != long || without < long+40 {
		t.Error("the trim reads what the scan had read")
	}
}

// A scan of another stream is not used.
func TestTrimIgnoresAScanOfAnotherStream(t *testing.T) {
	f := newMovedFixture(t)
	f.blockers = nil
	other := trimStream
	other.Origin = uid(0x77)
	cfg := f.config(f.sim)
	var err error
	if cfg.Scan, err = ScanReleases(f.ctx, f.src, other); err != nil {
		t.Fatal(err)
	}
	if res, err := Trim(f.ctx, cfg); err != nil || res.Through != 6 || !res.Reused {
		t.Fatalf("%+v %v", res, err)
	}
}

// A release that is damaged between the scan and the trim is not used, and nothing is unlinked.
func TestTrimRefusesAReleaseDamagedBehindTheScan(t *testing.T) {
	f := newMovedFixture(t)
	f.blockers = nil
	cfg := f.config(f.sim)
	var err error
	if cfg.Scan, err = ScanReleases(f.ctx, f.src, trimStream); err != nil {
		t.Fatal(err)
	}
	before := f.list(segment.OriginDirectory(trimStream))
	name := segment.OriginDirectory(trimStream) + "/" + segmentFrameName(f.releases(f.src)[0].Sequence)
	file, err := f.sim.Open(f.ctx, name, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteAt(f.ctx, []byte{0xff, 0xff, 0xff}, 60); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if res, err := Trim(f.ctx, cfg); err == nil || len(res.Reclaimed) != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	if after := f.list(segment.OriginDirectory(trimStream)); !slices.Equal(before, after) {
		t.Fatalf("%v, and before %v", after, before)
	}
}

// openFS calls each before it opens a file to read it.
type openFS struct {
	segment.Backend
	each *func()
}

func (b openFS) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	if each := *b.each; each != nil && flag == os.O_RDONLY {
		*b.each = nil // not for the files that each itself opens
		each()
		*b.each = each
	}
	return b.Backend.Open(ctx, name, flag, perm)
}

// Writers that go on beside a scan do not keep it reading: it ends at the end that it found. The trim reads the rest.
func TestAScanEndsBesideAWriter(t *testing.T) {
	f := newMovedFixture(t)
	f.blockers = nil
	var each func()
	f.src = f.open(openFS{f.sim, &each})
	end := f.src.Next()
	each = func() {
		if n := f.src.Next(); n < end+20 {
			f.appendThrough(n) // one more for each frame that the scan reads
		}
	}
	scan, err := ScanReleases(f.ctx, f.src, trimStream)
	each = nil
	if err != nil || scan.cursor.Position().Sequence != end-1 || f.src.Next() < end+5 {
		t.Fatalf("the scan ended at %d, not at %d, and the stream at %d: %v", scan.cursor.Position().Sequence, end-1, f.src.Next(), err)
	}
	cfg := f.config(f.sim)
	cfg.Scan = scan
	if res, err := Trim(f.ctx, cfg); err != nil || res.Through != 6 || !res.Reused || scan.cursor.Position().Sequence+1 != f.src.Next() {
		t.Fatalf("%+v %v", res, err)
	}
}
