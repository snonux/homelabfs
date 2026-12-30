package closurestore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

var errInjected = errors.New("injected")

func id(b byte) (u record.UUID) {
	u[0], u[6], u[8] = b, 0x40, 0x80
	return u
}

var (
	testStream = record.OriginStream{Cluster: id(1), Volume: id(2), Generation: id(3), Configuration: id(4), Epoch: 1, Origin: id(5), Journal: id(6)}
	testLimits = segment.OriginLimits{Instance: segment.Limits{Segments: 3, Bytes: 64 << 10}, Instances: 32}
)

func frame(t *testing.T, stream record.OriginStream, n uint64) []byte {
	t.Helper()
	r := record.NormalRecord{Stream: stream, Sequence: n, Operation: id(80), Creator: record.Launch{Node: stream.Origin, Incarnation: id(99)},
		Payload: record.OriginOpen{Segment: id(70), MaximumBytes: 1024}}
	if n > 1 {
		r.Payload = record.OriginSeal{Segment: id(70), First: n - 1, Last: n - 1, Bytes: 1, SHA256: record.Hash{1}}
	}
	raw, err := record.EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// witness is a backend that fails the test when a pointer or a file becomes
// visible under its final name before what it needs is durable. It tracks
// durability itself: a failed or partial sync gives none.
type witness struct {
	*vfs.Simulator
	t        *testing.T
	dirty    map[string]bool // written, not synced since
	unlinked map[string]bool // renamed into place, directory not synced since
	step     func(op string) error
	after    func(op string) error   // the step happened, its result is lost
	meta     func(vfs.Info) vfs.Info // edits what an open file's Stat says
	short    bool                    // writes lose their last byte, silently
}

func newWitness(t *testing.T, c vfs.Config) *witness {
	t.Helper()
	sim, err := vfs.NewSimulator(c)
	if err != nil {
		t.Fatal(err)
	}
	return &witness{Simulator: sim, t: t, dirty: map[string]bool{}, unlinked: map[string]bool{}}
}

func (w *witness) do(op string, act func() error) error {
	if w.step != nil {
		if err := w.step(op); err != nil {
			return err
		}
	}
	if err := act(); err != nil {
		return err
	}
	if w.after != nil {
		return w.after(op)
	}
	return nil
}

func (w *witness) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (f vfs.File, err error) {
	if flag&os.O_CREATE == 0 {
		f, err = w.Simulator.Open(ctx, name, flag, mode)
	} else {
		err = w.do("create", func() error { f, err = w.Simulator.Open(ctx, name, flag, mode); return err })
	}
	if err != nil {
		return nil, err
	}
	return witnessFile{f, w, name}, nil
}

func (w *witness) Mkdir(ctx context.Context, name string, mode fs.FileMode) error {
	return w.do("mkdir", func() error { return w.Simulator.Mkdir(ctx, name, mode) })
}

func (w *witness) Rename(ctx context.Context, from, to string) error {
	if strings.HasPrefix(to, Root) {
		if w.dirty[from] {
			w.t.Errorf("%s is exposed before its bytes are synced", to)
		}
		if strings.HasSuffix(to, "/"+pointerName) && len(w.unlinked) > 0 {
			w.t.Errorf("the pointer moves while names are not durable: %v", w.unlinked)
		}
	}
	return w.do("rename", func() error {
		if err := w.Simulator.Rename(ctx, from, to); err != nil {
			return err
		}
		if !strings.Contains(to, "/"+damagedPrefix) { // a copy that nothing names
			w.unlinked[to] = true
		}
		return nil
	})
}

func (w *witness) SyncDir(ctx context.Context, name string) error {
	return w.do("syncdir", func() error {
		if err := w.Simulator.SyncDir(ctx, name); err != nil {
			return err
		}
		for f := range w.unlinked {
			if f[:strings.LastIndex(f, "/")] == name {
				delete(w.unlinked, f)
			}
		}
		return nil
	})
}

type witnessFile struct {
	vfs.File
	w    *witness
	name string
}

func (f witnessFile) Stat(ctx context.Context) (vfs.Info, error) {
	i, err := f.File.(vfs.Statter).Stat(ctx)
	if f.w.meta != nil {
		i = f.w.meta(i)
	}
	return i, err
}

func (f witnessFile) WriteAt(ctx context.Context, p []byte, off int64) (n int, err error) {
	f.w.dirty[f.name] = true
	if f.w.short {
		p = p[:len(p)-1]
	}
	err = f.w.do("write", func() error { n, err = f.File.WriteAt(ctx, p, off); return err })
	if err != nil {
		n, _ = f.File.WriteAt(ctx, p[:len(p)/2], off)
	}
	return n, err
}

func (f witnessFile) Sync(ctx context.Context) error {
	return f.w.do("sync", func() error {
		if err := f.File.Sync(ctx); err != nil {
			return err
		}
		delete(f.w.dirty, f.name)
		return nil
	})
}

// fixture is one node's rolling stream and its closure store on one backend.
type fixture struct {
	t   *testing.T
	w   *witness
	src *segment.OriginSource
	s   *Store
}

func newFixture(t *testing.T, c vfs.Config, frames int) *fixture {
	t.Helper()
	f := &fixture{t: t, w: newWitness(t, c)}
	dir := ""
	for c := range strings.SplitSeq(segment.OriginDirectory(testStream), "/") {
		parent := "."
		if dir != "" {
			parent = dir
			c = dir + "/" + c
		}
		if err := errors.Join(f.w.Mkdir(t.Context(), c, 0o700), f.w.SyncDir(t.Context(), parent)); err != nil {
			t.Fatal(err)
		}
		dir = c
	}
	f.openSource()
	f.append(frames)
	f.open()
	return f
}

func (f *fixture) openSource() {
	f.t.Helper()
	src, err := segment.OpenRollingOriginSource(f.t.Context(), f.w, testStream, testLimits)
	if err != nil {
		f.t.Fatal(err)
	}
	f.src = src
}

func (f *fixture) open() {
	f.t.Helper()
	s, err := f.reopen()
	if err != nil {
		f.t.Fatal(err)
	}
	f.s = s
}

// reopen closes the fixture's store and opens its directory again.
func (f *fixture) reopen() (*Store, error) {
	f.t.Helper()
	if f.s != nil {
		if err := f.s.Close(); err != nil {
			f.t.Fatal(err)
		}
	}
	return Open(f.t.Context(), f.w, id(1), id(9))
}

func (f *fixture) last() uint64 {
	in := f.src.Instances()
	if len(in) == 0 {
		return 0
	}
	return in[len(in)-1].Last
}

func (f *fixture) append(k int) {
	f.t.Helper()
	for range k {
		if _, err := f.src.Append(f.t.Context(), frame(f.t, testStream, f.last()+1)); err != nil {
			f.t.Fatal(err)
		}
	}
}

// manifest is the successor of the current checkpoint over the whole stream.
func (f *fixture) manifest(baseline record.ArtifactRef, archive []record.ArchiveRef) record.ClosureCheckpoint {
	f.t.Helper()
	last, err := record.NormalReference(frame(f.t, testStream, f.last()))
	if err != nil {
		f.t.Fatal(err)
	}
	kind := func(k uint16) record.NormalRef { r := last; r.Kind = k; return r }
	k := record.SelectedRef{Slot: record.OrderedSlot{Authority: record.Hash{1}, Sequencer: last.Creator, Serial: 1}, Certificate: kind(record.NormalSelectionKind)}
	m := record.ClosureCheckpoint{Checkpoint: id(200), Cluster: id(1), Closure: id(9), Authority: record.Hash{1}, Cut: k,
		Volumes: []record.VolumeCut{{Volume: id(2), Generation: id(3), Cut: k}}, Sources: []record.SourceCut{{Stream: testStream, Anchor: 1, Through: last.Sequence, Last: &last}},
		Slots:         []record.SlotMapping{{Serial: 1, Selection: k.Certificate, Grant: kind(record.NormalGrantKind), Fragment: kind(record.NormalFragmentKind), Choice: kind(record.NormalChoiceKind)}},
		IssuedThrough: 1, Baseline: baseline, Archive: archive}
	if c, ok, err := f.s.Current(); err != nil {
		f.t.Fatal(err)
	} else if ok {
		m.Predecessor = &c.Digest
	}
	return m
}

// checkpoint archives the stream, writes a baseline and publishes both.
func (f *fixture) checkpoint(ctx context.Context) error {
	archive, err := f.s.Archive(ctx, testStream, f.src)
	if err != nil {
		return err
	}
	baseline, err := f.s.Put(ctx, fmt.Appendf(nil, "baseline at %d", f.last()))
	if err != nil {
		return err
	}
	_, err = f.s.Publish(ctx, f.manifest(baseline, archive), nil)
	return err
}

// wantWhole requires that everything the pointer names is there, byte for
// byte, and that the current checkpoint's cut is one of cuts (0: none).
func (f *fixture) wantWhole(why string, cuts ...uint64) {
	f.t.Helper()
	c, ok, err := f.s.Current()
	if err != nil {
		f.t.Fatalf("%s: %v", why, err)
	}
	var cut uint64
	if ok {
		cut = c.Manifest.Sources[0].Through
		for _, ref := range artifacts(c.Manifest) {
			if _, err := f.s.Get(f.t.Context(), ref); err != nil {
				f.t.Fatalf("%s: %v", why, err)
			}
		}
		sealed := c.Manifest.Archive[len(c.Manifest.Archive)-1].Last
		if err := f.s.VerifyArchive(f.t.Context(), testStream, 1, sealed); err != nil {
			f.t.Fatalf("%s: %v", why, err)
		}
	}
	if !slices.Contains(cuts, cut) {
		f.t.Fatalf("%s: current cut %d, want one of %v", why, cut, cuts)
	}
}

// One failed step, or one whose result is lost, at every step of the first
// and of a succeeding publication, live and with a crash, under every loss
// mode: the pointer names the old or the new checkpoint, whole; what an open
// exposed survives another crash; and the publication can be repeated.
func TestPublishFailureAtEveryStep(t *testing.T) {
	for _, data := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear} {
		for _, names := range []vfs.LossMode{vfs.Lose, vfs.Keep} {
			for _, first := range []bool{true, false} {
				for _, crash := range []bool{false, true} {
					for _, lost := range []bool{false, true} {
						t.Run(fmt.Sprintf("data%d-names%d-first%v-crash%v-lost%v", data, names, first, crash, lost), func(t *testing.T) {
							t.Parallel()
							steps := 0
							for failPublication(t, vfs.Config{DataLoss: data, NamespaceLoss: names, Seed: 1}, first, crash, lost, steps) {
								steps++
							}
							if steps < 12 {
								t.Fatalf("only %d steps", steps)
							}
						})
					}
				}
			}
		}
	}
}

// failPublication reports false when the publication has no step k.
func failPublication(t *testing.T, c vfs.Config, first, crash, lost bool, k int) bool {
	t.Helper()
	f := newFixture(t, c, 7)
	old := uint64(0)
	if !first {
		if err := f.checkpoint(t.Context()); err != nil {
			t.Fatal(err)
		}
		old = 7
		f.append(6)
	}
	cut, seen := f.last(), 0
	hook := func(string) error {
		if seen++; seen == k+1 {
			return errInjected
		}
		return nil
	}
	if lost {
		f.w.after = hook
	} else {
		f.w.step = hook
	}
	err := f.checkpoint(t.Context())
	f.w.step, f.w.after = nil, nil
	if seen <= k {
		if err != nil {
			t.Fatal(err)
		}
		return false
	}
	why := fmt.Sprintf("step %d", k)
	if !errors.Is(err, errInjected) {
		t.Fatalf("%s: %v", why, err)
	}
	uncertain := errors.Is(err, ErrUncertain)
	if _, _, again := f.s.Current(); (again != nil) != uncertain {
		t.Fatalf("%s: uncertain %v, but a later call gives %v", why, uncertain, again)
	}
	if !uncertain {
		f.wantWhole(why+", live", old)
	}
	if crash {
		f.w.Crash()
		f.openSource()
	}
	if crash || uncertain {
		f.open()
	}
	f.wantWhole(why, old, cut)
	shown, _, _ := f.s.Current()
	f.w.Crash()
	f.openSource()
	f.open()
	if now, _, _ := f.s.Current(); now.Digest != shown.Digest {
		t.Fatalf("%s: an exposed checkpoint changed in a crash", why)
	}
	if err := f.checkpoint(t.Context()); err != nil {
		t.Fatalf("%s: repeated: %v", why, err)
	}
	f.w.Crash()
	f.openSource()
	f.open()
	f.wantWhole(why+", repeated", cut)
	return true
}

// A failed step of an open exposes nothing; the next open goes on.
func TestOpenFailureAtEveryStep(t *testing.T) {
	for k := 0; ; k++ {
		f := newFixture(t, vfs.Config{}, 7)
		if err := f.checkpoint(t.Context()); err != nil {
			t.Fatal(err)
		}
		seen := 0
		f.w.step = func(string) error {
			if seen++; seen == k+1 {
				return errInjected
			}
			return nil
		}
		s, err := f.reopen()
		f.w.step = nil
		if seen <= k {
			if err != nil || k < 7 {
				t.Fatalf("%d steps, %v", k, err)
			}
			return
		}
		if s != nil || !errors.Is(err, errInjected) {
			t.Fatalf("step %d: %v", k, err)
		}
		f.w.Crash()
		f.open()
		f.wantWhole(fmt.Sprintf("step %d", k), 7)
	}
}

// Cancellation at any step leaves a sound store, never an uncertain one.
func TestPublishCanceledAtEveryStep(t *testing.T) {
	for k := 0; ; k++ {
		f := newFixture(t, vfs.Config{}, 7)
		ctx, cancel := context.WithCancel(t.Context())
		seen := 0
		f.w.step = func(string) error {
			if seen++; seen == k+1 {
				cancel()
			}
			return nil
		}
		err := f.checkpoint(ctx)
		f.w.step = nil
		cancel()
		if seen <= k {
			return
		}
		if err != nil && !errors.Is(err, context.Canceled) || errors.Is(err, ErrUncertain) {
			t.Fatalf("step %d: %v", k, err)
		}
		f.wantWhole(fmt.Sprintf("step %d", k), 0, 7)
		if err := f.checkpoint(t.Context()); err != nil {
			t.Fatalf("step %d: %v", k, err)
		}
	}
}

// An artifact that the manifest does not name itself, such as one with claims, must be
// durable too: made by this store, or read back and verified by it. Being there is not
// enough, and a damaged one is never enough.
func TestPublishWantsArtifactsBeside(t *testing.T) {
	f := newFixture(t, vfs.Config{}, 5)
	ctx := t.Context()
	base, err := f.s.Put(ctx, []byte("baseline"))
	if err != nil {
		t.Fatal(err)
	}
	beside, err := f.s.Put(ctx, []byte("claims"))
	if err != nil {
		t.Fatal(err)
	}
	unknown := beside
	unknown.Name, unknown.SHA256 = strings.Repeat("ab", 32), record.Hash(bytes.Repeat([]byte{0xab}, 32))
	m := f.manifest(base, nil)
	if _, err := f.s.Publish(ctx, m, nil, beside, unknown); !errors.Is(err, ErrRefused) {
		t.Fatalf("without the second one: %v", err)
	}
	if f.s, err = f.reopen(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Get(ctx, base); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Publish(ctx, m, nil, beside); !errors.Is(err, ErrRefused) {
		t.Fatalf("a file that this store never looked at: %v", err)
	}
	if _, err := f.s.Get(ctx, beside); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Publish(ctx, m, nil, beside); err != nil {
		t.Fatal(err)
	}
}

func TestPublishRefusals(t *testing.T) {
	f := newFixture(t, vfs.Config{}, 7)
	archive, err := f.s.Archive(t.Context(), testStream, f.src)
	if err != nil {
		t.Fatal(err)
	}
	baseline, err := f.s.Put(t.Context(), []byte("baseline"))
	if err != nil {
		t.Fatal(err)
	}
	good := f.manifest(baseline, archive)
	foreign := good
	foreign.Closure = id(10)
	orphan := good
	orphan.Predecessor = &record.Hash{7}
	unknown := good
	unknown.Baseline = Reference([]byte("never put"))
	renamed := good
	renamed.Baseline.Length++
	for name, m := range map[string]record.ClosureCheckpoint{"foreign": foreign, "orphan": orphan, "unknown artifact": unknown, "other reference": renamed} {
		if _, err := f.s.Publish(t.Context(), m, nil); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := f.s.Publish(t.Context(), good, func() (func(), error) { return nil, errInjected }); !errors.Is(err, errInjected) {
		t.Fatal(err)
	}
	f.wantWhole("refused", 0)
	first, err := f.s.Publish(t.Context(), good, nil)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := f.s.Publish(t.Context(), good, nil); err != nil || again.Digest != first.Digest {
		t.Fatalf("published twice: %v", err)
	}
	sibling := good
	sibling.Checkpoint = id(201)
	if _, err := f.s.Publish(t.Context(), sibling, nil); !errors.Is(err, ErrRefused) {
		t.Fatalf("a sibling replaced the current checkpoint: %v", err)
	}
	sibling.Predecessor = &record.Hash{7}
	if _, err := f.s.Publish(t.Context(), sibling, nil); !errors.Is(err, ErrRefused) {
		t.Fatalf("the successor of another checkpoint: %v", err)
	}
	if _, err := Open(t.Context(), f.w, id(1), record.UUID{}); err == nil {
		t.Fatal("opened without a closure")
	}
}

// overwrite replaces name's bytes in place.
func (f *fixture) overwrite(name string, data []byte) {
	f.t.Helper()
	file, err := f.w.Simulator.Open(f.t.Context(), f.s.dir+"/"+name, os.O_RDWR, 0)
	if err != nil {
		f.t.Fatal(err)
	}
	_, err = file.WriteAt(f.t.Context(), data, 0)
	if err := errors.Join(file.Truncate(f.t.Context(), int64(len(data))), err, file.Close()); err != nil {
		f.t.Fatal(err)
	}
}

// A pointer that is valid in itself but of another closure, or that gives
// another manifest length, is refused.
func TestPointerIdentity(t *testing.T) {
	for name, edit := range map[string]func(*pointer){"cluster": func(p *pointer) { p.cluster = id(7) }, "closure": func(p *pointer) { p.closure = id(7) }, "length": func(p *pointer) { p.length++ },
		"length of nothing": func(p *pointer) { p.digest = record.Hash{} }} {
		f := newFixture(t, vfs.Config{}, 7)
		if err := f.checkpoint(t.Context()); err != nil {
			t.Fatal(err)
		}
		raw, err := f.s.read(t.Context(), pointerName, 0, 1<<10)
		if err != nil {
			t.Fatal(err)
		}
		p, err := decodePointer(raw)
		if err != nil {
			t.Fatal(err)
		}
		edit(&p)
		f.overwrite(pointerName, p.encode())
		if _, err := f.reopen(); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// CURRENT exists before anything it could name, so no other file beside its
// absence is a new store: not a manifest, nor an artifact alone.
func TestLostPointerIsNotANewStore(t *testing.T) {
	f := newFixture(t, vfs.Config{}, 7)
	if _, err := f.s.Put(t.Context(), []byte("artifact")); err != nil {
		t.Fatal(err)
	}
	f.open()
	f.wantWhole("artifact, nothing published", 0)
	if err := f.w.Unlink(t.Context(), f.s.dir+"/"+pointerName); err != nil {
		t.Fatal(err)
	}
	if _, err := f.reopen(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("a lost pointer: %v", err)
	}
}

// The pointer of an empty store is durable when Open returns: nothing may be
// stored before it is.
func TestCreateIsDurable(t *testing.T) {
	w := newWitness(t, vfs.Config{})
	s, err := Open(t.Context(), w, id(1), id(9))
	if err != nil {
		t.Fatal(err)
	}
	w.Crash()
	if _, err := w.Stat(t.Context(), s.dir+"/"+pointerName); err != nil {
		t.Fatalf("after a crash: %v", err)
	}
}

// A directory has one open store, also beside another process or root. A
// closed store stores nothing, and a failed open or a crash keeps no lock.
func TestOneStorePerDirectory(t *testing.T) {
	dir := t.TempDir()
	var roots [2]*vfs.OS
	for i := range roots {
		root, err := vfs.NewOS(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = root.Close() })
		roots[i] = root
	}
	first, err := Open(t.Context(), roots[0], id(1), id(9))
	if err != nil {
		t.Fatal(err)
	}
	for i, root := range roots {
		if _, err := Open(t.Context(), root, id(1), id(9)); !errors.Is(err, vfs.ErrLocked) {
			t.Fatalf("root %d: a second store: %v", i, err)
		}
	}
	if s, err := Open(t.Context(), roots[1], id(1), id(10)); err != nil {
		t.Fatalf("another closure: %v", err)
	} else if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := first.Put(t.Context(), []byte("open")); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(first.Close(), first.Close()); err != nil {
		t.Fatal(err)
	}
	if _, err := first.Put(t.Context(), []byte("closed")); err == nil {
		t.Error("a closed store stores")
	}
	second, err := Open(t.Context(), roots[1], id(1), id(9))
	if err != nil {
		t.Fatalf("after Close: %v", err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}

	f := newFixture(t, vfs.Config{}, 7)
	f.w.Crash()
	if f.s, err = Open(t.Context(), f.w, id(1), id(9)); err != nil {
		t.Fatalf("after a crash: %v", err)
	}
	f.overwrite(pointerName, []byte("damaged"))
	for range 2 {
		if _, err := f.reopen(); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("a failed open: %v", err)
		}
	}
}

// A directory of the store that group or others can write is not private.
func TestWritableDirectoryIsRefused(t *testing.T) {
	path := []string{Root, id(1).String(), id(9).String()}
	for at := range path {
		for mode, ok := range map[fs.FileMode]bool{0o777: false, 0o720: false, 0o702: false, 0o755: true, 0o700: true} {
			w := newWitness(t, vfs.Config{})
			for i := range path[:at+1] {
				m := fs.FileMode(0o700)
				if i == at {
					m = mode
				}
				if err := w.Mkdir(t.Context(), strings.Join(path[:i+1], "/"), m); err != nil {
					t.Fatal(err)
				}
			}
			_, err := Open(t.Context(), w, id(1), id(9))
			if ok != (err == nil) || !ok && !errors.Is(err, ErrCorrupt) {
				t.Errorf("%s with mode %o: %v", path[at], mode, err)
			}
			if _, err := w.Stat(t.Context(), strings.Join(path, "/")+"/"+pointerName); ok != (err == nil) {
				t.Errorf("%s with mode %o: the pointer: %v", path[at], mode, err)
			}
		}
	}
}

// Creating the store may fail or crash at any step: the next open creates it.
func TestCreateFailureAtEveryStep(t *testing.T) {
	for _, names := range []vfs.LossMode{vfs.Lose, vfs.Keep} {
		for k := 0; ; k++ {
			w := newWitness(t, vfs.Config{NamespaceLoss: names})
			seen := 0
			w.step = func(string) error {
				if seen++; seen == k+1 {
					return errInjected
				}
				return nil
			}
			s, err := Open(t.Context(), w, id(1), id(9))
			w.step = nil
			if seen <= k {
				if err != nil || k < 10 {
					t.Fatalf("%d steps, %v", k, err)
				}
				break
			}
			if s != nil || !errors.Is(err, errInjected) {
				t.Fatalf("step %d: %v", k, err)
			}
			w.Crash()
			if s, err = Open(t.Context(), w, id(1), id(9)); err != nil {
				t.Fatalf("step %d: %v", k, err)
			}
			if _, ok, err := s.Current(); ok || err != nil {
				t.Fatalf("step %d: %v, %v", k, ok, err)
			}
		}
	}
}

// A file with another mode or a second link is not the store's, and neither is
// a manifest under another one's name or of another closure.
func TestForeignFilesFailClosed(t *testing.T) {
	for name, edit := range map[string]func(f *fixture, c Checkpoint){
		"mode": func(f *fixture, c Checkpoint) {
			f.w.meta = func(i vfs.Info) vfs.Info { i.Mode = 0o644; return i }
		},
		"link": func(f *fixture, c Checkpoint) {
			f.w.meta = func(i vfs.Info) vfs.Info { i.Links = 2; return i }
		},
		"other manifest": func(f *fixture, c Checkpoint) {
			c.Manifest.Checkpoint = id(201)
			raw, err := record.EncodeClosureCheckpoint(c.Manifest)
			if err != nil {
				t.Fatal(err)
			}
			f.overwrite(manifestName(c.Digest), raw)
		},
		"other closure": func(f *fixture, c Checkpoint) {
			m := c.Manifest
			m.Closure = id(10)
			raw, err := record.EncodeClosureCheckpoint(m)
			if err != nil {
				t.Fatal(err)
			}
			d, err := record.ClosureCheckpointDigest(m)
			if err != nil {
				t.Fatal(err)
			}
			if err := f.s.publish(t.Context(), manifestName(d), raw); err != nil {
				t.Fatal(err)
			}
			f.overwrite(pointerName, pointer{cluster: id(1), closure: id(9), digest: d, length: uint64(len(raw))}.encode())
		},
	} {
		f := newFixture(t, vfs.Config{}, 7)
		if err := f.checkpoint(t.Context()); err != nil {
			t.Fatal(err)
		}
		c, _, _ := f.s.Current()
		edit(f, c)
		if _, err := f.reopen(); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A write that ends early without an error is a failed one.
func TestShortWriteIsNoArtifact(t *testing.T) {
	f := newFixture(t, vfs.Config{}, 7)
	f.w.short = true
	if _, err := f.s.Put(t.Context(), []byte("artifact")); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("a short write: %v", err)
	}
	f.w.short = false
	for _, size := range []int{0, MaxArtifact + 1} { // never touched, so not in memory
		if _, err := f.s.Put(t.Context(), make([]byte, size)); !errors.Is(err, ErrRefused) {
			t.Fatalf("an artifact of %d bytes: %v", size, err)
		}
	}
	if _, err := f.s.Put(t.Context(), []byte("artifact")); err != nil {
		t.Fatal(err)
	}
}

// Damage to any byte region of any file, and a missing file, fail closed.
func TestDamageFailsClosed(t *testing.T) {
	names := func(f *fixture) (pointer, manifest, baseline, archive string) {
		c, _, _ := f.s.Current()
		return pointerName, manifestName(c.Digest), artifactName(c.Manifest.Baseline.SHA256), artifactName(c.Manifest.Archive[0].Artifact.SHA256)
	}
	flip := func(at int) func([]byte) []byte {
		return func(b []byte) []byte { b = slices.Clone(b); b[at] ^= 1; return b }
	}
	for name, c := range map[string]struct {
		file int
		edit func([]byte) []byte
		open bool // whether Open already refuses
	}{
		"pointer version": {0, flip(11), true}, "pointer digest": {0, flip(50), true}, "pointer sum": {0, flip(pointerSize - 1), true},
		"pointer short": {0, func(b []byte) []byte { return b[:50] }, true}, "pointer empty": {0, func([]byte) []byte { return nil }, true},
		"manifest": {1, flip(60), true}, "manifest version": {1, flip(9), true}, "baseline": {2, flip(3), false},
		"baseline short": {2, func(b []byte) []byte { return b[1:] }, true}, "archive": {3, flip(400), false}, "archive long": {3, func(b []byte) []byte { return append(slices.Clone(b), 0) }, true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, vfs.Config{}, 7)
			if err := f.checkpoint(t.Context()); err != nil {
				t.Fatal(err)
			}
			p, m, b, a := names(f)
			file := []string{p, m, b, a}[c.file]
			raw, err := f.s.read(t.Context(), file, 0, MaxArtifact)
			if err != nil {
				t.Fatal(err)
			}
			cur, _, _ := f.s.Current()
			f.overwrite(file, c.edit(raw))
			s, err := f.reopen()
			if c.open {
				if !errors.Is(err, ErrCorrupt) {
					t.Fatalf("opened: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			_, baseErr := s.Get(t.Context(), cur.Manifest.Baseline)
			archErr := s.VerifyArchive(t.Context(), testStream, 1, 6)
			if want := []error{baseErr, archErr}[c.file-2]; !errors.Is(want, ErrCorrupt) {
				t.Fatalf("damage not seen: %v, %v", baseErr, archErr)
			}
			// The damaged file is evidence: a new publication never replaces it.
			if _, err := s.Put(t.Context(), raw); !errors.Is(err, ErrCorrupt) {
				t.Fatalf("replaced: %v", err)
			}
		})
	}
	t.Run("missing", func(t *testing.T) {
		for i := range 4 {
			f := newFixture(t, vfs.Config{}, 7)
			if err := f.checkpoint(t.Context()); err != nil {
				t.Fatal(err)
			}
			p, m, b, a := names(f)
			if err := f.w.Unlink(t.Context(), f.s.dir+"/"+[]string{p, m, b, a}[i]); err != nil {
				t.Fatal(err)
			}
			if _, err := f.reopen(); !errors.Is(err, ErrCorrupt) {
				t.Fatalf("file %d: %v", i, err)
			}
		}
	})
}

// Named finds what the next Open would refuse, while this lifetime still knows its
// checkpoint. The next publication cures it.
func TestNamedReadsThePointer(t *testing.T) {
	f := newFixture(t, vfs.Config{}, 7)
	if err := f.s.Named(t.Context()); !errors.Is(err, ErrRefused) {
		t.Fatalf("nothing published: %v", err)
	}
	if err := f.checkpoint(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Named(t.Context()); err != nil {
		t.Fatal(err)
	}
	raw, err := f.s.read(t.Context(), pointerName, pointerSize, pointerSize)
	if err != nil {
		t.Fatal(err)
	}
	for at := range raw {
		bad := bytes.Clone(raw)
		bad[at] ^= 1
		f.overwrite(pointerName, bad)
		if err := f.s.Named(t.Context()); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("byte %d: %v", at, err)
		}
	}
	p, err := decodePointer(raw)
	if err != nil {
		t.Fatal(err)
	}
	p.digest[0] ^= 1
	f.overwrite(pointerName, p.encode())
	if err := f.s.Named(t.Context()); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("another checkpoint: %v", err)
	}
	if err := f.w.Unlink(t.Context(), f.s.dir+"/"+pointerName); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Named(t.Context()); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("no pointer: %v", err)
	}
}

// ReadCurrent tells what is published beside an open store, and makes nothing: neither the
// directory of a store that is not there nor a pointer.
func TestReadCurrentWritesNothing(t *testing.T) {
	empty := newWitness(t, vfs.Config{})
	empty.step = func(op string) error { t.Errorf("a step on the disk: %s", op); return nil }
	if m, raw, err := ReadCurrent(t.Context(), empty, testStream.Cluster, id(7)); err != nil || raw != nil || m.Closure != (record.UUID{}) {
		t.Fatalf("an empty disk: %+v %v", m, err)
	}
	f := newFixture(t, vfs.Config{}, 3)
	look := func() (record.ClosureCheckpoint, []byte, error) {
		f.w.step = func(op string) error { t.Errorf("a step on the disk: %s", op); return nil }
		defer func() { f.w.step = nil }()
		return ReadCurrent(t.Context(), f.w, f.s.cluster, f.s.closure)
	}
	if _, raw, err := look(); err != nil || raw != nil {
		t.Fatalf("nothing is published: %v", err)
	}
	if err := f.checkpoint(t.Context()); err != nil {
		t.Fatal(err)
	}
	c, _, _ := f.s.Current()
	m, raw, err := look()
	if err != nil || m.Baseline != c.Manifest.Baseline || Reference(raw) != m.Baseline {
		t.Fatalf("%+v %v", m, err)
	}
	f.overwrite(artifactName(m.Baseline.SHA256), append([]byte{raw[0] ^ 1}, raw[1:]...))
	if _, _, err := look(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("a damaged baseline: %v", err)
	}
}

// A store without its pointer, or with that of another closure, is damaged for ReadCurrent as
// it is for Open: "nothing is published" would be wrong.
func TestReadCurrentWithoutThePointer(t *testing.T) {
	f := newFixture(t, vfs.Config{}, 3)
	if err := f.checkpoint(t.Context()); err != nil {
		t.Fatal(err)
	}
	look := func() error {
		_, _, err := ReadCurrent(t.Context(), f.w, f.s.cluster, f.s.closure)
		return err
	}
	other := pointer{cluster: f.s.cluster, closure: id(8)}
	f.overwrite(pointerName, other.encode())
	if err := look(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("the pointer of another closure: %v", err)
	}
	if err := f.w.Unlink(t.Context(), f.s.dir+"/"+pointerName); err != nil {
		t.Fatal(err)
	}
	if err := look(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("no pointer: %v", err)
	}
}

func TestReadCurrentManifestLength(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t, vfs.Config{}, 7)
	if err := f.checkpoint(ctx); err != nil {
		t.Fatal(err)
	}
	p := f.s.pointerTo(f.s.current)
	for _, length := range []uint64{0, p.length - 1, p.length + 1} {
		other := p
		other.length = length
		f.overwrite(pointerName, other.encode())
		m, raw, err := ReadCurrent(ctx, f.w, f.s.cluster, f.s.closure)
		if !errors.Is(err, ErrCorrupt) || raw != nil || m.Closure.Valid() {
			t.Fatalf("length %d, closure %v, bytes %d, err %v", length, m.Closure, len(raw), err)
		}
	}
}

// The reader reads the checkpoint that it was opened at, and knows when CURRENT moved on.
func TestReaderOfTheCurrentCheckpoint(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t, vfs.Config{}, 7)
	if r, err := OpenCurrent(ctx, f.w, f.s.cluster, f.s.closure); r != nil || err != nil {
		t.Fatal("nothing is published", r, err)
	}
	if err := f.checkpoint(ctx); err != nil {
		t.Fatal(err)
	}
	r, err := OpenCurrent(ctx, f.w, f.s.cluster, f.s.closure)
	if err != nil || r.Checkpoint().Digest != f.s.current.Digest {
		t.Fatal(r, err)
	}
	ref := r.Checkpoint().Manifest.Baseline
	if raw, err := r.Get(ctx, ref); err != nil || Reference(raw) != ref {
		t.Fatal(err)
	}
	if before, err := r.Before(ctx); before != nil || err != nil {
		t.Fatal("the first one has none before it", err)
	}
	if still, err := r.Current(ctx); !still || err != nil {
		t.Fatal(still, err)
	}
	if err := f.checkpoint(ctx); err != nil {
		t.Fatal(err)
	}
	if still, err := r.Current(ctx); still || err != nil {
		t.Fatal(still, err)
	}
	next, err := OpenCurrent(ctx, f.w, f.s.cluster, f.s.closure)
	if err != nil {
		t.Fatal(err)
	}
	before, err := next.Before(ctx)
	if err != nil || before == nil || before.Checkpoint != r.Checkpoint().Manifest.Checkpoint {
		t.Fatal(before, err)
	}
	ref.SHA256[0] ^= 1
	if _, err := next.Get(ctx, ref); !errors.Is(err, ErrCorrupt) {
		t.Fatal(err)
	}
}
