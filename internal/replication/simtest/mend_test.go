package simtest

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// tryOpen opens r on b as a node does that mends.
func (f *resyncFixture) tryOpen(b segment.Backend, edit func(*receiver.Config)) error {
	f.t.Helper()
	own, err := segment.OpenRollingOriginSource(f.ctx, f.disk, f.w.Stream(NodeB), segment.OriginLimits{})
	if err != nil {
		f.t.Fatal(err)
	}
	cfg := receiver.Config{Backend: b, Self: f.w.Launch(NodeB), Authority: f.w.Authority, Volume: f.w.volume,
		Own: own, OwnStream: f.w.Stream(NodeB), CopyLimits: f.limit, Interval: 1, Mends: true}
	if edit != nil {
		edit(&cfg)
	}
	r, err := receiver.Open(f.ctx, cfg)
	if err == nil {
		f.r = r
	}
	return err
}

func (f *resyncFixture) mustOpen() {
	f.t.Helper()
	if err := f.tryOpen(f.disk, nil); err != nil {
		f.t.Fatal(err)
	}
}

// flip changes one byte of a file for good.
func (f *resyncFixture) flip(name string) []byte {
	f.t.Helper()
	raw := f.readFile(name)
	raw[len(raw)/2] ^= 1
	f.put(name, raw)
	return raw
}

// resynced are the streams whose copy has a RESYNC anchor.
func (f *resyncFixture) resynced() (out []record.OriginStream) {
	for s := range f.frames {
		for _, a := range f.anchors(s) {
			if a.Basis == segment.AnchorResync {
				out = append(out, s)
				break
			}
		}
	}
	if len(out) == 0 {
		f.t.Fatal("no copy was changed by the resync")
	}
	return out
}

// claimed is what the checkpoints of r say about s, 0 for none.
func (f *resyncFixture) claimed(s record.OriginStream) uint64 {
	f.t.Helper()
	if err := f.r.Flush(f.ctx); err != nil {
		f.t.Fatal(err)
	}
	all, err := f.r.Checkpoints()
	if err != nil {
		f.t.Fatal(err)
	}
	for _, k := range all {
		if k.Stream == s {
			return k.Last.Sequence
		}
	}
	return 0
}

// takesAndClaimsNothing sends each copy that rests on the installed checkpoint its next frame. It is
// taken, and nothing says so.
func (f *resyncFixture) takesAndClaimsNothing() {
	f.t.Helper()
	took := 0
	for _, s := range f.resynced() {
		next := f.r.Status(s).Through + 1
		if next > uint64(len(f.frames[s])) {
			continue
		}
		took++
		reply, err := f.r.Ingest(f.ctx, s.Origin, f.frames[s][next-1])
		if err != nil || reply.Action != receiver.Appended || reply.Checkpoint != nil {
			f.t.Fatalf("frame %d of %s: %+v %v", next, s.Origin, reply, err)
		}
		ref, err := record.NormalReference(f.frames[s][next-1])
		if err != nil {
			f.t.Fatal(err)
		}
		if err := f.r.Holds(f.ctx, ref); !errors.Is(err, receiver.ErrCopyUnusable) {
			f.t.Fatalf("somebody may rest on it: %v", err)
		}
		if _, err := f.r.Copy(s); !errors.Is(err, receiver.ErrCopyUnusable) {
			f.t.Fatal(err)
		}
		if _, err := f.r.CopyEvidence(s); !errors.Is(err, receiver.ErrCopyKept) {
			f.t.Fatal(err)
		}
		if n := f.claimed(s); n != 0 {
			f.t.Fatalf("a checkpoint of %s names frame %d", s.Origin, n)
		}
		if src, err := f.r.ReopenCopy(f.ctx, s.Origin); err != nil || src == nil {
			f.t.Fatalf("nobody can read the order in it: %v", err)
		}
	}
	if took == 0 {
		f.t.Fatal("no copy had a frame to take")
	}
	if _, ok, err := f.r.InstalledCheckpoint(f.ctx); ok || err == nil {
		f.t.Fatal("it counts as installed")
	}
	if _, err := f.disk.Stat(f.ctx, receiver.LostRoot); err != nil {
		f.t.Fatalf("no trace on the disk: %v", err)
	}
}

// aside counts the files that were kept in the gated directory, and wants raw among them.
func (f *resyncFixture) aside(raw []byte) (n int) {
	f.t.Helper()
	found := raw == nil
	for _, e := range f.entries(f.gated()) {
		if strings.HasPrefix(e.Name, "damaged-") {
			n++
			found = found || string(f.readFile(f.gated()+"/"+e.Name)) == string(raw)
		}
	}
	if !found {
		f.t.Fatal("the damaged bytes are gone")
	}
	return n
}

// installedBehind is a fixture whose checkpoint p is installed, with frames owed above it.
func installedBehind(t *testing.T, seed uint64) (*resyncFixture, *pinned) {
	f := newResyncFixture(t, seed, vfs.Lose)
	p := f.behind()
	f.finish(p)
	if err := f.r.Flush(f.ctx); err != nil {
		t.Fatal(err)
	}
	return f, p
}

// A byte of the installed checkpoint is bad at a start, or goes bad and is seen later, or the file is
// gone. The copies take frames and claim nothing until the file is written again from the stage.
func TestADamagedInstalledCheckpointClaimsNothingUntilItIsMended(t *testing.T) {
	t.Parallel()
	for _, k := range []string{"start", "gone", "live"} {
		t.Run(k, func(t *testing.T) {
			t.Parallel()
			f, p := installedBehind(t, 7850)
			f.mustOpen()
			if done, err := f.r.MendInstalled(f.ctx, nil); done || err != nil {
				t.Fatal("mended a whole one", err)
			}
			name := f.rootDir(p) + "/baseline"
			var raw []byte
			if k == "gone" {
				if err := errors.Join(f.disk.Unlink(f.ctx, name), f.disk.SyncDir(f.ctx, path.Dir(name))); err != nil {
					t.Fatal(err)
				}
			} else {
				raw = f.flip(name)
			}
			if k != "live" {
				f.disk.Crash()
				if err := f.tryOpen(f.disk, func(c *receiver.Config) { c.Mends = false }); err == nil {
					t.Fatal("opened without anybody who mends")
				}
				f.mustOpen()
			} else if _, _, err := f.r.InstalledCheckpoint(f.ctx); err == nil {
				t.Fatal("the damage is not seen")
			}
			if d, bad := f.r.InstalledBroken(); !bad || d != p.d {
				t.Fatal(d, bad)
			}
			f.takesAndClaimsNothing()
			if done, err := f.r.MendInstalled(f.ctx, nil); !done || err != nil {
				t.Fatal(done, err)
			}
			if d, ok, err := f.r.InstalledCheckpoint(f.ctx); !ok || err != nil || d != p.d {
				t.Fatal(d, ok, err)
			}
			for _, s := range f.resynced() {
				if n := f.claimed(s); n != f.r.Status(s).Through {
					t.Fatalf("mended, and %s is confirmed up to %d", s.Origin, n)
				}
			}
			if want := map[bool]int{true: 0, false: 1}[k == "gone"]; f.aside(raw) != want {
				t.Fatal("not one file was kept")
			}
			f.replay(p)
			f.crash() // also a node that does not mend opens it
		})
	}
}

// opens notes the names that were opened for reading.
type opens struct {
	*vfs.Simulator
	names []string
}

func (d *opens) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if flag == os.O_RDONLY {
		d.names = append(d.names, name)
	}
	return d.Simulator.Open(ctx, name, flag, mode)
}

// Neither the chunk nor the manifest nor the pointer can be written again from the stage. A later
// checkpoint replaces the damaged one and reads nothing of it.
func TestALaterCheckpointReplacesADamagedOne(t *testing.T) {
	t.Parallel()
	for _, k := range []string{"chunk", "manifest", "pointer"} {
		t.Run(k, func(t *testing.T) {
			t.Parallel()
			f, p := installedBehind(t, 7851)
			next := f.supersede(p)
			var raw []byte
			switch k {
			case "chunk":
				f.flip(f.rootDir(p) + "/baseline")
				f.flip(f.stageDir(p) + "/baseline/00000000000000000001.chunk")
			case "manifest":
				f.flip(f.stageDir(p) + "/manifest")
			case "pointer":
				raw = f.flip(f.gated() + "/ROOT")
			}
			f.disk.Crash()
			f.mustOpen()
			f.takesAndClaimsNothing()
			for range 2 {
				if done, err := f.r.MendInstalled(f.ctx, nil); done || err == nil {
					t.Fatal("mended with nothing to mend it from", err)
				}
			}
			for name := range f.belongs(p) {
				if strings.Contains(name, "/tmp-") {
					t.Fatal("left behind:", name)
				}
			}
			d := &opens{Simulator: f.disk}
			if err := f.tryOpen(d, nil); err != nil {
				t.Fatal(err)
			}
			d.names = nil
			f.finish(next)
			for _, name := range d.names {
				if strings.HasPrefix(name, f.rootDir(p)) || strings.HasPrefix(name, f.stageDir(p)) {
					t.Fatal("read of the damaged one:", name)
				}
			}
			f.aside(raw)
			for _, s := range f.resynced() {
				if n := f.claimed(s); n != f.r.Status(s).Through || n == 0 {
					t.Fatalf("%s is confirmed up to %d", s.Origin, n)
				}
			}
			f.replay(next)
			f.crash()
		})
	}
}

// The stage that the copies name is published again when only the pointer is bad.
func TestABadPointerIsPublishedAgain(t *testing.T) {
	t.Parallel()
	f, p := installedBehind(t, 7852)
	raw := f.flip(f.gated() + "/ROOT")
	f.disk.Crash()
	f.mustOpen()
	f.takesAndClaimsNothing()
	if !f.finishResync() || f.finishResync() {
		t.Fatal("not once")
	}
	if d, ok, err := f.r.InstalledCheckpoint(f.ctx); !ok || err != nil || d != p.d {
		t.Fatal(d, ok, err)
	}
	f.aside(raw)
	f.replay(p)
	f.crash()
}

// stopDisk fails the change number left and all that follow.
type stopDisk struct {
	*vfs.Simulator
	left int
}

func (d *stopDisk) step() error {
	if d.left--; d.left < 0 {
		return errCrash
	}
	return nil
}

func (d *stopDisk) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if flag&os.O_CREATE != 0 {
		if err := d.step(); err != nil {
			return nil, err
		}
	}
	return d.Simulator.Open(ctx, name, flag, mode)
}

func (d *stopDisk) Rename(ctx context.Context, from, to string) error {
	if err := d.step(); err != nil {
		return err
	}
	return d.Simulator.Rename(ctx, from, to)
}

func (d *stopDisk) Unlink(ctx context.Context, name string) error {
	if err := d.step(); err != nil {
		return err
	}
	return d.Simulator.Unlink(ctx, name)
}

func (d *stopDisk) SyncDir(ctx context.Context, name string) error {
	if err := d.step(); err != nil {
		return err
	}
	return d.Simulator.SyncDir(ctx, name)
}

// A power cut at each change of a mend leaves something that is mended at the next start.
func TestAPowerCutWithinAMend(t *testing.T) {
	t.Parallel()
	for n := 0; ; n++ {
		f, p := installedBehind(t, 7853)
		raw := f.flip(f.rootDir(p) + "/baseline")
		f.disk.Crash()
		d := &stopDisk{Simulator: f.disk, left: 1 << 30}
		if err := f.tryOpen(d, nil); err != nil {
			t.Fatal(err)
		}
		d.left = n
		done, err := f.r.MendInstalled(f.ctx, nil)
		if done {
			if n < 5 {
				t.Fatal("too few steps", n)
			}
			return
		}
		if !errors.Is(err, errCrash) {
			t.Fatal(n, err)
		}
		f.disk.Crash()
		f.mustOpen()
		if _, bad := f.r.InstalledBroken(); bad {
			if done, err := f.r.MendInstalled(f.ctx, nil); !done || err != nil {
				t.Fatal(n, done, err)
			}
		}
		f.aside(raw)
		f.replay(p)
	}
}
