package simtest

import (
	"errors"
	"io/fs"
	"path"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// The root pointer does not read at the open, and reads later (receiver/mend.go).

// The pointer reads again, but the older checkpoint that it names is damaged. The copy that waits
// for the unfinished install takes nothing more from then on.
func TestAPointerThatReadsLateHoldsAnUnfinishedCopy(t *testing.T) {
	t.Parallel()
	f, p, next, s := halfInstalled(t, 7910)
	f.flip(f.stageDir(next) + "/baseline/00000000000000000001.chunk") // the install cannot end
	f.flip(f.rootDir(p) + "/baseline")
	d := &sickDisk{Simulator: f.disk, sick: func(op, name string) bool { return op == "read" && strings.HasSuffix(name, "/ROOT") }}
	if err := f.tryOpen(d, nil); err != nil {
		t.Fatal(err)
	}
	if at, broken := f.r.InstalledBroken(); !broken || at != [32]byte{} {
		t.Fatalf("%x %v", at, broken)
	}
	d.sick = nil
	if done, err := f.r.FinishResync(f.ctx, nil); done || err == nil {
		t.Fatal("finished from a bad stage", err)
	}
	if at, broken := f.r.InstalledBroken(); !broken || at != p.d {
		t.Fatalf("%x %v", at, broken)
	}
	for _, sc := range next.m.Sources {
		if sc.Stream != s {
			continue
		}
		if reply, err := f.r.Ingest(f.ctx, s.Origin, f.frames[s][sc.Through]); err == nil && reply.Action == receiver.Appended {
			t.Fatal("it took a frame")
		}
	}
	if n := f.claimed(s); n != 0 {
		t.Fatal("claimed", n)
	}
}

// The pointer reads again while the stage of the unfinished install is checked. That try leaves it
// alone. The next one knows it, and ends the install.
func TestAPointerThatReadsDuringTheCheckIsNotReplacedUnseen(t *testing.T) {
	t.Parallel()
	f, _, next, _ := halfInstalled(t, 7911)
	sick := true
	d := &sickDisk{Simulator: f.disk}
	d.sick = func(op, name string) bool {
		sick = sick && !strings.HasSuffix(name, "/INTENT")
		return sick && op == "read" && strings.HasSuffix(name, "/ROOT")
	}
	if err := f.tryOpen(d, nil); err != nil {
		t.Fatal(err)
	}
	before := string(f.readFile(f.gated() + "/ROOT"))
	if done, err := f.r.FinishResync(f.ctx, nil); done || !errors.Is(err, receiver.ErrStagingBlocked) {
		t.Fatal(done, err)
	}
	if string(f.readFile(f.gated()+"/ROOT")) != before {
		t.Fatal("the pointer changed")
	}
	if done, err := f.r.FinishResync(f.ctx, nil); !done || err != nil {
		t.Fatal(done, err)
	}
	f.replay(next)
	f.crash()
}

// The pointer is bad, and the stage that is gone is the newer one. The older one does not replace it.
func TestABadPointerIsNotReplacedByAnOlderStage(t *testing.T) {
	t.Parallel()
	f, _, next, _ := halfInstalled(t, 7912)
	raw := f.flip(f.gated() + "/ROOT")
	intent := f.stageDir(next) + "/INTENT"
	if err := errors.Join(f.disk.Unlink(f.ctx, intent), f.disk.SyncDir(f.ctx, path.Dir(intent))); err != nil {
		t.Fatal(err)
	}
	f.mustOpen()
	if done, err := f.r.FinishResync(f.ctx, nil); done || !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(done, err)
	}
	if string(f.readFile(f.gated()+"/ROOT")) != string(raw) {
		t.Fatal("the pointer changed")
	}
}

// The sync behind the move of a damaged copy fails, the install is asked again, and then the power
// goes. The damaged copy is still there.
func TestAMovedCopyIsDurableBehindAFailedSync(t *testing.T) {
	t.Parallel()
	f, p, s, bad := badCopy(t, 7913)
	failed := false
	d := &sickDisk{Simulator: f.disk}
	d.sick = func(op, name string) bool {
		if failed || op != "syncdir" || name != "replica-v3/divergent-evidence" {
			return false
		}
		_, err := f.disk.Stat(f.ctx, copyDir(s, true))
		failed = err == nil
		return failed
	}
	if err := f.tryOpen(d, nil); err != nil {
		t.Fatal(err)
	}
	_, good := f.holders(p, -1)
	if _, err := f.r.AdvanceResync(f.ctx, f.resync(p, good)); err == nil || !failed {
		t.Fatal("no failure", err)
	}
	if _, err := f.r.AdvanceResync(f.ctx, f.resync(p, good)); err != nil {
		t.Fatal(err)
	}
	f.disk.Crash()
	f.mustOpen()
	f.copyAside(s, bad)
	f.replay(p)
}
