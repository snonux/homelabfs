package keepstore

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// slowly ends the time of a look behind each part that it reads.
type slowly struct {
	Backend
	end   context.CancelFunc
	reads int
}

type slowFile struct {
	vfs.File
	b *slowly
}

func (b *slowly) Open(ctx context.Context, name string, flag int, perm os.FileMode) (vfs.File, error) {
	f, err := b.Backend.Open(ctx, name, flag, perm)
	return slowFile{f, b}, err
}

func (f slowFile) ReadAt(ctx context.Context, p []byte, at int64) (int, error) {
	n, err := f.File.ReadAt(ctx, p, at)
	if f.b.reads++; f.b.end != nil {
		f.b.end()
	}
	return n, err
}

func (f slowFile) Stat(ctx context.Context) (vfs.Info, error) { return f.File.(vfs.Statter).Stat(ctx) }

// A look goes on where the last one had no more time, reads each part once, and a repeat behind the end nothing. A byte that is wrong or
// too many, and a file that is gone, are errors.
func TestVerifyGoesOn(t *testing.T) {
	disk, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	slow := &slowly{Backend: disk}
	s := openTakeovers(t, slow, Limits{})
	want := taken(t, 3)
	for i := range byte(3) {
		want.Witnesses[0].Ledger = append(want.Witnesses[0].Ledger, bytes.Repeat([]byte{i + 1}, 1<<20))
	}
	if err := s.Keep(t.Context(), want); err != nil {
		t.Fatal(err)
	}
	hash := hashOf(t, want.Successor)
	raw, err := encodeTakeover(want)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.Verify(t.Context(), hashOf(t, authority(9)), &Check{}); ok || err != nil {
		t.Fatalf("one that is not kept: %v, %v", ok, err)
	}
	var c Check
	looks := 0
	for slow.reads = 0; ; looks++ {
		ctx, end := context.WithCancel(t.Context())
		slow.end = end
		size, ok, err := s.Verify(ctx, hash, &c)
		if end(); !ok || size != int64(len(raw)) || looks > 9 {
			t.Fatalf("look %d: %d of %d bytes, %v, %v", looks, size, len(raw), ok, err)
		}
		if err == nil {
			break
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
	slow.end = nil
	if looks != 3 || slow.reads != 4 {
		t.Fatalf("%d looks, %d reads", looks+1, slow.reads)
	}
	if _, _, err := s.Verify(t.Context(), hash, &c); err != nil || slow.reads != 4 {
		t.Fatalf("a repeat: %v, %d reads", err, slow.reads)
	}

	file := path.Join(takeoverDir, s.names[0])
	writes := func(p []byte, at int64) {
		t.Helper()
		f, err := disk.Open(t.Context(), file, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteAt(t.Context(), p, at); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	bad := func(what string, want error) {
		t.Helper()
		var c Check
		if _, _, err := s.Verify(t.Context(), hash, &c); !errors.Is(err, want) || c.at != 0 {
			t.Fatalf("%s: %v, at %d", what, err, c.at)
		}
	}
	writes([]byte{raw[2<<20] ^ 1}, 2<<20)
	bad("a wrong byte", ErrCorrupt)
	writes([]byte{raw[2<<20]}, 2<<20)
	if _, _, err := s.Verify(t.Context(), hash, &Check{}); err != nil {
		t.Fatal(err)
	}
	writes([]byte{0}, int64(len(raw)))
	bad("one more byte", ErrCorrupt)
	if err := disk.Unlink(t.Context(), file); err != nil {
		t.Fatal(err)
	}
	bad("no file", os.ErrNotExist)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	bad("a closed store", errClosed)
}
