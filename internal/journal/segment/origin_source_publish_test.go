package segment

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// publishDisk fails the directory sync of failDir, once, and cuts every
// write short, without an error, while short is set.
type publishDisk struct {
	Backend
	failDir string
	short   bool
}

type cutFile struct{ vfs.File }

func (d *publishDisk) SyncDir(ctx context.Context, name string) error {
	if name == d.failDir {
		d.failDir = ""
		return errFailpoint
	}
	return d.Backend.SyncDir(ctx, name)
}

func (d *publishDisk) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	f, err := d.Backend.Open(ctx, name, flag, perm)
	if err == nil && d.short && flag&os.O_CREATE != 0 {
		return cutFile{f}, nil
	}
	return f, err
}

func (f cutFile) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	return f.File.WriteAt(ctx, p[:len(p)/2], off)
}

func (f *anchorFixture) publish(b Backend, name, data, temp string) error {
	return PublishOriginFile(f.ctx, b, f.stream, name, []byte(data), temp, nil)
}

// No spool file may lie in a stream: not below the origin or the replica
// tree, whatever name a caller gives it (review 105 round 2, M5).
func TestPublishOriginFileSpoolOutsideStreams(t *testing.T) {
	for _, tree := range []string{"origin-v3", "replica-v3"} {
		if OriginSpool == tree || strings.HasPrefix(OriginSpool, tree+"/") || strings.HasPrefix(tree, OriginSpool+"/") {
			t.Fatalf("spool %s in %s", OriginSpool, tree)
		}
	}
	f := newAnchorFixture(t)
	for _, temp := range []string{"", ".", "..", "/", "a/b", "../origin-v3/x", "../replica-v3/x"} {
		err := f.publish(f.sim, originName(1), "frame", temp)
		if !errors.Is(err, ErrNotPublished) || !strings.Contains(err.Error(), "spool name") {
			t.Errorf("temp %q: %v", temp, err)
		}
	}
	if s := f.mustOpen(t); s.next != 1 {
		t.Fatal("something was published")
	}
}

// An existing name is never replaced: identical bytes are accepted, others
// are corruption (review 105 round 2, M2).
func TestPublishOriginFileKeepsExisting(t *testing.T) {
	f := newAnchorFixture(t)
	if err := f.publish(f.sim, originName(1), "frame", "t1"); err != nil {
		t.Fatal(err)
	}
	if err := f.publish(f.sim, originName(1), "frame", "t2"); err != nil {
		t.Fatalf("identical: %v", err)
	}
	for _, other := range []string{"other", "fram", "frame and more", ""} {
		if err := f.publish(f.sim, originName(1), other, "t3"); !errors.Is(err, ErrCorrupt) || errors.Is(err, ErrNotPublished) {
			t.Errorf("%q over an existing file: %v", other, err)
		}
	}
	if got := string(f.read(t, originName(1))); got != "frame" {
		t.Fatalf("existing file now holds %q", got)
	}
}

// A short write that reports no error publishes nothing (M2).
func TestPublishOriginFileShortWrite(t *testing.T) {
	f := newAnchorFixture(t)
	d := &publishDisk{Backend: f.sim, short: true}
	if err := f.publish(d, originName(1), "frame", "t1"); !errors.Is(err, io.ErrShortWrite) || !errors.Is(err, ErrNotPublished) {
		t.Fatal(err)
	}
	if _, err := f.sim.Stat(f.ctx, OriginDirectory(f.stream)+"/"+originName(1)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("published: %v", err)
	}
}

// The spool's own name may be left unsynced by a failed attempt; the next
// publication makes it durable, or a crash would take the rename with it.
func TestPublishOriginFileAfterUnsyncedSpool(t *testing.T) {
	f := newAnchorFixture(t)
	d := &publishDisk{Backend: f.sim, failDir: "."}
	if err := f.publish(d, originName(1), "frame", "t1"); !errors.Is(err, errFailpoint) || !errors.Is(err, ErrNotPublished) {
		t.Fatal(err)
	}
	if err := f.publish(d, originName(1), "frame", "t1"); err != nil {
		t.Fatal(err)
	}
	f.sim.Crash()
	if got := string(f.read(t, originName(1))); got != "frame" {
		t.Fatalf("published file holds %q after a crash", got)
	}
}

// A source whose spool cannot be synced does not open: its names may not be
// durable (B5). A missing spool is no error.
func TestOpenOriginSourceNeedsSpoolSync(t *testing.T) {
	f := newAnchorFixture(t)
	f.append(t, f.mustOpen(t), 1, 2)
	if err := f.publish(f.sim, originName(3), string(originFrame(t, 3)), "t1"); err != nil {
		t.Fatal(err)
	}
	d := &publishDisk{Backend: f.sim, failDir: OriginSpool}
	if _, err := OpenRollingOriginSource(f.ctx, d, f.stream, f.limit); !errors.Is(err, errFailpoint) {
		t.Fatalf("opened over an unsynced spool: %v", err)
	}
	if s, err := OpenRollingOriginSource(f.ctx, d, f.stream, f.limit); err != nil || s.next != 4 {
		t.Fatal(err)
	}
}

// A name that an earlier attempt renamed without finishing its syncs is made
// durable by the retry that finds it, on its own: without a reopen (review 105
// round 3, P1). Each of the two syncs is needed and its failure is reported.
func TestPublishOriginFileRetrySyncsExisting(t *testing.T) {
	half := func(t *testing.T) *anchorFixture {
		f := newAnchorFixture(t)
		stop := func(step string) error {
			if strings.HasPrefix(step, "link:") {
				return errFailpoint
			}
			return nil
		}
		if err := PublishOriginFile(f.ctx, f.sim, f.stream, originName(1), []byte("frame"), "t1", stop); !errors.Is(err, errFailpoint) {
			t.Fatal(err)
		}
		return f
	}
	f := half(t)
	if err := f.publish(f.sim, originName(1), "frame", "t2"); err != nil {
		t.Fatal(err)
	}
	f.sim.Crash()
	if got := string(f.read(t, originName(1))); got != "frame" {
		t.Fatalf("published file holds %q after a crash", got)
	}
	for _, dir := range []string{OriginDirectory(f.stream), OriginSpool} {
		f := half(t)
		d := &publishDisk{Backend: f.sim, failDir: dir}
		if err := f.publish(d, originName(1), "frame", "t2"); !errors.Is(err, errFailpoint) || errors.Is(err, ErrNotPublished) {
			t.Errorf("failed sync of %s: %v", dir, err)
		}
	}
}
