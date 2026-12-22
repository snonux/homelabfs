//go:build linux

package nodemount

import (
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// A page that the kernel writes long after the umount returned is not a umount
// that took too long: gate G8 looks at the end of the umount only.
func TestLatePageIsNotAnOverrun(t *testing.T) {
	for _, restart := range []bool{false, true} {
		bubble(t, func(t *testing.T, r *rig) {
			r.stage(1)
			r.serve(AnswerServing, "inc2/1", StopKilled)
			r.alive = []superblock{{netip.MustParseAddr("10.9.0.1"), port}}
			time.AfterFunc(28*time.Second, func() { r.set(func() { r.alive = nil }) })
			_, err := r.unmount(1)
			wantReason(t, err, CodeUnavailable, "superblock-alive")
			if w := r.last(); w.Done == 0 || w.Done > time.Second || w.Gone != 0 || w.Outcome != OutcomePending || len(r.waits) != 0 {
				t.Fatalf("the end of the umount is not on record: %+v, observed %v", w, r.waits)
			}
			if restart {
				r.restart()
			}
			if _, err := r.unmount(1); err != nil {
				t.Fatal(err)
			}
			w := r.last()
			if w.Overrun || w.Defect != "" || w.UpperBound || w.Attempts != 1 || w.Done > time.Second || seconds(w.Gone) != "28" || w.Outcome != OutcomeUnmounted {
				t.Fatalf("wait %+v", w)
			}
			if len(r.waits) != 1 || r.waits[0] != w {
				t.Fatalf("observed %+v", r.waits)
			}
		})
	}
}

// The other way round: a umount that itself ends after the window is an overrun,
// even if its last attempt began in time and worked.
func TestUmountThatEndsAfterTheWindowIsAnOverrun(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		r.serve(AnswerServing, "inc2/1", StopKilled)
		r.umounts = append(busySteps(15), step{took: 3 * time.Second})
		if _, err := r.unmount(1); err != nil {
			t.Fatal(err)
		}
		if w := r.last(); !w.Overrun || seconds(w.Done) != "18" || w.Gone < w.Done || w.GaveUp != 0 {
			t.Fatalf("wait %+v", w)
		}
	})
}

func TestGuestRebootWhileAPageIsLate(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		r.alive = []superblock{{netip.MustParseAddr("10.9.0.1"), port}}
		_, err := r.unmount(1)
		wantReason(t, err, CodeUnavailable, "superblock-alive")
		r.boot, r.alive = "boot-2", nil
		r.restart()
		if w := r.last(); w.Outcome != OutcomeRebooted || w.Done == 0 || w.Gone != 0 {
			t.Fatalf("wait %+v", w)
		}
	})
}

// One view has one mount in the guest and one export has one mount, whatever
// the host says about ports. The second case of each pair runs while the first
// mount child is blocked: only the record knows of it.
func TestSecondMountOfAViewOrExportIsRefused(t *testing.T) {
	for name, change := range map[string]func(*StageRequest){
		"same view, other port": func(q *StageRequest) { q.Port++ },
		"same port, other view": func(q *StageRequest) { q.ID.View = "other" },
	} {
		for _, blocked := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				bubble(t, func(t *testing.T, r *rig) {
					if blocked {
						hold := make(chan struct{})
						defer close(hold)
						r.mounting = []step{{hold: hold}}
						_, err := r.m.Stage(t.Context(), stageReq(1))
						wantReason(t, err, CodeDeadline, "mount-running")
					} else {
						r.stage(1)
					}
					q := stageReq(2)
					q.Target = "/kubelet/stage2"
					change(&q)
					_, err := r.m.Stage(t.Context(), q)
					wantReason(t, err, CodeUnavailable, "older-mount")
					if len(r.argv) != 1 {
						t.Fatalf("commands %q", r.argv)
					}
				})
			})
		}
	}
	// Another view, or the same view name of another volume, is no conflict.
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		for i, id := range []Identity{{Volume: "vol-a", View: "other", Stage: 1}, {Volume: "vol-b", View: "music-writer", Stage: 1}} {
			q := StageRequest{ID: id, Target: "/kubelet/" + id.Volume + id.View, Port: port + 1 + uint16(i), FileID: rootID}
			if _, err := r.m.Stage(t.Context(), q); err != nil {
				t.Fatal(err)
			}
		}
	})
}

// vanishingStage starts a Publish whose staged mount vanishes after the check
// and before the bind, so that the child binds the local directory.
func vanishingStage(t *testing.T, r *rig, q PublishRequest) error {
	t.Helper()
	r.table = []mountEntry{rootFS}
	r.stage(1)
	r.mounting = []step{{took: 2 * time.Second}}
	time.AfterFunc(time.Second, func() { r.set(func() { r.table = []mountEntry{rootFS} }) })
	_, err := r.m.Publish(t.Context(), q)
	return err
}

func TestBindOfTheLocalDirectoryIsUnmounted(t *testing.T) {
	for _, readOnly := range []bool{false, true} {
		bubble(t, func(t *testing.T, r *rig) {
			q := podReq(1, 1)
			q.ReadOnly = readOnly
			err := vanishingStage(t, r, q)
			wantReason(t, err, CodeRefused, "identity-mismatch")
			rec, _ := r.m.Lookup(podPath)
			if len(at(r.table, podPath)) != 0 || rec.Phase != PhaseFailed || r.umountCount() != 1 {
				t.Fatalf("%+v, mounts %v", rec, r.table)
			}
			if _, err := r.m.Unmount(t.Context(), podPath, q.ID); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// The same when the driver dies before it sees the bind and unpublish comes next.
func TestUnpublishRemovesABindOfTheLocalDirectory(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.mounting = nil
		r.table = []mountEntry{rootFS}
		r.stage(1)
		r.table = []mountEntry{rootFS}
		want := Record{Format: recordFormat, ID: podID(1, 1), Target: podPath, Staged: stagePath, Source: "10.9.0.1:/",
			Port: port, FileID: rootID, BootID: r.boot, Phase: PhaseMounting, Mounts: 1, MountAuthority: "inc1/1", Child: "mount"}
		if err := save(r.dir, want); err != nil {
			t.Fatal(err)
		}
		r.set(func() { r.effect([]string{"mount", "-o", "bind", stagePath, podPath}) })
		r.restart()
		if _, err := r.m.Unmount(t.Context(), podPath, want.ID); err != nil {
			t.Fatal(err)
		}
		if len(at(r.table, podPath)) != 0 {
			t.Fatalf("mounts %v", r.table)
		}
	})
}

// Only the directory below the staged mount is ours. Anything else at the
// target stays, however close it looks.
func TestForeignMountAtAPublicationIsPreserved(t *testing.T) {
	local := rootFS
	local.ID, local.Target, local.Root = 50, podPath, stagePath
	for name, change := range map[string]func(*mountEntry){
		"directory":  func(e *mountEntry) { e.Root = "/kubelet/other" },
		"whole":      func(e *mountEntry) { e.Root = "/" },
		"device":     func(e *mountEntry) { e.Device = "8:2" },
		"source":     func(e *mountEntry) { e.Source = "/dev/vdb" },
		"filesystem": func(e *mountEntry) { e.FSType = "tmpfs" },
	} {
		t.Run(name, func(t *testing.T) {
			bubble(t, func(t *testing.T, r *rig) {
				r.table = []mountEntry{rootFS}
				r.stage(1)
				foreign := local
				change(&foreign)
				r.mounting = []step{{took: 2 * time.Second, keep: true}}
				time.AfterFunc(time.Second, func() { r.set(func() { r.table = append(r.table, foreign) }) })
				_, err := r.m.Publish(t.Context(), podReq(1, 1))
				wantReason(t, err, CodeRefused, "unknown-mount")
				_, err = r.m.Unmount(t.Context(), podPath, podID(1, 1))
				wantReason(t, err, CodeRefused, "unknown-mount")
				if r.umountCount() != 0 || len(at(r.table, podPath)) != 1 {
					t.Fatal("a foreign mount was unmounted")
				}
			})
		})
	}
}

// The local directory is found through the mount that holds it, not the root.
func TestDirectoryBelow(t *testing.T) {
	kubelet := mountEntry{Device: "8:2", Root: "/@data", Target: "/kubelet", FSType: "btrfs", Source: "/dev/vdb"}
	sibling := mountEntry{Device: "8:3", Root: "/", Target: "/kub", FSType: "xfs", Source: "/dev/vdc"}
	nfs := mountEntry{Device: "0:26", Root: "/", Target: stagePath, FSType: "nfs", Source: "10.9.0.1:/"}
	table := []mountEntry{rootFS, kubelet, sibling, nfs}
	want := mountEntry{Device: "8:2", Root: "/@data/stage", FSType: "btrfs", Source: "/dev/vdb"}
	if !isDirectoryBelow(table, stagePath, want) {
		t.Fatal("not recognised")
	}
	for _, e := range []mountEntry{nfs, {Device: "8:1", Root: stagePath, FSType: "xfs", Source: "/dev/vda1"}} {
		if isDirectoryBelow(table, stagePath, e) {
			t.Fatalf("%+v accepted", e)
		}
	}
	// The directory was removed: the kernel adds a suffix that no path can have.
	removed := want
	removed.Root += "//deleted"
	if !isDirectoryBelow(table, stagePath, removed) {
		t.Fatal("removed directory not recognised")
	}
	removed.Root = "/@data/other//deleted"
	if isDirectoryBelow(table, stagePath, removed) {
		t.Fatal("another removed directory accepted")
	}
	// Of stacked mounts the last one is on top.
	upper := kubelet
	upper.Device, upper.Root = "8:4", "/"
	if stacked := append(slices.Clone(table), upper); isDirectoryBelow(stacked, stagePath, want) ||
		!isDirectoryBelow(stacked, stagePath, mountEntry{Device: "8:4", Root: "/stage", FSType: "btrfs", Source: "/dev/vdb"}) {
		t.Fatal("the covered mount was used")
	}
	// /kub does not hold /kubelet/stage.
	if !isDirectoryBelow([]mountEntry{rootFS, sibling}, stagePath, mountEntry{Device: "8:1", Root: stagePath, FSType: "xfs", Source: "/dev/vda1"}) {
		t.Fatal("a sibling was used")
	}
	if isDirectoryBelow(nil, stagePath, want) {
		t.Fatal("accepted without a mount table")
	}
}

// Exit status 16 is EX_FILEIO: umount.nfs returns it for every umount(2) that
// failed. Only the text says busy.
func TestExitStatus16IsNotBusy(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		r.serve(AnswerServing, "inc2/1", StopKilled)
		r.umounts = slices.Repeat([]step{{code: 16, out: "umount.nfs: /x: Input/output error"}}, 20)
		_, err := r.unmount(1)
		wantReason(t, err, CodeInternal, "umount-failed")
		if w := r.last(); r.umountCount() != 1 || w.Outcome != OutcomeFailed || w.Overrun {
			t.Fatalf("%d attempts, wait %+v", r.umountCount(), w)
		}
	})
}

// After an Unmount was asked for, Stage of that generation never touches the
// record again, also if the mount had been refused.
func TestStageDoesNotUndoAnUnfinishedUnmount(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.inode, r.umounts = 2, busySteps(2)
		_, err := r.m.Stage(t.Context(), stageReq(1))
		wantReason(t, err, CodeRefused, "identity-mismatch")
		_, err = r.unmount(1)
		wantReason(t, err, CodeInternal, "umount-busy")
		r.inode = rootID
		for range 2 {
			_, err = r.m.Stage(t.Context(), stageReq(1))
			wantReason(t, err, CodeUnavailable, "unmounting")
			r.restart()
		}
		if rec, _ := r.m.Lookup(stagePath); rec.Phase != PhaseUnmounting || rec.Mismatch == "" || r.umountCount() != 2 {
			t.Fatalf("%+v", rec)
		}
		if rec, err := r.unmount(1); err != nil || rec.Phase != PhaseUnmounted {
			t.Fatalf("%+v, %v", rec, err)
		}
		_, err = r.m.Stage(t.Context(), stageReq(1))
		wantReason(t, err, CodeRefused, "stale-generation")
	})
}

// The stage is unmounted after Publish checked it and before the bind starts.
func TestStageUnmountedWhilePublishRuns(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		r.onAsk = func() {
			if _, err := r.unmount(1); err != nil {
				t.Error(err)
			}
		}
		_, err := r.m.Publish(t.Context(), podReq(1, 1))
		wantReason(t, err, CodeUnavailable, "not-staged")
		if len(r.argv) != 2 { // mount and umount of the stage
			t.Fatalf("commands %q", r.argv)
		}
	})
}

func TestWritablePublicationOfAReadOnlyStage(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		q := stageReq(1)
		q.ReadOnly = true
		if _, err := r.m.Stage(t.Context(), q); err != nil {
			t.Fatal(err)
		}
		_, err := r.m.Publish(t.Context(), podReq(1, 1))
		wantReason(t, err, CodeInvalid, "request")
		if _, known := r.m.Lookup(podPath); known || len(r.argv) != 1 {
			t.Fatalf("commands %q", r.argv)
		}
	})
}

func TestEmptyAuthorityIsNoAnswer(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.serve(AnswerServing, "", StopKilled)
		_, err := r.m.Stage(t.Context(), stageReq(1))
		wantReason(t, err, CodeUnavailable, "export-unknown")
		r.serve(AnswerServing, "inc1/1", StopUnknown)
		r.stage(1)
		r.serve(AnswerServing, "", StopKilled)
		_, err = r.unmount(1)
		wantReason(t, err, CodeUnavailable, "export-unknown")
		if len(r.argv) != 1 {
			t.Fatalf("commands %q", r.argv)
		}
	})
}

func TestUnknownStopKindIsRecordedAsUnknown(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		r.serve(AnswerServing, "inc2/1", "tidy")
		if _, err := r.unmount(1); err != nil {
			t.Fatal(err)
		}
		if w := r.last(); w.Stop != StopUnknown {
			t.Fatalf("wait %+v", w)
		}
	})
}

func TestStatDeviceMustMatchMountinfo(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.device = "0:99" // neither the parent's nor the one in mountinfo
		rec, err := r.m.Stage(t.Context(), stageReq(1))
		wantReason(t, err, CodeRefused, "identity-mismatch")
		if !strings.Contains(rec.Mismatch, "mountinfo says 0:26") || len(r.table) != 0 {
			t.Fatalf("%+v", rec)
		}
	})
}

func TestTwoLiveRecordsForOneTargetRefuseToOpen(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		second := r.stage(1)
		second.ID.Stage = 2
		if err := save(r.dir, second); err != nil {
			t.Fatal(err)
		}
		if err := r.m.Close(); err != nil {
			t.Fatal(err)
		}
		_, err := open(r.m.c, r.system(), r.fakeKernel)
		wantReason(t, err, CodeInternal, "records")
		if !strings.Contains(err.Error(), "two live records") {
			t.Fatal(err)
		}
	})
}

// save syncs the new file before the rename and the directory after it, and
// reports either failure.
func TestSaveSyncsFileThenDirectory(t *testing.T) {
	real := fsync
	t.Cleanup(func() { fsync = real })
	dir := t.TempDir()
	r := Record{Format: recordFormat, ID: stageID(1), Target: stagePath}
	name := filepath.Join(dir, r.key()+recordSuffix)
	broken := errors.New("broken")
	for _, failing := range []string{"", name + ".tmp", dir} {
		if err := os.RemoveAll(name); err != nil {
			t.Fatal(err)
		}
		type event struct {
			path    string
			renamed bool
		}
		var got []event
		fsync = func(f *os.File) error {
			_, err := os.Stat(name)
			got = append(got, event{f.Name(), err == nil})
			if f.Name() == failing {
				return broken
			}
			return real(f)
		}
		err := save(dir, r)
		if (failing == "") != (err == nil) || failing != "" && !errors.Is(err, broken) {
			t.Fatalf("failing %q: %v", failing, err)
		}
		want := []event{{name + ".tmp", false}, {dir, true}}
		if failing == name+".tmp" {
			want = want[:1] // not renamed over the old record
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("failing %q: syncs %v, want %v", failing, got, want)
		}
	}
}
