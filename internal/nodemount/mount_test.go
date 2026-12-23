//go:build linux

package nodemount

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestStageMountsOnceAndVerifies(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		rec := r.stage(1)
		if rec.Phase != PhaseMounted || rec.MountAuthority != "inc1/1" || rec.BootID != "boot-1" {
			t.Fatalf("%+v", rec)
		}
		r.restart()
		r.stage(1)
		want := [][]string{{"/usr/bin/mount", "-t", "nfs", "-o",
			"rw,nosuid,nodev,port=20490,mountport=20490,vers=3,proto=tcp,mountproto=tcp,nolock,hard,timeo=600,retrans=2,actimeo=1,lookupcache=positive", "10.9.0.1:/", stagePath}}
		if !reflect.DeepEqual(r.argv, want) {
			t.Fatalf("commands %q", r.argv)
		}
	})
}

// without takes one of a mount's own options away.
func without(option string) func(*mountEntry) {
	return func(e *mountEntry) {
		e.Options = slices.DeleteFunc(slices.Clone(e.Options), func(o string) bool { return o == option })
	}
}

// Every deviation is refused and unmounted, and nothing stays behind.
func TestIdentityMismatchIsRefusedAndUnmounted(t *testing.T) {
	replace := func(from, to string) func(*mountEntry) {
		return func(e *mountEntry) {
			e.SBOptions = strings.Split(strings.Replace(strings.Join(e.SBOptions, ","), from, to, 1), ",")
		}
	}
	for name, mutate := range map[string]func(*mountEntry){
		"type":           func(e *mountEntry) { e.FSType = "nfs4" },
		"subtree":        func(e *mountEntry) { e.Root = "/sub" },
		"parent device":  func(e *mountEntry) { e.Device = "8:1" },
		"soft":           replace("hard", "soft"),
		"port":           replace("port=20490", "port=2049"),
		"mountport":      replace("mountport=20490", "mountport=1"),
		"version":        replace("vers=3", "vers=4.2"),
		"locks":          replace(",nolock", ""),
		"cache":          func(e *mountEntry) { e.SBOptions = append(e.SBOptions, "nocto") },
		"attribute time": func(e *mountEntry) { e.SBOptions = append(e.SBOptions, "acregmax=600") },
		"read-only":      func(e *mountEntry) { e.Options[0] = "ro" },
		"ro superblock":  func(e *mountEntry) { e.SBOptions[0] = "ro" },
		"setuid":         without("nosuid"),
		"devices":        without("nodev"),
	} {
		t.Run(name, func(t *testing.T) {
			bubble(t, func(t *testing.T, r *rig) {
				r.mutate = mutate
				rec, err := r.m.Stage(t.Context(), stageReq(1))
				wantReason(t, err, CodeRefused, "identity-mismatch")
				if rec.Phase != PhaseFailed || rec.Mismatch == "" || len(r.table) != 0 || r.umountCount() != 1 {
					t.Fatalf("%+v, mounts %v", rec, r.table)
				}
			})
		})
	}
	t.Run("root inode", func(t *testing.T) {
		bubble(t, func(t *testing.T, r *rig) {
			r.inode = 2
			_, err := r.m.Stage(t.Context(), stageReq(1))
			wantReason(t, err, CodeRefused, "identity-mismatch")
			if len(r.table) != 0 {
				t.Fatal("still mounted")
			}
			// The host corrects itself: nothing is mounted, so the same
			// generation may retry with other parameters.
			q := stageReq(1)
			q.FileID, q.Port = 2, 20491
			rec, err := r.m.Stage(t.Context(), q)
			if err != nil || rec.FileID != 2 || rec.Port != 20491 || rec.Mounts != 2 || len(rec.Waits) != 1 {
				t.Fatalf("%+v, %v", rec, err)
			}
		})
	})
}

// A refused mount that will not go stays refused, also after a restart, and is
// never handed out.
func TestRefusedMountThatIsBusyStaysRefused(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.inode, r.umounts = 2, busySteps(2)
		_, err := r.m.Stage(t.Context(), stageReq(1))
		wantReason(t, err, CodeRefused, "identity-mismatch")
		r.inode = rootID
		r.restart()
		_, err = r.m.Stage(t.Context(), stageReq(1))
		wantReason(t, err, CodeRefused, "identity-mismatch")
		if rec, _ := r.m.Lookup(stagePath); rec.Phase != PhaseUnmounting || rec.Abnormal() == "" {
			t.Fatalf("%+v", rec)
		}
		if _, err := r.m.Publish(t.Context(), podReq(1, 1)); err == nil {
			t.Fatal("published from a refused stage")
		}
		if _, err = r.unmount(1); err != nil {
			t.Fatal(err)
		}
	})
}

// An Unmount behind the running child ends the generation, although it could not
// begin its umount: the caller was told to come back for the unmount, so no
// Stage may finish the mount meanwhile.
func TestBlockedMountIsJoined(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		hold := make(chan struct{})
		release := sync.OnceFunc(func() { close(hold) })
		defer release()
		r.mounting = []step{{hold: hold}}
		for i := range 4 {
			if i == 2 {
				r.restart()
			}
			start := time.Now()
			_, err := r.m.Stage(t.Context(), stageReq(1))
			wantReason(t, err, CodeDeadline, "mount-running")
			if time.Since(start) != 15*time.Second {
				t.Fatalf("waited %v", time.Since(start))
			}
		}
		_, err := r.unmount(1) // must not umount beside it
		wantReason(t, err, CodeDeadline, "mount-running")
		if len(r.argv) != 1 {
			t.Fatalf("commands %q", r.argv)
		}
		if rec, _ := r.m.Lookup(stagePath); rec.Phase != PhaseMounting || !rec.Retiring {
			t.Fatalf("the unmount left no trace: %+v", rec)
		}
		_, err = r.m.Stage(t.Context(), stageReq(1))
		wantReason(t, err, CodeUnavailable, "unmounting")
		release()
		synctest.Wait()
		for range 2 { // the mount worked, and the intent outlives the driver
			_, err = r.m.Stage(t.Context(), stageReq(1))
			wantReason(t, err, CodeUnavailable, "unmounting")
			r.restart()
		}
		if len(r.argv) != 1 || len(r.table) != 1 {
			t.Fatalf("commands %q, mounts %v", r.argv, r.table)
		}
		if rec, err := r.unmount(1); err != nil || rec.Phase != PhaseUnmounted || len(r.table) != 0 {
			t.Fatalf("%+v, %v", rec, err)
		}
		if rec := r.stage(2); rec.Retiring {
			t.Fatalf("%+v", rec)
		}
	})
}

func TestMountInterruptedByARestart(t *testing.T) {
	for _, worked := range []bool{true, false} {
		bubble(t, func(t *testing.T, r *rig) {
			r.mounting = []step{{took: 2 * time.Second, keep: !worked}}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			_, err := r.m.Stage(ctx, stageReq(1))
			wantReason(t, err, CodeDeadline, "mount-running")
			time.Sleep(5 * time.Second)
			r.restart()
			if !worked {
				_, err := r.m.Stage(t.Context(), stageReq(1))
				wantReason(t, err, CodeUnavailable, "mount-interrupted")
			}
			r.stage(1)
			if want := map[bool]int{true: 1, false: 2}[worked]; len(r.argv) != want {
				t.Fatalf("commands %q", r.argv)
			}
		})
	}
}

func TestFailedMountLeavesNothingAndMayRetry(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.mounting = []step{{code: 32, out: "mount.nfs: Connection refused"}}
		rec, err := r.m.Stage(t.Context(), stageReq(1))
		wantReason(t, err, CodeInternal, "mount-failed")
		if !strings.Contains(err.Error(), "Connection refused") || rec.Phase != PhaseFailed {
			t.Fatalf("%+v, %v", rec, err)
		}
		if rec := r.stage(1); rec.Mounts != 2 {
			t.Fatalf("%+v", rec)
		}
	})
}

func TestNothingIsDoneUnlessServing(t *testing.T) {
	for _, a := range []Answer{AnswerRefusing, AnswerWaiting, ""} {
		bubble(t, func(t *testing.T, r *rig) {
			r.serve(a, "inc1/1", StopUnknown)
			_, err := r.m.Stage(t.Context(), stageReq(1))
			wantReason(t, err, CodeUnavailable, "not-serving")
			if len(r.argv) != 0 || recordFiles(t, r.dir) != 0 {
				t.Fatal("something was done")
			}
		})
	}
}

func TestOlderMountOfTheViewBlocksStage(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		old := mountEntry{ID: 5, Target: "/elsewhere", FSType: "nfs", Source: "10.9.0.1:/", SBOptions: []string{"rw", "port=20490"}}
		r.other = []mountEntry{old}
		_, err := r.m.Stage(t.Context(), stageReq(1))
		wantReason(t, err, CodeUnavailable, "older-mount")
		r.other[0].SBOptions = []string{"rw"} // no port shown: counts as ours
		_, err = r.m.Stage(t.Context(), stageReq(1))
		wantReason(t, err, CodeUnavailable, "older-mount")
		r.other[0].SBOptions = []string{"rw", "port=20491"} // another view
		r.stage(1)
		_, err = r.m.Stage(t.Context(), stageReq(2))
		wantReason(t, err, CodeUnavailable, "older-mount")
		q := stageReq(2)
		q.Target = "/kubelet/stage2"
		_, err = r.m.Stage(t.Context(), q)
		wantReason(t, err, CodeUnavailable, "older-mount")
		if len(r.argv) != 1 {
			t.Fatalf("commands %q", r.argv)
		}
	})
}

func TestSameGenerationWithOtherParametersIsRefused(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(2)
		q := stageReq(2)
		q.ReadOnly = true
		_, err := r.m.Stage(t.Context(), q)
		wantReason(t, err, CodeRefused, "target-conflict")
		_, err = r.m.Stage(t.Context(), stageReq(1))
		wantReason(t, err, CodeRefused, "stale-generation")
	})
}

// K04: the mount is gone, an ordinary directory lies there.
func TestMountGoneIsNotPublished(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		r.table = nil
		_, err := r.m.Stage(t.Context(), stageReq(1))
		wantReason(t, err, CodeRefused, "mount-gone")
		_, err = r.m.Publish(t.Context(), podReq(1, 1))
		wantReason(t, err, CodeRefused, "mount-gone")
		if len(r.argv) != 1 {
			t.Fatalf("commands %q", r.argv)
		}
	})
}

func TestPublishBindsAndVerifiesTheTarget(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		_, err := r.m.Publish(t.Context(), podReq(1, 1))
		wantReason(t, err, CodeUnavailable, "not-staged")
		r.stage(1)
		q := podReq(1, 1)
		q.ReadOnly = true
		for range 2 {
			if _, err := r.m.Publish(t.Context(), q); err != nil {
				t.Fatal(err)
			}
		}
		if want := []string{"/usr/bin/mount", "-o", "bind,ro,nosuid,nodev", stagePath, podPath}; len(r.argv) != 2 || !reflect.DeepEqual(r.argv[1], want) {
			t.Fatalf("commands %q", r.argv)
		}
		_, err = r.m.Publish(t.Context(), podReq(1, 2))
		wantReason(t, err, CodeUnavailable, "older-mount")
		// The remount was lost, or it lost an option of the staged mount.
		for i, lost := range []func(*mountEntry){func(e *mountEntry) { e.Options[0] = "rw" }, without("nosuid"), without("nodev")} {
			r.mutate = lost
			q.ID, q.Target = podID(1, 3+uint64(i)), "/kubelet/pod3"
			_, err = r.m.Publish(t.Context(), q)
			wantReason(t, err, CodeRefused, "identity-mismatch")
			if len(at(r.table, "/kubelet/pod3")) != 0 {
				t.Fatal("refused bind is still mounted")
			}
			if _, err := r.m.Unmount(t.Context(), q.Target, q.ID); err != nil {
				t.Fatal(err)
			}
		}
	})
}

// A writable bind asks for the options itself and does not rely on the staged
// mount, and one that lost them later is not confirmed.
func TestWritablePublicationHasNoDevicesOrSetuid(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		if _, err := r.m.Publish(t.Context(), podReq(1, 1)); err != nil {
			t.Fatal(err)
		}
		if want := []string{"/usr/bin/mount", "-o", "bind,nosuid,nodev", stagePath, podPath}; !reflect.DeepEqual(r.argv[1], want) {
			t.Fatalf("commands %q", r.argv)
		}
		without("nosuid")(&r.table[1]) // somebody remounted it
		_, err := r.m.Publish(t.Context(), podReq(1, 1))
		wantReason(t, err, CodeRefused, "identity-mismatch")
	})
}

// A stat on a hard mount can block. It is joined, and no umount runs beside it:
// it would hold the mount busy.
func TestBlockedIdentityCheckIsJoined(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		gate := make(chan struct{})
		r.statGate = gate
		for range 2 {
			_, err := r.m.Stage(t.Context(), stageReq(1))
			wantReason(t, err, CodeDeadline, "identity-check-running")
		}
		_, err := r.unmount(1)
		wantReason(t, err, CodeDeadline, "identity-check-running")
		if len(r.argv) != 1 {
			t.Fatalf("commands %q", r.argv)
		}
		r.mu.Lock()
		r.statGate = nil
		r.mu.Unlock()
		close(gate)
		synctest.Wait()
		if _, err := r.unmount(1); err != nil {
			t.Fatal(err)
		}
	})
}

func TestInvalidRequests(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		for _, change := range []func(*StageRequest){
			func(q *StageRequest) { q.Target = "relative" },
			func(q *StageRequest) { q.Target = "/a/../b" },
			func(q *StageRequest) { q.Target = "/a\nb" },
			func(q *StageRequest) { q.Target = "/" },
			func(q *StageRequest) { q.ID.Volume = "" },
			func(q *StageRequest) { q.ID.Stage = 0 },
			func(q *StageRequest) { q.ID.Publication = 1 },
			func(q *StageRequest) { q.Port = 0 },
			func(q *StageRequest) { q.FileID = 0 },
		} {
			q := stageReq(1)
			change(&q)
			_, err := r.m.Stage(t.Context(), q)
			wantReason(t, err, CodeInvalid, "request")
		}
	})
}

// If the record cannot be written, no child starts.
func TestNoChildWithoutADurableRecord(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		rec, _ := r.m.Lookup(stagePath)
		blocker := filepath.Join(r.dir, rec.key()+recordSuffix+".tmp")
		if err := os.Mkdir(blocker, 0o700); err != nil {
			t.Fatal(err)
		}
		_, err := r.unmount(1)
		wantReason(t, err, CodeInternal, "record-write")
		if r.umountCount() != 0 {
			t.Fatal("umount ran without a record")
		}
	})
}

func TestBadRecordOrSecondDriverRefusesToOpen(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		_, err := open(r.m.c, r.system(), r.fakeKernel)
		wantReason(t, err, CodeRefused, "state-directory")
		if err := r.m.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(r.dir, "x.json"), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err = open(r.m.c, r.system(), r.fakeKernel)
		wantReason(t, err, CodeInternal, "records")
	})
}
