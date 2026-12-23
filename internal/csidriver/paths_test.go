//go:build linux

package csidriver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"git.buetow.org/homelabfs/internal/nodemount"
)

func exists(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("it was removed: %v", err)
	}
}

// at sends one call with the given paths; an empty one keeps the rig's.
func (r *rig) at(call, staging, target string) error {
	if staging == "" {
		staging = r.staging(viewA)
	}
	if target == "" {
		target = r.target("pod-1")
	}
	var err error
	switch ctx := r.t.Context(); call {
	case "stage":
		q := r.stageRequest(viewA)
		q.StagingTargetPath = staging
		_, err = r.node.NodeStageVolume(ctx, q)
	case "publish":
		q := r.publishRequest(viewA, "pod-1")
		q.StagingTargetPath, q.TargetPath = staging, target
		_, err = r.node.NodePublishVolume(ctx, q)
	case "unpublish":
		_, err = r.node.NodeUnpublishVolume(ctx, &csi.NodeUnpublishVolumeRequest{VolumeId: viewA.handle(), TargetPath: target})
	case "unstage":
		_, err = r.node.NodeUnstageVolume(ctx, &csi.NodeUnstageVolumeRequest{VolumeId: viewA.handle(), StagingTargetPath: staging})
	}
	return err
}

// Whoever reaches the socket names only kubelet's own places, in every call. A
// refused call asks the host nothing and touches nothing.
func TestNodePathsOutsideKubelet(t *testing.T) {
	r := newRig(t)
	outside := filepath.Join(t.TempDir(), "empty")
	plugin := filepath.Join(r.dir, "plugins/csi.homelabfs.buetow.org")
	// The volume directories of pod-1: a real one, links out and to the real one, a file.
	csiDir := filepath.Dir(filepath.Dir(r.target("pod-1")))
	real := filepath.Join(csiDir, "real/mount")
	r.ok(os.Mkdir(outside, 0o700), os.Mkdir(plugin, 0o700), os.MkdirAll(real, 0o700),
		os.Mkdir(r.staging(viewB), 0o700), os.Symlink(outside, filepath.Join(csiDir, "link")), os.Symlink(filepath.Dir(real), filepath.Join(csiDir, "inside")),
		os.Symlink(outside, r.staging(viewA)+"-link"), os.WriteFile(filepath.Join(csiDir, "file"), nil, 0o600))
	stagingRoot, pod := filepath.Dir(r.staging(viewA)), filepath.Join(r.pods(), "pod-1")
	bad := map[string][]string{
		"staging-path": {outside, r.target("x"), stagingRoot, stagingRoot + "-x/y", filepath.Join(plugin, "x"), filepath.Join(r.dir, "plugins"), r.staging(viewA) + "-link/x"},
		"target-path": {outside, r.staging(viewB), r.dir, r.pods(), filepath.Join(r.dir, "pods-x/y"),
			filepath.Join(csiDir, "link/mount"), filepath.Join(csiDir, "inside/mount"), filepath.Join(csiDir, "file/mount"),
			// Not kubelet's own form.
			filepath.Join(r.pods(), "x"), pod, csiDir, filepath.Join(csiDir, "mount"), filepath.Join(csiDir, "pv"), real + "/x", real + "/mount", filepath.Join(csiDir, "pv/other"),
			filepath.Join(csiDir, "a/b/mount"), pod + "/volumes/kubernetes.io~empty-dir/pv/mount", pod + "/volumes/kubernetes.io~csi-x/pv/mount",
			pod + "/volume-subpaths/kubernetes.io~csi/pv/mount", pod + "/volumes/x/kubernetes.io~csi/pv/mount", r.pods() + "/a/b/volumes/kubernetes.io~csi/pv/mount",
			r.pods() + "/volumes/kubernetes.io~csi/pv/mount", r.pods() + "//volumes/kubernetes.io~csi/pv/mount", csiDir + "//mount",
			csiDir + "/../mount", r.pods() + "/../volumes/kubernetes.io~csi/pv/mount", csiDir + "/./mount", r.target("pod-1") + "/"},
	}
	for _, c := range []struct{ call, reason string }{
		{"stage", "staging-path"}, {"unstage", "staging-path"}, {"publish", "staging-path"}, {"publish", "target-path"}, {"unpublish", "target-path"},
	} {
		for _, p := range bad[c.reason] {
			t.Run(c.call+" "+strings.TrimPrefix(p, r.dir), func(t *testing.T) {
				staging, target := p, ""
				if c.reason == "target-path" {
					staging, target = "", p
				}
				wantStatus(t, r.at(c.call, staging, target), codes.InvalidArgument, c.reason)
			})
		}
	}
	for _, p := range []string{outside, plugin, real, r.staging(viewB)} {
		exists(t, p)
	}
	if calls := r.host.Calls(); len(calls) != 0 || r.guest.Made != 0 {
		t.Fatalf("calls %v, %d mounts", calls, r.guest.Made)
	}
}

// Another mount below kubelet's directory, as another pod's volume is one, is no
// place for a target either.
func TestNodePathsOverAnotherMount(t *testing.T) {
	r := newRig(t)
	r.ok(os.Mkdir(filepath.Join(r.pods(), "proc"), 0o700))
	// /proc is a mount of every Linux machine; nothing is mounted by this test.
	wantStatus(t, checkPlace("/proc/sys", "/", "target-path"), codes.InvalidArgument, "target-path")
	r.ok(checkPlace(filepath.Join(r.pods(), "proc/x"), r.pods(), "target-path"))
}

// A pod can change what lies in its own disk-backed emptyDir at any time, also
// between the check of a path and its mount. The three cases of the second review:
// nothing is mounted there, so nothing can be led elsewhere or left behind.
func TestNodeTargetsThatAPodCanChange(t *testing.T) {
	type pod struct {
		*rig
		parent, outside string
	}
	target := func(p pod) string { return filepath.Join(p.parent, "mount") }
	swap := func(p pod) error { // for a link to a directory outside kubelet's
		return errors.Join(os.Rename(p.parent, p.parent+"-real"), os.Symlink(p.outside, p.parent))
	}
	back := func(p pod) error { return errors.Join(os.Remove(p.parent), os.Rename(p.parent+"-real", p.parent)) }
	for name, attack := range map[string]func(*testing.T, pod){
		"blind swapping": func(t *testing.T, p pod) {
			stop, done := make(chan struct{}), make(chan error, 1)
			go func() {
				for {
					if err := errors.Join(swap(p), back(p)); err != nil {
						done <- err
						return
					}
					select {
					case <-stop:
						done <- nil
						return
					case <-time.After(100 * time.Microsecond):
					}
				}
			}()
			accepted := 0
			for range 200 {
				if err := p.at("publish", "", target(p)); status.Code(err) != codes.InvalidArgument {
					accepted++
				}
			}
			close(stop)
			p.ok(<-done)
			if accepted != 0 {
				t.Errorf("%d of 200 publishes were not refused", accepted)
			}
		},
		"one swap right before the mount": func(t *testing.T, p pod) {
			p.window = func() { p.window = nil; p.ok(swap(p)) }
			err := p.at("publish", "", target(p))
			if status.Code(err) != codes.InvalidArgument {
				t.Errorf("publish: %v", err)
			}
		},
		"the parent renamed after the publish": func(t *testing.T, p pod) {
			err := p.at("publish", "", target(p))
			p.ok(os.Rename(p.parent, p.parent+"-gone"))
			if end := p.at("unpublish", "", target(p)); status.Code(err) != codes.InvalidArgument || status.Code(end) != codes.InvalidArgument {
				t.Errorf("publish: %v, unpublish: %v", err, end)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := pod{rig: newRig(t), outside: t.TempDir()}
			p.parent = filepath.Join(p.pods(), "pod-1/volumes/kubernetes.io~empty-dir/cache/pv")
			p.ok(os.MkdirAll(p.parent, 0o700), p.stage(viewA))
			attack(t, p)
			if left, err := os.ReadDir(p.outside); err != nil || len(left) != 0 {
				t.Errorf("outside kubelet's directory: %v %v", left, err)
			}
			if p.guest.Made != 1 {
				t.Errorf("%d mounts beside the stage", p.guest.Made-1)
			}
		})
	}
}

// A target is that of the pod that the request names.
func TestNodeTargetOfAnotherPod(t *testing.T) {
	r := newRig(t)
	r.ok(r.stage(viewA))
	r.host.Calls()
	for _, pod := range []string{"pod-2", "pod", "pod-1/", "pod-1/volumes"} {
		q := r.publishRequest(viewA, "pod-1")
		q.VolumeContext[podUIDKey] = pod
		_, err := r.node.NodePublishVolume(t.Context(), q)
		wantStatus(t, err, codes.InvalidArgument, "target-path")
	}
	if calls := r.host.Calls(); len(calls) != 0 || r.guest.Made != 1 {
		t.Fatalf("calls %v, %d mounts", calls, r.guest.Made)
	}
	r.ok(r.publish(viewA, "pod-1"), r.unpublish(viewA, "pod-1"), r.unstage(viewA))
	r.clean(viewA)
}

// Unpublish removes a directory only if a record says that it was this view's
// target.
func TestNodeRemovesOnlyRecordedTargets(t *testing.T) {
	r := newRig(t)
	r.ok(os.MkdirAll(r.target("other"), 0o700), r.stage(viewA), r.unpublish(viewA, "other"))
	exists(t, r.target("other"))
	r.ok(r.publish(viewA, "pod-1"))
	r.restart()
	r.ok(r.unpublish(viewA, "pod-1"))
	if _, err := os.Lstat(r.target("pod-1")); !errors.Is(err, unix.ENOENT) {
		t.Fatalf("a recorded target is left: %v", err)
	}
	r.ok(r.unpublish(viewA, "pod-1"), r.unpublish(viewA, "never-made"), r.unstage(viewA))
	r.clean(viewA)
}

// Without the filter rules nothing is published, but what was can be ended.
func TestNodePublishNeedsTheFilter(t *testing.T) {
	r := newRig(t)
	r.ok(r.stage(viewA), r.publish(viewA, "pod-1"))
	r.host.Calls()
	r.filter = errors.New("no table")
	r.want(r.publish(viewA, "pod-2"), codes.FailedPrecondition, "guest-filter-missing")
	r.want(r.publish(viewA, "pod-1"), codes.Unavailable, "guest-filter-missing") // kubelet must not forget it
	if r.guest.Made != 2 {
		t.Fatalf("%d mounts", r.guest.Made)
	}
	r.ok(r.unpublish(viewA, "pod-1"), r.unstage(viewA))
	r.clean(viewA)
}

// A driver with another kubelet directory could never end these mounts.
func TestNewNodeKubeletDirMoved(t *testing.T) {
	r := newRig(t)
	r.ok(r.stage(viewA))
	c := r.node.c
	c.KubeletDir = t.TempDir()
	c.GuestFilter = func(context.Context) error { return nil }
	if _, err := NewNode(c); err == nil || !strings.Contains(err.Error(), r.staging(viewA)) {
		t.Fatalf("accepted a mount outside: %v", err)
	}
	r.ok(r.unstage(viewA))
	if _, err := NewNode(c); err != nil {
		t.Fatal(err)
	}
	// Nor one that is no target of kubelet's.
	odd := filepath.Join(c.KubeletDir, "pods/pod-1/volumes/kubernetes.io~empty-dir/pv/mount")
	r.guest.Known[odd] = nodemount.Record{ID: viewA.identity(1, 1), Target: odd, Phase: nodemount.PhaseMounted}
	if _, err := NewNode(c); err == nil || !strings.Contains(err.Error(), odd) {
		t.Fatalf("accepted a mount that no unpublish can name: %v", err)
	}
}
