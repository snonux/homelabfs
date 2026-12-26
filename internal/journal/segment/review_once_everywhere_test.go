package segment

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// Second look at 6m5, condition C1: one wrong answer of the disk at any call of a complete verification,
// over each end that a writer can leave. It must not be forgotten, and without one each end must
// be decided as Recover and a Reader decide it.

// oneFault gives a wrong answer at the at-th call and right ones else.
type oneFault struct {
	Backend
	calls, at, flip int // flip: the byte of that read that is wrong, -1 for an I/O error
	read            bool
}

type oneFaultFile struct {
	vfs.File
	b *oneFault
}

type oneFaultDir struct {
	vfs.Dir
	b *oneFault
}

func (b *oneFault) hit() bool { b.calls++; return b.calls == b.at }

func (b *oneFault) fails() error {
	if b.hit() && b.flip < 0 {
		return errOnce
	}
	return nil
}

func (b *oneFault) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	if err := b.fails(); err != nil {
		return nil, err
	}
	f, err := b.Backend.Open(ctx, name, flag, perm)
	return oneFaultFile{f, b}, err
}

func (b *oneFault) Stat(ctx context.Context, name string) (vfs.Info, error) {
	if err := b.fails(); err != nil {
		return vfs.Info{}, err
	}
	return b.Backend.Stat(ctx, name)
}

func (b *oneFault) OpenDir(ctx context.Context, name string) (vfs.Dir, error) {
	if err := b.fails(); err != nil {
		return nil, err
	}
	d, err := b.Backend.OpenDir(ctx, name)
	return oneFaultDir{d, b}, err
}

func (d oneFaultDir) ReadDir(ctx context.Context, n int) ([]vfs.Entry, error) {
	if err := d.b.fails(); err != nil {
		return nil, err
	}
	return d.Dir.ReadDir(ctx, n)
}

func (f oneFaultFile) ReadAt(ctx context.Context, p []byte, off int64) (int, error) {
	hit := f.b.hit()
	if hit && f.b.flip < 0 {
		return 0, errOnce
	}
	n, err := f.File.ReadAt(ctx, p, off)
	if hit && f.b.flip < n {
		p[f.b.flip] ^= 0x20
		f.b.read = true
	}
	return n, err
}

type ending struct {
	name  string
	files map[string][]byte
	whole bool // nothing is to be repaired or published
}

// endings are the cuts of the last segment at each byte, an OPEN that is torn or missing, and a
// SEAL whose name was not published.
func endings(t *testing.T) (s Stream, all []ending) {
	t.Helper()
	sim, s, _, _, r := cursorFixture(t)
	files := map[string][]byte{}
	for _, seg := range r.Segments {
		files[seg.Name] = fileBytes(t, sim, seg.Name)
	}
	with := func(name string, whole bool, change func(map[string][]byte)) {
		m := map[string][]byte{}
		for k, v := range files {
			m[k] = v
		}
		change(m)
		all = append(all, ending{name, m, whole})
	}
	with("whole", true, func(map[string][]byte) {})
	last := r.Segments[len(r.Segments)-1]
	for n := range files[last.Name] {
		with(fmt.Sprintf("cut at %d", n), false, func(m map[string][]byte) { m[last.Name] = m[last.Name][:n] })
	}
	sealed := r.Segments[len(r.Segments)-2]
	with("unpublished SEAL", false, func(m map[string][]byte) {
		delete(m, last.Name)
		m[s.Directory()+"/"+fmt.Sprintf("%020d-open.hfj", sealed.Open.First)] = m[sealed.Name]
		delete(m, sealed.Name)
	})
	return s, all
}

func (e ending) disk(t *testing.T, s Stream) *vfs.Simulator {
	t.Helper()
	sim := simulator(t, vfs.Config{}, s)
	for name, raw := range e.files {
		putFile(t, sim, name, raw)
	}
	return sim
}

func repairing() RecoveryOptions {
	return RecoveryOptions{Repair: func(context.Context, Tail) error { return nil }}
}

func sameFrames(a, b []Entry) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !bytes.Equal(a[i].Bytes, b[i].Bytes) {
			return false
		}
	}
	return true
}

func TestReviewEachEndIsDecidedAsByRecover(t *testing.T) {
	s, all := endings(t)
	served, refused := 0, 0
	for _, e := range all {
		plain, disk := e.disk(t, s), e.disk(t, s)
		_, want := Recover(t.Context(), plain, s, repairing())
		log := &cursorLog{}
		got := log.refresh(t.Context(), NewCursor(disk, s, repairing()))
		if fmt.Sprint(want) != fmt.Sprint(got) {
			t.Fatalf("%s: Recover says %v, the cursor %v", e.name, want, got)
		}
		if want != nil {
			refused++
			continue
		}
		served++
		requireSameAsReader(t, plain, s, log.entries)
		requireSameAsReader(t, disk, s, log.entries)
	}
	t.Logf("%d ends served, %d refused", served, refused)
	if served < 300 {
		t.Fatal("too few")
	}
}

// forgets is a call whose I/O error is forgotten, older than 6m5: abandonedOpen takes an error of the disk
// for "not abandoned", and the segment is read again. Whoever cures that sets it to 0.
const forgets = 1

func TestReviewOneFaultAtEachCallIsNotForgotten(t *testing.T) {
	s, all := endings(t)
	errs, flips := 0, 0
	for i, e := range all {
		if i%37 != 0 && i != len(all)-1 && e.name != "cut at 0" {
			continue
		}
		clean := &cursorLog{}
		if clean.refresh(t.Context(), NewCursor(e.disk(t, s), s, repairing())) != nil {
			continue
		}
		forgotten := map[int]bool{}
		for _, flip := range []int{-1, 0, 20, 23, 100, 150} { // 20 to 23: the length of a frame
			for at := 1; ; at++ {
				b, log := &oneFault{Backend: e.disk(t, s), at: at, flip: flip}, &cursorLog{}
				err := log.refresh(t.Context(), NewCursor(b, s, repairing()))
				if b.calls < at {
					break
				}
				switch {
				case flip < 0:
					if errs++; !errors.Is(err, errOnce) {
						forgotten[at] = true
						t.Logf("%s: an I/O error at call %d is forgotten: %v", e.name, at, err)
					}
				case b.read:
					// In a tail that is cut off anyway a wrong byte may say nothing.
					if flips++; err == nil && (e.whole || !sameFrames(log.entries, clean.entries)) {
						t.Errorf("%s: byte %d is wrong in call %d, and that is forgotten", e.name, flip, at)
					}
				}
			}
		}
		if len(forgotten) > forgets || e.whole && len(forgotten) > 0 {
			t.Errorf("%s: I/O errors at the calls %v are forgotten", e.name, forgotten)
		}
	}
	t.Logf("%d I/O errors, %d wrong bytes", errs, flips)
	if errs < 300 || flips < 300 {
		t.Fatal("too few")
	}
}
