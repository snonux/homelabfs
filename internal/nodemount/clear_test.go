//go:build linux

package nodemount

import (
	"errors"
	"net/netip"
	"os"
	"testing"
)

// Clear works without the view's port, so a mount of the server counts unless
// another view's record explains its port.
func TestClear(t *testing.T) {
	server := netip.MustParseAddr("10.9.0.1")
	leaked := func(options ...string) mountEntry {
		return mountEntry{ID: 7, Device: "0:30", Root: "/", Target: "/elsewhere", FSType: "nfs", Source: "10.9.0.1:/", SBOptions: options}
	}
	for name, c := range map[string]struct {
		change func(*rig)
		reason string
	}{
		"nothing mounted":              {func(*rig) {}, ""},
		"other view mounted":           {func(r *rig) { r.stage(1) }, ""},
		"other server":                 {func(r *rig) { x := leaked("port=1"); x.Source = "10.9.0.2:/"; r.other = []mountEntry{x} }, ""},
		"other server's superblock":    {func(r *rig) { r.alive = []superblock{{netip.MustParseAddr("10.9.0.2"), 1}} }, ""},
		"unrecorded mount":             {func(r *rig) { r.other = []mountEntry{leaked("port=1")} }, "older-mount"},
		"beside another view's":        {func(r *rig) { r.stage(1); r.other = []mountEntry{leaked("port=1")} }, "older-mount"},
		"unrecorded, port not shown":   {func(r *rig) { r.stage(1); r.other = []mountEntry{leaked("rw")} }, "older-mount"},
		"unrecorded superblock":        {func(r *rig) { r.alive = []superblock{{server, port}} }, "superblock-alive"},
		"other view's late superblock": {func(r *rig) { r.stage(1); r.alive = []superblock{{server, port}} }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			bubble(t, func(t *testing.T, r *rig) {
				c.change(r)
				err := r.m.Clear("vol-b", "other")
				if c.reason != "" {
					wantReason(t, err, CodeUnavailable, c.reason)
				} else if err != nil {
					t.Fatal(err)
				}
			})
		})
	}
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		wantReason(t, r.m.Clear("vol-a", "music-writer"), CodeUnavailable, "older-mount")
		if _, err := r.unmount(1); err != nil {
			t.Fatal(err)
		}
		if err := r.m.Clear("vol-a", "music-writer"); err != nil {
			t.Fatal(err)
		}
	})
}

// Another view that is mounted while Clear reads the guest's mounts is explained
// by the second look at the records.
func TestClearDuringAnotherMount(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		scan, first := r.m.sys.allMounts, true
		r.m.sys.allMounts = func() ([]mountEntry, error) {
			if first {
				first = false
				r.stage(1)
			}
			return scan()
		}
		if err := r.m.Clear("vol-b", "other"); err != nil {
			t.Fatal(err)
		}
	})
}

// A mount that is being unmounted still holds, also while its mount command runs.
func TestClearBehindRetiring(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.stage(1)
		r.set(func() { r.umounts = busySteps(1) })
		if _, err := r.unmount(1); err == nil {
			t.Fatal("not busy")
		}
		wantReason(t, r.m.Clear("vol-a", "music-writer"), CodeUnavailable, "older-mount")
		r.restart()
		wantReason(t, r.m.Clear("vol-a", "music-writer"), CodeUnavailable, "older-mount")
	})
	bubble(t, func(t *testing.T, r *rig) {
		hold := make(chan struct{})
		r.set(func() { r.mounting = []step{{hold: hold}} })
		_, err := r.m.Stage(t.Context(), stageReq(1))
		wantReason(t, err, CodeDeadline, "mount-running")
		_, err = r.unmount(1)
		wantReason(t, err, CodeDeadline, "mount-running")
		if rec, _ := r.m.Lookup(stagePath); !rec.Retiring || rec.Phase != PhaseMounting {
			t.Fatalf("record %+v", rec)
		}
		wantReason(t, r.m.Clear("vol-a", "music-writer"), CodeUnavailable, "older-mount")
		close(hold)
	})
}

// A first record whose write failed after the file appeared must not come back
// as a live one: the caller may have ended that generation at the host meanwhile.
func TestFailedFirstRecordLeavesNothing(t *testing.T) {
	broken := errors.New("broken disk")
	bubble(t, func(t *testing.T, r *rig) {
		oldSync, oldRemove := fsync, remove
		defer func() { fsync, remove = oldSync, oldRemove }()
		fsync = func(f *os.File) error {
			if f.Name() == r.dir {
				return broken
			}
			return nil
		}
		_, err := r.m.Stage(t.Context(), stageReq(1))
		wantReason(t, err, CodeInternal, "record-write")
		if n := recordFiles(t, r.dir); n != 0 {
			t.Fatalf("%d records", n)
		}
		remove = func(string) error { return broken }
		_, err = r.m.Stage(t.Context(), stageReq(2))
		wantReason(t, err, CodeInternal, "record-write")
		// While the file is there, nothing says that the generation has no record.
		_, err = r.unmount(2)
		wantReason(t, err, CodeInternal, "record-write")
		wantReason(t, r.m.Clear("vol-a", "music-writer"), CodeInternal, "record-write")
		fsync, remove = oldSync, oldRemove
		if err := r.m.Clear("vol-a", "music-writer"); err != nil {
			t.Fatal(err)
		}
		r.restart()
		if rec, ok := r.m.Lookup(stagePath); ok {
			t.Fatalf("record %+v", rec)
		}
		r.stage(3)
	})
}
