//go:build linux

package daemoncli

// The review of T15, the cold start: a C that lives, a crash behind each step of the first attempt with an A that comes back
// meanwhile, two commands at once, an end of an own journal that the stop of the guest cut off, and the advice behind the close.
// A test with Shows in its name passes while its finding is there, and the cure turns it round (docs/reviews/REVIEW-ad5-t15.md).

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// deadDisk is the disk under the logs of a controller. It takes no name any more from the record of one step on, before that record has its
// own (or behind it): as if the guest had gone down there.
type deadDisk struct {
	participant.Root
	step   string
	kind   uint8
	behind bool
	dead   *atomic.Bool
}

var errDeadDisk = errors.New("the guest is down")

func (d *deadDisk) Rename(ctx context.Context, from, to string) error {
	if d.dead.Load() {
		return errDeadDisk
	}
	hit := false
	if strings.HasPrefix(to, "transition-v1/") {
		if f, err := d.Open(ctx, from, os.O_RDONLY, 0); err == nil {
			raw := make([]byte, transition.MaxRecordBytes)
			n, _ := f.ReadAt(ctx, raw, 0)
			_ = f.Close()
			if r, err := transition.Decode(raw[:n]); err == nil && r.Step != 0 {
				hit = stepName(r.Step) == d.step && r.Type == d.kind
			}
		}
	}
	if hit && !d.behind {
		d.dead.Store(true)
		return errDeadDisk
	}
	err := d.Root.Rename(ctx, from, to)
	if hit {
		d.dead.Store(true)
		<-ctx.Done() // else the step goes on, and I4 may commit
		return errDeadDisk
	}
	return err
}

// risesWith is rises with other options.
func (l *coldLab) risesWith(m int, n byte, opts serveOptions) {
	l.t.Helper()
	l.mu.Lock()
	l.rig.Boot(l.node(m), n, true)
	l.mu.Unlock()
	l.boots(m, l.configs[m].AllOriginTakeoverGuestLaunch)
	l.p.ontoCopy(m)
	l.startOne(m, opts)
	l.p.lives[m] = append(l.p.lives[m], launchOf(l.serves[m]))
}

func (l *coldLab) allDown() {
	l.t.Helper()
	for _, m := range []int{0, 1, 2} {
		l.goesDown(m)
	}
	l.p.ends()
}

// goesThroughIt approves what the status asks for, until the attempt is over.
func (l *coldLab) goesThroughIt(attempt string) *admin.TakeoverController {
	l.t.Helper()
	done := map[int]bool{}
	c := l.comesTo(l.at, "the end or an approval", func(c *admin.TakeoverController) bool {
		if a := c.Approval; a != nil && !done[int(a.Number)] {
			done[int(a.Number)] = true
			l.approves(a, attempt)
		}
		return c.Over && !c.Runs || c.Step == "V1" || len(c.Step) == 2 && strings.Contains("SLMI", c.Step[:1])
	})
	if !c.Over {
		c = l.isOver()
	}
	return c
}

// Only B was started again. A and C run in the launches that the authority names, and C has a client that writes. The cold start at C or at
// B makes a pair with the C that lives: A's guest is stopped first, and every write that C was told of is there.
func TestReviewT15BesideACThatLives(t *testing.T) {
	for _, at := range []int{2, 1} {
		t.Run(itoa(at), func(t *testing.T) {
			l := newColdLab(t)
			l.goesDown(1)
			l.rises(1, 41)
			l.joined2(1)
			l.leads(at)
			attempt := l.cold(at)
			if c := l.goesThroughIt(attempt); c.State != "FINISHED" {
				t.Fatalf("%+v", c)
			}
			l.p.ends()
			l.nowStops(1, 1, 0)
			l.servesAgain()
		})
	}
}

// Everything goes down once more behind each step of a cold start. A ran in the first one and stays down in the second. Up to the commit the
// next cold start finishes. Behind it, and before the first write of the successor, nothing helps, as part 21 says.
func TestReviewT15DownBehindEachStep(t *testing.T) {
	for _, x := range []struct {
		step   string
		kind   uint8
		behind bool
		closed bool
	}{
		{"D2", transition.TypeComplete, false, false}, {"C1", transition.TypeComplete, false, false}, {"C2", transition.TypeComplete, true, false},
		{"C4", transition.TypeComplete, true, false}, {"S2", transition.TypeComplete, false, false}, {"L2", transition.TypeComplete, true, false}, {"M3", transition.TypeComplete, false, false},
		{"I2", transition.TypeComplete, false, false}, {"I3", transition.TypeComplete, true, false}, {"I4", transition.TypeIntent, true, false}, {"I4", transition.TypeComplete, false, true},
	} {
		name := x.step + "-" + itoa(int(x.kind))
		t.Run(name, func(t *testing.T) {
			l := newColdLab(t)
			l.allDown()
			dead, opts := new(atomic.Bool), l.opts()
			opts.takeoverSeams.disk = func(r participant.Root) participant.Root {
				return &deadDisk{Root: r, step: x.step, kind: x.kind, behind: x.behind, dead: dead}
			}
			l.rises(0, 40)
			l.rises(1, 41)
			l.risesWith(2, 42, opts)
			l.settled(0, 1, 2)
			first := l.cold(2)
			done := map[int]bool{}
			for end := time.Now().Add(5 * time.Minute); !dead.Load(); time.Sleep(5 * time.Millisecond) { // the race detector makes a look long
				if c := l.controller(2); c.Approval != nil && !done[int(c.Approval.Number)] {
					done[int(c.Approval.Number)] = true
					l.approves(c.Approval, first)
				}
				if time.Now().After(end) {
					t.Fatalf("it never came to %s: %+v", name, l.controller(2))
				}
			}
			l.noneServes(1, 2)
			for _, m := range []int{0, 1, 2} {
				l.stopOne(m)
				if l.rig.Guest(l.node(m)).Running {
					l.isRecorded(m)
				}
			}
			l.rises(1, 51)
			l.rises(2, 52)
			if x.closed {
				l.behindTheCommit()
				return
			}
			l.joined2(1, 2)
			second := l.cold(2, "--supersede", first)
			if c := l.goesThroughIt(second); c.State != "FINISHED" || c.Attempt != second {
				t.Fatalf("%+v", c)
			}
			l.servesAgain()
		})
	}
}

// behindTheCommit: B and C were started again between the commit of the successor and its first write. They come up under it, and no cold
// start of it begins: neither disk has what it began with, nor a frame of its epoch, which looks like a disk that lost them.
func (l *coldLab) behindTheCommit() {
	l.t.Helper()
	again := &coldAgain{coldLab: l}
	l.p.await("daemon 2 under the successor", func() (ok bool) {
		_, again.second, ok = l.serves[2].node.Replication().InstalledAuthority()
		return ok
	})
	again.settled2(1, 2)
	l.lost = l.node(1)
	var blocks []string
	l.p.await("what the disk of C lacks", func() bool {
		blocks = planNamesOf(l.plan(2, again.named2()...).Blocks)
		return slices.Contains(blocks, takeover.BlockNoBase)
	})
	if r, _, err := l.give(2, "takeover-start", append(again.named2(), "--cold")...); err == nil {
		l.t.Fatalf("%+v", r)
	}
	if r, _, err := l.give(2, "takeover-base", "--volume", l.configs[2].VolumeID); err == nil {
		l.t.Fatalf("%+v", r)
	}
	l.noneServes(1, 2)
	l.t.Logf("closed for good: %v", blocks)
}

// joined2 is joined, also for a node that nothing closed yet.
func (l *coldLab) joined2(nodes ...int) {
	l.t.Helper()
	for _, m := range nodes {
		l.p.await("the join record of daemon "+itoa(m), func() bool {
			h := l.serves[m].node.AdminNotInstalled()
			if h == nil {
				return true
			}
			for _, a := range h.Also {
				if a.Reason == normalnode.HeldJoin {
					return false
				}
			}
			return h.Reason != normalnode.HeldJoin
		})
	}
}

// Two people give the command at the same time, at B's node and at C's. One attempt gets the volume, and it finishes.
func TestReviewT15TwoCommandsAtOnce(t *testing.T) {
	l := newColdLab(t)
	l.allDown()
	l.rises(1, 41)
	l.rises(2, 42)
	l.settled(1, 2)
	var got [3]string
	t.Run("both", func(t *testing.T) {
		for _, m := range []int{1, 2} {
			t.Run(itoa(m), func(t *testing.T) {
				t.Parallel()
				r, _, err := l.give(m, "takeover-start", append(l.named(), "--cold")...)
				t.Logf("%d: %q %+v %v", m, r.Attempt, r.Refused, err)
				got[m] = r.Attempt
			})
		}
	})
	if got[1] == "" && got[2] == "" {
		t.Skip("both were refused for the moment, which is safe")
	}
	owner := ""
	l.p.await("a reservation", func() bool { owner = l.reserved(2); return owner != "" })
	at := 1
	if owner == got[2] {
		at = 2
	}
	l.leads(at)
	if c := l.goesThroughIt(owner); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	if other := got[3-at]; other != "" {
		if c := l.controller(3 - at); c != nil && c.State == "FINISHED" {
			t.Fatalf("two attempts finished: %+v", c)
		}
	}
	l.servesAgain()
}

// A guest that the broker stops ends in the middle of a write: the file of the next frame of C's own journal is there, and its bytes never
// came to the disk. That is how a cold start begins, and the volume has to come back.
func TestReviewT15ShowsAnOwnEndThatIsCutStopsIt(t *testing.T) {
	l := newColdLab(t)
	l.allDown()
	own := filepath.Join(l.configs[2].ControlDir, "normal-journal", "origin-v3")
	last := ""
	if err := filepath.WalkDir(own, func(name string, d os.DirEntry, err error) error {
		if err == nil && filepath.Ext(name) == ".hfsn" && strings.Contains(name, l.configs[2].NodeID) {
			last = max(last, name)
		}
		return err
	}); err != nil || last == "" {
		t.Fatal(last, err)
	}
	var n int
	if _, err := fmt.Sscanf(strings.TrimLeft(filepath.Base(last)[1:], "0"), "%d.hfsn", &n); err != nil {
		t.Fatal(err)
	}
	next := filepath.Join(filepath.Dir(last), fmt.Sprintf("s%020d.hfsn", n+1))
	// The daemon of the lab ended cleanly. One whose guest was stopped leaves no note of its ends.
	if err := errors.Join(os.WriteFile(next, nil, 0o600), os.Remove(filepath.Join(l.configs[2].ControlDir, endsFile))); err != nil {
		t.Fatal(err)
	}
	l.rises(1, 41)
	l.rises(2, 42)
	var r admin.TakeoverReply
	for range 100 {
		var err error
		if r, _, err = l.give(2, "takeover-start", append(l.named(), "--cold")...); err == nil {
			l.leads(2)
			t.Fatal("it is cured: turn this test round, to the end of the attempt and every acknowledged write")
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Logf("no way on, C is %s: %+v", l.configs[2].NodeID, r.Refused)
}

// Behind the close of an attempt a command that comes before the join record of the new launch is refused. It passes by itself, so the
// refusal may not say that only a successor helps.
func TestReviewT15TheAdviceBeforeTheJoinRecord(t *testing.T) {
	l := newColdLab(t)
	l.allDown()
	l.rises(1, 41)
	l.rises(2, 42)
	l.settled(1, 2)
	first := l.cold(2)
	l.comesTo(2, "C3", func(c *admin.TakeoverController) bool { return c.Approval != nil })
	l.goesDown(2)
	l.goesDown(1)
	l.rises(2, 43) // B is still down, so nobody has the record
	l.rises(1, 44)
	seen := false
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		r, _, err := l.give(2, "takeover-start", append(l.named(), "--cold", "--supersede", first)...)
		if err == nil {
			if !seen {
				t.Skip("the record was there before the first command that came so far")
			}
			return
		}
		for _, line := range r.Refused {
			if line.Name == normalnode.BlockNotInstalled {
				seen = true
				if !strings.Contains(line.Needs, "passes by itself") {
					t.Errorf("a wait of moments is told as: %s | %s", line.Reason, line.Needs)
				}
			}
		}
	}
	t.Fatal("no command came through")
}

// A's guest starts again behind the close, as its host does by itself. Its daemon gets no join record any more (JOINS_CLOSED), and C3 finds
// the guest in a launch that no record names. The end of that one is what it needs then: a stop that a person approves, or one that the
// broker recorded already. The review showed here that neither helped (finding 4).
func TestReviewT15AIsBack(t *testing.T) {
	for _, x := range []struct{ cold, recorded bool }{{true, false}, {true, true}, {false, false}, {false, true}} {
		t.Run(fmt.Sprintf("cold=%t,recorded=%t", x.cold, x.recorded), func(t *testing.T) {
			l := newColdLab(t)
			l.goesDown(0)
			if x.cold {
				l.goesDown(1)
				l.goesDown(2)
				l.rises(1, 41)
				l.rises(2, 42)
				l.settled(1, 2)
			}
			l.p.ends()
			attempt := ""
			if x.cold {
				attempt = l.cold(2)
			} else {
				attempt = l.begins(2)
			}
			l.comesTo(2, "C3", func(c *admin.TakeoverController) bool { return c.Approval != nil })
			l.returns(0)
			l.theRun(attempt)
			c := l.comesTo(2, "the stop of that guest", func(c *admin.TakeoverController) bool { return c.Approval != nil && c.Approval.Stop })
			if c.Approval.Launch != l.rig.Guest(l.node(0)).Target.Launch.Launch.String() || !strings.Contains(c.Detail, "which no join record names") {
				t.Fatalf("%+v %+v", c, c.Approval)
			}
			l.noneServes(1, 2)
			if x.recorded {
				l.goesDown(0)
			} else {
				l.nowStops(1)
				l.approves(c.Approval, attempt)
			}
			if c := l.isOver(); c.State != "FINISHED" || c.Attempt != attempt {
				t.Fatalf("%+v", c)
			}
			l.nowStops(2)
			l.servesAgain()
		})
	}
}

// The same without a cold start: the guest of C goes down behind the close of the first attempt, and B lives on.
func TestReviewT15BesideABThatLives(t *testing.T) {
	l := newColdLab(t)
	l.goesDown(0)
	first := l.begins(2)
	l.comesTo(2, "C3", func(c *admin.TakeoverController) bool { return c.Approval != nil })
	l.goesDown(2)
	l.p.ends()
	l.rises(2, 42)
	second := ""
	l.p.await("the start", func() bool {
		r, _, err := l.give(2, "takeover-start", append(l.named(), "--supersede", first)...)
		second = r.Attempt
		return err == nil
	})
	if c := l.goesThroughIt(second); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	l.servesAgain()
}
