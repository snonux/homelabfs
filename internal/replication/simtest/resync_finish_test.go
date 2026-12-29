package simtest

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

func (f *resyncFixture) finishResync() bool {
	f.t.Helper()
	done, err := f.r.FinishResync(f.ctx, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	return done
}

// stopAnchored drives p until its first copy has the anchor, and no further.
func (f *resyncFixture) stopAnchored(p *pinned) {
	f.t.Helper()
	_, good := f.holders(p, -1)
	rs := f.resync(p, good)
	rs.Failpoint = func(at string) error {
		if strings.HasPrefix(at, "copy:") && strings.HasSuffix(at, ":anchor") {
			return errCrash
		}
		return nil
	}
	if _, err := f.r.AdvanceResync(f.ctx, rs); !errors.Is(err, errCrash) {
		f.t.Fatalf("no copy was anchored: %v", err)
	}
}

// An install ends after its first changed copy. No holder is left and nobody names the policy
// any more: the stage of the INTENT is finished from the disk, also behind a crash.
func TestAnUnfinishedInstallEndsFromTheDisk(t *testing.T) {
	t.Parallel()
	for _, crash := range []bool{false, true} {
		f := newResyncFixture(t, 7841, vfs.Lose)
		p := f.behind()
		if f.finishResync() {
			t.Fatal("something was finished on a disk without a stage")
		}
		f.stopAnchored(p)
		if crash {
			f.crash()
		}
		if !f.finishResync() {
			t.Fatal("the gated copy was left")
		}
		if f.finishResync() {
			t.Fatal("finished twice")
		}
		f.replay(p)
	}
}

// Before the first copy changes nothing hangs on the stage, so nothing goes on without a policy.
func TestAStageWithoutAChangedCopyIsNotFinished(t *testing.T) {
	t.Parallel()
	f := newResyncFixture(t, 7842, vfs.Lose)
	p := f.behind()
	f.stopAt(p, "root/baseline")
	if f.finishResync() {
		t.Fatal("a stage was installed that no copy waits for")
	}
	f.finish(p)
	f.replay(p)
}

// A damaged part of the stage ends it with a reason. The copies stay as they are.
func TestADamagedStageIsNotFinished(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"/STAGED", "/manifest", "/baseline.chunks", "/baseline/00000000000000000000.chunk", "/INTENT"} {
		f := newResyncFixture(t, 7843, vfs.Lose)
		p := f.behind()
		f.stopAnchored(p)
		f.crash()
		raw := f.readFile(f.stageDir(p) + name)
		raw[len(raw)-1] ^= 1
		f.put(f.stageDir(p)+name, raw)
		done, err := f.r.FinishResync(f.ctx, nil)
		if done || err == nil {
			t.Fatalf("%s: %v %v", name, done, err)
		}
		if _, err := f.disk.Stat(f.ctx, f.gated()+"/ROOT"); err == nil {
			t.Fatalf("%s: the root pointer was published", name)
		}
	}
}

// The node installed another authority without any promise: Permitted still says yes, and the
// install stops before the first copy. What the receiver writes is not concerned.
func TestAnotherAuthorityStopsAnInstallBeforeItsFirstCopy(t *testing.T) {
	t.Parallel()
	f := newResyncFixture(t, 7844, vfs.Lose)
	p := f.behind()
	f.snapshot()
	current := true
	own, err := segment.OpenRollingOriginSource(f.ctx, f.disk, f.w.Stream(NodeB), segment.OriginLimits{})
	if err != nil {
		t.Fatal(err)
	}
	f.r, err = receiver.Open(f.ctx, receiver.Config{Backend: f.disk, Self: f.w.Launch(NodeB), Authority: f.w.Authority, Volume: f.w.volume,
		Own: own, OwnStream: f.w.Stream(NodeB), CopyLimits: f.limit, Interval: 1,
		Permitted: func() bool { return true }, MayInstall: func() bool { return current }})
	if err != nil {
		t.Fatal(err)
	}
	_, good := f.holders(p, -1)
	rs := f.resync(p, good)
	rs.Failpoint = func(at string) error {
		if at == "root/baseline" {
			current = false
		}
		if strings.HasPrefix(at, "copy:") {
			t.Errorf("a copy was changed at %s", at)
		}
		return nil
	}
	if _, err := f.r.AdvanceResync(f.ctx, rs); !errors.Is(err, receiver.ErrNotPermitted) {
		t.Fatal(err)
	}
	if err := f.r.Flush(f.ctx); err != nil {
		t.Fatalf("the last checkpoints of the round: %v", err)
	}
	f.checkPreInstall(p)
}
