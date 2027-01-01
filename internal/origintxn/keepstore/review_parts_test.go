package keepstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path"
	"runtime"
	"runtime/debug"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/vfs"
)

// A scan has little in memory also where the size is in something else than a frame: a length that damage made as long as all that follows,
// a text, and the names of the frames on a sealed disk, of which a disk with small frames has very many.
func TestReviewPartsWhatAScanHasInMemory(t *testing.T) {
	const size = 64 << 20
	long := binary.BigEndian.AppendUint64([]byte(takeoverMagic), size)
	long = append(long, make([]byte, size)...)
	text := framed(t, 2)
	text.Witnesses[0].Disk.Mark = string(bytes.Repeat([]byte{'x'}, size))
	names := framed(t, 2)
	end := &names.Witnesses[0].Disk.Ends[0]
	end.Frames, end.Through = map[uint64]record.NormalRef{}, 200000
	for n := uint64(1); n <= end.Through; n++ {
		end.Frames[n] = record.NormalRef{Stream: end.Stream, Sequence: n, Creator: authority(1).Sequencer, Kind: record.NormalGrantKind, SHA256: record.Hash{byte(n)}}
	}
	encoded := func(x origintxn.Takeover) []byte {
		raw, err := encodeTakeover(x)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	for _, c := range []struct {
		what  string
		raw   []byte
		takes bool
	}{{"a length", long, false}, {"a text", encoded(text), true}, {"names of frames", encoded(names), true}} {
		defer debug.SetGCPercent(debug.SetGCPercent(1)) // what is measured is in use, and not what was dropped
		var before, during runtime.MemStats
		var most uint64
		runtime.GC()
		runtime.ReadMemStats(&before)
		stop, done := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(done)
			for {
				runtime.ReadMemStats(&during)
				most = max(most, during.HeapAlloc)
				select {
				case <-stop:
					return
				case <-time.After(time.Millisecond):
				}
			}
		}()
		_, _, err := scanTakeover(bytes.NewReader(c.raw), int64(len(c.raw)), nil)
		close(stop)
		<-done
		if (err == nil) != c.takes {
			t.Fatalf("%s: %v", c.what, err)
		}
		if got := int64(most-min(most, before.HeapAlloc)) >> 20; got > 16 {
			t.Errorf("%s: %d MiB of memory at once for %d MiB", c.what, got, len(c.raw)>>20)
		}
	}
}

// A store that was closed has given its directory back. What still comes to it touches nothing of the store that has the directory now.
func TestReviewPartsAClosedStoreTouchesNothing(t *testing.T) {
	encoded := func(x origintxn.Takeover) []byte {
		raw, err := encodeTakeover(x)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	x, y := encoded(framed(t, 2)), encoded(framed(t, 3))
	for _, ends := range []bool{true, false} { // the late one has ended, or has all of its bytes and is asked next
		d := disk(t, 1, vfs.Lose)
		gone := openTakeovers(t, d, Limits{})
		if err := gone.Close(); err != nil {
			t.Fatal(err)
		}
		now := openTakeovers(t, d, Limits{})
		a, err := now.receives(t.Context(), bytes.NewReader(x), int64(len(x)), hashOf(t, authority(2)))
		if err != nil {
			t.Fatal(err)
		}
		if late, err := gone.receives(t.Context(), bytes.NewReader(y), int64(len(y)), hashOf(t, authority(3))); err == nil && ends {
			_ = late.ends(t.Context())
		}
		if err := errors.Join(a.keeps(t.Context()), a.ends(t.Context())); err != nil {
			t.Errorf("the open store: %v", err)
		}
		if err := now.Close(); err != nil {
			t.Fatal(err)
		}
		if s, err := OpenTakeovers(t.Context(), d, takeoverDir, Limits{}); err != nil {
			t.Errorf("at the next start: %v", err)
		} else {
			_ = s.Close()
		}
	}
}

// One operation of a Take fails, done or not, and the disk lives on. What was beside the store makes it no less certain, and the same store
// takes the same again; one that is uncertain says so. Then the power goes, and at the next start all or nothing of the evidence is there.
func TestReviewPartsATakeAfterAnIOError(t *testing.T) {
	all := longChain(t)
	src := newKeeper(t, disk(t, 1, vfs.Lose))
	keepAll(t, src.starts, all[:3]...)
	x := from(t, 2, all[2])
	x.Journals[0].Frames = opens(t, 3)
	src.keeps(t, x)
	raw := src.give(t, 2)
	hash := hashOf(t, authority(2))
	for _, loss := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Random} {
		for _, after := range []bool{false, true} {
			certain := 0
			for at := 1; ; at++ {
				d := disk(t, uint64(at), loss) //nolint:gosec // small
				f := &flaky{Simulator: d, after: after}
				k := newKeeper(t, f)
				f.ops, f.at = 0, at
				err := k.take(t, 2, raw)
				hit := f.ops >= at
				_, there := k.takeovers.Digest(hash)
				switch {
				case err != nil && (errors.Is(err, ErrHandover) || errors.Is(err, ErrCorrupt) || errors.Is(err, ErrDiffer)):
					t.Fatalf("%v, operation %d: the disk is taken for damage: %v", loss, at, err)
				case err != nil && !errors.Is(err, ErrUncertain):
					certain++
					if err := k.take(t, 2, raw); err != nil {
						t.Fatalf("%v, operation %d: again: %v", loss, at, err)
					}
					if !bytes.Equal(k.give(t, 2), raw) {
						t.Fatal("other bytes")
					}
				case err == nil && !there:
					t.Fatal("nothing is there")
				}
				d.Crash()
				k = newKeeper(t, d)
				if _, ok := k.takeovers.Digest(hash); ok && !bytes.Equal(k.give(t, 2), raw) || !ok && err == nil {
					t.Fatalf("%v, operation %d: %v, %v", loss, at, ok, err)
				}
				if err := k.take(t, 2, raw); err != nil {
					t.Fatalf("%v, operation %d: behind the power cut: %v", loss, at, err)
				}
				if slices.Contains(filesOf(t, d, takeoverDir), arriving) {
					t.Fatal("what came is still there")
				}
				if !hit {
					break
				}
			}
			if certain < 3 {
				t.Errorf("%d operations beside the store", certain)
			}
		}
	}
}

// The power goes in a take, again in the next one, and in the opening between them.
func TestReviewPartsPowerCutsInARow(t *testing.T) {
	x := framed(t, 3)
	raw, err := encodeTakeover(x)
	if err != nil {
		t.Fatal(err)
	}
	hash, digest := hashOf(t, x.Successor), record.Hash(sha256.Sum256(raw))
	for _, loss := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear, vfs.Random} {
		for first := 1; first < 10; first++ {
			for second := 1; second < 16; second++ {
				d := disk(t, uint64(100*first+second), loss) //nolint:gosec // small
				had := false
				for _, at := range []int{first, second, first} {
					f := &failing{Simulator: d}
					if at == second {
						f.at = at // the opening too
					}
					s, err := OpenTakeovers(t.Context(), f, takeoverDir, Limits{})
					if errors.Is(err, ErrCorrupt) {
						t.Fatalf("%v, %d and %d: %v", loss, first, second, err)
					}
					if err == nil {
						if _, ok := s.Digest(hash); had && !ok {
							t.Fatalf("%v, %d and %d: what was kept is gone", loss, first, second)
						}
						if at != second {
							f.at, f.ops = at, 0
						}
						had = s.KeepFrom(t.Context(), bytes.NewReader(raw), int64(len(raw)), hash, digest) == nil || had
					}
					d.Crash()
				}
				s := openTakeovers(t, d, Limits{})
				if err := s.KeepFrom(t.Context(), bytes.NewReader(raw), int64(len(raw)), hash, digest); err != nil {
					t.Fatalf("%v, %d and %d: at last: %v", loss, first, second, err)
				}
				if got := filesOf(t, d, takeoverDir); len(got) != 1 {
					t.Fatalf("%q", got)
				}
			}
		}
	}
}

// Whatever lies under the name of what comes, no opening takes it for a record, and none is refused for it.
func TestReviewPartsWhatAnArrivalLeft(t *testing.T) {
	x := framed(t, 2)
	raw, err := encodeTakeover(x)
	if err != nil {
		t.Fatal(err)
	}
	for _, left := range [][]byte{nil, raw[:77], raw, bytes.Repeat([]byte{0xff}, 5000)} {
		d := disk(t, 1, vfs.Lose)
		if err := openTakeovers(t, d, Limits{}).Close(); err != nil {
			t.Fatal(err)
		}
		f, err := d.Open(t.Context(), path.Join(takeoverDir, arriving), os.O_WRONLY|os.O_CREATE, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(write(t.Context(), d, path.Join(takeoverDir, arriving), left, 0), f.Close()); err != nil {
			t.Fatal(err)
		}
		s := openTakeovers(t, d, Limits{Bytes: int64(len(raw)), Records: 1})
		if _, ok := s.Digest(hashOf(t, x.Successor)); ok || len(filesOf(t, d, takeoverDir)) != 0 {
			t.Fatal("it is a record, or still there")
		}
		if err := s.Keep(t.Context(), x); err != nil {
			t.Fatal(err)
		}
	}
}

// All at once over one store: what is given is right or not kept, what was taken is there, and all of it ends.
func TestReviewPartsAllAtOnce(t *testing.T) {
	d := disk(t, 1, vfs.Lose)
	s := openTakeovers(t, d, Limits{})
	raws, given := map[uint64][]byte{}, map[uint64][]byte{}
	for n := uint64(2); n < 7; n++ {
		x := framed(t, n)
		raw, err := encodeTakeover(x)
		if err != nil {
			t.Fatal(err)
		}
		k := newKeeper(t, disk(t, n, vfs.Lose))
		k.keeps(t, x)
		raws[n], given[n] = raw, k.give(t, n)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	var all sync.WaitGroup
	var told [7]atomic.Bool // that it is kept
	may := func(what string, err error, or ...error) {
		if err != nil && !slices.ContainsFunc(or, func(x error) bool { return errors.Is(err, x) }) {
			t.Errorf("%s: %v", what, err)
		}
	}
	for n := uint64(2); n < 7; n++ {
		hash, digest, x := hashOf(t, authority(n)), record.Hash(sha256.Sum256(raws[n])), framed(t, n)
		for _, does := range []func(){
			func() {
				err := Take(ctx, bytes.NewReader(given[n]), hash, s, nil)
				may("take", err, ErrOver)
				if err == nil {
					told[n].Store(true)
				}
			},
			func() {
				may("keep from", s.KeepFrom(ctx, bytes.NewReader(raws[n]), int64(len(raws[n])), hash, digest), ErrOver)
			},
			func() { may("keep", s.Keep(ctx, x), ErrOver) },
			func() {
				bad := slices.Clone(given[n])
				bad[len(bad)/2] ^= 1
				if err := Take(ctx, bytes.NewReader(bad), hash, s, nil); !errors.Is(err, ErrHandover) {
					t.Errorf("damaged: %v", err)
				}
			},
			func() {
				var out bytes.Buffer
				err := Give(ctx, &out, hash, s, nil)
				may("give", err, ErrNotKept)
				if err == nil && !bytes.Equal(out.Bytes(), given[n]) {
					t.Error("other bytes")
				}
			},
			func() { // from the store into itself
				from, to := io.Pipe()
				go func() { to.CloseWithError(Give(ctx, to, hash, s, nil)) }()
				may("round", Take(ctx, from, hash, s, nil), ErrNotKept, ErrOver, ErrHandover)
				_ = from.Close()
			},
			func() { _, _, err := s.Scan(ctx, hash, nil); may("scan", err) },
			func() {
				if n == 4 {
					may("drop", s.DropOld(ctx, hash))
				}
			},
		} {
			all.Go(func() {
				for range 15 {
					does()
				}
			})
		}
	}
	done := make(chan struct{})
	go func() { all.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(90 * time.Second):
		t.Fatal("they wait for each other")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openTakeovers(t, d, Limits{})
	for n := uint64(4); n < 7; n++ {
		if got, ok := s.Digest(hashOf(t, authority(n))); !ok && !told[n].Load() && n == 5 {
			continue // 6 came before it, and 4 dropped what was over: so 5 counts as over too
		} else if !ok || got != sha256.Sum256(raws[n]) {
			t.Errorf("%d is not there", n)
		}
	}
}

// A scan drops each part once it has held it against the authorities. So it refuses what Check refuses, whichever part of a list it is.
func TestReviewPartsAScanChecksWhatItDrops(t *testing.T) {
	hash := func(n uint64) record.Hash { return hashOf(t, authority(n)) }
	edits := []func(*origintxn.Takeover, record.Hash){
		func(x *origintxn.Takeover, h record.Hash) { x.Lost = append(x.Lost, h) },
		func(x *origintxn.Takeover, h record.Hash) { x.Lost = append([]record.Hash{h}, x.Lost...) },
		func(x *origintxn.Takeover, h record.Hash) { x.LostPartners = []record.Hash{h} },
		func(x *origintxn.Takeover, h record.Hash) { x.LostPartners = []record.Hash{x.Lost[0], h} },
		func(x *origintxn.Takeover, h record.Hash) { x.Witnesses[0].Authority = h },
		func(x *origintxn.Takeover, h record.Hash) { x.Witnesses[1].Authority = h },
		func(x *origintxn.Takeover, h record.Hash) { x.Equivalents[0].Authority = h },
		func(x *origintxn.Takeover, h record.Hash) { x.Equivalents[len(x.Equivalents)-1].Authority = h },
		func(x *origintxn.Takeover, h record.Hash) { x.Start = h },
		func(x *origintxn.Takeover, h record.Hash) { x.Start, x.Baseline = h, record.Hash{} },
		func(x *origintxn.Takeover, _ record.Hash) { x.Baseline = record.Hash{} },
		func(x *origintxn.Takeover, _ record.Hash) { x.Predecessors = append(x.Predecessors, x.Successor) },
		func(x *origintxn.Takeover, _ record.Hash) { x.Predecessors = append(x.Predecessors, x.Predecessors[0]) },
		func(x *origintxn.Takeover, _ record.Hash) { x.Predecessors = nil },
		func(x *origintxn.Takeover, _ record.Hash) { x.Predecessors, x.Lost, x.Witnesses = nil, nil, nil },
		func(x *origintxn.Takeover, _ record.Hash) { x.Predecessors = x.Predecessors[1:] },
	}
	taken, refused := 0, 0
	for i, edit := range edits {
		for _, h := range []record.Hash{hash(1), hash(2), hash(3), hash(4), {}} { // 3 is the successor, and 4 nobody
			x := framed(t, 3)
			x.Witnesses, x.Equivalents, x.Lost = slices.Clone(x.Witnesses), slices.Clone(x.Equivalents), slices.Clone(x.Lost)
			edit(&x, h)
			c := &takeoverCodec{raw: []byte(takeoverMagic)} // as encodeTakeover, without Check
			if len(x.LostPartners) > 0 {
				c.raw, c.partners = []byte(takeoverPartnersMagic), true
			}
			if c.takeover(&x); c.err != nil {
				continue
			}
			_, want := decodeTakeover(c.raw)
			_, _, err := scanTakeover(bytes.NewReader(c.raw), int64(len(c.raw)), nil)
			if (err == nil) != (want == nil) || errors.Is(err, origintxn.ErrContradiction) != errors.Is(want, origintxn.ErrContradiction) {
				t.Errorf("change %d with %x: a scan says %v, and the whole %v", i, h[:2], err, want)
			}
			if err == nil {
				taken++
			} else {
				refused++
			}
		}
	}
	if taken < 5 || refused < 20 {
		t.Error(taken, refused)
	}
}

// The store is closed and its directory opened again while much arrives and is given. Each store that is open is sound, whatever comes late
// to one before it, and all that was said to be kept is there.
func TestReviewPartsClosedAndOpenedWhileItArrives(t *testing.T) {
	d := disk(t, 1, vfs.Lose)
	var given [3][]byte
	for i := range given {
		k := newKeeper(t, disk(t, 2, vfs.Lose))
		k.keeps(t, framed(t, uint64(2+i))) //nolint:gosec // small
		given[i] = k.give(t, uint64(2+i))  //nolint:gosec // small
	}
	var all sync.WaitGroup
	kept := make([]bool, len(given))
	var mu sync.Mutex
	for round := range 60 {
		s, err := OpenTakeovers(t.Context(), d, takeoverDir, Limits{})
		if err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
		mu.Lock()
		for i, was := range kept {
			if _, ok := s.Digest(hashOf(t, authority(uint64(2+i)))); was && !ok { //nolint:gosec // small
				t.Fatalf("round %d: %d is gone", round, i)
			}
		}
		mu.Unlock()
		for i, raw := range given {
			hash := hashOf(t, authority(uint64(2+i))) //nolint:gosec // small
			all.Go(func() {
				time.Sleep(time.Duration(round*i%7) * 30 * time.Microsecond)
				err := Take(t.Context(), bytes.NewReader(raw), hash, s, nil)
				if err != nil && !errors.Is(err, errClosed) {
					t.Errorf("take: %v", err)
				}
				if err == nil {
					mu.Lock()
					kept[i] = true
					mu.Unlock()
				}
			})
			all.Go(func() {
				var out bytes.Buffer
				if err := Give(t.Context(), &out, hash, s, nil); err == nil && !bytes.Equal(out.Bytes(), raw) || err != nil && !errors.Is(err, errClosed) && !errors.Is(err, ErrNotKept) {
					t.Errorf("give: %v", err)
				}
			})
		}
		time.Sleep(time.Duration(round%5) * 50 * time.Microsecond)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if round%10 == 9 { // else they come late to the stores behind this one
			all.Wait()
		}
	}
	all.Wait()
	if slices.Contains(kept, false) {
		t.Error(kept)
	}
}
