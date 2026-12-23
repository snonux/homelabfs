//go:build linux

package csidriver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"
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
	r.ok(os.Mkdir(outside, 0o700), os.Mkdir(plugin, 0o700), os.Mkdir(r.target("real"), 0o700), os.Mkdir(r.target("real/x"), 0o700),
		os.Mkdir(r.staging(viewB), 0o700), os.Symlink(outside, r.target("link")), os.Symlink(r.target("real"), r.target("inside")),
		os.Symlink(outside, r.staging(viewA)+"-link"), os.WriteFile(r.target("file"), nil, 0o600))
	stagingRoot := filepath.Dir(r.staging(viewA))
	bad := map[string][]string{
		"staging-path": {outside, r.target("x"), stagingRoot, stagingRoot + "-x/y", filepath.Join(plugin, "x"), filepath.Join(r.dir, "plugins"), r.staging(viewA) + "-link/x"},
		"target-path": {outside, r.staging(viewB), r.dir, filepath.Join(r.dir, "pods"), filepath.Join(r.dir, "pods-x/y"), r.target("link/x"),
			r.target("inside/x"), r.target("file/x")},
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
	for _, p := range []string{outside, plugin, r.target("real/x"), r.staging(viewB)} {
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
	r.ok(os.Mkdir(r.target("proc"), 0o700))
	// /proc is a mount of every Linux machine; nothing is mounted by this test.
	wantStatus(t, checkPlace("/proc/sys", "/", "target-path"), codes.InvalidArgument, "target-path")
	r.ok(checkPlace(r.target("proc/x"), filepath.Join(r.dir, "pods"), "target-path"))
}

// Unpublish removes a directory only if a record says that it was this view's
// target.
func TestNodeRemovesOnlyRecordedTargets(t *testing.T) {
	r := newRig(t)
	r.ok(os.Mkdir(r.target("other"), 0o700), r.stage(viewA), r.unpublish(viewA, "other"))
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
}
