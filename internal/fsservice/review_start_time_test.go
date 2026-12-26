package fsservice

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/apply"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of 6m5: a disk that answers differently at the n-th reading of a start. A start opens each
// segment once for each reading (and once for J0), so the openings of one segment count the readings.

// turningSource lets the openings from..to of one segment read what change makes of its bytes.
type turningSource struct {
	storage.Filesystem
	name     string
	from, to int64
	fail     error
	whole    []byte // what those openings read, if there is no fail
	opened   atomic.Int64
	hits     atomic.Int64
}

func (s *turningSource) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	f, err := s.Filesystem.Open(ctx, name, flag, perm)
	if err != nil || name != s.name {
		return f, err
	}
	if n := s.opened.Add(1); n < s.from || n > s.to {
		return f, nil
	}
	return &turnedFile{f, s}, nil
}

type turnedFile struct {
	vfs.File
	s *turningSource
}

func (f *turnedFile) ReadAt(ctx context.Context, p []byte, off int64) (int, error) {
	n, err := f.File.ReadAt(ctx, p, off)
	f.s.hits.Add(1)
	if f.s.fail != nil {
		return 0, f.s.fail
	}
	copy(p[:n], f.s.whole[off:])
	return n, err
}

// turned is a stopped volume with sealed segments, and bytes for one of them.
type turned struct {
	name string
	raw  []byte
	fail error
}

// turnMode is a volume whose starts build a new store, use the kept one, refuse it, or trim too.
type turnMode struct {
	name                 string
	reuse, trim, refused bool
}

var turnModes = []turnMode{{name: "replay"}, {name: "reuse", reuse: true}, {name: "refused", reuse: true, refused: true}, {name: "trim", reuse: true, trim: true}}

// turning is a stopped volume, of which each start gets a copy.
type turning struct {
	*fixture
	mode turnMode
}

func turnedVolume(t *testing.T, m turnMode) *turning {
	t.Helper()
	x := &turning{setup(t, "os"), m}
	x.c.Storage.Reuse, x.c.Storage.Trim = m.reuse, m.trim
	x.c.Logf = func(string, ...any) {}
	if m.trim {
		x.c.Storage.IntervalBytes, x.c.Segment.MaximumBytes = 16<<10, 4<<10
	}
	if m.refused {
		x.c.FreshWorkspace = func(context.Context) (Workspace, error) {
			x.workspace()
			return x.c.Workspace, nil
		}
	}
	x.start()
	h := x.create(x.c.Storage.Root, "f").Handle
	for i := range 70 {
		x.writeCommit(h, i)
	}
	x.stop()
	if m.refused {
		x.spoilIndex()
	}
	return x
}

func (x *turning) stop() {
	x.t.Helper()
	if err := x.service.Close(); err != nil {
		x.t.Fatal(err)
	}
	x.service = nil
}

// copied gives the root's copy: a start that fails leaves its index open in this process, and may
// have changed the store.
func (x *turning) copied(root storage.Filesystem) storage.Filesystem {
	x.t.Helper()
	to := x.fresh()
	base := to.(*vfs.OS).HostPath()
	err := os.CopyFS(base, os.DirFS(root.(*vfs.OS).HostPath()))
	if err == nil {
		err = filepath.WalkDir(base, func(name string, d fs.DirEntry, err error) error {
			if err != nil || !d.IsDir() {
				return errors.Join(err, os.Chmod(name, 0o600))
			}
			return os.Chmod(name, 0o700)
		})
	}
	if err != nil {
		x.t.Fatal(err)
	}
	return to
}

// next is one start of a copy, in the kept workspace if the volume has one.
func (x *turning) next(source func(storage.Filesystem) storage.Filesystem) (err error) {
	x.t.Helper()
	old := x.c
	defer func() { x.c = old }()
	x.c.Source, x.c.Reservations = source(x.copied(old.Source)), x.copied(old.Reservations)
	if x.mode.reuse {
		w := old.Workspace
		x.counter++
		x.c.Workspace = Workspace{ID: uid(x.counter), Data: x.copied(w.Data), Journal: x.copied(w.Journal), Progress: x.copied(w.Progress)}
	} else {
		x.workspace()
	}
	s, err := New(x.t.Context(), x.c)
	if err != nil {
		return err
	}
	if e := s.Close(); e != nil {
		x.t.Fatal(e)
	}
	return nil
}

// spoilIndex makes the kept store one that the next start refuses.
func (x *turning) spoilIndex() {
	x.t.Helper()
	f, err := x.c.Workspace.Data.Open(x.t.Context(), "index.db", os.O_RDWR, 0)
	if err == nil {
		_, err = f.WriteAt(x.t.Context(), make([]byte, 16<<10), 0)
		err = errors.Join(err, f.Close())
	}
	if err != nil {
		x.t.Fatal(err)
	}
}

// journal gives the names and bytes of the segments, in order.
func (x *turning) journal() (names []string, raws [][]byte) {
	x.t.Helper()
	dir := x.c.Stream.Directory()
	d, err := x.c.Source.OpenDir(x.t.Context(), dir)
	if err != nil {
		x.t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	var entries []vfs.Entry
	for err == nil {
		var page []vfs.Entry
		page, err = d.ReadDir(x.t.Context(), 64)
		entries = append(entries, page...)
	}
	if !errors.Is(err, io.EOF) {
		x.t.Fatal(err)
	}
	slices.SortFunc(entries, func(a, b vfs.Entry) int { return strings.Compare(a.Name, b.Name) })
	for _, e := range entries {
		name, raw := path.Join(dir, e.Name), make([]byte, e.Info.Size)
		f, err := x.c.Source.Open(x.t.Context(), name, os.O_RDONLY, 0)
		if err != nil {
			x.t.Fatal(err)
		}
		if _, err = f.ReadAt(x.t.Context(), raw, 0); err != nil && !errors.Is(err, io.EOF) {
			x.t.Fatal(err)
		}
		if err = f.Close(); err != nil {
			x.t.Fatal(err)
		}
		names, raws = append(names, name), append(raws, raw)
	}
	return names, raws
}

// damages are an error of the disk and a flipped bit in a sealed segment, and another last frame.
func (x *turning) damages() []turned {
	x.t.Helper()
	names, raws := x.journal()
	n := len(names)
	if n < 2 || !strings.HasSuffix(names[n-1], "-open.hfj") {
		x.t.Fatal(names)
	}
	flipped := slices.Clone(raws[n-2])
	flipped[len(flipped)/2] ^= 4
	return []turned{
		{name: names[n-2], fail: errInjected},
		{name: names[n-2], raw: flipped},
		{name: names[n-1], raw: otherLastFrame(x.t, raws[n-1])},
	}
}

// otherLastFrame is a segment whose last frame is right in itself, of the same length, and another one.
func otherLastFrame(t *testing.T, raw []byte) []byte {
	t.Helper()
	last := 0
	for at := 0; at < len(raw); {
		last = at
		at += int(uint32(raw[at+20])<<24 | uint32(raw[at+21])<<16 | uint32(raw[at+22])<<8 | uint32(raw[at+23]))
	}
	r, err := record.Decode(raw[last:])
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Operation[5] ^= 1
	other, err := record.Encode(r)
	if err != nil || len(other) != len(raw)-last {
		t.Fatal(err, len(other), len(raw)-last)
	}
	return append(raw[:last:last], other...)
}

// turn starts the volume over a disk that answers so in these openings.
func (x *turning) turn(d turned, from, to int64) (src *turningSource, err error) {
	x.t.Helper()
	err = x.next(func(plain storage.Filesystem) storage.Filesystem {
		src = &turningSource{Filesystem: plain, name: d.name, from: from, to: to, whole: d.raw, fail: d.fail}
		return src
	})
	return src, err
}

const never = int64(1) << 40

// mostOpenings is more than a start opens one segment.
const mostOpenings = 10

// Damage that is there from the n-th reading on is refused, whichever reading is the first to meet it.
func TestReviewDamageFromTheNthReadingOnIsRefused(t *testing.T) {
	for _, m := range turnModes {
		t.Run(m.name, func(t *testing.T) {
			x, met := turnedVolume(t, m), 0
			damages := x.damages()
			for i := range 3 {
				for n := int64(1); n <= mostOpenings; n++ {
					src, err := x.turn(damages[i], n, never)
					t.Logf("damage %d from opening %d on: %d reads of it, %v", i, n, src.hits.Load(), shortError(err))
					if src.hits.Load() == 0 {
						break
					}
					if met++; err == nil {
						t.Errorf("damage %d from opening %d on was read and served", i, n)
					}
				}
			}
			if met < 9 {
				t.Fatalf("only %d damages were met", met)
			}
		})
	}
}

// swallowed is how many readings of a start meet an error of the disk or a wrong checksum and serve
// all the same: finding F1 of the review of 6m5. Before 6m5 it was none. It is the last complete
// verification: segment.Cursor.rebuild drops what its first scan found if the reading after it is
// good. Whoever cures that sets it to 0.
const swallowed = 1

// Damage that one reading meets and no other: that reading must not be for nothing.
func TestReviewDamageInOneReadingOnly(t *testing.T) {
	for _, m := range turnModes {
		t.Run(m.name, func(t *testing.T) {
			x := turnedVolume(t, m)
			damages := x.damages()
			for i := range 2 {
				served, met := 0, 0
				for n := int64(1); n <= mostOpenings; n++ {
					src, err := x.turn(damages[i], n, n)
					if src.opened.Load() < n {
						break // no start opens it so often
					}
					t.Logf("damage %d only at opening %d: %d reads of it, %v", i, n, src.hits.Load(), shortError(err))
					if src.hits.Load() == 0 {
						continue // J0 opens it and reads nothing
					}
					if met++; err == nil {
						served++
					}
				}
				if met < 3 || served != swallowed {
					t.Errorf("damage %d: %d readings met it, %d of them served, want %d", i, met, served, swallowed)
				}
			}
		})
	}
}

func shortError(err error) string {
	if err == nil {
		return "SERVED"
	}
	s := err.Error()
	return "refused: " + s[strings.LastIndex(s, "/")+1:]
}

// The frames that the replay gets are those that discover gave to others too (s.prepared, s.disk,
// the selection): nobody changes one, or the applied history would not be the journal.
func TestReviewHeldFramesStayWhatTheDiskHas(t *testing.T) {
	x := turnedVolume(t, turnModes[0])
	x.workspace()
	x.start()
	defer x.stop()
	s := x.service
	held := &heldJournal{}
	if err := s.readHeld(t.Context(), held, func(segment.Entry) error { return nil }); err != nil {
		t.Fatal(err)
	}
	frames := slices.Clone(held.entries)
	x.workspace()
	ac := s.config.Apply
	ac.Storage, ac.Workspace, ac.Authorizer = s.config.Storage, x.c.Workspace.ID, s.authorizer()
	r, err := apply.Replay(t.Context(), x.c.Workspace.Data, x.c.Workspace.Journal, x.c.Workspace.Progress, held, s.selection, ac)
	if err != nil {
		t.Fatal(err)
	}
	if _, last := r.HistorySpan(); last != uint64(len(frames)) || len(held.entries) != 0 {
		t.Fatal(last, len(frames), len(held.entries))
	}
	for i, e := range frames {
		raw, err := record.Encode(e.Record)
		if err != nil || !bytes.Equal(raw, e.Bytes) || !r.HistoryFrameMatches(uint64(i)+1, raw) || record.Hash(sha256.Sum256(e.Bytes)) != e.Reference.SHA256 {
			t.Fatalf("frame %d was changed: %v", i+1, err)
		}
	}
}
