package segment

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// ownDisk has frames 1..whole of the fixture stream, two in each instance, and rest as
// the file name behind them.
func ownDisk(t *testing.T, sim Backend, whole uint64, name string, rest []byte) record.OriginStream {
	t.Helper()
	stream := originFixture().Stream
	mkdirOrigin(t, sim, stream)
	s, err := OpenRollingOriginSource(context.Background(), sim, stream, rollLimit(2))
	if err != nil {
		t.Fatal(err)
	}
	appendOrigin(t, s, 1, whole)
	if name != "" {
		writeRaw(t, sim, OriginDirectory(stream)+"/"+name, rest)
	}
	return stream
}

func keepAll(t *testing.T) *vfs.Simulator {
	t.Helper()
	sim, err := vfs.NewSimulator(vfs.Config{DataLoss: vfs.Keep, NamespaceLoss: vfs.Keep})
	if err != nil {
		t.Fatal(err)
	}
	return sim
}

// secondSeal is the whole seal of frames 3 and 4.
func secondSeal(t *testing.T) []byte {
	t.Helper()
	sim := keepAll(t)
	stream := ownDisk(t, sim, 5, "", nil)
	s, err := newOriginSource(sim, stream, rollLimit(2))
	if err != nil {
		t.Fatal(err)
	}
	seal, err := s.readFile(t.Context(), originSealName(1), originSealSize, originSealSize)
	if err != nil {
		t.Fatal(err)
	}
	return seal
}

func setAside(t *testing.T, b Backend, end *OwnCutEnd) error {
	t.Helper()
	return SetOwnCutEndAside(t.Context(), b, rollLimit(2), *end, TornEvidenceDirectory(end.Stream)+"/note.json", []byte("why"))
}

// A cut at each byte of a frame and of a seal: the look finds it and changes nothing, and
// the move leaves a stream that ends with its last whole frame, with the bytes kept.
func TestOwnCutEndAtEveryByte(t *testing.T) {
	seal := secondSeal(t)
	for _, c := range []struct {
		name  string
		whole uint64
		bytes []byte
		seal  bool
	}{
		{originName(1), 0, originFrame(t, 1), false},
		{originName(4), 3, originFrame(t, 4), false},
		{originSealName(1), 4, seal, true},
	} {
		for size := range c.bytes {
			sim := keepAll(t)
			stream := ownDisk(t, sim, c.whole, c.name, c.bytes[:size])
			var log []string
			end, err := FindOwnCutEnd(t.Context(), recordingBackend{sim, &log}, stream, rollLimit(2))
			if err != nil || end == nil || end.Seal != c.seal || end.Sequence != c.whole+1 || !bytes.Equal(end.Bytes, c.bytes[:size]) || (end.Last == nil) != (c.whole == 0) || end.Last != nil && end.Last.Sequence != c.whole {
				t.Fatalf("%s, %d bytes: %+v, %v", c.name, size, end, err)
			}
			if len(log) != 0 {
				t.Fatalf("the look wrote: %q", log)
			}
			if err := setAside(t, sim, end); err != nil {
				t.Fatalf("%s, %d bytes: %v", c.name, size, err)
			}
			assertFrameBytes(t, sim, end.Path, c.bytes[:size])
			assertFrameBytes(t, sim, TornEvidenceDirectory(stream)+"/note.json", []byte("why"))
			if s, err := OpenRollingOriginSource(t.Context(), sim, stream, rollLimit(2)); err != nil || s.Next() != c.whole+1 {
				t.Fatalf("the journal afterwards: %v", err)
			}
			if again, err := FindOwnCutEnd(t.Context(), sim, stream, rollLimit(2)); again != nil || err != nil {
				t.Fatalf("a second look: %+v, %v", again, err)
			}
		}
	}
}

// Whatever is not surely a cut end is refused, by the look already.
func TestOwnCutEndRefusesOtherDamage(t *testing.T) {
	flip := func(b []byte, at int) []byte {
		b = bytes.Clone(b)
		b[at] ^= 1
		return b
	}
	frame, seal := originFrame(t, 4), secondSeal(t)
	mended := bytes.Clone(frame)
	mended[frameLengthAt+2]++ // a whole frame that says it is longer
	mended[frameLengthAt+4+2]++
	for name, c := range map[string]struct {
		whole uint64
		file  string
		bytes []byte
	}{
		"a whole frame with a bad byte":   {3, originName(4), flip(frame, len(frame)-1)},
		"a whole frame with a bad length": {3, originName(4), mended},
		"a cut frame with a bad magic":    {3, originName(4), flip(frame[:50], 3)},
		"a cut frame of another stream":   {3, originName(4), flip(frame[:150], 30)},
		"a cut frame of another place":    {3, originName(4), originFrame(t, 5)[:140]},
		"zeros":                           {3, originName(4), make([]byte, 100)},
		"a gap before the cut frame":      {3, originName(5), originFrame(t, 5)[:100]},
		"a cut seal with a bad byte":      {4, originSealName(1), flip(seal[:60], 40)},
		"a cut seal below another frame":  {5, originSealName(1), seal[:20]},
	} {
		sim := keepAll(t)
		stream := ownDisk(t, sim, c.whole, c.file, c.bytes)
		if end, err := FindOwnCutEnd(t.Context(), sim, stream, rollLimit(2)); end != nil || err == nil {
			t.Errorf("%s: %+v, %v", name, end, err)
		}
	}
}

// With the limits of the daemon these two frames leave room, so no seal was due.
func TestOwnCutEndRefusesAnEarlySeal(t *testing.T) {
	sim := keepAll(t)
	stream := ownDisk(t, sim, 2, originSealName(0), secondSeal(t)[:16])
	if end, err := FindOwnCutEnd(t.Context(), sim, stream, OriginLimits{}); end != nil || !errors.Is(err, ErrNotCutOff) {
		t.Fatalf("%+v, %v", end, err)
	}
}

// The move takes only the end that was looked at.
func TestSetOwnCutEndAsideRefusesAnotherEnd(t *testing.T) {
	sim, frame := keepAll(t), originFrame(t, 4)
	stream := ownDisk(t, sim, 3, originName(4), frame[:100])
	end, err := FindOwnCutEnd(t.Context(), sim, stream, rollLimit(2))
	if err != nil {
		t.Fatal(err)
	}
	writeRaw(t, sim, OriginDirectory(stream)+"/"+originName(4), frame[:101])
	if err := setAside(t, sim, end); !errors.Is(err, ErrTornRefused) {
		t.Fatalf("a longer end: %v", err)
	}
	if _, err := sim.Stat(t.Context(), "origin-v3/torn-evidence"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the refused move made a place: %v", err)
	}
	writeRaw(t, sim, OriginDirectory(stream)+"/"+originName(4), frame)
	if err := setAside(t, sim, end); !errors.Is(err, ErrTornRefused) {
		t.Fatalf("a whole frame: %v", err)
	}
}

// The power goes at every step of the move. The bytes are in one of the two places, whole,
// and the same two steps again come to the same end, with the note beside the bytes.
func TestSetOwnCutEndAsideCutAnywhere(t *testing.T) {
	for name, rest := range map[string][]byte{originName(5): originFrame(t, 5)[:99], originSealName(1): secondSeal(t)[:33]} {
		stream := originFixture().Stream
		vfstest.Sweep(t, func(t *testing.T, c *vfstest.Cut) {
			ownDisk(t, c.Simulator, 4, "", nil)
			if name == originName(5) {
				writeRaw(t, c.Simulator, OriginDirectory(stream)+"/"+originSealName(1), secondSeal(t))
			}
			writeRaw(t, c.Simulator, OriginDirectory(stream)+"/"+name, rest)
		}, func(t *testing.T, c *vfstest.Cut) error {
			end, err := FindOwnCutEnd(t.Context(), c, stream, rollLimit(2))
			if err != nil || end == nil {
				t.Fatalf("the look: %+v, %v", end, err)
			}
			return setAside(t, c, end)
		}, func(t *testing.T, c *vfstest.Cut) {
			end, err := FindOwnCutEnd(t.Context(), c.Simulator, stream, rollLimit(2))
			if err != nil {
				t.Fatalf("after the cut: %v", err)
			}
			if end != nil {
				if !bytes.Equal(end.Bytes, rest) {
					t.Fatalf("%d bytes after the cut", len(end.Bytes))
				}
				if err := setAside(t, c.Simulator, end); err != nil {
					t.Fatal(err)
				}
			} else if err := SyncOwnCutEnd(t.Context(), c.Simulator, stream); err != nil {
				t.Fatal(err)
			}
			c.Crash() // what is synced now stays
			dir := TornEvidenceDirectory(stream)
			assertFrameBytes(t, c.Simulator, dir+"/note.json", []byte("why"))
			names, err := readNames(t.Context(), c.Simulator, dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, n := range names {
				if n != "note.json" {
					assertFrameBytes(t, c.Simulator, dir+"/"+n, rest)
				}
			}
			if s, err := OpenRollingOriginSource(t.Context(), c.Simulator, stream, rollLimit(2)); len(names) != 2 || err != nil || s.Next() != 5 {
				t.Fatalf("kept %q, the journal: %v", names, err)
			}
		})
	}
}

// At every cut the stream opens for reading up to its last whole frame. Its files stay as they
// are, no frame can be appended, and what else is damaged stays closed.
func TestOpenCutOwnReadsWhatIsWhole(t *testing.T) {
	seal := secondSeal(t)
	for _, c := range []struct {
		name  string
		whole uint64
		bytes []byte
	}{{originName(1), 0, originFrame(t, 1)}, {originName(4), 3, originFrame(t, 4)}, {originSealName(1), 4, seal}} {
		for size := range c.bytes {
			sim := keepAll(t)
			stream := ownDisk(t, sim, c.whole, c.name, c.bytes[:size])
			var log []string
			s, end, err := OpenCutOwn(t.Context(), recordingBackend{sim, &log}, stream, rollLimit(2))
			if err != nil || end == nil || end.Name != c.name || s.Next() != c.whole+1 {
				t.Fatalf("%s, %d bytes: %+v, %v", c.name, size, end, err)
			}
			if _, err := s.Append(t.Context(), originFrame(t, c.whole+1)); err == nil {
				t.Fatalf("%s, %d bytes: it took another frame", c.name, size)
			}
			for _, op := range log {
				if !strings.HasPrefix(op, "fsync ") && !strings.HasPrefix(op, "syncdir ") {
					t.Fatalf("%s, %d bytes: it wrote: %q", c.name, size, log)
				}
			}
			assertFrameBytes(t, sim, OriginDirectory(stream)+"/"+c.name, c.bytes[:size])
		}
	}
	sim := keepAll(t)
	if s, end, err := OpenCutOwn(t.Context(), sim, ownDisk(t, sim, 3, "", nil), rollLimit(2)); s != nil || end != nil || err != nil {
		t.Fatalf("a whole stream: %+v, %v", end, err)
	}
	sim = keepAll(t)
	broken := bytes.Clone(originFrame(t, 4))
	broken[len(broken)-1] ^= 1
	if s, _, err := OpenCutOwn(t.Context(), sim, ownDisk(t, sim, 3, originName(4), broken), rollLimit(2)); s != nil || err == nil {
		t.Fatal("a damaged frame counts as cut")
	}
}
