package closurestore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task 9d5, slice 6c5c: a store writes over a name only where the bytes there were read and
// are not what the name says.

// blind is the witness whose files cannot be read while set: an error, or a short read.
type blind struct {
	*witness
	set bool
}

type blindFile struct{ witnessFile }

func (b *blind) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	f, err := b.witness.Open(ctx, name, flag, mode)
	if err != nil || !b.set {
		return f, err
	}
	return blindFile{f.(witnessFile)}, nil
}

func (blindFile) ReadAt(_ context.Context, p []byte, _ int64) (int, error) {
	return len(p) / 2, errInjected
}

// heals closes the fixture's store and opens it as one that heals with what known says.
func (f *fixture) heals(known Known, told func(error)) error {
	f.t.Helper()
	if f.s != nil {
		if err := f.s.Close(); err != nil {
			f.t.Fatal(err)
		}
	}
	s, err := OpenHealing(f.t.Context(), f.w, id(1), id(9), known, told)
	if err == nil {
		f.s = s
	}
	return err
}

// files returns every file of the store.
func (f *fixture) files() map[string]string {
	f.t.Helper()
	d, err := f.w.OpenDir(f.t.Context(), f.s.dir)
	if err != nil {
		f.t.Fatal(err)
	}
	out := map[string]string{}
	entries, _ := d.ReadDir(f.t.Context(), vfs.MaxReadDir)
	for _, e := range entries {
		file, err := f.w.Simulator.Open(f.t.Context(), f.s.dir+"/"+e.Name, os.O_RDONLY, 0)
		if err != nil {
			f.t.Fatal(err)
		}
		data := make([]byte, e.Info.Size)
		if n, _ := file.ReadAt(f.t.Context(), data, 0); n != len(data) {
			f.t.Fatal("short read")
		}
		if err := errors.Join(file.Close()); err != nil {
			f.t.Fatal(err)
		}
		out[e.Name] = string(data)
	}
	return out
}

func flipped(b string) string { return string([]byte{b[0] ^ 1}) + b[1:] }

var damages = map[string]func(string) string{
	"flipped": flipped, "short": func(b string) string { return b[1:] }, "long": func(b string) string { return b + "x" }, "empty": func(string) string { return "" },
	"more than a piece": func(b string) string { return strings.Repeat(b, 2*pieceSize/len(b)) },
}

func TestPutReplacesDamagedBytes(t *testing.T) {
	data := []byte("the claims")
	name := artifactName(Reference(data).SHA256)
	for how, damage := range damages {
		t.Run(how, func(t *testing.T) {
			f := newFixture(t, vfs.Config{}, 3)
			var told []error
			if err := f.heals(Known{}, func(err error) { told = append(told, err) }); err != nil {
				t.Fatal(err)
			}
			if _, err := f.s.Put(t.Context(), data); err != nil {
				t.Fatal(err)
			}
			before, bad := f.files(), damage(string(data))
			f.overwrite(name, []byte(bad))
			if _, err := f.s.Put(t.Context(), data); err != nil {
				t.Fatal(err)
			}
			if len(told) != 1 || !errors.Is(told[0], ErrHealing) || !strings.Contains(told[0].Error(), name) || !strings.Contains(told[0].Error(), fmt.Sprintf("%d bytes", len(bad))) {
				t.Fatalf("told %v", told)
			}
			after, kept := f.files(), 0
			for file, b := range after {
				if strings.HasPrefix(file, damagedPrefix+name) && b == bad && strings.Contains(told[0].Error(), file) {
					delete(after, file)
					kept++
				}
			}
			if kept != 1 || !maps.Equal(before, after) {
				t.Fatalf("%d copies kept of the damaged file, files %d and %d", kept, len(before), len(after))
			}
		})
	}
	t.Run("a store that does not heal", func(t *testing.T) {
		f := newFixture(t, vfs.Config{}, 3)
		if _, err := f.s.Put(t.Context(), data); err != nil {
			t.Fatal(err)
		}
		f.overwrite(name, []byte("other"))
		f.unchanged(func() error { _, err := f.s.Put(t.Context(), data); return err }, ErrCorrupt)
	})
}

// unchanged wants do to end with an error that is want, and no file to change.
func (f *fixture) unchanged(do func() error, want error) {
	f.t.Helper()
	before := f.files()
	if err := do(); !errors.Is(err, want) || errors.Is(err, ErrUncertain) {
		f.t.Fatalf("%v, want %v", err, want)
	}
	if !maps.Equal(before, f.files()) {
		f.t.Fatal("a file changed")
	}
}

// What is no proof of damage changes nothing, although the bytes are damaged too.
func TestNoHealingWithoutProof(t *testing.T) {
	for _, target := range []string{"artifact", "manifest", "manifest before", "pointer"} {
		t.Run(target, func(t *testing.T) {
			f, name, heal := healingFixture(t, vfs.Config{}, target)
			f.w.step = func(op string) error { t.Errorf("a step for whole bytes: %s", op); return nil }
			f.unchanged(heal, nil)
			f.w.step = nil
			f.overwrite(name, []byte(flipped(f.files()[name])))
			eye := &blind{f.w, true}
			f.s.b = eye
			f.unchanged(heal, errInjected)
			eye.set = false
			f.w.meta = func(i vfs.Info) vfs.Info { i.Mode = 0o644; return i }
			f.unchanged(heal, ErrCorrupt)
			f.w.meta = func(i vfs.Info) vfs.Info { i.Links = 2; return i }
			f.unchanged(heal, ErrCorrupt)
			f.w.meta = func(i vfs.Info) vfs.Info { i.Size = MaxArtifact + 1; return i }
			f.unchanged(heal, ErrCorrupt)
			f.w.meta = nil
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if err := f.s.mend(ctx, name, []byte("x")); err == nil {
				t.Fatal("healed after a cancellation")
			}
			if err := heal(); err != nil {
				t.Fatal(err)
			}
			if target == "artifact" {
				return // Put makes a missing one, as ever
			}
			if err := f.w.Unlink(t.Context(), f.s.dir+"/"+name); err != nil {
				t.Fatal(err)
			}
			if err := heal(); err == nil || f.files()[name] != "" {
				t.Fatalf("a missing file came back: %v", err)
			}
		})
	}
}

// healingFixture has two checkpoints in a store that heals, and returns the name of one of
// its files with the call that heals it.
func healingFixture(t *testing.T, c vfs.Config, target string) (f *fixture, name string, heal func() error) {
	t.Helper()
	f = newFixture(t, c, 7)
	if err := f.heals(Known{}, nil); err != nil {
		t.Fatal(err)
	}
	if err := f.checkpoint(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.append(6)
	if err := f.checkpoint(t.Context()); err != nil {
		t.Fatal(err)
	}
	cur, _, _ := f.s.Current()
	ref := cur.Manifest.Baseline
	mend := func() error { return f.s.Mend(t.Context()) }
	switch target {
	case "artifact":
		data := []byte(f.files()[artifactName(ref.SHA256)])
		return f, artifactName(ref.SHA256), func() error { _, err := f.s.Put(t.Context(), data); return err }
	case "manifest":
		return f, manifestName(cur.Digest), mend
	case "manifest before":
		return f, manifestName(*cur.Manifest.Predecessor), mend
	}
	return f, pointerName, func() error { return f.s.Point(t.Context()) }
}

// One failed step of a healing, or one whose result is lost, alone or with a crash after
// it, under every loss mode: the name has the damaged bytes or the right ones, the store
// is not uncertain and opens, and the healing can be repeated.
func TestHealingFailureAtEveryStep(t *testing.T) {
	for _, target := range []string{"artifact", "manifest", "manifest before", "pointer"} {
		for _, data := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear} {
			for _, names := range []vfs.LossMode{vfs.Lose, vfs.Keep} {
				for _, crash := range []bool{false, true} {
					for _, lost := range []bool{false, true} {
						t.Run(fmt.Sprintf("%s-data%d-names%d-crash%v-lost%v", target, data, names, crash, lost), func(t *testing.T) {
							t.Parallel()
							steps := 0
							for failHealing(t, vfs.Config{DataLoss: data, NamespaceLoss: names, Seed: 1}, target, crash, lost, steps) {
								steps++
							}
							if steps != 10 { // two files with 4 steps each and a directory sync each
								t.Fatalf("%d steps", steps)
							}
						})
					}
				}
			}
		}
	}
}

// failHealing reports false when the healing has no step k.
func failHealing(t *testing.T, c vfs.Config, target string, crash, lost bool, k int) bool {
	t.Helper()
	f, name, heal := healingFixture(t, c, target)
	right := f.files()[name]
	bad := flipped(right)
	f.overwrite(name, []byte(bad))
	f.syncFile(name)
	seen := 0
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
	err := heal()
	f.w.step, f.w.after = nil, nil
	if seen <= k {
		if err != nil {
			t.Fatal(err)
		}
		return false
	}
	if errors.Is(err, ErrUncertain) || err != nil && !errors.Is(err, errInjected) {
		t.Fatalf("step %d: %v", k, err)
	}
	if _, ok, err := f.s.Current(); !ok || err != nil {
		t.Fatalf("step %d: the store is not usable: %v", k, err)
	}
	known := f.s.Known()
	if crash {
		f.w.Crash()
	}
	if now := f.files()[name]; now != right && (now != bad || err == nil) {
		t.Fatalf("step %d, %v: %q", k, err, now)
	}
	if err := f.heals(known, nil); err != nil {
		t.Fatalf("step %d: it does not open: %v", k, err)
	}
	if err := heal(); err != nil {
		t.Fatalf("step %d: again: %v", k, err)
	}
	f.w.Crash()
	if f.files()[name] != right {
		t.Fatalf("step %d: a healed file is damaged after a crash", k)
	}
	f.open()
	f.wantWhole(fmt.Sprintf("step %d", k), 13)
	return true
}

func (f *fixture) syncFile(name string) {
	f.t.Helper()
	file, err := f.w.Simulator.Open(f.t.Context(), f.s.dir+"/"+name, os.O_RDWR, 0)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := errors.Join(file.Sync(f.t.Context()), file.Close()); err != nil {
		f.t.Fatal(err)
	}
}

// A healed file whose directory was not synced can be damaged again after a crash. No call
// rests on it before the directory is synced.
func TestHealedFileIsDurableBeforeItIsUsed(t *testing.T) {
	f, name, heal := healingFixture(t, vfs.Config{NamespaceLoss: vfs.Lose}, "artifact")
	cur, _, _ := f.s.Current()
	right := f.files()[name]
	f.overwrite(name, []byte(flipped(right)))
	f.syncFile(name)
	renamed := false
	f.w.step = func(op string) error {
		if op == "syncdir" && f.files()[name] == right {
			renamed = true
			return errInjected
		}
		return nil
	}
	if err := heal(); !errors.Is(err, errInjected) || !renamed {
		t.Fatal(renamed, err)
	}
	ctx, stream := t.Context(), testStream
	for call, do := range map[string]func() error{
		"get":        func() error { _, err := f.s.Get(ctx, cur.Manifest.Baseline); return err },
		"put":        func() error { _, err := f.s.Put(ctx, []byte("new")); return err },
		"publish":    func() error { _, err := f.s.Publish(ctx, cur.Manifest, nil); return err },
		"checkpoint": func() error { _, err := f.s.Checkpoint(ctx, cur.Digest); return err },
		"named":      func() error { return f.s.Named(ctx) }, "mend": func() error { return f.s.Mend(ctx) }, "point": func() error { return f.s.Point(ctx) },
		"archived": func() error { _, err := f.s.Archived(ctx, stream, 1); return err },
		"verify":   func() error { return f.s.VerifyArchive(ctx, stream, 1, 6) },
	} {
		if err := do(); !errors.Is(err, errInjected) {
			t.Errorf("%s rests on it: %v", call, err)
		}
	}
	f.w.step = nil
	if _, err := f.s.Get(ctx, cur.Manifest.Baseline); err != nil {
		t.Fatal(err)
	}
	f.w.Crash()
	if f.files()[name] != right {
		t.Fatal("damaged again")
	}
}

// Damage for which Open refuses a store is put right by one that knows the checkpoint from
// its lifetime, also if the rename of a new pointer left it uncertain. A new lifetime knows
// nothing and stays shut.
func TestOpenOverDamage(t *testing.T) {
	for _, target := range []string{"artifact", "manifest", "manifest before", "pointer"} {
		for how, damage := range damages {
			if target == "artifact" && how == "flipped" || target == "manifest before" {
				continue // Open does not see these
			}
			for _, moved := range []bool{false, true} {
				t.Run(fmt.Sprint(target, " ", how, ", new pointer visible ", moved), func(t *testing.T) {
					f, name, heal := healingFixture(t, vfs.Config{}, target)
					cut := f.last()
					f.failPointer(moved)
					if moved && target != "artifact" { // the new checkpoint is the one that is there
						cut = f.last()
						if target == "manifest" {
							name = manifestName(f.s.heal.next.Digest)
						}
					}
					if target == "pointer" { // who cannot tell takes the one that was current for certain
						cut = 13
					}
					f.overwrite(name, []byte(damage(f.files()[name])))
					known := f.s.Known()
					if target != "artifact" || !moved { // the new checkpoint has another baseline
						if err := f.heals(Known{}, nil); !errors.Is(err, ErrCorrupt) {
							t.Fatalf("a new lifetime: %v", err)
						}
					}
					if err := f.heals(known, nil); err != nil {
						t.Fatal(err)
					}
					if err := heal(); err != nil {
						t.Fatal(err)
					}
					if target == "artifact" && moved {
						cut = f.last()
					}
					f.open()
					f.wantWhole("healed", cut)
				})
			}
		}
	}
}

// failPointer publishes a third checkpoint whose pointer's rename fails, after its effect
// if moved.
func (f *fixture) failPointer(moved bool) {
	f.t.Helper()
	f.append(6)
	pointerNow := f.files()[pointerName]
	fail := func(op string) error {
		h := f.s.heal
		if op == "rename" && h.next != nil && (!moved || f.files()[pointerName] != pointerNow) {
			return errInjected
		}
		return nil
	}
	f.s.heal.next = nil
	if moved {
		f.w.after = fail
	} else {
		f.w.step = func(op string) error {
			if f.s.heal.next == nil {
				return nil
			}
			return fail(op)
		}
	}
	err := f.checkpoint(f.t.Context())
	f.w.step, f.w.after = nil, nil
	if !errors.Is(err, ErrUncertain) {
		f.t.Fatal(err)
	}
}

// A whole pointer is judged by what it names: that of the checkpoint before comes from a
// disk that lost a write and is put right, one that nobody here knows stays and is refused.
func TestWholePointerToAnotherCheckpoint(t *testing.T) {
	f, _, point := healingFixture(t, vfs.Config{}, "pointer")
	right, known := f.files()[pointerName], f.s.Known()
	f.overwrite(pointerName, f.s.pointerTo(known.previous).encode())
	if err := point(); err != nil || f.files()[pointerName] != right {
		t.Fatalf("the one before: %v", err)
	}
	f.overwrite(pointerName, f.s.pointerTo(known.previous).encode())
	if err := f.heals(known, nil); err != nil || f.files()[pointerName] != right {
		t.Fatalf("the one before, at the open: %v", err)
	}
	strange := *known.current
	strange.Digest[0] ^= 1
	f.overwrite(pointerName, f.s.pointerTo(&strange).encode())
	f.unchanged(point, ErrCorrupt)
	f.unchanged(func() error { return f.heals(known, nil) }, ErrCorrupt)
}

// The manifest before the current one is known from its first reading in a new lifetime.
func TestManifestBeforeIsLearned(t *testing.T) {
	f, name, _ := healingFixture(t, vfs.Config{}, "manifest before")
	cur, _, _ := f.s.Current()
	right := f.files()[name]
	if err := f.heals(Known{}, nil); err != nil {
		t.Fatal(err)
	}
	f.overwrite(name, []byte(flipped(right)))
	if err := f.s.Mend(t.Context()); err != nil || f.files()[name] == right {
		t.Fatalf("healed from nothing: %v", err)
	}
	f.overwrite(name, []byte(right))
	if _, err := f.s.Checkpoint(t.Context(), *cur.Manifest.Predecessor); err != nil {
		t.Fatal(err)
	}
	f.overwrite(name, []byte(flipped(right)))
	if err := f.s.Mend(t.Context()); err != nil || f.files()[name] != right {
		t.Fatal(err)
	}
}

// The copy of the damaged bytes is a help and no condition: without it the file is healed
// all the same, and the report says so.
func TestHealingWithoutACopy(t *testing.T) {
	f, name, heal := healingFixture(t, vfs.Config{}, "artifact")
	right := f.files()[name]
	f.overwrite(name, []byte(flipped(right)))
	var told []error
	f.s.heal.told = func(err error) { told = append(told, err) }
	creates := 0
	f.w.step = func(op string) error {
		if op == "create" {
			if creates++; creates == 2 {
				return errInjected
			}
		}
		return nil
	}
	err := heal()
	f.w.step = nil
	copies := slices.ContainsFunc(slices.Collect(maps.Keys(f.files())), func(n string) bool { return strings.HasPrefix(n, damagedPrefix) })
	if err != nil || f.files()[name] != right || copies || len(f.temps()) != 0 {
		t.Fatalf("%v, copies %v", err, copies)
	}
	if len(told) != 1 || !strings.Contains(told[0].Error(), "nothing: injected") {
		t.Fatalf("told %v", told)
	}
}

// A cancellation after the copy, right before the rename, leaves the file as it is and no
// temporary one. From the rename on nothing is cut short.
func TestHealingCanceled(t *testing.T) {
	for at, op := range []string{"syncdir", "rename"} { // of the copy, and of the file itself
		f, name, _ := healingFixture(t, vfs.Config{}, "manifest")
		right := f.files()[name]
		bad := flipped(right)
		f.overwrite(name, []byte(bad))
		ctx, cancel := context.WithCancel(t.Context())
		seen := 0
		f.w.step = func(now string) error {
			if now == op {
				if seen++; seen == at+1 {
					cancel()
				}
			}
			return nil
		}
		err := f.s.Mend(ctx)
		f.w.step = nil
		want := []string{bad, right}[at]
		if (err != nil) != (at == 0) || err != nil && !errors.Is(err, context.Canceled) || f.files()[name] != want || len(f.temps()) != 0 {
			t.Fatalf("canceled at the %s: %v, temporary files %v", op, err, f.temps())
		}
		cancel()
	}
}

// The same damage that comes back leaves one copy, and a manifest that Publish finds
// damaged from an earlier try is healed too.
func TestHealingTwice(t *testing.T) {
	f, name, heal := healingFixture(t, vfs.Config{}, "artifact")
	right, n := f.files()[name], 0
	for range 2 {
		f.overwrite(name, []byte(flipped(right)))
		if err := heal(); err != nil {
			t.Fatal(err)
		}
		if n != 0 && len(f.files()) != n {
			t.Fatal("a second copy")
		}
		n = len(f.files())
	}
	f.append(6)
	base, err := f.s.Put(t.Context(), []byte("third"))
	if err != nil {
		t.Fatal(err)
	}
	m := f.manifest(base, nil)
	if _, err := f.s.Publish(t.Context(), m, func() (func(), error) { return nil, errInjected }); !errors.Is(err, errInjected) {
		t.Fatal(err)
	}
	d, err := record.ClosureCheckpointDigest(m)
	if err != nil {
		t.Fatal(err)
	}
	whole := f.files()[manifestName(d)]
	f.overwrite(manifestName(d), bytes.ToUpper([]byte(whole)))
	if _, err := f.s.Publish(t.Context(), m, nil); err != nil || f.files()[manifestName(d)] != whole {
		t.Fatal(err)
	}
}
