package normalnode

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Interpose on the actual private file and record whether a parent sync
// could have passed without verified bytes and a successful file sync.
type reviewIntentDisk struct {
	vfs.FS
	bad string
	log []string
}
type reviewIntentFile struct {
	vfs.File
	disk *reviewIntentDisk
	mode string
}

func (d *reviewIntentDisk) step(name string) error {
	d.log = append(d.log, name)
	if d.bad == name {
		return errors.New("injected " + name)
	}
	return nil
}
func (d *reviewIntentDisk) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	f, err := d.FS.Open(ctx, name, flag, mode)
	if err != nil {
		return nil, err
	}
	kind := "read"
	if flag&os.O_WRONLY != 0 {
		kind = "write"
	}
	return &reviewIntentFile{File: f, disk: d, mode: kind}, nil
}

func (d *reviewIntentDisk) SyncDir(ctx context.Context, dir string) error {
	if err := d.step("parent"); err != nil {
		return err
	}
	return d.FS.SyncDir(ctx, dir)
}
func (f *reviewIntentFile) Sync(ctx context.Context) error {
	if err := f.disk.step(f.mode + "-sync"); err != nil {
		return err
	}
	return f.File.Sync(ctx)
}
func (f *reviewIntentFile) Close() error {
	return errors.Join(f.File.Close(), f.disk.step(f.mode+"-close"))
}
func (f *reviewIntentFile) Stat(ctx context.Context) (vfs.Info, error) {
	st, err := f.File.(vfs.Statter).Stat(ctx)
	if f.disk.bad == "foreign" {
		st.UID++
	}
	return st, errors.Join(err, f.disk.step("stat"))
}
func (f *reviewIntentFile) ReadAt(ctx context.Context, b []byte, off int64) (int, error) {
	n, err := f.File.ReadAt(ctx, b, off)
	if n > 0 && f.disk.bad == "changed" {
		b[0] ^= 1
	}
	return n, errors.Join(err, f.disk.step("read"))
}
func (f *reviewIntentFile) WriteAt(ctx context.Context, b []byte, off int64) (int, error) {
	if f.disk.bad == "short" {
		b = b[:len(b)-1]
	}
	n, err := f.File.WriteAt(ctx, b, off)
	return n, errors.Join(err, f.disk.step("write"))
}

func TestReviewRestartIntentOrdering(t *testing.T) {
	data := []byte("this exact intent")
	for _, bad := range []string{"write", "write-sync", "write-close", "stat", "read", "read-sync", "read-close", "foreign", "changed", "short"} {
		t.Run(bad, func(t *testing.T) {
			ctx, dir := t.Context(), t.TempDir()
			root, err := vfs.NewOS(ctx, dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := root.Close(); err != nil {
					t.Error(err)
				}
			}()
			d := &reviewIntentDisk{FS: root, bad: bad}
			if err := saveIntent(ctx, d, "record", data); err == nil || slices.Contains(d.log, "parent") {
				t.Fatalf("fault %v, trace %v", err, d.log)
			}
			d.bad, d.log = "", nil
			err = saveIntent(ctx, d, "record", data)
			if bad == "short" {
				got, readErr := os.ReadFile(filepath.Join(dir, "record"))
				if err == nil || readErr != nil || !slices.Equal(got, data[:len(data)-1]) {
					t.Fatalf("short write changed: %q, read %v retry %v", got, readErr, err)
				}
				return
			}
			want := []string{"stat", "read", "read-sync", "read-close", "parent"}
			if err != nil || !slices.Equal(d.log, want) {
				t.Fatalf("retry %v trace %v", err, d.log)
			}
		})
	}
}

// A different attempt at the same installed closure may not reach Revoke
// after an earlier pass, even with exactly the same ordered launches.
func TestReviewRestartIntentStopsAnotherPass(t *testing.T) {
	cfg, _ := setup(t)
	cfg.OrderLaunches = true
	a := restartAuthority()
	auth := filepath.Join(t.TempDir(), "authority")
	if err := InstallAuthorityFile(auth, a); err != nil {
		t.Fatal(err)
	}
	cfg.Replication = ReplicationConfig{Enabled: true, AuthorityFile: auth, Readiness: &ReadinessOptions{}}
	start := func() *Node {
		n, err := Start(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	first := start()
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	// The startup observer in setup requires exactly one lifetime.
	cfg.Transport.Network = transport.TCP{}
	n := start()
	f := &fakeRestart{}
	c := f.config()
	c.RecordExclusion, c.ListAfterExclusion, c.Store = true, true, nil
	c.Previous = func(context.Context) (record.Launch, bool, error) { return predecessor, true, nil }
	if _, err := n.RunRestart(t.Context(), c); err == nil || len(f.asked) > 0 {
		t.Fatalf("wrong predecessor %v, asks %v", err, f.asked)
	}
	c.Previous = n.PreviousLaunch
	if s, err := n.RunRestart(t.Context(), c); err != nil || s.Hold != recovery.Waiting || len(f.asked) != 1 {
		t.Fatalf("first %v %v, asks %v", s, err, f.asked)
	}
	name := filepath.Join(cfg.ControlDir, "restart-excluding-v1-"+n.Identity().Incarnation.String()+"-"+a.Closure.String()+".json")
	before, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := n.RunRestart(t.Context(), c); err == nil || len(f.asked) != 1 {
		t.Fatalf("second %v, asks %v", err, f.asked)
	}
	after, err := os.ReadFile(name)
	if err != nil || !slices.Equal(before, after) {
		t.Fatalf("intent changed %q to %q, read %v", before, after, err)
	}
}
