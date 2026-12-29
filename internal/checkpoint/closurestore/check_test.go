package closurestore

import (
	"bytes"
	"errors"
	"reflect"
	"testing"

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
