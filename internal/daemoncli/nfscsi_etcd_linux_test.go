//go:build linux

package daemoncli

import (
	"os"
	"os/exec"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// TestCSIClaimCommandEtcd makes the first claim in a real etcd and stages with it.
func TestCSIClaimCommandEtcd(t *testing.T) {
	etcd := openCSIClaims
	r := newCSIRig(t)
	openCSIClaims = etcd // newCSIRig's cleanup restores it too
	r.file.EtcdEndpoints = []string{startEmbeddedEtcd(t, r.pki)}
	r.save()
	r.init()
	_, stop := startNFSServe(t, r.config)
	for _, want := range []string{admin.CSIClaimCreated, admin.CSIClaimExists} {
		if c, err := r.claim(r.confirmed()...); err != nil || c.State != want || c.Worker != "" {
			t.Fatalf("%+v %v, want %s", c, err, want)
		}
	}
	staged := r.stage()
	r.wantNFS("staged", 0)
	if c, err := r.claim(r.confirmed()...); err != nil || c.State != admin.CSIClaimExists || c.Worker != "r0" || c.Stage != staged.Stage {
		t.Fatalf("held %+v %v", c, err)
	}
	r.wantNFS("still staged", 0)
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// TestCSIKilledDaemonHelper is the process that TestCSIKilledDaemon kills.
func TestCSIKilledDaemonHelper(t *testing.T) {
	config := os.Getenv("HOMELABFS_CSI_KILL_CONFIG")
	if config == "" {
		t.Skip("subprocess fixture only")
	}
	withTestLoopback(t)
	csihostapi.AdmitLoopbackForTest(true)
	t.Fatal(Run(t.Context(), []string{"nfs-serve", "--config", config, "--disposable-validation"}, os.Stdout, os.Stderr))
}

// TestCSIKilledDaemon kills a real daemon process under a stage whose claim is
// in a real etcd. The next daemon knows about the kill, checks the claim and
// serves the same stage without a new mount.
func TestCSIKilledDaemon(t *testing.T) {
	etcd := openCSIClaims
	r := newCSIRig(t)
	openCSIClaims = etcd // newCSIRig's cleanup restores it too
	r.file.EtcdEndpoints = []string{startEmbeddedEtcd(t, r.pki)}
	r.save()
	r.init()
	claims, closeClaims, err := openCSIClaims(t.Context(), r.file, csiTestCluster)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeClaims() })
	if err := csirecord.ProvisionClaim(t.Context(), claims, r.volume); err != nil {
		t.Fatal(err)
	}
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), bin, "-test.run=^TestCSIKilledDaemonHelper$")
	cmd.Env = append(os.Environ(), "HOMELABFS_CSI_KILL_CONFIG="+r.config)
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	staged := r.stage()
	before := r.ready()
	r.wantNFS("staged", 0)
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	// The admin socket of a killed daemon is preserved until an operator
	// removes it (docs/spec/Administration.md).
	if err := os.Remove(socketPath(r.c)); err != nil {
		t.Fatal(err)
	}
	_, stop := startNFSServe(t, r.config)
	st := r.ready()
	if st.Stop != csihostapi.StopKilled || st.Answer != csihostapi.AnswerServing || st.Stage == nil || st.Stage.Generation != staged.Stage || st.Authority.Incarnation == before.Authority.Incarnation || st.Authority.Closure != before.Authority.Closure {
		t.Fatalf("status %+v, before the kill %+v", st, before)
	}
	r.wantNFS("readopted", 0)
	r.unstage(staged.Stage)
	if c, err := csirecord.ReadClaim(t.Context(), claims, r.volume); err != nil || c.Claim.Worker != "" {
		t.Fatalf("claim %+v %v", c, err)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}
