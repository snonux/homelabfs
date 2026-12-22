//go:build linux

package nodemount

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"testing"
	"testing/synctest"
	"time"
)

// The tests of what a Wait claims: how many attempts there were, whether an
// overrun is proven, and what is reported when.

func (r *rig) lateUntil(d time.Duration) {
	r.set(func() { r.alive = []superblock{{netip.MustParseAddr("10.9.0.1"), port}} })
	if d > 0 {
		time.AfterFunc(d, func() { r.set(func() { r.alive = nil }) })
	}
}

// A driver that dies between the record and the child leaves an attempt that
// nobody knows to have run. It must not turn the real first one into a retry.
func TestAttemptWithoutAKnownChildIsNoDefect(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		r.serve(AnswerServing, "inc2/1", StopClean)
		r.umounts = []step{{dieBefore: true}}
		r.dies(1, 0)
		if w := r.last(); w.Attempts != 1 || !w.Starting {
			t.Fatalf("the attempt was not announced: %+v", w)
		}
		if _, err := r.unmount(1); err != nil {
			t.Fatal(err)
		}
		if w := r.last(); r.umountCount() != 1 || w.Attempts != 1 || w.Unconfirmed != 1 || w.Starting || w.Defect != "" {
			t.Fatalf("%d umounts, wait %+v", r.umountCount(), w)
		}
	})
}

// The same crash after the child exists. What the next driver can prove counts:
// a child it still finds has run, and so has one that freed the target.
func TestAttemptWhoseDriverDiedAfterItsStart(t *testing.T) {
	for name, c := range map[string]struct {
		first                 step
		attempts, unconfirmed int
		defect                bool
	}{
		"found running, busy": {step{code: 16, out: busyText, took: 2 * time.Second}, 2, 0, true},
		"ended unseen, busy":  {step{code: 16, out: busyText}, 1, 1, false},
		"ended unseen, freed": {step{}, 1, 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			bubble(t, func(t *testing.T, r *rig) {
				r.stage(1)
				r.serve(AnswerServing, "inc2/1", StopClean)
				c.first.dieAfter = true
				r.umounts = []step{c.first}
				r.dies(1, time.Second)
				if _, err := r.unmount(1); err != nil {
					t.Fatal(err)
				}
				w := r.last()
				if w.Attempts != c.attempts || w.Unconfirmed != c.unconfirmed || w.Starting || (w.Defect != "") != c.defect {
					t.Fatalf("wait %+v", w)
				}
			})
		})
	}
}

// A child that a driver saw start stays an attempt, also if none saw it end.
func TestConfirmedAttemptThatFailedUnseenIsADefect(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		r.serve(AnswerServing, "inc2/1", StopClean)
		r.umounts = []step{{code: 16, out: busyText, took: 2 * time.Second}}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		_, err := r.m.Unmount(ctx, stagePath, stageID(1))
		wantReason(t, err, CodeDeadline, "umount-running")
		if r.last().Starting {
			t.Fatal("the start was not confirmed")
		}
		time.Sleep(3 * time.Second)
		r.restart()
		if _, err := r.unmount(1); err != nil {
			t.Fatal(err)
		}
		if w := r.last(); w.Attempts != 2 || w.Unconfirmed != 0 || w.Defect == "" {
			t.Fatalf("wait %+v", w)
		}
	})
}

func TestChildThatCannotStartIsNoAttempt(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		r.serve(AnswerServing, "inc2/1", StopClean)
		r.umounts = []step{{fail: errors.New("no memory")}}
		_, err := r.unmount(1)
		wantReason(t, err, CodeInternal, "umount-not-started")
		if w := r.last(); w.Attempts != 0 || w.Starting {
			t.Fatalf("wait %+v", w)
		}
		if _, err := r.unmount(1); err != nil {
			t.Fatal(err)
		}
		if w := r.last(); w.Attempts != 1 || w.Unconfirmed != 0 || w.Defect != "" {
			t.Fatalf("wait %+v", w)
		}
	})
}

func TestGuestRebootAfterAnUnconfirmedAttempt(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		r.umounts = []step{{dieBefore: true}}
		r.boot = "boot-1"
		func() {
			defer func() { _ = recover() }()
			_, _ = r.unmount(1)
		}()
		r.boot, r.table = "boot-2", nil
		r.restart()
		if w := r.last(); w.Outcome != OutcomeRebooted || w.Starting || w.Attempts != 0 || w.Unconfirmed != 1 {
			t.Fatalf("wait %+v", w)
		}
	})
}

// Time in which nobody tried says nothing about the kernel, whether the driver
// was down or no call came. The overrun stays, marked as not proven.
func TestOverrunWithoutADriverIsNotProven(t *testing.T) {
	for _, restart := range []bool{true, false} {
		bubble(t, func(t *testing.T, r *rig) {
			r.stage(1)
			r.serve(AnswerServing, "inc2/1", StopKilled)
			r.umounts = busySteps(1)
			ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
			defer cancel()
			_, err := r.m.Unmount(ctx, stagePath, stageID(1))
			wantReason(t, err, CodeDeadline, "umount-retrying")
			time.Sleep(20 * time.Second)
			if restart {
				r.restart()
			}
			if _, err := r.unmount(1); err != nil {
				t.Fatal(err)
			}
			w := r.last()
			if !w.Overrun || !w.OverrunUnproven || w.UpperBound || w.Attempts != 2 || w.Unattended < 19*time.Second || w.Unattended > 20*time.Second {
				t.Fatalf("wait %+v", w)
			}
		})
	}
}

// A driver restart alone does not excuse an overrun that was seen.
func TestProvenOverruns(t *testing.T) {
	short := func(t *testing.T, r *rig) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		_, err := r.m.Unmount(ctx, stagePath, stageID(1))
		wantReason(t, err, CodeDeadline, "umount-running")
	}
	for name, c := range map[string]struct {
		umounts []step
		run     func(*testing.T, *rig)
	}{
		"slow last attempt": {append(busySteps(15), step{took: 3 * time.Second}), func(*testing.T, *rig) {}},
		"slow attempts": {[]step{{code: 16, out: busyText, took: 8 * time.Second}, {code: 16, out: busyText, took: 5 * time.Second}, {took: 4 * time.Second}},
			func(*testing.T, *rig) {}},
		"one child, adopted": {[]step{{took: 18 * time.Second}}, func(t *testing.T, r *rig) {
			short(t, r)
			time.Sleep(4 * time.Second)
			r.restart()
		}},
		"blocked": {[]step{{took: 40 * time.Second}}, func(t *testing.T, r *rig) {
			_, err := r.unmount(1)
			wantReason(t, err, CodeDeadline, "umount-running")
			if w := r.last(); !w.Overrun || w.OverrunUnproven {
				t.Fatalf("wait %+v", w)
			}
			time.Sleep(20 * time.Second)
		}},
		"still busy after a pause": {busySteps(2), func(t *testing.T, r *rig) {
			ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
			defer cancel()
			_, err := r.m.Unmount(ctx, stagePath, stageID(1))
			wantReason(t, err, CodeDeadline, "umount-retrying")
			time.Sleep(20 * time.Second)
			_, err = r.unmount(1)
			wantReason(t, err, CodeInternal, "umount-busy")
			time.Sleep(time.Hour)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			bubble(t, func(t *testing.T, r *rig) {
				r.stage(1)
				r.serve(AnswerServing, "inc2/1", StopKilled)
				r.umounts = c.umounts
				c.run(t, r)
				if _, err := r.unmount(1); err != nil {
					t.Fatal(err)
				}
				if w := r.last(); !w.Overrun || w.OverrunUnproven || w.UpperBound {
					t.Fatalf("wait %+v", w)
				}
			})
		})
	}
}

// An attempt that began late, after a pause, and has not returned yet proves
// nothing until it has itself used up a window.
func TestLateBlockedAttemptIsProvenOnlyByItsOwnTime(t *testing.T) {
	for _, c := range []struct {
		took     time.Duration
		unproven bool
	}{{3 * time.Second, true}, {30 * time.Second, false}} {
		bubble(t, func(t *testing.T, r *rig) {
			r.stage(1)
			r.serve(AnswerServing, "inc2/1", StopKilled)
			r.umounts = append(busySteps(1), step{took: c.took})
			call := func() error {
				ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
				defer cancel()
				_, err := r.m.Unmount(ctx, stagePath, stageID(1))
				return err
			}
			wantReason(t, call(), CodeDeadline, "umount-retrying")
			time.Sleep(20 * time.Second)
			wantReason(t, call(), CodeDeadline, "umount-running")
			if w := r.last(); w.Outcome != OutcomeBlocked || !w.Overrun || !w.OverrunUnproven {
				t.Fatalf("wait %+v", w)
			}
			time.Sleep(time.Minute)
			if _, err := r.unmount(1); err != nil {
				t.Fatal(err)
			}
			if w := r.last(); !w.Overrun || w.OverrunUnproven != c.unproven {
				t.Fatalf("took %v: wait %+v", c.took, w)
			}
		})
	}
}

// Nobody saw the end: the umount may have been quick.
func TestOverrunFromAnUpperBoundIsNotProven(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		r.serve(AnswerServing, "inc2/1", StopKilled)
		r.umounts = []step{{took: 2 * time.Second}}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		_, err := r.m.Unmount(ctx, stagePath, stageID(1))
		wantReason(t, err, CodeDeadline, "umount-running")
		time.Sleep(time.Minute)
		r.restart()
		if _, err := r.unmount(1); err != nil {
			t.Fatal(err)
		}
		if w := r.last(); !w.Overrun || !w.OverrunUnproven || !w.UpperBound {
			t.Fatalf("wait %+v", w)
		}
	})
}

// A driver that adopts the child sees it end.
func TestAdoptedChildIsNoUpperBound(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		r.umounts = []step{{took: 5 * time.Second}}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		_, err := r.m.Unmount(ctx, stagePath, stageID(1))
		wantReason(t, err, CodeDeadline, "umount-running")
		r.restart()
		time.Sleep(time.Minute)
		if _, err := r.unmount(1); err != nil {
			t.Fatal(err)
		}
		if w := r.last(); w.UpperBound || seconds(w.Done) != "5" {
			t.Fatalf("wait %+v", w)
		}
	})
}

// A fault is reported when it is known, not when the last page is written: after
// a guest reboot that never comes.
func TestFaultIsReportedWhileTheSuperblockLives(t *testing.T) {
	for name, c := range map[string]struct {
		stop     StopKind
		umounts  []step
		abnormal string
	}{
		"overrun": {StopKilled, append(busySteps(15), step{took: 3 * time.Second}), "umount-overrun"},
		"defect":  {StopClean, busySteps(1), ""},
	} {
		t.Run(name, func(t *testing.T) {
			bubble(t, func(t *testing.T, r *rig) {
				r.stage(1)
				r.serve(AnswerServing, "inc2/1", c.stop)
				r.umounts = c.umounts
				r.lateUntil(0)
				rec, err := r.unmount(1)
				wantReason(t, err, CodeUnavailable, "superblock-alive")
				if len(r.waits) != 1 || r.waits[0] != r.last() || r.waits[0].Done == 0 || r.waits[0].Gone != 0 {
					t.Fatalf("observed %+v", r.waits)
				}
				if rec.Abnormal() != c.abnormal {
					t.Fatalf("abnormal %q", rec.Abnormal())
				}
				_, err = r.unmount(1)
				wantReason(t, err, CodeUnavailable, "superblock-alive")
				if len(r.waits) != 1 {
					t.Fatalf("reported again: %+v", r.waits)
				}
				r.lateUntil(time.Second)
				rec, err = r.unmount(1)
				if err != nil || len(r.waits) != 2 || r.waits[1].Gone == 0 || rec.Abnormal() != "" {
					t.Fatalf("%v, observed %+v", err, r.waits)
				}
			})
		})
	}
}

// Once the target is free, the reason of the earlier failure is out of date.
func TestAbnormalNamesTheCurrentCause(t *testing.T) {
	for _, c := range []struct {
		authority, abnormal string
	}{{"inc1/1", ""}, {"inc2/1", "umount-overrun"}} {
		bubble(t, func(t *testing.T, r *rig) {
			r.stage(1)
			r.serve(AnswerServing, c.authority, StopKilled)
			r.umounts = busySteps(1000)
			rec, err := r.unmount(1)
			wantReason(t, err, CodeInternal, "umount-busy")
			if rec.Abnormal() != "umount-busy" {
				t.Fatalf("abnormal %q", rec.Abnormal())
			}
			r.umounts = nil
			r.lateUntil(0)
			rec, err = r.unmount(1)
			wantReason(t, err, CodeUnavailable, "superblock-alive")
			if rec.Abnormal() != c.abnormal {
				t.Fatalf("%s: abnormal %q with a free target", c.authority, rec.Abnormal())
			}
		})
	}
}

// The end of the superblock is a matter of the staged mount only.
func TestPublicationHasNoSuperblockTime(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		if _, err := r.m.Publish(t.Context(), podReq(1, 1)); err != nil {
			t.Fatal(err)
		}
		rec, err := r.m.Unmount(t.Context(), podPath, podID(1, 1))
		if err != nil || len(rec.Waits) != 1 || rec.Waits[0].Done == 0 || rec.Waits[0].Gone != 0 {
			t.Fatalf("%+v, %v", rec.Waits, err)
		}
	})
}

// An unmount refused for its live publications has not begun: the stage goes on.
func TestRefusedUnmountEndsNothing(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		if _, err := r.m.Publish(t.Context(), podReq(1, 1)); err != nil {
			t.Fatal(err)
		}
		_, err := r.unmount(1)
		wantReason(t, err, CodeRefused, "live-publications")
		if rec := r.stage(1); rec.Retiring || rec.Phase != PhaseMounted {
			t.Fatalf("%+v", rec)
		}
	})
}

// The mount child fails after the unmount was asked for: nothing is mounted, and
// the generation still ends.
func TestUnmountBehindAMountThatFails(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.mounting = []step{{code: 32, out: "mount.nfs: timed out", took: 40 * time.Second}}
		_, err := r.m.Stage(t.Context(), stageReq(1))
		wantReason(t, err, CodeDeadline, "mount-running")
		_, err = r.unmount(1)
		wantReason(t, err, CodeDeadline, "mount-running")
		time.Sleep(time.Minute)
		synctest.Wait()
		_, err = r.m.Stage(t.Context(), stageReq(1))
		wantReason(t, err, CodeUnavailable, "unmounting")
		if rec, err := r.unmount(1); err != nil || rec.Phase != PhaseUnmounted || r.umountCount() != 0 {
			t.Fatalf("%+v, %v", rec, err)
		}
	})
}

// The driver dies at each sync of an unmount after a clean stop. The umount works
// at the first try, so no crash point may show a second one or a defect.
func TestCrashAtEverySyncOfAnUnmount(t *testing.T) {
	real := fsync
	t.Cleanup(func() { fsync = real })
	points := 0
	for done := false; !done; points++ {
		fsync = real
		bubble(t, func(t *testing.T, r *rig) {
			r.stage(1)
			r.serve(AnswerServing, "inc2/1", StopClean)
			left := points
			fsync = func(f *os.File) error {
				if left == 0 {
					fsync = real
					panic(errDied)
				}
				left--
				return real(f)
			}
			func() {
				defer func() {
					if e := recover(); e != nil && e != errDied {
						panic(e)
					}
				}()
				if _, err := r.unmount(1); err != nil {
					t.Fatal(err)
				}
				done = true
			}()
			fsync = real
			time.Sleep(time.Second)
			r.restart()
			rec, err := r.unmount(1)
			if err != nil || rec.Phase != PhaseUnmounted || r.umountCount() != 1 {
				t.Fatalf("point %d: %d umounts, %+v, %v", points, r.umountCount(), rec, err)
			}
			if w := r.last(); w.Attempts != 1 || w.Unconfirmed > 1 || w.Starting || w.Defect != "" || w.Overrun {
				t.Fatalf("point %d: wait %+v", points, w)
			}
		})
	}
	if points != 13 { // six record writes of two syncs, and the run without a crash
		t.Fatalf("%d points", points)
	}
}

// A host that is a little slow to answer between two attempts is no pause.
func TestShortDelayIsNotUnattended(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		r.serve(AnswerServing, "inc2/1", StopKilled)
		r.umounts = busySteps(3)
		time.AfterFunc(500*time.Millisecond, func() { r.set(func() { r.onAsk = func() { time.Sleep(500 * time.Millisecond) } }) })
		if _, err := r.unmount(1); err != nil {
			t.Fatal(err)
		}
		if w := r.last(); w.Unattended != 0 || w.Done != 3500*time.Millisecond {
			t.Fatalf("wait %+v", w)
		}
	})
}

// An unmount that joined the mount child and then fails is an unmount like any
// other: unmounting, and abnormal once it gave up.
func TestBusyUnmountBehindAMount(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.mounting = []step{{took: 20 * time.Second}}
		_, err := r.m.Stage(t.Context(), stageReq(1))
		wantReason(t, err, CodeDeadline, "mount-running")
		r.umounts = busySteps(1)
		rec, err := r.unmount(1)
		wantReason(t, err, CodeInternal, "umount-busy")
		if rec.Phase != PhaseUnmounting || rec.Abnormal() != "umount-busy" {
			t.Fatalf("%+v", rec)
		}
	})
}
