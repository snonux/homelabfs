//go:build linux

package csihostapi_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"git.buetow.org/homelabfs/internal/csidriver"
	"git.buetow.org/homelabfs/internal/csidriver/fakehost"
	"git.buetow.org/homelabfs/internal/csihostapi"
)

// TestCSINodeServiceLateRequest: a request that its caller gave up goes on inside
// the real server, after the node service has staged or published again. It must
// not end what is mounted then (B1), nor leave a claim (B2).
func TestCSINodeServiceLateRequest(t *testing.T) {
	dir := t.TempDir()
	staging, target := filepath.Join(dir, "plugins/kubernetes.io/csi/stage"), filepath.Join(dir, "pods/pod-1/volumes/kubernetes.io~csi/pv/mount")
	handle := csihostapi.PausedVolume.String() + "/music-writer"
	capability := &csi.VolumeCapability{AccessMode: &csi.VolumeCapability_AccessMode{Mode: csi.VolumeCapability_AccessMode_SINGLE_NODE_WRITER},
		AccessType: &csi.VolumeCapability_Mount{Mount: &csi.VolumeCapability_MountVolume{}}}
	type rig struct {
		host  csihostapi.PausedHost
		guest *fakehost.Guest
		node  *csidriver.Node
	}
	start := func(t *testing.T) *rig {
		t.Helper()
		r := &rig{host: csihostapi.NewPausedHost(t), guest: fakehost.NewGuest()}
		var err error
		r.node, err = csidriver.NewNode(csidriver.NodeConfig{Worker: "r0", Boot: csihostapi.PausedBoot, Host: r.host, Mounts: r.guest, StateDir: t.TempDir(), KubeletDir: dir,
			GuestFilter: func(context.Context) error { return nil }})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	type call func(context.Context, *rig) error
	var (
		stage call = func(ctx context.Context, r *rig) error {
			_, err := r.node.NodeStageVolume(ctx, &csi.NodeStageVolumeRequest{VolumeId: handle, StagingTargetPath: staging, VolumeCapability: capability})
			return err
		}
		unstage call = func(ctx context.Context, r *rig) error {
			_, err := r.node.NodeUnstageVolume(ctx, &csi.NodeUnstageVolumeRequest{VolumeId: handle, StagingTargetPath: staging})
			return err
		}
		publish call = func(ctx context.Context, r *rig) error {
			_, err := r.node.NodePublishVolume(ctx, &csi.NodePublishVolumeRequest{VolumeId: handle, StagingTargetPath: staging, TargetPath: target,
				VolumeCapability: capability, VolumeContext: map[string]string{"csi.storage.k8s.io/pod.uid": "pod-1"}})
			return err
		}
		unpublish call = func(ctx context.Context, r *rig) error {
			_, err := r.node.NodeUnpublishVolume(ctx, &csi.NodeUnpublishVolumeRequest{VolumeId: handle, TargetPath: target})
			return err
		}
	)
	ok := func(t *testing.T, r *rig, calls ...call) {
		t.Helper()
		for i, c := range calls {
			if err := c(t.Context(), r); err != nil {
				t.Fatalf("call %d: %v", i, err)
			}
		}
	}
	// giveUp sends the call and leaves it once its request is inside the server.
	giveUp := func(t *testing.T, r *rig, o csihostapi.Operation, c call) (finish func()) {
		t.Helper()
		reached, done, release := r.host.Pause(o)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		result := make(chan error, 1)
		go func() { result <- c(ctx, r) }()
		select {
		case <-reached:
		case err := <-result:
			t.Fatalf("%s was not sent: %v", o, err)
		case <-time.After(10 * time.Second):
			t.Fatalf("%s did not arrive", o)
		}
		cancel()
		if err := <-result; status.Code(err) != codes.DeadlineExceeded {
			t.Fatalf("got %v", err)
		}
		return func() { release(); <-done }
	}
	mounted := func(t *testing.T, r *rig) {
		t.Helper()
		s, there := r.host.Current()
		rec := r.guest.Known[staging]
		if c := r.host.Claim(t); !there || c.Worker != "r0" || c.Stage != rec.ID.Stage || s.Generation != rec.ID.Stage || !r.guest.Mounted[staging] {
			t.Fatalf("claim %+v, stage %+v, record %+v", c, s, rec)
		}
	}
	free := func(t *testing.T, r *rig) {
		t.Helper()
		if s, there := r.host.Current(); there || r.host.Claim(t).Worker != "" || len(r.guest.Mounted) != 0 {
			t.Fatalf("stage %+v, claim %+v, mounts %v", s, r.host.Claim(t), r.guest.Mounted)
		}
	}
	t.Run("Unstage", func(t *testing.T) {
		r := start(t)
		ok(t, r, stage)
		finish := giveUp(t, r, csihostapi.OpUnstage, unstage)
		ok(t, r, stage)
		finish()
		mounted(t, r)
		ok(t, r, publish, unpublish, unstage)
		free(t, r)
	})
	t.Run("Unstage of a stage without a record", func(t *testing.T) {
		r := start(t)
		giveUp(t, r, csihostapi.OpStage, stage)() // it took effect; nobody was told
		finish := giveUp(t, r, csihostapi.OpUnstage, unstage)
		ok(t, r, stage)
		finish()
		mounted(t, r)
		ok(t, r, unstage)
		free(t, r)
	})
	t.Run("Unpublish of a publication without a record", func(t *testing.T) {
		r := start(t)
		ok(t, r, stage)
		giveUp(t, r, csihostapi.OpPublish, publish)()
		finish := giveUp(t, r, csihostapi.OpUnpublish, unpublish)
		ok(t, r, publish)
		finish()
		mounted(t, r)
		if s, _ := r.host.Current(); len(s.Publications) != 1 || s.Publications[0].Generation != r.guest.Known[target].ID.Publication {
			t.Fatalf("publications %+v, bound %+v", s.Publications, r.guest.Known[target].ID)
		}
		ok(t, r, unpublish, unstage)
		free(t, r)
	})
	t.Run("Stage", func(t *testing.T) {
		r := start(t)
		finish := giveUp(t, r, csihostapi.OpStage, stage)
		ok(t, r, unstage)
		finish()
		if r.host.Claim(t).Worker != "r0" {
			t.Fatal("the late Stage did not take the claim")
		}
		ok(t, r, unpublish) // any next contact
		free(t, r)
	})
	// B2a: the Stage has passed the authority check when the authority changes, so
	// it still succeeds, and the host readopts it under the new authority.
	t.Run("Stage across an authority change", func(t *testing.T) {
		r := start(t)
		finish := giveUp(t, r, csihostapi.StageChecked, stage)
		r.host.Transition(t)
		ok(t, r, unstage)
		ok(t, r, unpublish, unpublish) // contacts that find nothing
		finish()
		if r.host.Claim(t).Worker != "r0" {
			t.Fatal("the late Stage did not take the claim")
		}
		ok(t, r, unpublish) // any next contact
		free(t, r)
	})
}
