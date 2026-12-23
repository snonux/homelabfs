package daemoncli

import (
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/vfs"
)

// endRefused runs nfs-csi-end-refused as an operator does, again if it met a step of the
// daemon's own.
func (r *csiRig) endRefused(stage uint64, alone bool) (ended admin.CSIRefusedEnded, err error) {
	r.t.Helper()
	args := []string{"nfs-csi-end-refused", "--config", r.config, "--stage", strconv.FormatUint(stage, 10), "--confirm", admin.CSIRefusedConfirmation(r.c.VolumeID, stage, alone)}
	var out strings.Builder
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		err = Run(r.t.Context(), args, &out, io.Discard)
		if err == nil {
			break
		}
		if !strings.Contains(err.Error(), csirecord.ErrBusy.Error()) || time.Now().After(deadline) {
			return ended, err
		}
	}
	if err := json.Unmarshal([]byte(out.String()), &ended); err != nil {
		r.t.Fatal(err, out.String())
	}
	return ended, nil
}

// refused is a rig whose stage serves, until one daemon sees the claim of another worker and
// the next one that of store then.
func (r *csiRig) refused(then func(own *csirecord.MemoryClaims) *csirecord.MemoryClaims) (stage uint64, stop func() error) {
	r.t.Helper()
	r.init()
	_, stop = startNFSServe(r.t, r.config)
	stage = r.stage().Stage
	if _, err := r.endRefused(stage, true); err == nil || !strings.Contains(err.Error(), csirecord.ErrNotRefused.Error()) {
		r.t.Fatal("a stage that serves:", err)
	}
	r.wantNFS("serves", 0)
	for _, claims := range []*csirecord.MemoryClaims{r.othersClaim(), then(r.claims)} {
		if err := stop(); err != nil {
			r.t.Fatal(err)
		}
		r.claims = claims
		_, stop = startNFSServe(r.t, r.config)
		r.refusing()
		r.wantNFS("claim lost", nfs3StatusIO)
	}
	return stage, stop
}

// TestCSIEndRefusedUncertain: a reply of the claim store that is lost in the middle of the end
// is reported and audited as uncertain, and the repeated command finishes.
func TestCSIEndRefusedUncertain(t *testing.T) {
	r := newCSIRig(t)
	stage, stop := r.refused(func(own *csirecord.MemoryClaims) *csirecord.MemoryClaims { return own })
	r.claims.LoseNextReply()
	if _, err := r.endRefused(stage, true); err == nil || !strings.Contains(err.Error(), admin.ErrUncertain.Error()) {
		t.Fatal("a lost reply:", err)
	}
	r.wantNFS("not complete", nfs3StatusIO)
	if _, err := r.endRefused(stage, true); err != nil {
		t.Fatal(err)
	}
	if n := r.auditedAs(admin.OpCSIRefusedEnd); n["uncertain"] != 1 || n["applied"] != 1 {
		t.Fatal("audit", n)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// TestCSIEndRefusedOlderClaim: a free claim from before the stage needs both statements.
func TestCSIEndRefusedOlderClaim(t *testing.T) {
	r := newCSIRig(t)
	stage, stop := r.refused(func(*csirecord.MemoryClaims) *csirecord.MemoryClaims {
		older := csirecord.NewMemoryClaims(csiTestCluster)
		if err := csirecord.ProvisionClaim(t.Context(), older, r.volume); err != nil {
			t.Fatal(err)
		}
		return older
	})
	if _, err := r.endRefused(stage, false); err == nil || !strings.Contains(err.Error(), csirecord.ErrClaimPredates.Error()) {
		t.Fatal("the short confirmation:", err)
	}
	r.wantNFS("not ended", nfs3StatusIO)
	if _, err := r.endRefused(stage, true); err != nil {
		t.Fatal(err)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// TestCSIEndRefusedNeedsTheKey: without nfs_csi the command refuses by itself, and the daemon
// does not know the operation.
func TestCSIEndRefusedNeedsTheKey(t *testing.T) {
	withTestLoopback(t)
	c, file := nfsFixture(t, loopbackNFS(t, "127.0.0.1"))
	r := &csiRig{t: t, c: c, config: file}
	_, stop := startNFSServe(t, file)
	if _, err := r.endRefused(1, true); err == nil || !strings.Contains(err.Error(), "requires nfs_csi") {
		t.Fatal(err)
	}
	if _, err := admin.CallCSIRefusedEnd(t.Context(), socketPath(c), admin.CSIRefusedRequest{Stage: 1}); err == nil || !strings.Contains(err.Error(), "invalid request") {
		t.Fatal(err)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// TestCSIEndRefusedCommand: over the real admin socket, the command ends only a stage that
// got IO because of its claim, and frees a claim only with the longer confirmation.
func TestCSIEndRefusedCommand(t *testing.T) {
	r := newCSIRig(t)
	stage, stop := r.refused(func(own *csirecord.MemoryClaims) *csirecord.MemoryClaims { return own })

	for _, confirm := range []string{"", "yes", admin.CSIRefusedConfirmation(r.c.VolumeID, stage+1, true)} {
		err := Run(t.Context(), []string{"nfs-csi-end-refused", "--config", r.config, "--stage", strconv.FormatUint(stage, 10), "--confirm", confirm}, io.Discard, io.Discard)
		if err == nil || !strings.Contains(err.Error(), admin.CSIRefusedConfirmation(r.c.VolumeID, stage, false)) {
			t.Fatalf("%q: %v", confirm, err)
		}
		if !strings.Contains(err.Error(), "a host whose guest rebooted or stopped with a stage counts as having one") {
			t.Fatal("the operator is not told what counts as a stage:", err)
		}
	}
	if _, err := r.endRefused(stage, false); err == nil || !strings.Contains(err.Error(), csirecord.ErrClaimNamed.Error()) {
		t.Fatal("the short confirmation:", err)
	}
	r.wantNFS("not ended", nfs3StatusIO)
	if ended, err := r.endRefused(stage, true); err != nil || ended.Stage != stage {
		t.Fatal(ended, err)
	}
	if c, err := csirecord.ReadClaim(t.Context(), r.claims, r.volume); err != nil || c.Claim.Worker != "" {
		t.Fatalf("claim %+v %v", c, err)
	}
	if next := r.stage().Stage; next <= stage {
		t.Fatal("generation", next)
	}
	r.wantNFS("staged again", 0)
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// othersClaim is a claim store in which another worker has staged the volume.
func (r *csiRig) othersClaim() *csirecord.MemoryClaims {
	r.t.Helper()
	claims := csirecord.NewMemoryClaims(csiTestCluster)
	disk, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		r.t.Fatal(err)
	}
	if err := errors.Join(csirecord.ProvisionClaim(r.t.Context(), claims, r.volume), csirecord.Create(r.t.Context(), disk, csiTestCluster, csirecord.ID(uuidN(43)), "r1")); err != nil {
		r.t.Fatal(err)
	}
	incarnation := csirecord.ID(uuidN(44))
	records, err := csirecord.Open(r.t.Context(), disk, claims, incarnation)
	if err != nil {
		r.t.Fatal(err)
	}
	a := csirecord.Authority{Incarnation: incarnation, Epoch: 1, Closure: strings.Repeat("ab", 32)}
	if _, err := records.Stage(r.t.Context(), csirecord.StageRequest{Volume: r.volume, View: r.file.View, Boot: csiTestBoot, Mode: csirecord.SingleNodeWriter, Authority: a}, a); err != nil {
		r.t.Fatal(err)
	}
	return claims
}

// refusing waits until the export answers IO.
func (r *csiRig) refusing() {
	r.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); r.status().Answer != csihostapi.AnswerRefusing; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			r.t.Fatalf("%+v", r.status())
		}
	}
}
