//go:build linux

package nodemount

import (
	"context"
	"net/netip"
	"reflect"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// The umount command is "umount -i TARGET" on every path: first try, retries, a
// refused mount and a pod target. No -f, no -l, no other flag.
func TestUmountArgvIsPinned(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		if _, err := r.m.Publish(t.Context(), podReq(1, 1)); err != nil {
			t.Fatal(err)
		}
		if _, err := r.m.Unmount(t.Context(), podPath, podID(1, 1)); err != nil {
			t.Fatal(err)
		}
		r.serve(AnswerServing, "inc2/1", StopKilled)
		r.umounts = busySteps(2)
		if _, err := r.unmount(1); err != nil {
			t.Fatal(err)
		}
		r.mutate = func(e *mountEntry) { e.FSType = "nfs4" }
		if _, err := r.m.Stage(t.Context(), stageReq(2)); err == nil {
			t.Fatal("mismatch accepted")
		}
		var got [][]string
		for _, a := range r.argv {
			if a[0] != "/usr/bin/mount" {
				got = append(got, a)
			}
		}
		u := []string{"/usr/bin/umount", "-i", stagePath}
		if want := [][]string{{"/usr/bin/umount", "-i", podPath}, u, u, u, u}; !reflect.DeepEqual(got, want) {
			t.Fatalf("umount commands %q, want %q", got, want)
		}
	})
}

func TestBusyAfterServerRestartIsRetriedWithinTheWindow(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		r.serve(AnswerServing, "inc2/1", StopKilled)
		r.umounts = busySteps(3)
		rec, err := r.unmount(1)
		if err != nil || rec.Phase != PhaseUnmounted {
			t.Fatalf("%+v, %v", rec, err)
		}
		w := r.last()
		if w.Attempts != 4 || seconds(w.Done) != "3" || !w.Window || w.Stop != StopKilled || w.Overrun || w.Defect != "" || w.Outcome != OutcomeUnmounted {
			t.Fatalf("wait %+v", w)
		}
		if len(r.waits) != 1 || r.waits[0] != w {
			t.Fatalf("observed %+v", r.waits)
		}
	})
}

func TestWindowEndsAfter15SecondsAndIsNotReopened(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		r.serve(AnswerServing, "inc2/1", StopUnknown)
		r.umounts = busySteps(1000)
		rec, err := r.unmount(1)
		wantReason(t, err, CodeInternal, "umount-busy")
		n := r.umountCount()
		if n != 16 || r.at[n-1]-r.at[0] > 15*time.Second {
			t.Fatalf("%d attempts at %v", n, r.at)
		}
		if rec.Abnormal() != "umount-busy" || len(r.table) != 1 || !r.last().Overrun {
			t.Fatalf("record %+v, mounts %v", rec, r.table)
		}
		// A kubelet retry, then one after a driver restart: one attempt each.
		for i := range 2 {
			_, err = r.unmount(1)
			wantReason(t, err, CodeInternal, "umount-busy")
			if got := r.umountCount(); got != n+i+1 {
				t.Fatalf("call %d made %d attempts", i, got-n-i)
			}
			r.restart()
		}
		if len(r.waits) != 1 {
			t.Fatalf("give-up reported %d times", len(r.waits))
		}
		// Success later is complete; the overrun stays on record.
		r.umounts = nil
		if _, err = r.unmount(1); err != nil {
			t.Fatal(err)
		}
		if w := r.last(); w.Outcome != OutcomeUnmounted || !w.Overrun || seconds(w.GaveUp) != "15" || w.Attempts != 19 {
			t.Fatalf("wait %+v", w)
		}
	})
}

// A driver that stops inside the window gets only the rest of it.
func TestWindowSurvivesDriverRestart(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		r.serve(AnswerServing, "inc2/1", StopKilled)
		r.umounts = busySteps(1000)
		ctx, cancel := context.WithTimeout(t.Context(), 5500*time.Millisecond)
		defer cancel()
		_, err := r.m.Unmount(ctx, stagePath, stageID(1))
		wantReason(t, err, CodeDeadline, "umount-retrying")
		r.restart()
		time.Sleep(3 * time.Second)
		_, err = r.unmount(1)
		wantReason(t, err, CodeInternal, "umount-busy")
		if d := r.at[len(r.at)-1] - r.at[0]; d > 15*time.Second || d < 13*time.Second {
			t.Fatalf("last attempt %v after the first", d)
		}
		if rec, _ := r.m.Lookup(stagePath); len(rec.Waits) != 1 {
			t.Fatalf("waits %+v", rec.Waits)
		}
	})
}

// The window is on disk before the first attempt runs, so a crash during that
// attempt does not restart it either.
func TestWindowIsDurableBeforeTheFirstAttempt(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		r.serve(AnswerServing, "inc2/1", StopKilled)
		hold := make(chan struct{})
		r.umounts = append([]step{{code: 32, out: busyText, hold: hold}}, busySteps(1000)...)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		_, err := r.m.Unmount(ctx, stagePath, stageID(1))
		wantReason(t, err, CodeDeadline, "umount-running")
		close(hold)
		synctest.Wait()
		r.restart()
		time.Sleep(20 * time.Second)
		_, err = r.unmount(1)
		wantReason(t, err, CodeInternal, "umount-busy")
		if r.umountCount() != 2 {
			t.Fatalf("%d attempts, want the first and one more", r.umountCount())
		}
	})
}

// A short caller deadline during a slow attempt does not use up the window.
func TestShortDeadlineKeepsTheWindow(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		r.serve(AnswerServing, "inc2/1", StopKilled)
		r.umounts = append([]step{{code: 32, out: busyText, took: 2 * time.Second}}, busySteps(2)...)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		_, err := r.m.Unmount(ctx, stagePath, stageID(1))
		wantReason(t, err, CodeDeadline, "umount-running")
		if _, err := r.unmount(1); err != nil {
			t.Fatal(err)
		}
		if w := r.last(); w.Attempts != 4 || w.GaveUp != 0 {
			t.Fatalf("wait %+v", w)
		}
	})
}

func TestSecondServerRestartOpensOneMoreWindow(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		r.serve(AnswerServing, "inc2/1", StopKilled)
		r.umounts = busySteps(1000)
		_, err := r.unmount(1)
		wantReason(t, err, CodeInternal, "umount-busy")
		r.serve(AnswerRefusing, "inc3/1", StopKilled)
		r.umounts = busySteps(2)
		if _, err := r.unmount(1); err != nil {
			t.Fatal(err)
		}
		rec, _ := r.m.Lookup(stagePath)
		if len(rec.Waits) != 2 || rec.Waits[0].Outcome != OutcomeBusy || rec.Waits[1].Attempts != 3 {
			t.Fatalf("waits %+v", rec.Waits)
		}
	})
}

// An authority that comes back does not get a second window.
func TestReturnedAuthorityGetsNoWindow(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		for i, a := range []string{"inc2/1", "inc3/1", "inc2/1"} {
			r.serve(AnswerServing, a, StopKilled)
			r.umounts = busySteps(1000)
			before := r.umountCount()
			_, err := r.unmount(1)
			wantReason(t, err, CodeInternal, "umount-busy")
			if got, want := r.umountCount()-before, []int{16, 16, 1}[i]; got != want {
				t.Fatalf("%s (%d): %d attempts, want %d", a, i, got, want)
			}
		}
	})
}

func TestRestartInsideTheWindowIsRecorded(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		r.serve(AnswerServing, "inc2/1", StopKilled)
		r.umounts = busySteps(4)
		time.AfterFunc(1500*time.Millisecond, func() { r.serve(AnswerServing, "inc3/1", StopKilled) })
		if _, err := r.unmount(1); err != nil {
			t.Fatal(err)
		}
		if len(r.waits) != 2 || r.waits[0].Outcome != OutcomeSuperseded || r.waits[0].Attempts != 2 || r.waits[1].Attempts != 3 {
			t.Fatalf("waits %+v", r.waits)
		}
	})
}

func TestBusyWithoutServerRestartIsOneAttemptPerCall(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		r.umounts = busySteps(2)
		for i := range 2 {
			_, err := r.unmount(1)
			wantReason(t, err, CodeInternal, "umount-busy")
			if r.umountCount() != i+1 {
				t.Fatalf("%d attempts after call %d", r.umountCount(), i+1)
			}
		}
		time.Sleep(time.Minute)
		if _, err := r.unmount(1); err != nil {
			t.Fatal(err)
		}
		if w := r.last(); w.Window || w.Overrun || w.Attempts != 3 {
			t.Fatalf("wait %+v", w)
		}
	})
}

func TestOtherFailureIsNotRetried(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		r.serve(AnswerServing, "inc2/1", StopKilled)
		r.umounts = []step{{code: 32, out: "umount: /x: must be superuser to unmount."}}
		_, err := r.unmount(1)
		wantReason(t, err, CodeInternal, "umount-failed")
		if r.umountCount() != 1 {
			t.Fatalf("%d attempts", r.umountCount())
		}
	})
}

// Rule 6: a umount that does not return is joined, never killed or doubled,
// by the same driver, by calls at the same time and after a restart.
func TestBlockedUmountIsJoined(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		hold := make(chan struct{})
		r.umounts = []step{{hold: hold}}
		var wg sync.WaitGroup
		for range 3 {
			wg.Go(func() {
				start := time.Now()
				_, err := r.unmount(1)
				var e *Error
				if e, _ = err.(*Error); e == nil || e.Code != CodeDeadline {
					t.Errorf("error %v", err)
				}
				if d := time.Since(start); d > 30*time.Second {
					t.Errorf("call took %v", d)
				}
			})
		}
		wg.Wait()
		if w := r.last(); w.Outcome != OutcomeBlocked || seconds(w.GaveUp) != "15" {
			t.Fatalf("wait %+v", w)
		}
		r.restart()
		_, err := r.unmount(1)
		wantReason(t, err, CodeDeadline, "umount-running")
		if r.umountCount() != 1 || len(r.running) != 1 {
			t.Fatalf("%d umounts started, %d running", r.umountCount(), len(r.running))
		}
		close(hold)
		if _, err := r.unmount(1); err != nil {
			t.Fatal(err)
		}
		if r.umountCount() != 1 || r.last().Outcome != OutcomeUnmounted {
			t.Fatalf("%d umounts, wait %+v", r.umountCount(), r.last())
		}
	})
}

// The time of a late success is when the child ended, not when a call came.
func TestLateSuccessIsTimedByTheChild(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		r.umounts = []step{{took: 20 * time.Second}}
		_, err := r.unmount(1)
		wantReason(t, err, CodeDeadline, "umount-running")
		time.Sleep(time.Hour)
		if _, err := r.unmount(1); err != nil {
			t.Fatal(err)
		}
		if w := r.last(); seconds(w.Done) != "20" || w.UpperBound {
			t.Fatalf("wait %+v", w)
		}
	})
}

// The umount worked, then the driver died before it could say so.
func TestUmountThatEndedWithoutADriver(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		r.umounts = []step{{took: 2 * time.Second}}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		_, err := r.m.Unmount(ctx, stagePath, stageID(1))
		wantReason(t, err, CodeDeadline, "umount-running")
		time.Sleep(5 * time.Second)
		r.restart()
		if _, err := r.unmount(1); err != nil {
			t.Fatal(err)
		}
		if w := r.last(); r.umountCount() != 1 || !w.UpperBound || w.Outcome != OutcomeUnmounted {
			t.Fatalf("%d umounts, wait %+v", r.umountCount(), w)
		}
	})
}

// Rule 2: nothing is tried while the export would let a umount block.
func TestNoUmountAgainstASilentExport(t *testing.T) {
	for _, a := range []Answer{AnswerWaiting, "", "other"} {
		bubble(t, func(t *testing.T, r *rig) {
			r.stage(1)
			r.serve(a, "inc2/1", StopKilled)
			_, err := r.unmount(1)
			wantReason(t, err, CodeUnavailable, "not-answering")
			r.stateErr = context.DeadlineExceeded
			_, err = r.unmount(1)
			wantReason(t, err, CodeUnavailable, "export-unknown")
			if r.umountCount() != 0 {
				t.Fatalf("answer %q: %d attempts", a, r.umountCount())
			}
			r.stateErr = nil
			r.serve(AnswerRefusing, "inc2/1", StopKilled)
			if _, err := r.unmount(1); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestZeroWaitIsRecorded(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		r.table = nil // somebody else unmounted it
		if _, err := r.unmount(1); err != nil {
			t.Fatal(err)
		}
		if w := r.last(); w.Attempts != 0 || w.Done != 0 || w.Outcome != OutcomeUnmounted || len(r.waits) != 1 {
			t.Fatalf("wait %+v, observed %d", w, len(r.waits))
		}
	})
}

func TestRetryAfterCleanStopIsADefect(t *testing.T) {
	for _, busy := range []int{0, 1, 1000} {
		bubble(t, func(t *testing.T, r *rig) {
			r.stage(1)
			r.serve(AnswerServing, "inc2/1", StopClean)
			r.umounts = busySteps(busy)
			_, _ = r.unmount(1)
			if got := r.last().Defect != ""; got != (busy > 0) {
				t.Fatalf("%d busy answers: defect %q", busy, r.last().Defect)
			}
		})
	}
}

// Success needs every mount namespace of the guest, not only the own one.
func TestMountInAnotherNamespaceBlocksSuccess(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		copied := r.table[0]
		copied.Target = "/host" + stagePath
		view2 := copied
		view2.SBOptions = []string{"rw", "port=20491"} // another view of the same host
		r.other = []mountEntry{view2, copied}
		rec, err := r.unmount(1)
		wantReason(t, err, CodeUnavailable, "mounted-elsewhere")
		if rec.Phase != PhaseUnmounting || r.umountCount() != 1 {
			t.Fatalf("%+v", rec)
		}
		r.other = []mountEntry{view2}
		if _, err := r.unmount(1); err != nil {
			t.Fatal(err)
		}
		if r.umountCount() != 1 {
			t.Fatal("unmounted twice")
		}
	})
}

// A umount can return while the kernel still has dirty pages of the mount: the
// superblock lives on and sends WRITEs later (seen on Linux 6.8). Until it is
// gone the unmount has not succeeded and the view cannot be staged again.
func TestSuperblockThatOutlivesTheUmountBlocksSuccess(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		server := netip.MustParseAddr("10.9.0.1")
		r.stage(1)
		r.alive = []superblock{{server, port + 1}, {netip.MustParseAddr("10.9.0.2"), port}} // others
		if _, err := r.unmount(1); err != nil {
			t.Fatal(err)
		}
		r.alive = []superblock{{server, port}}
		_, err := r.m.Stage(t.Context(), stageReq(2))
		wantReason(t, err, CodeUnavailable, "superblock-alive")
		r.alive = nil
		r.stage(2)
		r.alive = []superblock{{server, port}}
		start, n := time.Now(), r.umountCount()
		rec, err := r.unmount(2)
		wantReason(t, err, CodeUnavailable, "superblock-alive")
		if rec.Phase != PhaseUnmounting || time.Since(start) > 16*time.Second {
			t.Fatalf("%+v after %v", rec, time.Since(start))
		}
		r.restart()
		time.AfterFunc(5*time.Second, func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.alive = nil
		})
		if _, err := r.unmount(2); err != nil { // waits for it
			t.Fatal(err)
		}
		if w := r.last(); r.umountCount() != n+1 || w.Attempts != 1 || w.Done > time.Second || seconds(w.Gone) != "20" {
			t.Fatalf("%d umounts, wait %+v", r.umountCount()-n, w)
		}
	})
}

func TestStageWithLivePublicationIsNotUnmounted(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		if _, err := r.m.Publish(t.Context(), podReq(1, 1)); err != nil {
			t.Fatal(err)
		}
		_, err := r.unmount(1)
		wantReason(t, err, CodeRefused, "live-publications")
		if _, err := r.m.Unmount(t.Context(), podPath, podID(1, 1)); err != nil {
			t.Fatal(err)
		}
		if _, err := r.unmount(1); err != nil {
			t.Fatal(err)
		}
	})
}

// K03: a stale call never touches a newer mount.
func TestStaleUnmountIsANoOp(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		if _, err := r.unmount(1); err != nil {
			t.Fatal(err)
		}
		r.stage(2)
		n := r.umountCount()
		if _, err := r.unmount(1); err != nil {
			t.Fatal(err)
		}
		if r.umountCount() != n || len(r.table) != 1 {
			t.Fatal("the stale call unmounted")
		}
		_, err := r.unmount(3)
		wantReason(t, err, CodeRefused, "unknown-generation")
		if recordFiles(t, r.dir) != 2 {
			t.Fatal("the record of generation 1 is gone")
		}
	})
}

func TestUnknownMountIsPreserved(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		_, err := r.unmount(1)
		wantReason(t, err, CodeRefused, "no-record")
		foreign := mountEntry{ID: 7, Device: "0:9", Target: stagePath, Source: "tmpfs", FSType: "tmpfs"}
		r.table = []mountEntry{foreign}
		_, err = r.unmount(1)
		wantReason(t, err, CodeRefused, "unknown-mount")
		_, err = r.m.Stage(t.Context(), stageReq(1))
		wantReason(t, err, CodeRefused, "unknown-mount")
		r.table = nil
		r.stage(1)
		r.table[0].ID++ // our mount was replaced by another one
		_, err = r.unmount(1)
		wantReason(t, err, CodeRefused, "unknown-mount")
		r.table = append(r.table, foreign)
		_, err = r.unmount(1)
		wantReason(t, err, CodeRefused, "stacked-mounts")
		if r.umountCount() != 0 {
			t.Fatal("an unknown mount was unmounted")
		}
	})
}

func TestGuestRebootRetiresRecords(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		r.umounts = busySteps(1)
		_, _ = r.unmount(1)
		r.boot, r.table = "boot-2", nil
		r.restart()
		rec, err := r.unmount(1)
		if err != nil || rec.Phase != PhaseRebooted || rec.Waits[0].Outcome != OutcomeRebooted {
			t.Fatalf("%+v, %v", rec, err)
		}
		_, err = r.m.Stage(t.Context(), stageReq(1))
		wantReason(t, err, CodeRefused, "stale-generation")
		if rec := r.stage(2); rec.BootID != "boot-2" {
			t.Fatalf("%+v", rec)
		}
	})
}
