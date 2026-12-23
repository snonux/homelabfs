//go:build linux

package daemoncli

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/container-storage-interface/spec/lib/go/csi"

	"git.buetow.org/homelabfs/internal/csidriver"
	"git.buetow.org/homelabfs/internal/csidriver/fakehost"
	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/vfs"
)

// kubelet drives the real node service, which asks the real daemon over the host API. Only
// the guest's mounts are a stand-in.
type kubelet struct {
	t             *testing.T
	node          *csidriver.Node
	handle, stage string
}

func newKubelet(r *csiRig) *kubelet {
	r.t.Helper()
	if os.Geteuid() != 0 {
		r.t.Skip("needs root: the host API's real client connects from a reserved source port")
	}
	raw, err := os.ReadFile(r.pki.ca)
	if err != nil {
		r.t.Fatal(err)
	}
	block, _ := pem.Decode(raw)
	ca, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		r.t.Fatal(err)
	}
	host, err := csihostapi.NewClient(csihostapi.ClientConfig{Cluster: csiTestCluster, Worker: r.file.Worker, Certificate: r.client, ServerCA: ca,
		Host: netip.AddrPortFrom(netip.MustParseAddr("127.0.0.2"), uint16(r.file.APIPort))})
	if err != nil {
		r.t.Fatal(err)
	}
	dir, err := filepath.EvalSymlinks(r.t.TempDir())
	if err != nil {
		r.t.Fatal(err)
	}
	state := filepath.Join(dir, "state")
	if err := os.Mkdir(state, 0o700); err != nil {
		r.t.Fatal(err)
	}
	k := &kubelet{t: r.t, handle: r.volume.String() + "/" + r.file.View, stage: filepath.Join(dir, "plugins/kubernetes.io/csi/pv")}
	k.node, err = csidriver.NewNode(csidriver.NodeConfig{Worker: r.file.Worker, Boot: csiTestBoot, Host: host, Mounts: fakehost.NewGuest(), StateDir: state, KubeletDir: dir,
		GuestFilter: func(context.Context) error { return nil }})
	if err != nil {
		r.t.Fatal(err)
	}
	return k
}

func (k *kubelet) mustStage() {
	k.t.Helper()
	capability := &csi.VolumeCapability{AccessMode: &csi.VolumeCapability_AccessMode{Mode: csi.VolumeCapability_AccessMode_SINGLE_NODE_WRITER},
		AccessType: &csi.VolumeCapability_Mount{Mount: &csi.VolumeCapability_MountVolume{}}}
	if _, err := k.node.NodeStageVolume(k.t.Context(), &csi.NodeStageVolumeRequest{VolumeId: k.handle, StagingTargetPath: k.stage, VolumeCapability: capability}); err != nil {
		k.t.Fatal(err)
	}
}

func (k *kubelet) unstage() error {
	_, err := k.node.NodeUnstageVolume(k.t.Context(), &csi.NodeUnstageVolumeRequest{VolumeId: k.handle, StagingTargetPath: k.stage})
	return err
}

// cutOffUnstage leaves the records as a daemon does that is killed in the middle of the guest's
// Unstage: the end is recorded, the export was not closed.
func (r *csiRig) cutOffUnstage() (stage uint64) {
	r.t.Helper()
	fs, err := vfs.NewOS(r.t.Context(), filepath.Join(r.file.Dir, "records"))
	if err != nil {
		r.t.Fatal(err)
	}
	incarnation := csirecord.ID(uuidN(45))
	records, err := csirecord.Open(r.t.Context(), fs, r.claims, incarnation)
	if err != nil {
		r.t.Fatal(err)
	}
	a := csirecord.Authority{Incarnation: incarnation, Epoch: 1, Closure: strings.Repeat("ab", 32)}
	cur, _ := records.Current(r.volume)
	killed := errors.New("killed")
	err = errors.Join(records.Readopt(r.t.Context(), r.volume, a),
		records.Unstage(r.t.Context(), csirecord.StageRef{Volume: r.volume, View: r.file.View, Boot: csiTestBoot, Stage: cur.Generation}, a, func(context.Context) error { return killed }))
	if cur, _ = records.Current(r.volume); !errors.Is(err, killed) || cur.State != csirecord.Closing {
		r.t.Fatal(cur.State, err)
	}
	if err := fs.Close(); err != nil {
		r.t.Fatal(err)
	}
	return cur.Generation
}

// oneLook runs a daemon until it has read the claim.
func (r *csiRig) oneLook() {
	r.t.Helper()
	looked := make(chan struct{}, 1)
	r.claims.AfterRead(func() {
		select {
		case looked <- struct{}{}:
		default:
		}
	})
	_, stop := startNFSServe(r.t, r.config)
	select {
	case <-looked:
	case <-time.After(30 * time.Second):
		r.t.Fatal("the daemon does not look at the claim")
	}
	if err := stop(); err != nil {
		r.t.Fatal(err)
	}
}

// TestDriverFreesNoRestoredClaim (task wc5): the guest's Unstage was cut off, a daemon saw the
// claim held by another worker, and then the claim names the stage again. The driver goes on
// with its Unstage by itself. That must not free the claim beside the other worker's stage.
func TestDriverFreesNoRestoredClaim(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	k := newKubelet(r)
	_, stop := startNFSServe(t, r.config)
	r.ready()
	k.mustStage()
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	stage := r.cutOffUnstage()
	own := r.claims
	r.claims = r.othersClaim()
	r.oneLook()
	r.claims = own

	_, stop = startNFSServe(t, r.config)
	r.refusing()
	for range 3 {
		err := k.unstage()
		if c, cerr := csirecord.ReadClaim(t.Context(), own, r.volume); cerr != nil || c.Claim.Stage != stage {
			t.Fatalf("the driver's Unstage (%v) freed the claim beside the other worker: stage %d, %v", err, c.Claim.Stage, cerr)
		}
		if err == nil {
			t.Fatal("the driver believes that the stage has ended")
		}
	}
	if _, err := r.endRefused(stage, false); err == nil || !strings.Contains(err.Error(), csirecord.ErrClaimNamed.Error()) {
		t.Fatal("the short confirmation:", err)
	}
	if _, err := r.endRefused(stage, true); err != nil {
		t.Fatal(err)
	}
	if err := k.unstage(); err != nil {
		t.Fatal("after the operator's end:", err)
	}
	r.ready()
	k.mustStage()
	r.wantNFS("a new stage", 0)
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}
