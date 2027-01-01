package segment

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"reflect"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// opensLeft lets a look open that many frames, and then its time is over.
type opensLeft struct {
	Backend
	left   int
	cancel context.CancelFunc
	opened int
}

func (b *opensLeft) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	if b.left == 0 {
		b.cancel()
		return nil, ctx.Err()
	}
	b.left--
	b.opened++
	return b.Backend.Open(ctx, name, flag, perm)
}

// inParts looks again and again, each time with so few opens that none gets through alone.
func inParts(t *testing.T, l *OriginLooks, b Backend, stream record.OriginStream, opens int) (s *OriginSource, end *OwnCutEnd, looks int, err error) {
	t.Helper()
	left := ^uint64(0)
	for looks = 1; looks < 100; looks++ {
		ctx, cancel := context.WithCancel(t.Context())
		s, end, err = l.Look(ctx, &opensLeft{Backend: b, left: opens, cancel: cancel}, stream, rollLimit(3))
		over := ctx.Err() != nil
		cancel()
		if !over {
			return s, end, looks, err
		}
		if now := l.Left(stream); now > left {
			t.Fatalf("%d frames are left, before %d", now, left)
		} else {
			left = now
		}
	}
	t.Fatalf("no look with %d opens got through, %d frames are left: %v", opens, left, err)
	return nil, nil, 0, nil
}

func anyAge() *OriginLooks { return &OriginLooks{Age: time.Hour} }

// Looks that are all too short for the stream come to what one long look says: of a whole stream, of a cut frame and of a cut
// seal, and of damage within.
func TestLooksGoOn(t *testing.T) {
	for _, c := range []struct {
		name  string
		whole uint64
		bytes []byte
		harm  uint64
		opens int
	}{{"", 5, nil, 0, 4}, {originName(6), 5, originFrame(t, 6)[:50], 0, 12}, {originSealName(1), 4, secondSeal(t)[:9], 0, 9}, {"", 5, nil, 5, 8}, {"", 5, nil, 3, 8}} { // beside the frames a look opens the seals, and those of a cut end again
		sim := keepAll(t)
		stream := ownDisk(t, sim, c.whole, c.name, c.bytes)
		if c.harm > 0 {
			writeRaw(t, sim, OriginDirectory(stream)+"/"+originName(c.harm), []byte("damaged"))
		}
		want, wantEnd, wantErr := LookAtOriginSource(t.Context(), sim, stream, rollLimit(3))
		l := anyAge()
		got, end, looks, err := inParts(t, l, sim, stream, c.opens)
		if (err == nil) != (wantErr == nil) || err != nil && err.Error() != wantErr.Error() || (end == nil) != (wantEnd == nil) || end != nil && end.Name != wantEnd.Name {
			t.Fatalf("%+v: %v %+v, not %v %+v", c.name, err, end, wantErr, wantEnd)
		}
		if looks < 2 {
			t.Errorf("%q harm %d: one look was enough, which shows nothing", c.name, c.harm)
		}
		if err != nil {
			continue
		}
		if got.next != want.next || got.first != want.first || got.openFirst != want.openFirst || got.openBytes != want.openBytes || len(got.sealed) != len(want.sealed) || string(got.openHash.Sum(nil)) != string(want.openHash.Sum(nil)) {
			t.Fatalf("%q: %+v, not %+v", c.name, got, want)
		}
		if again, _, err := l.Look(t.Context(), sim, stream, rollLimit(3)); err != nil || again != got {
			t.Fatal("a stream that did not change is read again", err)
		}
	}
}

// What was verified is dropped with the first file that comes, goes or is replaced, and with its age.
func TestLooksForget(t *testing.T) {
	now := time.Now()
	for what, change := range map[string]func(b Backend, dir string) error{
		"a frame more": func(b Backend, dir string) error {
			writeRaw(t, b, dir+"/"+originName(6), originFrame(t, 6))
			return nil
		},
		"a frame less":    func(b Backend, dir string) error { return b.Unlink(t.Context(), dir+"/"+originName(5)) },
		"another size":    func(b Backend, dir string) error { writeRaw(t, b, dir+"/"+originName(2), []byte("x")); return nil },
		"no seal":         func(b Backend, dir string) error { return b.Unlink(t.Context(), dir+"/"+originSealName(0)) },
		"an hour is over": func(Backend, string) error { now = now.Add(time.Hour); return nil },
	} {
		sim := keepAll(t)
		stream := ownDisk(t, sim, 5, "", nil)
		l := &OriginLooks{Age: time.Hour, Now: func() time.Time { return now }}
		first, _, err := l.Look(t.Context(), sim, stream, rollLimit(3))
		if err != nil {
			t.Fatal(err)
		}
		if err := change(sim, OriginDirectory(stream)); err != nil {
			t.Fatal(err)
		}
		want, _, wantErr := LookAtOriginSource(t.Context(), sim, stream, rollLimit(3))
		got, _, err := l.Look(t.Context(), sim, stream, rollLimit(3))
		if (err == nil) != (wantErr == nil) || err == nil && (got == first || got.next != want.next) {
			t.Errorf("%s: %v, a fresh look %v", what, err, wantErr)
		}
	}
}

func TestEachBackInReadsNoOther(t *testing.T) {
	sim := keepAll(t)
	stream := ownDisk(t, sim, 5, "", nil)
	s, _, err := LookAtOriginSource(t.Context(), sim, stream, rollLimit(3))
	if err != nil {
		t.Fatal(err)
	}
	var got []uint64
	if _, err := s.EachBackIn(t.Context(), 2, 4, func(_ []byte, ref record.NormalRef) (bool, error) { got = append(got, ref.Sequence); return true, nil }); err != nil || len(got) != 3 || got[0] != 4 || got[2] != 2 {
		t.Fatal(got, err)
	}
	writeRaw(t, sim, OriginDirectory(stream)+"/"+originName(3), []byte("damaged"))
	if at, err := s.EachBackIn(t.Context(), 1, 5, func([]byte, record.NormalRef) (bool, error) { return true, nil }); err == nil || at != 3 {
		t.Fatal(at, err)
	}
}

// A look that holds what it verified gives each frame once from memory, as many as there is room for, and nothing of a file that changed since. What is
// read again, or behind LetGo, is read from the disk.
func TestALookHoldsWhatItVerified(t *testing.T) {
	for _, hold := range []int64{0, 700, 1 << 20} {
		b := keepAll(t)
		stream := ownDisk(t, b, 7, "", nil)
		counts := &opensLeft{Backend: b, left: 1 << 30}
		l := &OriginLooks{Age: time.Hour, Hold: hold}
		reads := func(s *OriginSource) (n int, all [][]byte) {
			t.Helper()
			before := counts.opened
			if _, err := s.EachBack(t.Context(), func(raw []byte, _ record.NormalRef) (bool, error) { all = append(all, raw); return true, nil }); err != nil {
				t.Fatal(err)
			}
			return counts.opened - before, all
		}
		s, _, err := l.Look(t.Context(), counts, stream, rollLimit(3))
		if err != nil {
			t.Fatal(err)
		}
		first, had := reads(s)
		again, all := reads(s)
		if !reflect.DeepEqual(had, all) || len(all) != 7 || again != 7 {
			t.Fatalf("%d and %d frames, %d opens", len(had), len(all), again)
		}
		switch {
		case hold == 0 && first != 7, hold == 700 && (first == 0 || first == 7), hold == 1<<20 && first != 0:
			t.Fatalf("with room for %d bytes the first reader opened %d files", hold, first)
		}
		l = &OriginLooks{Age: time.Hour, Hold: hold}
		if s, _, err = l.Look(t.Context(), counts, stream, rollLimit(3)); err != nil {
			t.Fatal(err)
		}
		if l.LetGo(); len(l.holds) != 0 {
			t.Fatal("something is held")
		}
		if n, _ := reads(s); n != 7 {
			t.Fatalf("behind LetGo a reader opened %d files", n)
		}
	}
}

// StillSealed hears of each change of a seal and of a cut end that leaves the names and the sizes as they were.
func TestStillSealed(t *testing.T) {
	half := secondSeal(t)[:60]
	for _, cut := range []bool{false, true} {
		b := keepAll(t)
		name, frames, files := "", uint64(6), []string{originSealName(0), originSealName(1)}
		if cut {
			name, frames = originSealName(1), 4
		}
		stream := ownDisk(t, b, frames, name, half)
		l := &OriginLooks{Age: time.Hour}
		if !l.StillSealed(t.Context()) {
			t.Fatal("no stream")
		}
		s, end, err := l.Look(t.Context(), b, stream, rollLimit(4))
		if err != nil || (end != nil) != cut {
			t.Fatal(end, err)
		}
		if raw, err := s.Raw(t.Context(), 3); err != nil || !reflect.DeepEqual(raw, func() []byte { raw, _ := s.readFrame(t.Context(), 3); return raw }()) {
			t.Fatal(err)
		}
		if !l.StillSealed(t.Context()) {
			t.Fatalf("cut %t: nothing changed", cut)
		}
		for _, file := range files {
			at := int64(50) // of the sum
			flip := func() {
				f, err := b.Open(t.Context(), OriginDirectory(stream)+"/"+file, os.O_RDWR, 0)
				if err != nil {
					t.Fatal(err)
				}
				was := make([]byte, 1)
				if _, err = f.ReadAt(t.Context(), was, at); err == nil {
					was[0] ^= 1
					_, err = f.WriteAt(t.Context(), was, at)
				}
				if err = errors.Join(err, f.Close()); err != nil {
					t.Fatal(err)
				}
			}
			if flip(); l.StillSealed(t.Context()) {
				t.Errorf("cut %t: %s is another one", cut, file)
			}
			if flip(); !l.StillSealed(t.Context()) {
				t.Errorf("cut %t: %s is as it was", cut, file)
			}
		}
	}
}

// With anchors too: whatever file changes in its place, a look that goes on is still one only if a new look finds the stream whole. What nobody can hold against
// anything, the sum in the seal of an instance whose frames are partly gone, is seen by neither.
func TestStillSealedWithAnchors(t *testing.T) {
	for name, trim := range map[string]func(f *anchorFixture){
		"nothing is gone":    func(*anchorFixture) {},
		"an instance is cut": func(f *anchorFixture) { f.unlinkFrames(t, 1, 2) },
		"the second run is":  func(f *anchorFixture) { f.unlinkFrames(t, 1, 7); f.unlink(t, originSealName(0), originSealName(1)) },
		"all below is trimmed": func(f *anchorFixture) {
			f.unlinkFrames(t, 1, 12)
			f.unlink(t, originSealName(0), originSealName(1), originSealName(2), originSealName(3))
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newAnchorFixture(t)
			f.twoAnchors(t)
			trim(f)
			l := &OriginLooks{Age: time.Hour}
			s, _, err := l.Look(t.Context(), f.sim, f.stream, f.limit)
			if err != nil {
				t.Fatal(err)
			}
			first, next := s.bounds()
			had := map[uint64][]byte{}
			still := func() bool {
				for n := first; n < next; n++ {
					raw, err := s.Raw(t.Context(), n)
					if had[n] == nil {
						had[n] = raw
					}
					if err != nil || !bytes.Equal(raw, had[n]) {
						return false
					}
				}
				return l.StillSealed(t.Context())
			}
			if !still() || len(had) != 3 {
				t.Fatalf("nothing changed, %d frames", len(had))
			}
			d, err := f.sim.OpenDir(t.Context(), OriginDirectory(f.stream))
			if err != nil {
				t.Fatal(err)
			}
			files, err := d.ReadDir(t.Context(), 64)
			if err != nil && !errors.Is(err, io.EOF) {
				t.Fatal(err)
			}
			unseen := 0
			for _, e := range files {
				raw := f.read(t, e.Name)
				for _, at := range []int{9, 20, len(raw) / 2, len(raw) - 1} {
					bad := bytes.Clone(raw)
					bad[at] ^= 1
					overwrite(t, f.sim, OriginDirectory(f.stream)+"/"+e.Name, bad)
					_, _, fresh := LookAtOriginSource(t.Context(), f.sim, f.stream, f.limit)
					if goesOn := still(); goesOn && fresh != nil {
						t.Errorf("%s, byte %d: it goes on, and a new look says: %v", e.Name, at, fresh)
					} else if goesOn {
						unseen++
					}
				}
				overwrite(t, f.sim, OriginDirectory(f.stream)+"/"+e.Name, raw)
				if !still() {
					t.Fatalf("%s is as it was", e.Name)
				}
			}
			if t.Logf("%d files, %d changes that nobody can see", len(files), unseen); unseen > 4 {
				t.Error("too many")
			}
		})
	}
}

func overwrite(t *testing.T, b Backend, name string, raw []byte) {
	t.Helper()
	f, err := b.Open(t.Context(), name, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteAt(t.Context(), raw, 0)
	if err = errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
}
