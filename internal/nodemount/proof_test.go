//go:build linux

package nodemount

import (
	"context"
	"errors"
	"testing"
	"time"
)

// The tests of batch review 4: when an overrun is proven, and that a fault on
// record is reported even if the driver dies first.

// try is one Unmount with a deadline that ends before the first retry.
func (r *rig) try() error {
	ctx, cancel := context.WithTimeout(r.t.Context(), 500*time.Millisecond)
	defer cancel()
	_, err := r.m.Unmount(ctx, stagePath, stageID(1))
	return err
}

func (r *rig) wantUnmounted() Wait {
	r.t.Helper()
	if _, err := r.unmount(1); err != nil {
		r.t.Fatal(err)
	}
	return r.last()
}

// killedServer stages and restarts the server uncleanly: umounts get a window.
func killedServer(t *testing.T, f func(*testing.T, *rig)) {
	t.Helper()
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		r.serve(AnswerServing, "inc2/1", StopKilled)
		f(t, r)
	})
}

// The driver gives up when the next retry would come too late, up to a second
// before the 15 s are over. That proves nothing about the rest of them.
func TestGivingUpEarlyProvesNoOverrun(t *testing.T) {
	for name, c := range map[string]struct {
		pause             time.Duration
		busy              bool // the next attempt too
		overrun, unproven bool
	}{
		"ended inside the window": {500 * time.Millisecond, false, false, false},
		"ended a little later":    {1500 * time.Millisecond, false, true, true},
		"ended much later":        {time.Minute, false, true, true},
		"still busy after 15 s":   {1500 * time.Millisecond, true, true, false},
		"still busy before 15 s":  {500 * time.Millisecond, true, true, true},
	} {
		t.Run(name, func(t *testing.T) {
			killedServer(t, func(t *testing.T, r *rig) {
				for range 15 {
					r.umounts = append(r.umounts, step{code: 32, out: busyText, took: 10 * time.Millisecond})
				}
				_, err := r.unmount(1)
				wantReason(t, err, CodeInternal, "umount-busy")
				if w := r.last(); w.GaveUp >= window || !w.Overrun || !w.OverrunUnproven {
					t.Fatalf("wait %+v", w)
				}
				time.Sleep(c.pause)
				if c.busy {
					r.umounts = busySteps(1)
					_, err := r.unmount(1)
					wantReason(t, err, CodeInternal, "umount-busy")
					time.Sleep(time.Minute)
				}
				if w := r.wantUnmounted(); w.Overrun != c.overrun || w.OverrunUnproven != c.unproven {
					t.Fatalf("wait %+v", w)
				}
				if len(r.waits) != 2 {
					t.Fatalf("observed %+v", r.waits)
				}
			})
		})
	}
}

// The first real umount came 20 s after the attempt that started the clock.
func TestOverrunWithAnUnconfirmedAttemptIsNotProven(t *testing.T) {
	killedServer(t, func(t *testing.T, r *rig) {
		r.umounts = append([]step{{dieBefore: true}}, busySteps(1)...)
		r.dies(1, 20*time.Second)
		_, err := r.unmount(1)
		wantReason(t, err, CodeInternal, "umount-busy")
		if w := r.last(); w.Unconfirmed != 1 || !w.Overrun || !w.OverrunUnproven {
			t.Fatalf("wait %+v", w)
		}
		time.Sleep(time.Second)
		if w := r.wantUnmounted(); !w.Overrun || !w.OverrunUnproven {
			t.Fatalf("wait %+v", w)
		}
	})
}

// The driver dies when a fault is on record and nobody was told.
func TestFaultIsReportedByTheNextDriver(t *testing.T) {
	for name, c := range map[string]struct {
		stop    StopKind
		umounts []step
		target  string
	}{
		"defect, late page":     {StopClean, busySteps(1), stagePath},
		"gave up busy":          {StopKilled, busySteps(1000), stagePath},
		"blocked":               {StopKilled, []step{{took: time.Minute}}, stagePath},
		"defect, a publication": {StopClean, busySteps(1), podPath},
	} {
		for _, reboot := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				bubble(t, func(t *testing.T, r *rig) {
					id := stageID(1)
					r.stage(1)
					if c.target == podPath {
						id = podID(1, 1)
						if _, err := r.m.Publish(t.Context(), podReq(1, 1)); err != nil {
							t.Fatal(err)
						}
					}
					r.serve(AnswerServing, "inc2/1", c.stop)
					r.umounts = c.umounts
					r.lateUntil(0)
					r.m.c.Observe = func(Record, Wait) { panic(errDied) }
					func() {
						defer func() {
							if e := recover(); e != errDied {
								t.Fatalf("the driver did not die: %v", e)
							}
						}()
						_, err := r.m.Unmount(t.Context(), c.target, id)
						t.Errorf("unmount returned %v", err)
					}()
					if reboot {
						time.Sleep(time.Hour) // the fake cannot cut a child off
						r.set(func() { r.boot, r.table, r.alive = "boot-2", nil, nil })
					}
					r.restart()
					rec, _ := r.m.Lookup(c.target)
					if len(r.waits) != 1 || r.waits[0] != rec.Waits[len(rec.Waits)-1] || r.waits[0].Unreported {
						t.Fatalf("observed %+v, record %+v", r.waits, rec)
					}
					r.restart()
					if len(r.waits) != 1 {
						t.Fatalf("reported again: %+v", r.waits)
					}
				})
			})
		}
	}
}

// The umount was seen to work, but the mount table could not be read then. The
// next call knows the end all the same.
func TestEndIsKnownAfterAFailedTableRead(t *testing.T) {
	killedServer(t, func(t *testing.T, r *rig) {
		r.breakTable()
		_, err := r.unmount(1)
		wantReason(t, err, CodeInternal, "mountinfo")
		time.Sleep(20 * time.Second)
		if w := r.wantUnmounted(); w.UpperBound || w.Overrun || w.Done > time.Second {
			t.Fatalf("wait %+v", w)
		}
	})
}

// breakTable lets the first read of the mount table after a umount fail.
func (r *rig) breakTable() {
	read, n := r.m.sys.mounts, r.umountCount()
	r.m.sys.mounts = func() ([]mountEntry, error) {
		if r.umountCount() > n {
			r.m.sys.mounts = read
			return nil, errors.New("no memory")
		}
		return read()
	}
}

// The end of an attempt that failed is not the end of the umount: somebody else
// freed the target at an unknown time.
func TestEndOfAFailedAttemptIsNotTheEnd(t *testing.T) {
	killedServer(t, func(t *testing.T, r *rig) {
		r.umounts = busySteps(1)
		r.breakTable()
		_, err := r.unmount(1)
		wantReason(t, err, CodeInternal, "mountinfo")
		time.Sleep(20 * time.Second)
		r.set(func() { r.table = nil })
		if w := r.wantUnmounted(); !w.UpperBound || seconds(w.Done) != "20" || !w.OverrunUnproven {
			t.Fatalf("wait %+v", w)
		}
	})
}

// An attempt that worked says nothing about a later one that nobody saw end.
func TestEndOfAnEarlierUmountIsNotReused(t *testing.T) {
	killedServer(t, func(t *testing.T, r *rig) {
		r.umounts = []step{{keep: true}, {took: 2 * time.Second}} // the first exits 0 without effect
		_, err := r.unmount(1)
		wantReason(t, err, CodeInternal, "umount-failed")
		wantReason(t, r.try(), CodeDeadline, "umount-running")
		time.Sleep(10 * time.Second)
		r.restart()
		if w := r.wantUnmounted(); !w.UpperBound || seconds(w.Done) != "10" {
			t.Fatalf("wait %+v", w)
		}
	})
}

// The umount exited 0, but the driver saw that the mount was still there. If
// somebody else frees the target later, the end of that umount is not the end.
func TestEndOfAUmountWithoutEffectIsNotTheEnd(t *testing.T) {
	killedServer(t, func(t *testing.T, r *rig) {
		r.umounts = []step{{keep: true}}
		_, err := r.unmount(1)
		wantReason(t, err, CodeInternal, "umount-failed")
		time.Sleep(40 * time.Second)
		r.set(func() { r.table = nil })
		if w := r.wantUnmounted(); !w.UpperBound || seconds(w.Done) != "40" || !w.Overrun || !w.OverrunUnproven {
			t.Fatalf("wait %+v", w)
		}
	})
}

// busyThenLate makes a first umount that is busy, in a call that ends before the
// retry.
func (r *rig) busyThenLate(t *testing.T, stop StopKind) {
	t.Helper()
	r.stage(1)
	r.serve(AnswerServing, "inc2/1", stop)
	r.umounts = busySteps(1)
	wantReason(t, r.try(), CodeDeadline, "umount-retrying")
	if w := r.last(); !w.Busy || w.Attempts != 1 || w.Defect != "" || len(r.waits) != 0 {
		t.Fatalf("wait %+v, observed %+v", w, r.waits)
	}
}

// After a clean stop the first umount must work. How the wait ends then does not
// matter: a busy one is a defect, reported once.
func TestBusyAfterACleanStopIsADefectHoweverTheWaitEnds(t *testing.T) {
	for _, stop := range []StopKind{StopClean, StopKilled} {
		for name, end := range map[string]func(*testing.T, *rig) Outcome{
			"superseded": func(_ *testing.T, r *rig) Outcome {
				r.serve(AnswerServing, "inc3/1", StopKilled)
				r.wantUnmounted()
				return OutcomeSuperseded
			},
			"superseded, driver died": func(_ *testing.T, r *rig) Outcome {
				r.serve(AnswerServing, "inc3/1", StopKilled)
				r.umounts = []step{{dieBefore: true}}
				r.dies(1, 0)
				return OutcomeSuperseded
			},
			"reboot": func(_ *testing.T, r *rig) Outcome {
				r.boot, r.table = "boot-2", nil
				r.restart()
				return OutcomeRebooted
			},
			"reboot during the retry": func(_ *testing.T, r *rig) Outcome {
				r.umounts = []step{{dieBefore: true}}
				r.boot = "boot-1"
				func() {
					defer func() { _ = recover() }()
					_, _ = r.unmount(1)
				}()
				r.boot, r.table = "boot-2", nil
				r.restart()
				return OutcomeRebooted
			},
			"freed by somebody else": func(_ *testing.T, r *rig) Outcome {
				r.set(func() { r.table = nil })
				r.wantUnmounted()
				return OutcomeUnmounted
			},
		} {
			t.Run(string(stop)+", "+name, func(t *testing.T) {
				bubble(t, func(t *testing.T, r *rig) {
					r.busyThenLate(t, stop)
					want := end(t, r)
					r.restart() // must not report again
					rec, _ := r.m.Lookup(stagePath)
					w := rec.Waits[0]
					if w.Outcome != want || (w.Defect != "") != (stop == StopClean) || w.Unreported {
						t.Fatalf("wait %+v", w)
					}
					defects := 0
					for _, w := range r.waits {
						if w.Defect != "" && w.Outcome == want { // a staged mount's fault is also given before its end
							defects++
						}
					}
					if defects != map[StopKind]int{StopClean: 1}[stop] {
						t.Fatalf("observed %+v", r.waits)
					}
				})
			})
		}
	}
}

// A first umount that nobody knows to have run is no defect, however the wait
// ends. One that ran has failed if the next driver still finds the mount.
func TestSupersededWaitWithoutABusyAnswer(t *testing.T) {
	for name, c := range map[string]struct {
		first  step
		defect bool
	}{
		"never started":  {step{dieBefore: true}, false},
		"end not seen":   {step{code: 32, out: busyText, took: 2 * time.Second}, true},
		"no such child":  {step{fail: errors.New("no memory")}, false},
		"start not seen": {step{code: 32, out: busyText, dieAfter: true}, false},
	} {
		t.Run(name, func(t *testing.T) {
			bubble(t, func(t *testing.T, r *rig) {
				r.stage(1)
				r.serve(AnswerServing, "inc2/1", StopClean)
				r.umounts = []step{c.first}
				if c.first.dieBefore || c.first.dieAfter {
					r.dies(1, time.Second)
				} else if err := r.try(); err == nil {
					t.Fatal("no error")
				}
				time.Sleep(5 * time.Second)
				r.restart()
				r.serve(AnswerServing, "inc3/1", StopKilled)
				r.wantUnmounted()
				rec, _ := r.m.Lookup(stagePath)
				if w := rec.Waits[0]; w.Outcome != OutcomeSuperseded || (w.Defect != "") != c.defect {
					t.Fatalf("wait %+v", w)
				}
			})
		})
	}
}

// Every pause counts, from the end of one attempt to the start of the next, or
// from the start if nobody saw the end.
func TestPausesAddUp(t *testing.T) {
	killedServer(t, func(t *testing.T, r *rig) {
		r.umounts = append(busySteps(2), step{code: 32, out: busyText, took: time.Second})
		wantReason(t, r.try(), CodeDeadline, "umount-retrying")
		time.Sleep(2500 * time.Millisecond) // attempts at 0 and 3 s
		wantReason(t, r.try(), CodeDeadline, "umount-retrying")
		time.Sleep(3500 * time.Millisecond) // and at 7 s, not seen to end
		wantReason(t, r.try(), CodeDeadline, "umount-running")
		time.Sleep(4500 * time.Millisecond)
		r.restart() // and at 12 s
		if w := r.wantUnmounted(); w.Unattended != 12*time.Second || w.Attempts != 4 || w.Overrun {
			t.Fatalf("wait %+v", w)
		}
	})
}

func TestUnattendedCountsFromTheFirstUnseenAttempt(t *testing.T) {
	killedServer(t, func(t *testing.T, r *rig) {
		r.umounts = []step{{code: 32, out: busyText, took: time.Second}}
		wantReason(t, r.try(), CodeDeadline, "umount-running")
		time.Sleep(4500 * time.Millisecond)
		r.restart()
		if w := r.wantUnmounted(); w.Unattended != 5*time.Second {
			t.Fatalf("wait %+v", w)
		}
	})
}

// An earlier child that no record names still runs: none was started, so there
// was no attempt.
func TestEarlierChildStillRunningIsNoAttempt(t *testing.T) {
	killedServer(t, func(t *testing.T, r *rig) {
		rec, _ := r.m.Lookup(stagePath)
		old := &child{done: make(chan struct{})}
		r.set(func() { r.running[rec.key()] = old })
		_, err := r.unmount(1)
		wantReason(t, err, CodeDeadline, "umount-running")
		if w := r.last(); w.Attempts != 0 || w.Starting || r.umountCount() != 0 {
			t.Fatalf("wait %+v", w)
		}
		r.set(func() { delete(r.running, rec.key()) })
		old.finished, old.output = r.m.sys.boottime(), busyText
		close(old.done)
		if w := r.wantUnmounted(); w.Attempts != 1 || w.Unconfirmed != 0 {
			t.Fatalf("wait %+v", w)
		}
	})
}

// A mount child does not touch the wait of the mount before it.
func TestMountLeavesTheEarlierWaitAlone(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.inode = 2
		_, err := r.m.Stage(t.Context(), stageReq(1))
		wantReason(t, err, CodeRefused, "identity-mismatch")
		before := r.last()
		r.inode = rootID
		time.Sleep(time.Minute)
		if rec := r.stage(1); len(rec.Waits) != 1 || rec.Waits[0] != before {
			t.Fatalf("wait %+v, before %+v", rec.Waits, before)
		}
	})
}

func TestBlockedUmountWithoutAWindowIsNoOverrun(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		r.umounts = []step{{took: 40 * time.Second}}
		_, err := r.unmount(1)
		wantReason(t, err, CodeDeadline, "umount-running")
		if w := r.last(); w.Outcome != OutcomeBlocked || w.Overrun || w.OverrunUnproven {
			t.Fatalf("wait %+v", w)
		}
		time.Sleep(time.Minute)
		if w := r.wantUnmounted(); w.Overrun {
			t.Fatalf("wait %+v", w)
		}
	})
}

// An attempt began after a pause and had not returned: an unproven overrun. How
// it ends decides.
func TestUnprovenOverrunIsDecidedLater(t *testing.T) {
	for name, c := range map[string]struct {
		late   step
		reason string
		proven bool
	}{
		"busy":          {step{code: 32, out: busyText, took: 3 * time.Second}, "umount-busy", true},
		"another error": {step{code: 32, out: "umount: /x: no", took: 3 * time.Second}, "umount-failed", false},
	} {
		t.Run(name, func(t *testing.T) {
			killedServer(t, func(t *testing.T, r *rig) {
				r.umounts = append(busySteps(1), c.late)
				wantReason(t, r.try(), CodeDeadline, "umount-retrying")
				time.Sleep(20 * time.Second)
				wantReason(t, r.try(), CodeDeadline, "umount-running")
				if w := r.last(); !w.Overrun || !w.OverrunUnproven {
					t.Fatalf("wait %+v", w)
				}
				_, err := r.unmount(1)
				wantReason(t, err, CodeInternal, c.reason)
				if w := r.last(); !w.Overrun || w.OverrunUnproven == c.proven {
					t.Fatalf("wait %+v", w)
				}
			})
		})
	}
}

// The proof can also come with the end of the umount. That is news.
func TestProofAtTheEndIsReported(t *testing.T) {
	killedServer(t, func(t *testing.T, r *rig) {
		r.umounts = append(busySteps(1), step{took: 30 * time.Second})
		r.lateUntil(0)
		wantReason(t, r.try(), CodeDeadline, "umount-retrying")
		time.Sleep(20 * time.Second)
		wantReason(t, r.try(), CodeDeadline, "umount-running")
		time.Sleep(time.Minute)
		wantReason(t, r.try(), CodeUnavailable, "superblock-alive")
		if len(r.waits) != 2 || !r.waits[0].OverrunUnproven || !r.waits[1].Overrun || r.waits[1].OverrunUnproven {
			t.Fatalf("observed %+v", r.waits)
		}
	})
}

// A publication has no superblock to wait for: its fault is reported once.
func TestFaultOfAPublicationIsReportedOnce(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		if _, err := r.m.Publish(t.Context(), podReq(1, 1)); err != nil {
			t.Fatal(err)
		}
		r.serve(AnswerServing, "inc2/1", StopClean)
		r.umounts = busySteps(1)
		if _, err := r.m.Unmount(t.Context(), podPath, podID(1, 1)); err != nil {
			t.Fatal(err)
		}
		if len(r.waits) != 1 || r.waits[0].Defect == "" {
			t.Fatalf("observed %+v", r.waits)
		}
		r.restart()
		if len(r.waits) != 1 {
			t.Fatalf("reported again: %+v", r.waits)
		}
	})
}
