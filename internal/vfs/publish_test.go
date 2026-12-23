package vfs_test

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// TestPublishFileCutAnywhere: a cut shows the name absent or as it was, or
// complete, and the next attempt with the same temporary name gets through.
func TestPublishFileCutAnywhere(t *testing.T) {
	ctx, data := context.Background(), []byte("the new bytes")
	for _, old := range []string{"", "the old ones"} {
		vfstest.Sweep(t, func(t *testing.T, c *vfstest.Cut) {
			if old == "" {
				return
			}
			if err := vfs.PublishFile(ctx, c, "f.tmp", "f", []byte(old), nil); err != nil {
				t.Fatal(err)
			}
		}, func(_ *testing.T, c *vfstest.Cut) error {
			return vfs.PublishFile(ctx, c, "f.tmp", "f", data, nil)
		}, func(t *testing.T, c *vfstest.Cut) {
			if got := content(t, c, "f"); got != old && got != string(data) {
				t.Fatalf("the cut shows %q", got)
			}
			if err := vfs.PublishFile(ctx, c, "f.tmp", "f", data, nil); err != nil {
				t.Fatal(err)
			}
			c.Crash()
			if got := content(t, c, "f"); got != string(data) {
				t.Fatalf("published %q", got)
			}
		})
	}
}

func content(t *testing.T, c *vfstest.Cut, name string) string {
	t.Helper()
	f, err := c.Open(context.Background(), name, os.O_RDONLY, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	raw := make([]byte, 100)
	n, _ := f.ReadAt(context.Background(), raw, 0)
	if n == 0 {
		return "(empty)"
	}
	return string(raw[:n])
}

func TestPublishFileSteps(t *testing.T) {
	ctx, stop := context.Background(), errors.New("stop")
	for i, at := range []string{vfs.PublishSpooled, vfs.PublishRenamed, vfs.PublishSynced} {
		sim, err := vfs.NewSimulator(vfs.Config{})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		err = vfs.PublishFile(ctx, sim, "f.tmp", "f", []byte("x"), func(s string) error {
			if got = append(got, s); s == at {
				return stop
			}
			return nil
		})
		if !errors.Is(err, stop) || len(got) != i+1 || !slices.Contains(got, at) {
			t.Fatalf("%s: %v, %v", at, got, err)
		}
	}
	sim, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	for _, temp := range []string{"f", "other/f.tmp"} {
		if err := vfs.PublishFile(ctx, sim, temp, "f", nil, nil); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("temporary name %s: %v", temp, err)
		}
	}
}

func TestUnfinishedJSON(t *testing.T) {
	whole := `{"a":["b",12],"c":true}` + "\n"
	for n := range len(whole) - 1 {
		if !vfs.UnfinishedJSON([]byte(whole[:n])) {
			t.Errorf("the beginning %q does not count as unfinished", whole[:n])
		}
	}
	for _, raw := range []string{whole, whole[:len(whole)-1], "}", "\x00\x00", `{"a":` + "\x00\x00", whole + "x"} {
		if vfs.UnfinishedJSON([]byte(raw)) {
			t.Errorf("%q counts as unfinished", raw)
		}
	}
}

// shortFS writes all bytes but the last and reports so without an error.
type shortFS struct{ vfs.FS }

type shortFile struct{ vfs.File }

func (s shortFS) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	f, err := s.FS.Open(ctx, name, flag, mode)
	return shortFile{f}, err
}

func (f shortFile) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	return f.File.WriteAt(ctx, p[:len(p)-1], off)
}

// TestPublishFileRefusesAShortWrite: the name stays as it was.
func TestPublishFileRefusesAShortWrite(t *testing.T) {
	ctx := context.Background()
	sim, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := vfs.PublishFile(ctx, shortFS{sim}, "f.tmp", "f", []byte("data"), nil); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("short write: %v", err)
	}
	if _, err := sim.Stat(ctx, "f"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the short file has its final name: %v", err)
	}
}
