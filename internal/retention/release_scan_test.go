package retention

import (
	"context"
	"errors"
	"io/fs"
	"reflect"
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
