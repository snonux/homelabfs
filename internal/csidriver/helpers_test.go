//go:build linux

package csidriver

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"git.buetow.org/homelabfs/internal/csidriver/fakehost"
	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/nodemount"
)

func refuse(code nodemount.Code, reason string) error {
	return &nodemount.Error{Code: code, Reason: reason}
}

var (
	volA, volB   = fakehost.ID(10), fakehost.ID(11)
	boot1, boot2 = fakehost.ID(20), fakehost.ID(21)
	hostAddr     = netip.MustParseAddr("10.9.0.1")
	viewA        = view{volA, "music-writer"}
	viewB        = view{volB, "sync-data"}
	errMount     = &nodemount.Error{Code: nodemount.CodeInternal, Reason: "mount-failed"}
)

type rig struct {
	t      *testing.T
	host   *fakehost.Host
	guest  *fakehost.Guest
	node   *Node
	boot   csirecord.ID
	filter error
	// window, if set, runs between the check of a call's paths and its mount.
	window func()
	dir    string
	// intents is the driver's state directory.
	intents string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, guest: fakehost.NewGuest(), boot: boot1, dir: t.TempDir(), intents: t.TempDir()}
	r.host = fakehost.New(t, fakehost.Claims(t, volA, volB), "r0", 2, hostAddr)
	r.ok(os.MkdirAll(filepath.Dir(r.staging(viewA)), 0o700), os.Mkdir(r.pods(), 0o700))
	r.restart()
	return r
}

// restart is a restart of the driver: only the host and the library remember.
func (r *rig) restart() {
	r.t.Helper()
	n, err := NewNode(NodeConfig{Worker: "r0", Boot: r.boot, Host: r.host, Mounts: r.guest, StateDir: r.intents, KubeletDir: r.dir, GuestFilter: func(context.Context) error {
		if r.window != nil {
			r.window()
		}
		return r.filter
	}})
	if err != nil {
		r.t.Fatal(err)
	}
	n.statfs = func(string) (unix.Statfs_t, error) {
		return unix.Statfs_t{Type: unix.NFS_SUPER_MAGIC, Bsize: 4096, Blocks: 100, Bfree: 40, Bavail: 30, Files: 10, Ffree: 4}, nil
	}
	r.node = n
}

func (r *rig) staging(v view) string {
	return filepath.Join(r.dir, "plugins/kubernetes.io/csi", "stage-"+v.Name)
}
func (r *rig) pods() string { return filepath.Join(r.dir, "pods") }

// target is kubelet's own path for the volume of a pod with this UID.
func (r *rig) target(pod string) string {
	return filepath.Join(r.pods(), pod, "volumes/kubernetes.io~csi/pv/mount")
}

func capability(mode csi.VolumeCapability_AccessMode_Mode) *csi.VolumeCapability {
	return &csi.VolumeCapability{AccessMode: &csi.VolumeCapability_AccessMode{Mode: mode},
		AccessType: &csi.VolumeCapability_Mount{Mount: &csi.VolumeCapability_MountVolume{}}}
}

func rwo() *csi.VolumeCapability {
	return capability(csi.VolumeCapability_AccessMode_SINGLE_NODE_WRITER)
}

func (r *rig) stageRequest(v view) *csi.NodeStageVolumeRequest {
	return &csi.NodeStageVolumeRequest{VolumeId: v.handle(), StagingTargetPath: r.staging(v), VolumeCapability: rwo()}
}

func (r *rig) publishRequest(v view, pod string) *csi.NodePublishVolumeRequest {
	return &csi.NodePublishVolumeRequest{VolumeId: v.handle(), StagingTargetPath: r.staging(v), TargetPath: r.target(pod), VolumeCapability: rwo(),
		VolumeContext: map[string]string{podUIDKey: pod, kubernetesPrefix + "pod.name": "x", ephemeralKey: "false"}}
}

func (r *rig) stage(v view) error {
	_, err := r.node.NodeStageVolume(r.t.Context(), r.stageRequest(v))
	return err
}

func (r *rig) unstage(v view) error {
	_, err := r.node.NodeUnstageVolume(r.t.Context(), &csi.NodeUnstageVolumeRequest{VolumeId: v.handle(), StagingTargetPath: r.staging(v)})
	return err
}

func (r *rig) publish(v view, pod string) error {
	_, err := r.node.NodePublishVolume(r.t.Context(), r.publishRequest(v, pod))
	return err
}

func (r *rig) unpublish(v view, pod string) error {
	_, err := r.node.NodeUnpublishVolume(r.t.Context(), &csi.NodeUnpublishVolumeRequest{VolumeId: v.handle(), TargetPath: r.target(pod)})
	return err
}

func (r *rig) ok(errs ...error) {
	r.t.Helper()
	if err := errors.Join(errs...); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) want(err error, code codes.Code, reason string) {
	r.t.Helper()
	wantStatus(r.t, err, code, reason)
}

func wantStatus(t *testing.T, err error, code codes.Code, reason string) {
	t.Helper()
	got, _, _ := strings.Cut(status.Convert(err).Message(), ":")
	if status.Code(err) != code || got != reason {
		t.Fatalf("got %v, want %s %s", err, code, reason)
	}
}

// clean requires that the view has left nothing: no mount, no stage, a free claim.
func (r *rig) clean(v view) {
	r.t.Helper()
	if s, c := r.host.Current(v.Volume), r.host.Claim(v.Volume); s != nil || c.Worker != "" || len(r.guest.Mounted) != 0 {
		r.t.Fatalf("left: stage %+v, claim %+v, mounts %v", s, c, r.guest.Mounted)
	}
}

func (r *rig) checkBoots(want ...csirecord.ID) {
	r.t.Helper()
	got := r.host.Boots()
	if len(got) != len(want) {
		r.t.Fatalf("boot IDs %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			r.t.Fatalf("boot IDs %v, want %v", got, want)
		}
	}
}

var (
	_ Host   = (*csihostapi.Client)(nil)
	_ Host   = (*fakehost.Host)(nil)
	_ Mounts = (*nodemount.Manager)(nil)
)

func wantCode(t *testing.T, err error, code codes.Code) {
	t.Helper()
	if status.Code(err) != code {
		t.Fatalf("got %v, want %s", err, code)
	}
}
