package segment

import (
	"context"
	"io/fs"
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
