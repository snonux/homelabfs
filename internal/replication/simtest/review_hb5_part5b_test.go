package simtest

import (
	"context"
	"io/fs"
	"os"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Attacks of the second review of the resync on request (hb5, part 5): mend.go and badcopy.go.

// sickDisk gives EIO for what sick names, while it is set: op is "read", "rename" or "syncdir".
type sickDisk struct {
	*vfs.Simulator
	sick func(op, name string) bool
}

func (d *sickDisk) is(op, name string) error {
	if d.sick != nil && d.sick(op, name) {
		return &fs.PathError{Op: op, Path: name, Err: syscall.EIO}
	}
	return nil
}

func (d *sickDisk) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if flag == os.O_RDONLY {
		if err := d.is("read", name); err != nil {
			return nil, err
		}
	}
	return d.Simulator.Open(ctx, name, flag, mode)
}

func (d *sickDisk) SyncDir(ctx context.Context, name string) error {
	if err := d.is("syncdir", name); err != nil {
		return err
	}
	return d.Simulator.SyncDir(ctx, name)
}

// halfInstalled is a disk with p installed and an install of next that ended behind its first
// changed copy, s. That copy has nothing between the cut of p and the one of next.
func halfInstalled(t *testing.T, seed uint64) (f *resyncFixture, p, next *pinned, s record.OriginStream) {
	f, p = installedBehind(t, seed)
	next = f.supersede(p)
	f.write(NodeC, "above")
	f.write(NodeD, "above two")
	f.write(NodeE, "above three")
	f.refresh()
	f.stopAnchored(next)
	f.disk.Crash()
	for o := range f.frames {
		if as := f.anchors(o); len(as) > 0 && as[len(as)-1].Checkpoint == next.d {
			s = o
		}
	}
	if s == (record.OriginStream{}) {
		t.Fatal("no copy of the unfinished install")
	}
	return f, p, next, s
}

// The root pointer does not read for a moment, while a copy waits for the install of a later
// checkpoint. The pointer reads again and names the older one. The copy lacks the frames
// between both, so nothing may be claimed for it. RED on purpose.
func TestReviewHB5Part5bAPointerThatReadsAgainFoundsNoUnfinishedCopy(t *testing.T) {
	t.Parallel()
	f, p, next, s := halfInstalled(t, 7900)
	d := &sickDisk{Simulator: f.disk, sick: func(op, name string) bool { return op == "read" && strings.HasSuffix(name, "/ROOT") }}
	if err := f.tryOpen(d, nil); err != nil {
		t.Fatal(err)
	}
	var cut uint64
	for _, sc := range next.m.Sources {
		if sc.Stream == s {
			cut = sc.Through
		}
	}
	if reply, err := f.r.Ingest(f.ctx, s.Origin, f.frames[s][cut]); err != nil {
		t.Fatal(reply.Action, err)
	}
	// FinishResync comes first and would end the unfinished install. Its stage has a bad byte.
	f.flip(f.stageDir(next) + "/baseline/00000000000000000001.chunk")
	if done, err := f.r.FinishResync(f.ctx, nil); done || err == nil {
		t.Fatal("finished from a bad stage", err)
	}
	d.sick = nil
	if _, err := f.r.MendInstalled(f.ctx, nil); err != nil {
		t.Fatal(err)
	}
	if at, ok, err := f.r.InstalledCheckpoint(f.ctx); err != nil || !ok || at != p.d {
		t.Fatal("not the older one", ok, err)
	}
	var older uint64 // what the installed checkpoint covers may be claimed
	for _, sc := range p.m.Sources {
		if sc.Stream == s {
			older = sc.Through
		}
	}
	if n := f.claimed(s); n > older {
		t.Errorf("a checkpoint claims frame %d; the installed checkpoint ends at %d, and the copy begins at %d", n, older, cut+1)
	}
	if _, err := f.r.Copy(s); err == nil {
		t.Error("a reader may use it")
	}
}

// One sync fails once behind the move of the damaged copy. The install tries again in the same
// lifetime. RED on purpose: it cannot before a restart.
func TestReviewHB5Part5bAFailedSyncBehindTheMove(t *testing.T) {
	t.Parallel()
	f, p, s, bad := badCopy(t, 7901)
	once := false
	d := &sickDisk{Simulator: f.disk}
	if err := f.tryOpen(d, nil); err != nil {
		t.Fatal(err)
	}
	d.sick = func(op, name string) bool {
		if !once && op == "syncdir" && strings.HasPrefix(copyDir(s, true), name+"/") {
			if _, err := f.disk.Stat(f.ctx, copyDir(s, true)); err == nil {
				once = true
				return true
			}
		}
		return false
	}
	_, good := f.holders(p, -1)
	if _, err := f.r.AdvanceResync(f.ctx, f.resync(p, good)); err == nil || !once {
		t.Fatal("no failure", err)
	}
	if _, err := f.r.AdvanceResync(f.ctx, f.resync(p, good)); err != nil {
		t.Errorf("no install any more until a restart: %v", err)
		f.mustOpen()
		if _, err := f.r.AdvanceResync(f.ctx, f.resync(p, good)); err != nil {
			t.Fatal("nor behind it: ", err)
		}
	}
	f.copyAside(s, bad)
	f.replay(p)
}

// Two checkpoints were installed one behind the other and the first one's stage is retired. A copy
// that did not need the second still names the first. The pointer goes bad. RED on purpose.
func TestReviewHB5Part5bABadPointerBehindARetiredStage(t *testing.T) {
	t.Parallel()
	f, p := installedBehind(t, 7902)
	next := f.supersede(p)
	old := 0
	for _, sc := range next.m.Sources { // one copy catches up by itself
		if sc.Stream.Origin == f.w.Stream(NodeC).Origin {
			f.ingest(sc.Stream, f.r.Status(sc.Stream).Through+1, sc.Through)
		}
	}
	f.finish(next)
	f.retire()
	for _, s := range f.resynced() {
		if as := f.anchors(s); as[len(as)-1].Checkpoint == p.d {
			old++
		}
	}
	if old == 0 {
		t.Fatal("no copy names the first checkpoint")
	}
	f.flip(f.gated() + "/ROOT")
	f.disk.Crash()
	f.mustOpen()
	f.takesAndClaimsNothing()
	done, err := f.r.FinishResync(f.ctx, nil)
	if !done || err != nil {
		t.Fatalf("the stage of the newer one is whole, and the pointer stays bad: %v %v", done, err)
	}
	if at, ok, err := f.r.InstalledCheckpoint(f.ctx); err != nil || !ok || at != next.d {
		t.Fatal("another checkpoint is installed", ok, err)
	}
	f.replay(next)
}

// A disk error that passes closes the copy at the open. Behind it the copy is whole, so the install
// leaves its frames where they are.
func TestReviewHB5Part5bAPassingErrorMovesNoCopy(t *testing.T) {
	t.Parallel()
	f := newResyncFixture(t, 7903, vfs.Lose)
	p, s := f.behind(), f.w.Stream(NodeC)
	d := &sickDisk{Simulator: f.disk, sick: func(op, name string) bool { return op == "read" && strings.HasPrefix(name, copyDir(s, false)+"/") }}
	if err := f.tryOpen(d, nil); err != nil {
		t.Fatal(err)
	}
	if st := f.r.Status(s); st.State != receiver.StateFailed {
		t.Fatalf("%+v", st)
	}
	d.sick = nil
	_, good := f.holders(p, -1)
	_, _ = f.r.AdvanceResync(f.ctx, f.resync(p, good))
	if _, err := f.disk.Stat(f.ctx, copyDir(s, true)); err == nil {
		t.Fatal("a whole copy was moved aside")
	}
	f.mustOpen()
	if _, err := f.r.AdvanceResync(f.ctx, f.resync(p, good)); err != nil {
		t.Fatal(err)
	}
	f.replay(p)
}

// The product's file system moves a directory as the simulator does.
func TestReviewHB5Part5bADirectoryMovesOnARealDisk(t *testing.T) {
	t.Parallel()
	disk, err := vfs.NewOS(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = disk.Close() }()
	for _, dir := range []string{"a", "a/b", "e"} {
		if err := disk.Mkdir(t.Context(), dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := disk.Rename(t.Context(), "a/b", "e/b"); err != nil {
		t.Fatal(err)
	}
}
