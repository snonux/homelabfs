//go:build linux

package csiintegration

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"git.buetow.org/homelabfs/internal/csirecord"
)

// The case is kubelet: it makes the parent directories, sends the CSI calls over
// the driver's socket and repeats those that say so.

const callTimeout = 40 * time.Second

var (
	writer = capability(csi.VolumeCapability_AccessMode_SINGLE_NODE_WRITER)
	reader = capability(csi.VolumeCapability_AccessMode_MULTI_NODE_READER_ONLY)
)

func capability(mode csi.VolumeCapability_AccessMode_Mode) *csi.VolumeCapability {
	return &csi.VolumeCapability{
		AccessMode: &csi.VolumeCapability_AccessMode{Mode: mode},
		AccessType: &csi.VolumeCapability_Mount{Mount: &csi.VolumeCapability_MountVolume{}},
	}
}

func (e *export) handle() string { return e.volume.String() + "/" + viewName }

func (e *export) call(f func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(e.w.l.t.Context(), callTimeout)
	defer cancel()
	return f(ctx)
}

func (e *export) stageIn(ctx context.Context) error {
	if err := os.MkdirAll(filepath.Dir(e.staging()), 0o700); err != nil {
		return err
	}
	_, err := e.w.node.NodeStageVolume(ctx, &csi.NodeStageVolumeRequest{VolumeId: e.handle(), StagingTargetPath: e.staging(), VolumeCapability: e.mode})
	return err
}

func (e *export) stage() error { return e.call(e.stageIn) }

func (e *export) publish(pod string) error {
	return e.call(func(ctx context.Context) error {
		if err := os.MkdirAll(filepath.Dir(e.target(pod)), 0o700); err != nil {
			return err
		}
		_, err := e.w.node.NodePublishVolume(ctx, &csi.NodePublishVolumeRequest{VolumeId: e.handle(), StagingTargetPath: e.staging(), TargetPath: e.target(pod),
			VolumeCapability: e.mode, VolumeContext: map[string]string{"csi.storage.k8s.io/pod.uid": pod}})
		return err
	})
}

func (e *export) unpublish(pod string) error {
	return e.call(func(ctx context.Context) error {
		_, err := e.w.node.NodeUnpublishVolume(ctx, &csi.NodeUnpublishVolumeRequest{VolumeId: e.handle(), TargetPath: e.target(pod)})
		return err
	})
}

func (e *export) unstage() error {
	return e.call(func(ctx context.Context) error {
		_, err := e.w.node.NodeUnstageVolume(ctx, &csi.NodeUnstageVolumeRequest{VolumeId: e.handle(), StagingTargetPath: e.staging()})
		return err
	})
}

// works repeats a call as kubelet does until it succeeds. An answer that no
// repetition changes fails the case.
func (e *export) works(what string, f func() error) {
	e.w.l.t.Helper()
	e.w.l.until(what, func() error {
		err := f()
		switch status.Code(err) {
		case codes.OK, codes.Unavailable, codes.DeadlineExceeded, codes.Aborted:
			return err
		}
		e.w.l.t.Fatalf("%s: %v", what, err)
		return nil
	})
}

// up stages the volume and publishes it for a pod.
func (e *export) up(pod string) {
	e.w.l.t.Helper()
	e.works("stage", e.stage)
	e.works("publish", func() error { return e.publish(pod) })
}

// down is what kubelet does once the pods have ended.
func (e *export) down(pods ...string) {
	e.w.l.t.Helper()
	for _, pod := range pods {
		e.works("unpublish", func() error { return e.unpublish(pod) })
	}
	e.works("unstage", e.unstage)
	e.w.l.step("%s at %s: unpublished and unstaged", e.name, e.w.name)
}

func (l *lab) wantError(err error, code codes.Code, reason string) {
	l.t.Helper()
	if status.Code(err) != code || !strings.Contains(err.Error(), reason) {
		l.t.Fatalf("got %v, want %s %s", err, code, reason)
	}
}

// generations are what a restart or a repeated call must not change: the stage,
// the publications and the mounts themselves.
type generations struct {
	stage  uint64
	pods   map[string]uint64
	mounts string
}

func (e *export) generations() generations {
	e.w.l.t.Helper()
	st := e.ready()
	if st.Stage == nil || st.Stage.State != csirecord.Staged {
		e.w.l.t.Fatalf("not staged: %+v", st)
	}
	g := generations{stage: st.Stage.Generation, pods: map[string]uint64{}}
	targets := []string{e.staging()}
	for _, p := range st.Stage.Publications {
		g.pods[p.Pod] = p.Generation
		targets = append(targets, e.target(p.Pod))
	}
	var here []mount
	for _, m := range mounts(e.w.l.t) {
		if m.target == e.staging() || strings.HasSuffix(m.target, "/"+e.name+"/mount") && strings.HasPrefix(m.target, e.w.path("kubelet/pods")) {
			here = append(here, m)
			g.mounts += fmt.Sprintf("%+v\n", m)
		}
	}
	must(e.w.l.t, oneNFSMountEach(here, targets))
	return g
}

// oneNFSMountEach wants one mount at each target, of type nfs, and no other. Without
// a mount a pod's files go to the local directory below, and two empty lists of
// mounts are the same.
func oneNFSMountEach(here []mount, targets []string) error {
	for _, target := range targets {
		n := 0
		for _, m := range here {
			if m.target == target && m.fstype == "nfs" {
				n++
			}
		}
		if n != 1 {
			return fmt.Errorf("%d NFS mounts at %s, want 1; all: %+v", n, target, here)
		}
	}
	if len(here) != len(targets) {
		return fmt.Errorf("%d mounts for %q: %+v", len(here), targets, here)
	}
	return nil
}

func (e *export) wantSame(want generations) {
	e.w.l.t.Helper()
	if got := e.generations(); fmt.Sprint(got) != fmt.Sprint(want) {
		e.w.l.t.Fatalf("%s changed:\n%+v\nbefore:\n%+v", e.name, got, want)
	}
}

type mount struct{ id, device, root, target, fstype, source string }

// mounts reads this mount namespace, which every process of the case shares.
func mounts(t *testing.T) (out []mount) {
	t.Helper()
	raw, err := os.ReadFile("/proc/self/mountinfo")
	must(t, err)
	for line := range strings.Lines(string(raw)) {
		left, right, _ := strings.Cut(line, " - ")
		l, r := strings.Fields(left), strings.Fields(right)
		out = append(out, mount{id: l[0], device: l[2], root: l[3], target: l[4], fstype: r[0], source: r[1]})
	}
	return out
}

func nfsMounts(t *testing.T) (out []mount) {
	t.Helper()
	for _, m := range mounts(t) {
		if m.fstype == "nfs" {
			out = append(out, m)
		}
	}
	return out
}

// mountsAt are the mounts on one path.
func (l *lab) mountsAt(path string) (out []mount) {
	l.t.Helper()
	for _, m := range mounts(l.t) {
		if m.target == path {
			out = append(out, m)
		}
	}
	return out
}

// save writes and syncs a file as a pod does.
func save(name, text string) error {
	f, err := os.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	return errors.Join(err, f.Sync(), f.Close())
}

func (l *lab) wantFile(name, want string) {
	l.t.Helper()
	if got, err := os.ReadFile(name); err != nil || string(got) != want {
		l.t.Fatalf("%s has %q (%v), want %q", name, got, err, want)
	}
}

func (l *lab) wantIO(what string, err error) {
	l.t.Helper()
	if !errors.Is(err, syscall.EIO) {
		l.t.Fatalf("%s: %v, want an I/O error", what, err)
	}
}
