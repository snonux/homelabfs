package powercut

import (
	"context"
	"io/fs"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The attack of the second review (R2, R3): the disk runs full between two frames, and
// then something is wrong with the start on it.

// brokenStart refuses, once a write has failed, to open a journal file (open) or to
// truncate one (cut).
type brokenStart struct {
	storage.Filesystem
	broken    *atomic.Bool
	open, cut error
}

type brokenFile struct {
	vfs.File
	d brokenStart
}

func (d brokenStart) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	journal := strings.HasSuffix(name, ".hfj")
	if journal && d.broken.Load() && d.open != nil {
		return nil, d.open
	}
	f, err := d.Filesystem.Open(ctx, name, flag, perm)
	if err != nil || !journal {
		return f, err
	}
	return brokenFile{f, d}, nil
}

func (f brokenFile) Truncate(ctx context.Context, size int64) error {
	if f.d.broken.Load() && f.d.cut != nil {
		return f.d.cut
	}
	return f.File.Truncate(ctx, size)
}

// TestAStartOnTheFullDataset: four attempts whose second start was refused are a FAIL, and
// one whose truncate failed goes through and is named, whatever the error.
func TestAStartOnTheFullDataset(t *testing.T) {
	for _, tc := range []struct {
		name      string
		open, cut error
		want, why string
	}{
		{"refused", syscall.EIO, nil, Fail, "a start on the full dataset was refused: "},
		{"refused for want of space, and there is room for the payload", syscall.EDQUOT, nil, Fail, "a start on the full dataset was refused: "},
		{"its truncate has EIO", nil, syscall.EIO, Pass, "the start before it returned: truncate: " + syscall.EIO.Error()},
		{"its truncate has EDQUOT", nil, syscall.EDQUOT, Pass, "the start before it returned: truncate: " + syscall.EDQUOT.Error()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var attempts []FullAttempt
			for k := 1; k <= 4; k++ {
				j := FullJob(filepath.Join(t.TempDir(), "v"), "o55-20270101-r1", k)
				if err := nfsdev.Init(t.Context(), j.Dir, 0o700); err != nil {
					t.Fatal(err)
				}
				var broken atomic.Bool
				small, room := smallDisk(200<<10, 1, 1, nil, 0)
				under := func(s storage.Filesystem) storage.Filesystem {
					return brokenStart{small(s), &broken, tc.open, tc.cut}
				}
				a, err := fillUntilInside(t.Context(), j, func() (bool, error) { broken.Store(true); return room() }, under)
				if err != nil {
					t.Fatal(err)
				}
				r := VerifyFull(t.Context(), j, a)
				if a.Full, a.Result = true, &r; r.Outcome != OutcomeOK {
					t.Fatalf("with more room: %+v", r)
				}
				attempts = append(attempts, a)
			}
			vs := JudgeFull(attempts)
			if vs[0].Verdict != tc.want || strings.Count(said(vs), tc.why) != 4 {
				t.Errorf("%s, want %s and four times %q:\n%s", vs[0].Verdict, tc.want, tc.why, said(vs))
			}
		})
	}
}

// TestNoRoom: only a refusal for want of space, with no space behind it, is excused.
func TestNoRoom(t *testing.T) {
	if noRoom(syscall.ENOSPC, t.TempDir()) {
		t.Error("there is room")
	}
	if noRoom(syscall.EIO, "/proc") || !noRoom(syscall.ENOSPC, "/proc") { // it has no block at all
		t.Error("only want of space counts")
	}
}
