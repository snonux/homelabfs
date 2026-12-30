package closurestore

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"reflect"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

const chunk = int(record.ClosureChunkSize)

// publishData publishes a checkpoint whose baseline is data.
func (f *fixture) publishData(data []byte) {
	f.t.Helper()
	archive, err := f.s.Archive(f.t.Context(), testStream, f.src)
	if err != nil {
		f.t.Fatal(err)
	}
	ref, err := f.s.Put(f.t.Context(), data)
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.s.Publish(f.t.Context(), f.manifest(ref, archive), nil); err != nil {
		f.t.Fatal(err)
	}
}

// CheckCurrent says of every length what ReadCurrent says, and gives no more bytes than asked.
func TestCheckCurrentIsReadCurrent(t *testing.T) {
	for _, length := range []int{1, 7, chunk - 1, chunk, chunk + 1, 2*chunk + 5} {
		f := newFixture(t, vfs.Config{}, 3)
		if m, head, err := CheckCurrent(t.Context(), f.w, f.s.cluster, f.s.closure, 7); err != nil || head != nil || m.Closure.Valid() {
			t.Fatalf("nothing is published: %v %v", head, err)
		}
		data := bytes.Repeat([]byte("abcdefghijk"), length/11+1)[:length]
		f.publishData(data)
		want, _, err := ReadCurrent(t.Context(), f.w, f.s.cluster, f.s.closure)
		if err != nil {
			t.Fatal(err)
		}
		m, head, err := CheckCurrent(t.Context(), f.w, f.s.cluster, f.s.closure, 7)
		if err != nil || !reflect.DeepEqual(m, want) || !bytes.Equal(head, data[:min(7, length)]) {
			t.Fatalf("%d bytes: head %q, %v", length, head, err)
		}
	}
}

// A changed byte in any part, a missing or an added one, and a lost file are damage.
func TestCheckCurrentFindsDamage(t *testing.T) {
	f := newFixture(t, vfs.Config{}, 3)
	data := bytes.Repeat([]byte{5}, 2*chunk+5)
	f.publishData(data)
	name := artifactName(f.s.current.Manifest.Baseline.SHA256)
	check := func(why string) {
		t.Helper()
		m, head, err := CheckCurrent(t.Context(), f.w, f.s.cluster, f.s.closure, 7)
		if !errors.Is(err, ErrCorrupt) || head != nil || m.Closure.Valid() {
			t.Fatalf("%s: %q %v", why, head, err)
		}
	}
	for _, at := range []int{0, chunk, len(data) - 1} {
		bad := bytes.Clone(data)
		bad[at] ^= 1
		f.overwrite(name, bad)
		check("a changed byte")
	}
	f.overwrite(name, data[:len(data)-1])
	check("a byte less")
	f.overwrite(name, append(bytes.Clone(data), 5))
	check("a byte more")
	if err := f.w.Unlink(t.Context(), f.s.dir+"/"+name); err != nil {
		t.Fatal(err)
	}
	check("no file")
}

// It looks again only at what a producer that writes meanwhile explains, as ReadCurrent does.
func TestCheckCurrentLooksAgain(t *testing.T) {
	f := newFixture(t, vfs.Config{}, 4)
	if err := f.checkpoint(t.Context()); err != nil {
		t.Fatal(err)
	}
	d := &reviewCurrentDisk{witness: f.w}
	if _, head, err := CheckCurrent(t.Context(), d, f.s.cluster, f.s.closure, 7); !errors.Is(err, errInjected) || head != nil {
		t.Fatalf("%q %v", head, err)
	}
	if d.opened != 3 || d.attempts != 3 {
		t.Fatalf("%d and %d opens", d.opened, d.attempts)
	}
}

// slowDisk lets a look read so many parts of an artifact before its time is over.
type slowDisk struct {
	*witness
	parts int // left in this look
	over  context.CancelFunc
	read  []int64 // where each part began, of all looks
}

type slowFile struct {
	witnessFile
	d *slowDisk
}

func (d *slowDisk) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	f, err := d.witness.Open(ctx, name, flag, mode)
	if err != nil || !strings.Contains(name, "/"+artifactPrefix) {
		return f, err
	}
	return slowFile{f.(witnessFile), d}, nil
}

func (f slowFile) ReadAt(ctx context.Context, p []byte, at int64) (int, error) {
	if f.d.parts == 0 {
		f.d.over()
		return 0, ctx.Err()
	}
	f.d.parts--
	f.d.read = append(f.d.read, at)
	return f.File.ReadAt(ctx, p, at)
}

type checksWorld struct {
	*fixture
	d    *slowDisk
	k    *Checks
	now  time.Time
	data []byte
}

// newChecksWorld has a baseline of three parts and an hour for what was read of it.
func newChecksWorld(t *testing.T) *checksWorld {
	w := &checksWorld{fixture: newFixture(t, vfs.Config{}, 3), now: time.Unix(1000, 0), data: bytes.Repeat([]byte("abcdefghijk"), (2*chunk+5)/11+1)[:2*chunk+5]}
	w.publishData(w.data)
	w.d = &slowDisk{witness: w.w}
	w.k = &Checks{Age: time.Hour, Now: func() time.Time { return w.now }}
	return w
}

func (w *checksWorld) looks(parts int) ([]byte, error) {
	w.t.Helper()
	ctx, cancel := context.WithCancel(w.t.Context())
	defer cancel()
	w.d.parts, w.d.over, w.d.read = parts, cancel, nil
	m, head, err := w.k.Current(ctx, w.d, w.s.cluster, w.s.closure, 7)
	if (err == nil) != m.Closure.Valid() || err != nil && head != nil {
		w.t.Fatalf("head %q and %v", head, err)
	}
	return head, err
}

// late wants a look that ran out of time behind so many bytes.
func (w *checksWorld) late(parts int, left int64) {
	w.t.Helper()
	if _, err := w.looks(parts); !errors.Is(err, context.Canceled) || w.k.Left() != left {
		w.t.Fatalf("%d left, not %d: %v", w.k.Left(), left, err)
	}
}

// whole wants a look that comes to the end by reading exactly the parts from there on.
func (w *checksWorld) whole(why string, from ...int64) {
	w.t.Helper()
	head, err := w.looks(10)
	if err != nil || !bytes.Equal(head, w.data[:7]) || w.k.Left() != 0 || !reflect.DeepEqual(w.d.read, from) {
		w.t.Fatalf("%s: it read %v, not %v; %q %v", why, w.d.read, from, head, err)
	}
}

// A baseline that takes longer than one look is verified by several, each part once.
func TestChecksGoOn(t *testing.T) {
	w := newChecksWorld(t)
	size := int64(len(w.data))
	w.late(0, size)
	w.late(1, size-int64(chunk))
	w.late(1, 5)
	w.whole("the rest", 2*int64(chunk))
	w.whole("once more")
	w.now = w.now.Add(time.Hour - time.Second)
	w.whole("before the hour is over")
	w.now = w.now.Add(time.Second)
	w.whole("an hour later", 0, int64(chunk), 2*int64(chunk))
}

// What was read of a baseline says nothing of another one, nor of another file with its name, and damage is never kept as good.
func TestChecksDropWhatIsNotTheSame(t *testing.T) {
	all := []int64{0, int64(chunk), 2 * int64(chunk)}
	w := newChecksWorld(t)
	name := artifactName(w.s.current.Manifest.Baseline.SHA256)
	w.late(2, 5)
	bad := bytes.Clone(w.data)
	bad[len(bad)-1] ^= 1
	w.overwrite(name, bad)
	for range 2 {
		if _, err := w.looks(10); !errors.Is(err, ErrCorrupt) {
			t.Fatal(err)
		}
	}
	w.overwrite(name, w.data)
	w.whole("the damage is gone", all...)

	path := w.s.dir + "/" + name
	if err := w.w.Simulator.Rename(t.Context(), path, "aside"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.looks(10); !errors.Is(err, ErrCorrupt) {
		t.Fatal("no file:", err)
	}
	if err := w.w.Simulator.Rename(t.Context(), "aside", path); err != nil {
		t.Fatal(err)
	}
	w.whole("it was away", all...)

	info := func(i vfs.Info) vfs.Info { i.Identity.File += 1000; return i }
	w.w.meta = info
	w.whole("another file", all...)

	w.data = append([]byte("another"), w.data[7:]...)
	w.append(1)
	w.publishData(w.data)
	w.whole("another baseline", all...)
	if _, head, err := w.k.Current(t.Context(), w.w, w.s.cluster, w.s.closure, 9); err != nil || !bytes.Equal(head, w.data[:9]) {
		t.Fatalf("more of the head: %q %v", head, err)
	}
}
