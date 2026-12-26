package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/workstats"
)

// Task g55 (storage step S3): block checksums, block-wise apply, verify on
// read and the background pass. Every test compares what the store serves
// with an independent model of the file bytes.

// fileModel is the independent model: the bytes a file must hold.
type fileModel map[fsapi.ObjectID][]byte

func (m fileModel) write(id fsapi.ObjectID, off int64, data []byte) {
	b := m[id]
	if end := off + int64(len(data)); end > int64(len(b)) {
		b = append(b, make([]byte, end-int64(len(b)))...)
	}
	copy(b[off:], data)
	m[id] = b
}

func (m fileModel) truncate(id fsapi.ObjectID, size int64) {
	b := m[id]
	if size <= int64(len(b)) {
		m[id] = b[:size:size]
		return
	}
	m[id] = append(b, make([]byte, size-int64(len(b)))...)
}

// check asserts that the store serves exactly the model: whole reads, a
// random sub-range read, and an image digest equal to PayloadDigest(model).
func (f *fixture) check(m fileModel, rng *rand.Rand) {
	f.t.Helper()
	image, err := f.store.Export(f.t.Context())
	if err != nil {
		f.t.Fatal(err)
	}
	digests := map[fsapi.ObjectID][32]byte{}
	for _, p := range image.Payloads {
		digests[p.Object] = p.SHA256
	}
	for id, want := range m {
		if got := f.read(id); !bytes.Equal(got, want) {
			f.t.Fatalf("read of %v differs from the model (len %d vs %d)", id.Allocation, len(got), len(want))
		}
		if digests[id] != PayloadDigest(want) {
			f.t.Fatalf("image digest of %v is not PayloadDigest(model)", id.Allocation)
		}
		if len(want) > 0 && rng != nil {
			off := rng.Int64N(int64(len(want)))
			n := 1 + rng.Int64N(min(int64(len(want))-off, 300<<10))
			p := make([]byte, n)
			if k, e := f.store.Read(f.t.Context(), id, p, off); e != nil && !errors.Is(e, io.EOF) || int64(k) != n {
				f.t.Fatalf("range read [%d,+%d): n=%d %v", off, n, k, e)
			}
			if !bytes.Equal(p, want[off:off+n]) {
				f.t.Fatalf("range read [%d,+%d) differs from the model", off, n)
			}
		}
	}
}

func randomData(rng *rand.Rand, n int) []byte {
	b := make([]byte, n)
	switch rng.IntN(4) {
	case 0: // zeros: must hash like a hole
	case 1:
		b[rng.IntN(n)] = 1
	default:
		for i := range b {
			b[i] = byte(rng.Uint32())
		}
	}
	return b
}

// TestBlockChecksumsMatchModel: random writes (aligned, unaligned, across
// groups, past the end) and truncates; after every operation the store
// serves the model's bytes and the image digest is PayloadDigest(model).
func TestBlockChecksumsMatchModel(t *testing.T) {
	for _, backend := range []string{"simulator", "os"} {
		t.Run(backend, func(t *testing.T) {
			f := fixtureFor(t, backend)
			rng := rand.New(rand.NewPCG(55, 3))
			m := fileModel{}
			ids := []fsapi.ObjectID{objectID(2), objectID(3)}
			for i, id := range ids {
				f.apply(f.create(string(rune('a'+i)), fsapi.Regular, id))
				m[id] = nil
			}
			for step := range 120 {
				id := ids[rng.IntN(len(ids))]
				size := int64(len(m[id]))
				switch r := rng.IntN(10); {
				case r < 6:
					off := rng.Int64N(size + 300<<10 + 1)
					if rng.IntN(3) == 0 {
						off -= off % BlockSize
					}
					data := randomData(rng, 1+rng.IntN(70<<10))
					f.apply(f.write(id, off, data))
					m.write(id, off, data)
				case r < 9:
					n := rng.Int64N(size + 1)
					if rng.IntN(2) == 0 {
						n = size + rng.Int64N(200<<10)
					}
					f.apply(f.truncate(id, n))
					m.truncate(id, n)
				default:
					f.apply(f.truncate(id, 0))
					m.truncate(id, 0)
				}
				if step%7 == 0 || step == 119 {
					f.check(m, rng)
				}
			}
		})
	}
}

// TestPayloadDigestIsContentOnly: zeros written equal a hole, and the size
// is part of the digest.
func TestPayloadDigestIsContentOnly(t *testing.T) {
	f := fixtureFor(t, "simulator")
	a, b := objectID(2), objectID(3)
	f.apply(f.create("a", fsapi.Regular, a))
	f.apply(f.create("b", fsapi.Regular, b))
	f.apply(f.write(a, 300<<10, []byte("x")))
	f.apply(f.write(b, 0, make([]byte, 300<<10)))
	f.apply(f.write(b, 300<<10, []byte("x")))
	img := f.image()
	if img.Payloads[0].SHA256 != img.Payloads[1].SHA256 {
		t.Fatal("a hole and written zeros give different digests")
	}
	if PayloadDigest(make([]byte, 10)) == PayloadDigest(make([]byte, 11)) || PayloadDigest(nil) == PayloadDigest([]byte{0}) {
		t.Fatal("size is not part of the digest")
	}
}

// TestWriteHashesOnlyWrittenBlocks: a write hashes its own blocks and one
// record per group it touches, whatever the file size (design 7 (b)).
func TestWriteHashesOnlyWrittenBlocks(t *testing.T) {
	f := fixtureFor(t, "os")
	id := objectID(2)
	f.apply(f.create("big", fsapi.Regular, id))
	chunk := bytes.Repeat([]byte{7}, 1<<20)
	for off := int64(0); off < 8<<20; off += 1 << 20 {
		f.apply(f.write(id, off, chunk))
	}
	for name, c := range map[string]struct {
		off  int64
		n    int
		want int64 // payload bytes hashed
	}{
		"aligned 4 KiB": {5 << 20, 4096, 4096},
		// A partly covered block is read and verified, then rehashed.
		"partial block": {5<<20 + 100, 100, 2 * 4096},
		"two blocks":    {5<<20 + 4000, 200, 4 * 4096},
	} {
		t.Run(name, func(t *testing.T) {
			op := f.write(id, c.off, bytes.Repeat([]byte{9}, c.n))
			receipt, _ := operationBytes(op) // the receipt digest of Apply, not g55's
			before := workstats.Read()
			if err := f.store.Apply(t.Context(), op); err != nil {
				t.Fatal(err)
			}
			d := workstats.Read().Sub(before)
			if d.PayloadHashedBytes != c.want || d.HashedBytes-d.PayloadHashedBytes-int64(len(receipt)) > 2*recordBytes {
				t.Fatalf("hashed %d payload bytes, %d other (want %d payload, one record)", d.PayloadHashedBytes, d.HashedBytes-d.PayloadHashedBytes, c.want)
			}
			// One sum read and one sum write, plus the catalog records the
			// apply reads from the index when the layer does not hold them
			// (slot, operation ID, the object: S4b), a constant.
			if d.IndexRecords > 8 {
				t.Fatalf("index records %d, want one sum read and write and a few catalog reads", d.IndexRecords)
			}
		})
	}
	before := workstats.Read()
	if _, err := f.store.Export(t.Context()); err != nil {
		t.Fatal(err)
	}
	if d := workstats.Read().Sub(before); d.PayloadHashedBytes != 0 || d.HashedBytes > 2<<10 {
		t.Fatalf("export of an 8 MiB file hashed %d payload bytes, %d in all", d.PayloadHashedBytes, d.HashedBytes)
	}
}

func (f *fixture) corruptPayload(id fsapi.ObjectID, off int64, b []byte) {
	f.t.Helper()
	file, err := f.data.Open(f.t.Context(), objectPath(id)+"/payload", os.O_RDWR, 0)
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	if _, err = file.WriteAt(f.t.Context(), b, off); err != nil {
		f.t.Fatal(err)
	}
}

// TestVerifyOnReadRefusesDamage: a changed payload byte, bytes in a hole and
// a damaged sum record are refused with an I/O error and no bytes; a partial
// write never folds damaged bytes into a new checksum.
func TestVerifyOnReadRefusesDamage(t *testing.T) {
	for _, backend := range []string{"simulator", "os"} {
		t.Run(backend, func(t *testing.T) {
			setup := func(t *testing.T) (*fixture, fsapi.ObjectID) {
				f := fixtureFor(t, backend)
				id := objectID(2)
				f.apply(f.create("f", fsapi.Regular, id))
				f.apply(f.write(id, 0, bytes.Repeat([]byte("abcd"), 3<<14)))
				f.apply(f.truncate(id, 600<<10)) // a hole from 192 KiB on
				return f, id
			}
			refused := func(t *testing.T, f *fixture, id fsapi.ObjectID, off int64) {
				t.Helper()
				p := bytes.Repeat([]byte{0xee}, 8192)
				n, err := f.store.Read(t.Context(), id, p, off)
				if !errors.Is(err, fsapi.IO) || n != 0 || !bytes.Equal(p, bytes.Repeat([]byte{0xee}, 8192)) {
					t.Fatalf("damaged read served n=%d err=%v", n, err)
				}
			}
			t.Run("payload byte", func(t *testing.T) {
				f, id := setup(t)
				f.corruptPayload(id, 5000, []byte{'Z'})
				refused(t, f, id, 4096)
				// Blocks elsewhere still read.
				if _, err := f.store.Read(t.Context(), id, make([]byte, 4096), 64<<10); err != nil {
					t.Fatal(err)
				}
				// A partial write into the damaged block refuses too.
				if err := f.store.Apply(t.Context(), f.write(id, 4100, []byte("q"))); !errors.Is(err, fsapi.IO) {
					t.Fatalf("partial write over damage: %v", err)
				}
			})
			t.Run("bytes in a hole", func(t *testing.T) {
				f, id := setup(t)
				f.corruptPayload(id, 400<<10, []byte{1})
				refused(t, f, id, 400<<10-100)
			})
			if backend == "simulator" {
				t.Run("sum record", func(t *testing.T) {
					f, id := setup(t)
					if !f.store.idx.(*index.Model).Corrupt(index.Sum, sumKey(id, 0)) {
						t.Fatal("no record")
					}
					refused(t, f, id, 0)
				})
			}
		})
	}
}

// reopen starts the store again from its image, as a restart does.
func (f *fixture) reopen(image Image) {
	f.t.Helper()
	_ = f.store.Close()
	s, err := Open(f.t.Context(), f.data, f.journal, f.config, image)
	if err != nil {
		f.t.Fatal(err)
	}
	f.store = s
}

// TestDamagedIndexAtStartIsRebuilt (orchestrator, S3): index.db is a derived
// cache. Missing, zero-length, a corrupted page, or an index from an older
// state of the store (copied back from before the last writes) leads to a
// rebuild, never to wrong data: every read equals the model.
func TestDamagedIndexAtStartIsRebuilt(t *testing.T) {
	cases := map[string]func(t *testing.T, path string, stale []byte){
		"missing": func(t *testing.T, path string, _ []byte) {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		},
		"zero-length": func(t *testing.T, path string, _ []byte) {
			if err := os.Truncate(path, 0); err != nil {
				t.Fatal(err)
			}
		},
		"corrupted page": func(t *testing.T, path string, _ []byte) {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			// Garbage over every page after the two meta pages: branch,
			// leaf and freelist pages are all damaged.
			for i := 2 * 4096; i < len(raw); i++ {
				raw[i] = byte(i*131 + 7)
			}
			if err = os.WriteFile(path, raw, 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"older state": func(t *testing.T, path string, stale []byte) {
			if err := os.WriteFile(path, stale, 0o600); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, damage := range cases {
		t.Run(name, func(t *testing.T) {
			f := fixtureFor(t, "os")
			m := fileModel{}
			id := objectID(2)
			f.apply(f.create("f", fsapi.Regular, id))
			data := bytes.Repeat([]byte("old-"), 200<<10)
			f.apply(f.write(id, 0, data))
			m.write(id, 0, data)
			f.reopen(f.image())
			path := filepath.Join(f.dataDir, indexFile)
			stale, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			// The last writes: new content in old blocks, a cut, an extension.
			for _, w := range []struct {
				off  int64
				data []byte
			}{{4096, []byte("NEW!")}, {300 << 10, bytes.Repeat([]byte("n"), 9000)}} {
				f.apply(f.write(id, w.off, w.data))
				m.write(id, w.off, w.data)
			}
			f.apply(f.truncate(id, 500<<10))
			m.truncate(id, 500<<10)
			image := f.image()
			if err = f.store.Close(); err != nil {
				t.Fatal(err)
			}
			damage(t, path, stale)
			s, err := Open(t.Context(), f.data, f.journal, f.config, image)
			if err != nil {
				t.Fatalf("open with a %s index: %v", name, err)
			}
			f.store = s
			f.check(m, rand.New(rand.NewPCG(1, 2)))
			// The rebuilt index serves later writes too.
			f.apply(f.write(id, 8191, []byte("xy")))
			m.write(id, 8191, []byte("xy"))
			f.check(m, nil)
		})
	}
}

// TestRestoreRebuildsChecksums: a store restored from a snapshot verifies
// its reads and refuses a snapshot whose bytes do not match the digest.
func TestRestoreRebuildsChecksums(t *testing.T) {
	f := fixtureFor(t, "simulator")
	id := objectID(2)
	f.apply(f.create("f", fsapi.Regular, id))
	f.apply(f.write(id, 1000, bytes.Repeat([]byte("r"), 300<<10)))
	snap, err := f.store.Capture(t.Context(), 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	g := &fixture{t: t, config: f.config}
	g.data, g.journal = freshSim(t), freshSim(t)
	if g.store, err = Restore(t.Context(), g.data, g.journal, f.config, snap, 1<<30); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(g.read(id), f.read(id)) {
		t.Fatal("restored bytes differ")
	}
	snap.Data[0][5000] ^= 1
	if err = ValidateSnapshot(snap, f.config.Limits, 1<<30); !errors.Is(err, fsapi.IO) {
		t.Fatalf("damaged snapshot: %v", err)
	}
}

func freshSim(t *testing.T) Filesystem {
	t.Helper()
	s, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// TestMarkerIsThree: a new store writes store marker 3.0 in both roles.
func TestMarkerIsThree(t *testing.T) {
	f := fixtureFor(t, "simulator")
	for _, root := range []Filesystem{f.data, f.journal} {
		raw, err := readPrivate(t.Context(), root, "format.json", 0, 1<<12)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(raw, []byte(`"major":3,"minor":0`)) {
			t.Fatalf("marker %s", raw)
		}
	}
}

// passFixture is a store with three files of several groups each.
func passFixture(t *testing.T, backend string) (*fixture, []fsapi.ObjectID) {
	f := fixtureFor(t, backend)
	var ids []fsapi.ObjectID
	for i := range 3 {
		id := objectID(uint64(2 + i))
		ids = append(ids, id)
		f.apply(f.create(string(rune('a'+i)), fsapi.Regular, id))
		f.apply(f.write(id, 0, bytes.Repeat([]byte{byte(i + 1)}, 700<<10)))
	}
	return f, ids
}

var quick = PassOptions{SlicePause: time.Microsecond, BusyWindow: time.Nanosecond, BusyPause: time.Microsecond}

func TestPassVerifiesEveryGroup(t *testing.T) {
	for _, backend := range []string{"simulator", "os"} {
		t.Run(backend, func(t *testing.T) {
			f, _ := passFixture(t, backend)
			o := quick
			o.SliceRecords = 2 // several slices
			r, err := f.store.VerifyPass(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			if r.Records != 9 || r.Verified != 9 || r.Skipped != 0 || r.Overdue {
				t.Fatalf("report %+v", r)
			}
			if s := f.store.PassStatus(); s.Passes != 1 || s.Blocked != "" {
				t.Fatalf("status %+v", s)
			}
		})
	}
}

// A real corruption is reported after its second read and blocks the store.
func TestPassBlocksOnConfirmedMismatch(t *testing.T) {
	t.Run("payload", func(t *testing.T) {
		f, ids := passFixture(t, "os")
		f.corruptPayload(ids[1], 300<<10, []byte{0xff})
		later := f.write(ids[0], 0, []byte("x"))
		if _, err := f.store.VerifyPass(t.Context(), quick); !errors.Is(err, ErrBlocked) {
			t.Fatalf("got %v", err)
		}
		if s := f.store.PassStatus(); s.Blocked == "" {
			t.Fatal("no block reason")
		}
		if _, err := f.store.Read(t.Context(), ids[0], make([]byte, 1), 0); !errors.Is(err, fsapi.Unavailable) {
			t.Fatalf("blocked store still serves: %v", err)
		}
		if err := f.store.Apply(t.Context(), later); err == nil {
			t.Fatal("blocked store still applies")
		}
	})
	t.Run("index record", func(t *testing.T) {
		f, ids := passFixture(t, "simulator")
		f.store.idx.(*index.Model).Corrupt(index.Sum, sumKey(ids[2], 1))
		if _, err := f.store.VerifyPass(t.Context(), quick); !errors.Is(err, ErrBlocked) {
			t.Fatalf("got %v", err)
		}
	})
}

// A write between the two looks, a reclaim during the read and a commit
// between two slices raise no mismatch: the group is skipped and verified
// by the next pass.
func TestPassSkipsChangedGroups(t *testing.T) {
	f, ids := passFixture(t, "simulator")
	o := quick
	o.SliceRecords = 1
	var step int
	o.betweenLooks = func(id fsapi.ObjectID, g uint64) {
		step++
		switch step {
		case 2: // a write into the group just read
			f.apply(f.write(id, int64(g)*groupBytes+10, []byte("changed")))
		case 4: // a commit elsewhere, between slices
			f.apply(f.write(ids[2], 0, []byte("elsewhere")))
		case 5: // unlink and reclaim the file being read
			f.apply(f.unlink("b"))
			f.apply(f.op(Reclaim, ids[1]))
		}
	}
	r, err := f.store.VerifyPass(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	if r.Skipped < 2 {
		t.Fatalf("expected skipped groups: %+v", r)
	}
	o.betweenLooks = nil
	if r, err = f.store.VerifyPass(t.Context(), o); err != nil || r.Skipped != 0 || r.Verified != 6 {
		t.Fatalf("second pass %+v %v", r, err)
	}
}

func TestPassPacing(t *testing.T) {
	f, ids := passFixture(t, "simulator")
	f.apply(f.write(ids[0], 0, []byte("now")))
	o := quick
	o.BusyWindow = time.Hour // the last apply counts as load
	o.BusyPause = time.Millisecond
	o.MaxBusyWait = 3 * time.Millisecond
	o.Target = time.Nanosecond
	r, err := f.store.VerifyPass(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	if r.BusyWaits == 0 || r.Verified != 9 {
		t.Fatalf("pass did not pause under load, or stalled: %+v", r)
	}
	if !r.Overdue {
		t.Fatal("a pass over its target raises no alert")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = f.store.VerifyPass(ctx, o); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
}

// TestPassRacesWithWorker (acceptance 6a, S3): a hot block is rewritten in a
// loop, with a hook that holds the worker between its pwrite and the index
// update of its checksum, and a file is cut and regrown, while passes run.
// No mismatch may be raised, and the file's other groups are still
// verified. Run with -race. It is a stress test and depends on timing; the
// deterministic case of a read between pwrite and note is
// TestReadBetweenPwriteAndNote, which kills the guard mutant this test may
// miss.
func TestPassRacesWithWorker(t *testing.T) {
	for _, backend := range []string{"simulator", "os"} {
		t.Run(backend, func(t *testing.T) {
			f, ids := passFixture(t, backend)
			var held atomic.Int64
			f.store.hooks.afterWrite = func(fsapi.ObjectID) {
				held.Add(1)
				time.Sleep(50 * time.Microsecond)
			}
			ctx, cancel := context.WithCancel(t.Context())
			var wg sync.WaitGroup
			var verified, passes atomic.Int64
			var passErr error
			wg.Add(1)
			go func() {
				defer wg.Done()
				o := quick
				o.SliceRecords = 3
				for ctx.Err() == nil {
					r, err := f.store.VerifyPass(ctx, o)
					if err != nil {
						if ctx.Err() == nil {
							passErr = err
						}
						return
					}
					verified.Add(int64(r.Verified))
					passes.Add(1)
				}
			}()
			deadline := time.Now().Add(time.Second)
			for i := 0; time.Now().Before(deadline) || passes.Load() < 3; i++ {
				f.apply(f.write(ids[0], 4096, []byte{byte(i), byte(i >> 8)})) // the hot block
				if i%5 == 0 {
					f.apply(f.truncate(ids[1], 300<<10+int64(i%7)))
					f.apply(f.write(ids[1], 300<<10, bytes.Repeat([]byte{byte(i)}, 400<<10)))
				}
			}
			cancel()
			wg.Wait()
			if passErr != nil {
				t.Fatalf("pass raised a mismatch under concurrent writes: %v", passErr)
			}
			if held.Load() == 0 || passes.Load() < 3 || verified.Load() < 3*7 {
				t.Fatalf("held %d passes %d verified %d", held.Load(), passes.Load(), verified.Load())
			}
			if s := f.store.PassStatus(); s.Blocked != "" {
				t.Fatal(s.Blocked)
			}
		})
	}
}

// TestReadBetweenPwriteAndNote (review g55 round 1, acceptance 6a made
// deterministic): the pass reads a group while the worker is held between
// its pwrite and the index update of its checksum. The group must be skipped
// by the sequence lock and the open-group table, not by luck of timing.
// Kills the mutant "guard.look always returns 0, false".
func TestReadBetweenPwriteAndNote(t *testing.T) {
	f, ids := passFixture(t, "simulator")
	var ok bool
	var mismatch, err error
	done := make(chan struct{})
	f.store.hooks.afterWrite = func(id fsapi.ObjectID) {
		f.store.hooks.afterWrite = nil
		go func() {
			defer close(done)
			mismatch, ok, err = f.store.readGroupOnce(context.Background(), id, sumKey(id, 0), 0, quick)
		}()
		select {
		case <-done:
		case <-time.After(30 * time.Second): // for ever, if it waits: the worker is here
			t.Error("pass blocked on the worker: group not skipped while open")
		}
	}
	f.apply(f.write(ids[0], 4096, bytes.Repeat([]byte{0x55}, 10)))
	<-done
	if err != nil || ok || mismatch != nil {
		t.Fatalf("read between pwrite and note: ok=%v mismatch=%v err=%v", ok, mismatch, err)
	}
}

// TestTransientMismatchDoesNotBlock (review g55 round 1): a mismatch seen
// once but gone at the second read must not block the store. Kills the
// mutant "no confirming read".
func TestTransientMismatchDoesNotBlock(t *testing.T) {
	f, ids := passFixture(t, "os")
	f.corruptPayload(ids[0], 100, []byte{0xee})
	o := quick
	o.SliceRecords = 1
	n := 0
	o.betweenLooks = func(id fsapi.ObjectID, g uint64) {
		n++
		if n == 1 {
			f.corruptPayload(ids[0], 100, []byte{1}) // repair: passFixture wrote byte 1
		}
	}
	if _, err := f.store.VerifyPass(t.Context(), o); err != nil {
		t.Fatalf("transient mismatch blocked the store: %v", err)
	}
}
