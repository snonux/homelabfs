package apply

import (
	"context"
	"errors"
	"sort"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// progressFiles lists the regular files of a progress root, sorted.
func progressFiles(t *testing.T, p storage.Filesystem) []string {
	t.Helper()
	dir, err := p.OpenDir(t.Context(), ".")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	var names []string
	for {
		page, err := dir.ReadDir(t.Context(), 64)
		for _, e := range page {
			if e.Info.Mode.IsRegular() {
				names = append(names, e.Name)
			}
		}
		if err != nil || len(page) == 0 {
			break
		}
	}
	sort.Strings(names)
	return names
}

func images(names []string) int {
	n := 0
	for _, name := range names {
		if strings.HasPrefix(name, "image-") {
			n++
		}
	}
	return n
}

// TestSuspendWritesOneImage (storage step S4a, plan 2.1): applying effects
// writes no catalog image and no APPLIED, at replay and at every Advance;
// only a controlled suspend (the frozen 9p restart) publishes one image and
// APPLIED, a second suspend without a commit between reuses that image, and
// the published cut reopens through the barriered restart.
func TestSuspendWritesOneImage(t *testing.T) {
	f := newFixture(t, "sim")
	f.create("a", oid(20))
	for i := range 40 {
		f.write(oid(20), i, []byte{byte(i)})
	}
	data, journal, progress := fresh(t, "sim", vfs.Config{}), fresh(t, "sim", vfs.Config{}), fresh(t, "sim", vfs.Config{})
	result, err := f.replay(data, journal, progress, f.config)
	if err != nil {
		t.Fatal(err)
	}
	if got := progressFiles(t, progress); len(got) != 0 {
		t.Fatalf("replay of %d effects left %d progress files (%d images), want none", len(f.selection.Effects), len(got), images(got))
	}
	for i := range 40 {
		f.write(oid(20), 40+i, []byte{byte(i)})
		if err = result.Advance(t.Context(), f.reader(), f.selection); err != nil {
			t.Fatal(err)
		}
	}
	if got := progressFiles(t, progress); len(got) != 0 {
		t.Fatalf("40 advances left %d progress files (%d images), want none", len(got), images(got))
	}
	f.oracle(result.Store)
	token, err := result.SuspendRestart(t.Context(), f.reader(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if got := progressFiles(t, progress); len(got) != 2 || images(got) != 1 || got[0] != "APPLIED" {
		t.Fatalf("suspend published %v, want APPLIED and one image", got)
	}
	// A second suspend of the same cut (no commit between) reuses the image.
	if _, err = result.SuspendRestart(t.Context(), f.reader(), 1<<20); err != nil {
		t.Fatal(err)
	}
	if got := progressFiles(t, progress); len(got) != 2 || images(got) != 1 {
		t.Fatalf("second suspend of the same cut published %v", got)
	}
	reopened, err := token.Reopen(t.Context(), data, journal, progress, f.reader(), f.config.Authorizer)
	if err != nil {
		t.Fatal(err)
	}
	f.oracle(reopened.Store)
	// A later commit, then a suspend: one more image, APPLIED moves on.
	f.write(oid(20), 0, []byte("later"))
	if err = reopened.Advance(t.Context(), f.reader(), f.selection); err != nil {
		t.Fatal(err)
	}
	if got := progressFiles(t, progress); images(got) != 1 {
		t.Fatalf("advance after reopen published an image: %v", got)
	}
	if _, err = reopened.SuspendRestart(t.Context(), f.reader(), 1<<20); err != nil {
		t.Fatal(err)
	}
	if got := progressFiles(t, progress); len(got) != 3 || images(got) != 2 {
		t.Fatalf("suspend after a commit published %v, want APPLIED and two images", got)
	}
	// A fresh replay accepts the published APPLIED of the suspended workspace.
	f.config.Workspace = uid(1001)
	again, err := f.replay(fresh(t, "sim", vfs.Config{}), fresh(t, "sim", vfs.Config{}), progress, f.config)
	if err != nil {
		t.Fatal(err)
	}
	f.oracle(again.Store)
}

// TestSuspendRespectsProgressBudget: the image budget now limits suspends
// only. A suspend that does not fit is refused with NoSpace and publishes
// nothing; the result stays usable and applying more effects still works.
func TestSuspendRespectsProgressBudget(t *testing.T) {
	f := newFixture(t, "sim")
	f.create("a", oid(20))
	f.write(oid(20), 0, []byte("payload"))
	config := f.config
	config.MaxProgressBytes = progressSize + 16
	progress := fresh(t, "sim", vfs.Config{})
	result, err := f.replay(fresh(t, "sim", vfs.Config{}), fresh(t, "sim", vfs.Config{}), progress, config)
	if err != nil {
		t.Fatalf("replay under a progress budget smaller than one image: %v", err)
	}
	if _, err = result.SuspendRestart(t.Context(), f.reader(), 1<<20); !errors.Is(err, fsapi.NoSpace) {
		t.Fatalf("suspend over the progress budget: %v", err)
	}
	if got := progressFiles(t, progress); len(got) != 0 {
		t.Fatalf("refused suspend left %v", got)
	}
	f.write(oid(20), 0, []byte("more"))
	if err = result.Advance(t.Context(), f.reader(), f.selection); err != nil {
		t.Fatal(err)
	}
	f.oracle(result.Store)
}

// TestSuspendRefusesForeignOrHalfPublishedImage: an image of the cut that
// differs from the store's, or one whose APPLIED was never written (a
// suspend stopped between the two), refuses the suspend with Stale and
// changes nothing; a fresh replay still opens.
func TestSuspendRefusesForeignOrHalfPublishedImage(t *testing.T) {
	for _, test := range []string{"other-bytes", "half-published"} {
		t.Run(test, func(t *testing.T) {
			f := newFixture(t, "sim")
			f.create("a", oid(20))
			f.write(oid(20), 0, []byte("payload"))
			progress := fresh(t, "sim", vfs.Config{})
			config := f.config
			stop := errors.New("stop after the image")
			armed := test == "half-published"
			config.Hook = func(_ context.Context, b Boundary) error {
				if armed && b == ImageDurable {
					armed = false
					return stop
				}
				return nil
			}
			result, err := f.replay(fresh(t, "sim", vfs.Config{}), fresh(t, "sim", vfs.Config{}), progress, config)
			if err != nil {
				t.Fatal(err)
			}
			if test == "other-bytes" {
				name := imageName(config.Workspace, uint64(len(f.selection.Effects)-1))
				if err = writeFile(t.Context(), progress, name, []byte(`{"not":"this cut"}`)); err != nil {
					t.Fatal(err)
				}
			} else if _, err = result.SuspendRestart(t.Context(), f.reader(), 1<<20); !errors.Is(err, stop) {
				t.Fatalf("first suspend: %v", err)
			}
			before := progressFiles(t, progress)
			if _, err = result.SuspendRestart(t.Context(), f.reader(), 1<<20); !errors.Is(err, fsapi.Stale) {
				t.Fatalf("suspend over %s image: %v", test, err)
			}
			if after := progressFiles(t, progress); strings.Join(after, ",") != strings.Join(before, ",") {
				t.Fatalf("refused suspend changed the progress root: %v -> %v", before, after)
			}
			config.Hook = nil
			config.Workspace = uid(1001)
			again, err := f.replay(fresh(t, "sim", vfs.Config{}), fresh(t, "sim", vfs.Config{}), progress, config)
			if err != nil {
				t.Fatal(err)
			}
			f.oracle(again.Store)
		})
	}
}

// TestSuspendRefusesReplacedImage: a suspend publishes the cut, then its
// image file is replaced by other bytes while APPLIED still names the
// original. The next suspend of that cut must refuse with the "different
// image" reason, not take APPLIED as proof that the image is still its own
// (review m55 A1/A2, surviving mutant 1: the other-bytes branch disabled).
func TestSuspendRefusesReplacedImage(t *testing.T) {
	f := newFixture(t, "sim")
	f.create("a", oid(20))
	f.write(oid(20), 0, []byte("payload"))
	progress := fresh(t, "sim", vfs.Config{})
	result, err := f.replay(fresh(t, "sim", vfs.Config{}), fresh(t, "sim", vfs.Config{}), progress, f.config)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = result.SuspendRestart(t.Context(), f.reader(), 1<<20); err != nil {
		t.Fatal(err)
	}
	name := imageName(f.config.Workspace, uint64(len(f.selection.Effects)-1))
	if err = progress.Unlink(t.Context(), name); err != nil {
		t.Fatal(err)
	}
	if err = writeFile(t.Context(), progress, name, []byte(`{"not":"this cut"}`)); err != nil {
		t.Fatal(err)
	}
	before := progressFiles(t, progress)
	_, err = result.SuspendRestart(t.Context(), f.reader(), 1<<20)
	if !errors.Is(err, fsapi.Stale) || !strings.Contains(err.Error(), "a different image of this cut") {
		t.Fatalf("suspend over a replaced image: %v, want Stale (a different image of this cut)", err)
	}
	if after := progressFiles(t, progress); strings.Join(after, ",") != strings.Join(before, ",") {
		t.Fatalf("refused suspend changed the progress root: %v -> %v", before, after)
	}
}

// TestSuspendMakesPayloadDurable: applying an effect syncs no payload since
// S4a, so the suspend's Store.Export is the barrier: when EffectsDurable is
// reached every applied byte must survive a crash of the data root. The
// test crashes the data root (losing or tearing every unsynced write) at
// that boundary and reads the payloads back through the store's verified
// read. A second case crashes all roots after a whole suspend and reopens
// from the published cut (review m55 A1/A2, surviving mutant 2: the Export
// barrier removed from SuspendRestart).
func TestSuspendMakesPayloadDurable(t *testing.T) {
	payloads := map[fsapi.ObjectID][]byte{
		oid(20): []byte("payload that only the suspend makes durable"),
		oid(21): append([]byte{0, 0, 0}, "second"...),
	}
	for _, loss := range []vfs.LossMode{vfs.Lose, vfs.Tear} {
		c := vfs.Config{Seed: 7, DataLoss: loss, NamespaceLoss: vfs.Lose}
		f := newFixture(t, "sim")
		f.create("a", oid(20))
		f.write(oid(20), 0, payloads[oid(20)])
		f.create("b", oid(21))
		f.write(oid(21), 3, []byte("second"))
		data, journal, progress := fresh(t, "sim", c), fresh(t, "sim", c), fresh(t, "sim", c)
		config := f.config
		stop := errors.New("crash at EffectsDurable")
		config.Hook = func(_ context.Context, b Boundary) error {
			if b == EffectsDurable {
				data.(*vfs.Simulator).Crash()
				return stop
			}
			return nil
		}
		result, err := f.replay(data, journal, progress, config)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = result.SuspendRestart(t.Context(), f.reader(), 1<<20); !errors.Is(err, stop) {
			t.Fatalf("suspend did not reach EffectsDurable: %v", err)
		}
		for id, want := range payloads {
			got := make([]byte, len(want))
			if n, rerr := result.Store.Read(t.Context(), id, got, 0); rerr != nil || n != len(want) || string(got) != string(want) {
				t.Fatalf("loss %d: payload of %v after a crash at EffectsDurable: %q (%d, %v), want %q", loss, id.Allocation, got[:n], n, rerr, want)
			}
		}

		f.config.Workspace = uid(1100 + uint64(loss))
		data, journal, progress = fresh(t, "sim", c), fresh(t, "sim", c), fresh(t, "sim", c)
		result, err = f.replay(data, journal, progress, f.config)
		if err != nil {
			t.Fatal(err)
		}
		token, err := result.SuspendRestart(t.Context(), f.reader(), 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		for _, root := range []storage.Filesystem{data, journal, progress} {
			root.(*vfs.Simulator).Crash()
		}
		reopened, err := token.Reopen(t.Context(), data, journal, progress, f.reader(), f.config.Authorizer)
		if err != nil {
			t.Fatalf("loss %d: reopen after a crash following the suspend: %v", loss, err)
		}
		f.oracle(reopened.Store)
	}
}

// TestSuspendCountsEveryImage: each suspend that publishes an image counts
// it against MaxProgressBytes. With room for exactly one image, a suspend
// of a later cut is refused with NoSpace and publishes nothing (review m55
// A1/A2, surviving mutant 3: r.used not advanced after a suspend).
func TestSuspendCountsEveryImage(t *testing.T) {
	f := newFixture(t, "sim")
	f.create("a", oid(20))
	f.write(oid(20), 0, []byte("payload"))
	probe := fresh(t, "sim", vfs.Config{})
	result, err := f.replay(fresh(t, "sim", vfs.Config{}), fresh(t, "sim", vfs.Config{}), probe, f.config)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = result.SuspendRestart(t.Context(), f.reader(), 1<<20); err != nil {
		t.Fatal(err)
	}
	one := result.used
	if one <= progressSize {
		t.Fatalf("one suspend counted %d bytes, want an image plus APPLIED", one)
	}
	config := f.config
	config.Workspace = uid(1002)
	// Room for one image of this size plus a few bytes, not for two.
	config.MaxProgressBytes = one + one/2
	progress := fresh(t, "sim", vfs.Config{})
	result, err = f.replay(fresh(t, "sim", vfs.Config{}), fresh(t, "sim", vfs.Config{}), progress, config)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = result.SuspendRestart(t.Context(), f.reader(), 1<<20); err != nil {
		t.Fatalf("first suspend within the budget: %v", err)
	}
	f.write(oid(20), 1, []byte("x"))
	if err = result.Advance(t.Context(), f.reader(), f.selection); err != nil {
		t.Fatal(err)
	}
	before := progressFiles(t, progress)
	if _, err = result.SuspendRestart(t.Context(), f.reader(), 1<<20); !errors.Is(err, fsapi.NoSpace) {
		t.Fatalf("second image over the progress budget: %v, want NoSpace", err)
	}
	if after := progressFiles(t, progress); strings.Join(after, ",") != strings.Join(before, ",") {
		t.Fatalf("refused suspend changed the progress root: %v -> %v", before, after)
	}
}
