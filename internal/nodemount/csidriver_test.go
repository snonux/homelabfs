//go:build linux

package nodemount_test

import (
	"context"
	"net/netip"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"git.buetow.org/homelabfs/internal/csidriver"
	"git.buetow.org/homelabfs/internal/csidriver/fakehost"
	"git.buetow.org/homelabfs/internal/metrics"
	"git.buetow.org/homelabfs/internal/nodemount"
)

// TestCSINodeServiceOverTheLibrary runs the CSI node service with this library
// instead of the stand-in that its own tests use.
func TestCSINodeServiceOverTheLibrary(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server, volume := netip.MustParseAddr("10.9.0.1"), fakehost.ID(10)
		host := fakehost.New(t, fakehost.Claims(t, volume), "r0", 2, server)
		guest, dir, intents := nodemount.NewFakeGuest(t), t.TempDir(), t.TempDir()
		var waits csidriver.WaitMetrics
		var m *nodemount.Manager
		var node *csidriver.Node
		start := func() {
			t.Helper()
			if m != nil {
				if err := m.Close(); err != nil {
					t.Fatal(err)
				}
			}
			m = guest.Open(t, dir, server, csidriver.Export{Host: host}, waits.Observe)
			var err error
			node, err = csidriver.NewNode(csidriver.NodeConfig{Worker: "r0", Boot: fakehost.ID(20), Host: host, Mounts: m, StateDir: intents, KubeletDir: "/kubelet", GuestFilter: func(context.Context) error { return nil }})
			if err != nil {
				t.Fatal(err)
			}
		}
		start()
		const target = "/kubelet/pods/pod-1/volumes/kubernetes.io~csi/pv/mount"
		handle := volume.String() + "/music-writer"
		capability := &csi.VolumeCapability{AccessMode: &csi.VolumeCapability_AccessMode{Mode: csi.VolumeCapability_AccessMode_SINGLE_NODE_WRITER},
			AccessType: &csi.VolumeCapability_Mount{Mount: &csi.VolumeCapability_MountVolume{}}}
		stage := func() error {
			_, err := node.NodeStageVolume(t.Context(), &csi.NodeStageVolumeRequest{VolumeId: handle, StagingTargetPath: "/kubelet/plugins/kubernetes.io/csi/stage", VolumeCapability: capability})
			return err
		}
		publish := func() error {
			_, err := node.NodePublishVolume(t.Context(), &csi.NodePublishVolumeRequest{VolumeId: handle, StagingTargetPath: "/kubelet/plugins/kubernetes.io/csi/stage", TargetPath: target,
				VolumeCapability: capability, VolumeContext: map[string]string{"csi.storage.k8s.io/pod.uid": "pod-1"}})
			return err
		}
		unpublish := func() error {
			_, err := node.NodeUnpublishVolume(t.Context(), &csi.NodeUnpublishVolumeRequest{VolumeId: handle, TargetPath: target})
			return err
		}
		unstage := func() error {
			_, err := node.NodeUnstageVolume(t.Context(), &csi.NodeUnstageVolumeRequest{VolumeId: handle, StagingTargetPath: "/kubelet/plugins/kubernetes.io/csi/stage"})
			return err
		}
		ok := func(f func() error) {
			t.Helper()
			if err := f(); err != nil {
				t.Fatal(err)
			}
		}
		want := func(f func() error, code codes.Code, reason string) {
			t.Helper()
			if err := f(); status.Code(err) != code || !strings.HasPrefix(status.Convert(err).Message(), reason+":") {
				t.Fatalf("got %v, want %s %s", err, code, reason)
			}
		}
		// The mount command blocks; the driver restarts; the next call joins it.
		release := guest.HoldMount()
		want(stage, codes.DeadlineExceeded, "mount-running")
		start()
		time.AfterFunc(5*time.Second, release)
		ok(stage)
		ok(stage)
		ok(publish)
		ok(publish)
		if commands, mounts := guest.Commands(); commands != 2 || mounts != 2 {
			t.Fatalf("%d commands, %d mounts", commands, mounts)
		}
		want(unstage, codes.FailedPrecondition, "live-publications")
		// The daemon restarts and the umount is busy for a while: the window.
		host.Restart()
		ok(unpublish)
		ok(unpublish)
		guest.Busy(3)
		guest.LatePage(server, true)
		want(unstage, codes.Unavailable, "superblock-alive")
		if host.Current(volume) == nil || host.Claim(volume).Worker != "r0" {
			t.Fatal("the stage ended before the last page was written")
		}
		start()
		guest.LatePage(server, false)
		ok(unstage)
		ok(unstage)
		if s, c := host.Current(volume), host.Claim(volume); s != nil || c.Worker != "" {
			t.Fatalf("stage %+v, claim %+v", s, c)
		}
		raw, err := metrics.Encode(waits.Families())
		if err != nil || !strings.Contains(string(raw), `homelabfs_csi_umount_attempts_total{outcome="unmounted",view="music-writer",volume="`+volume.String()+`"} 5`) {
			t.Fatalf("%v\n%s", err, raw)
		}
		// The volume can be used again, also when the unstage was interrupted.
		ok(stage)
		guest.Busy(1)
		want(unstage, codes.Internal, "umount-busy")
		ok(stage)
		ok(publish)
		if s := host.Current(volume); s.Generation != 3 || len(s.Publications) != 1 {
			t.Fatalf("stage %+v", s)
		}
	})
}
