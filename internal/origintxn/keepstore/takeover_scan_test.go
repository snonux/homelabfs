package keepstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"math/rand/v2"
	"path"
	"reflect"
	"runtime"
	"slices"
	"testing"
	"testing/iotest"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/vfs"
)

// opens are n frames of the first authority, each of a journal of its own.
func opens(t *testing.T, n uint64) (out [][]byte) {
	t.Helper()
	s := record.OriginStream{Cluster: id(4), Volume: id(8), Generation: id(9), Configuration: id(10), Epoch: 1, Origin: id(1), Journal: id(14)}
	for i := range n {
		s.Journal[15] = byte(i) //nolint:gosec // small
		raw, err := record.EncodeNormal(record.NormalRecord{Stream: s, Sequence: 1, Operation: id(15), Creator: record.Launch{Node: id(1), Incarnation: id(16)}, Payload: record.OriginOpen{Segment: id(17), MaximumBytes: 1024}})
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, raw)
	}
	return out
}

// framed is taken with frames in the journals.
func framed(t *testing.T, n uint64) origintxn.Takeover {
	x := taken(t, n)
	x.Journals[0].Frames = opens(t, 3)
	return x
}

// bare is x as a scan gives it, and its frames.
func bare(x origintxn.Takeover) (origintxn.Takeover, [][]byte) {
	var frames [][]byte
	x.Journals, x.Equivalents, x.Witnesses = slices.Clone(x.Journals), slices.Clone(x.Equivalents), slices.Clone(x.Witnesses)
	for i := range x.Journals {
		frames = append(frames, x.Journals[i].Frames...)
		x.Journals[i].Frames = nil
	}
	for i := range x.Equivalents {
		frames = append(frames, x.Equivalents[i].Frames...)
		x.Equivalents[i].Frames = nil
	}
	for i, w := range x.Witnesses {
		x.Witnesses[i] = origintxn.Witness{Authority: w.Authority}
	}
	return x, frames
}

// A scan takes what decodeTakeover takes and nothing else, in whatever pieces the bytes come, and has every frame once.
func TestAScanTakesWhatDecodes(t *testing.T) {
	var from [][]byte
	for n := uint64(2); n < 5; n++ {
		raw, err := encodeTakeover(framed(t, n))
		if err != nil {
			t.Fatal(err)
		}
		from = append(from, raw)
	}
	same := func(what string, x []byte) bool {
		t.Helper()
		want, decodes := decodeTakeover(x)
		var frames [][]byte
		var r io.Reader = bytes.NewReader(x)
		if len(x)%7 == 0 {
			r = iotest.OneByteReader(r)
		}
		got, digest, err := scanTakeover(r, int64(len(x)), func(raw []byte) error { frames = append(frames, bytes.Clone(raw)); return nil })
		if (err == nil) != (decodes == nil) {
			t.Fatalf("%s: a scan says %v, and the whole %v", what, err, decodes)
		}
		if err != nil {
			if !errors.Is(err, errForm) && !errors.Is(err, origintxn.ErrContradiction) && errors.Is(decodes, errForm) {
				t.Fatalf("%s: %v, and the whole %v", what, err, decodes)
			}
			return false
		}
		if head, all := bare(want); !reflect.DeepEqual(got, head) || !reflect.DeepEqual(frames, all) || digest != sha256.Sum256(x) {
			t.Fatalf("%s: %+v, %d frames; want %+v, %d", what, got, len(frames), head, len(all))
		}
		return true
	}
	for _, raw := range from {
		if !same("whole", raw) || same("longer", append(slices.Clone(raw), 0)) {
			t.Fatal("not the bytes of a takeover alone")
		}
		for n := range raw {
			same("cut", raw[:n])
			for _, x := range []byte{1, 0x80, 0xff} {
				bad := slices.Clone(raw)
				bad[n] ^= x
				same("changed", bad)
			}
		}
	}
	r, passed := rand.New(rand.NewPCG(7, 2)), 0 //nolint:gosec // seeded
	for range 20000 {
		x := slices.Clone(from[r.IntN(len(from))])
		at := len(takeoverMagic) + r.IntN(len(x)-len(takeoverMagic)-16)
		n := 1 + r.IntN(min(200, len(x)-at-1))
		switch r.IntN(4) {
		case 0:
			binary.BigEndian.PutUint64(x[at:], []uint64{uint64(len(x) - at - 8), 1 << 40, 1 << 63, 0, 1, 2}[r.IntN(6)]) //nolint:gosec // small
		case 1:
			binary.BigEndian.PutUint32(x[at:], uint32(r.IntN(900))) //nolint:gosec // small
		case 2:
			x = slices.Delete(x, at, at+n)
		case 3:
			x = slices.Insert(x, at, slices.Clone(x[at:at+n])...)
		}
		if same("random", x) {
			passed++
		}
	}
	if passed == 0 {
		t.Error("no change was another takeover")
	}
}

// What a disk or a caller says comes back as it is, and is no word about the bytes.
func TestAScanThatFails(t *testing.T) {
	raw, err := encodeTakeover(framed(t, 3))
	if err != nil {
		t.Fatal(err)
	}
	bad := errors.New("the disk")
	for at := range len(raw) {
		if _, _, err := scanTakeover(io.MultiReader(bytes.NewReader(raw[:at]), iotest.ErrReader(bad)), int64(len(raw)), nil); !errors.Is(err, bad) || errors.Is(err, errForm) {
			t.Fatalf("at byte %d: %v", at, err)
		}
	}
	for n := range 5 {
		if _, _, err := scanTakeover(bytes.NewReader(raw), int64(len(raw)), func([]byte) error {
			if n--; n < 0 {
				return bad
			}
			return nil
		}); !errors.Is(err, bad) {
			t.Fatal(err)
		}
	}
}

// Evidence of 200 MiB goes from one node to another, is taken by the store at its next start, and is asked what it names, with a few MiB of
// memory. The disk is one of the machine, as the simulator has its files in memory.
func TestLargeEvidenceNeedsLittleMemory(t *testing.T) {
	root := func() *vfs.OS {
		r, err := vfs.NewOS(t.Context(), t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = r.Close() })
		return r
	}
	x := framed(t, 2)
	size := 200
	if testing.Short() {
		size = 50
	}
	part := bytes.Repeat([]byte{7}, 1<<20)
	for range size {
		x.Equivalents[0].Frames = append(x.Equivalents[0].Frames, part) // the same bytes: here they take no memory
	}
	a, b := root(), root()
	gives, takes := openTakeovers(t, a, Limits{}), openTakeovers(t, b, Limits{})
	if err := gives.Keep(t.Context(), x); err != nil {
		t.Fatal(err)
	}
	hash := hashOf(t, x.Successor)
	least := func(what string, does func() error) {
		t.Helper()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		err := does()
		runtime.ReadMemStats(&after)
		if got := (after.TotalAlloc - before.TotalAlloc) >> 20; err != nil || got > 16 {
			t.Errorf("%s: %d MiB of memory for %d MiB, %v", what, got, size, err)
		}
	}
	from, to := io.Pipe()
	least("on its way", func() error {
		go func() { to.CloseWithError(Give(t.Context(), to, hash, gives, nil)) }()
		return Take(t.Context(), from, hash, takes, nil)
	})
	least("asked", func() error {
		got, ok, err := takes.Scan(t.Context(), hash, nil)
		if want, _ := bare(x); !ok || !reflect.DeepEqual(got, want) {
			t.Errorf("%v, %+v", ok, got)
		}
		return err
	})
	if err := takes.Close(); err != nil {
		t.Fatal(err)
	}
	least("opened", func() (err error) { takes, err = OpenTakeovers(t.Context(), b, takeoverDir, Limits{}); return err })
	if got, ok := takes.Digest(hash); !ok || got != func() record.Hash { d, _ := gives.Digest(hash); return d }() {
		t.Error("it is another one")
	}
	_ = takes.Close()
}

// KeepFrom is Keep. What it refuses leaves nothing, and a power cut leaves the evidence whole or none of it.
func TestEvidenceIsKeptFromItsBytes(t *testing.T) {
	x := framed(t, 3)
	raw, err := encodeTakeover(x)
	if err != nil {
		t.Fatal(err)
	}
	hash, digest := hashOf(t, x.Successor), record.Hash(sha256.Sum256(raw))
	keeps := func(s *Takeovers, raw []byte, of, digest record.Hash) error {
		return s.KeepFrom(t.Context(), bytes.NewReader(raw), int64(len(raw)), of, digest)
	}
	d := disk(t, 1, vfs.Lose)
	s := openTakeovers(t, d, Limits{})
	bad := slices.Clone(raw)
	bad[len(bad)/2] ^= 1
	for what, c := range map[string]struct {
		raw        []byte
		of, digest record.Hash
		want       error
	}{"changed": {bad, hash, digest, ErrNotEvidence}, "cut": {raw[:len(raw)-1], hash, digest, ErrNotEvidence}, "another hash": {raw, hash, record.Hash{1}, ErrNotEvidence}, "of another authority": {raw, record.Hash{1}, digest, ErrDiffer}} {
		if err := keeps(s, c.raw, c.of, c.digest); !errors.Is(err, c.want) || c.want == ErrDiffer && errors.Is(err, ErrNotEvidence) {
			t.Errorf("%s: %v", what, err)
		}
	}
	disk1 := errors.New("the disk")
	if err := s.KeepFrom(t.Context(), io.MultiReader(bytes.NewReader(raw[:99]), iotest.ErrReader(disk1)), int64(len(raw)), hash, digest); !errors.Is(err, disk1) || errors.Is(err, ErrNotEvidence) {
		t.Error(err)
	}
	if got := filesOf(t, d, takeoverDir); len(got) != 0 {
		t.Fatalf("left behind: %q", got)
	}
	for range 2 {
		if err := keeps(s, raw, hash, digest); err != nil {
			t.Fatal(err)
		}
	}
	if got, ok, err := s.Load(t.Context(), hash); err != nil || !ok || !reflect.DeepEqual(got, x) || len(filesOf(t, d, takeoverDir)) != 1 {
		t.Fatalf("%v, %v, %q", ok, err, filesOf(t, d, takeoverDir))
	}
	other := framed(t, 3)
	other.Gone = nil
	raw2, err := encodeTakeover(other)
	if err != nil {
		t.Fatal(err)
	}
	if err := keeps(s, raw2, hash, sha256.Sum256(raw2)); !errors.Is(err, ErrDiffer) {
		t.Errorf("a second one for the authority: %v", err)
	}
	for _, limits := range []Limits{{Bytes: int64(len(raw)) - 1}, {Bytes: int64(len(raw)) + 9, Records: 1}} {
		small := openTakeovers(t, disk(t, 2, vfs.Lose), limits)
		if limits.Records == 1 {
			if err := small.Keep(t.Context(), taken(t, 2)); err != nil {
				t.Fatal(err)
			}
		}
		if err := keeps(small, raw, hash, digest); !errors.Is(err, ErrFull) || errors.Is(err, ErrUncertain) {
			t.Errorf("%+v: %v", limits, err)
		}
	}
	for _, loss := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear, vfs.Random} {
		whole := 0
		for at := 1; ; at++ {
			d := disk(t, uint64(at), loss) //nolint:gosec // small
			f := &failing{Simulator: d}
			s := openTakeovers(t, f, Limits{})
			f.at, f.ops = at, 0
			err := keeps(s, raw, hash, digest)
			d.Crash()
			s = openTakeovers(t, d, Limits{})
			if _, err := d.Stat(t.Context(), path.Join(takeoverDir, arriving)); err == nil {
				t.Fatalf("cut %d: what came is still beside the store", at)
			}
			got, ok, lerr := s.Load(t.Context(), hash)
			if lerr != nil || ok && !reflect.DeepEqual(got, x) || err == nil && !ok {
				t.Fatalf("cut %d: %v, %v, %v", at, err, ok, lerr)
			}
			if err := keeps(s, raw, hash, digest); err != nil {
				t.Fatalf("cut %d: again: %v", at, err)
			}
			if ok {
				whole++
			}
			if err == nil {
				break
			}
		}
		if whole == 0 {
			t.Error("no cut behind the end")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := openTakeovers(t, disk(t, 3, vfs.Lose), Limits{}).KeepFrom(ctx, bytes.NewReader(raw), int64(len(raw)), hash, digest); !errors.Is(err, context.Canceled) || errors.Is(err, ErrUncertain) {
		t.Error(err)
	}
}
