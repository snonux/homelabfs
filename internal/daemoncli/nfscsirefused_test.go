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

// TestCSIEndRefusedCommand: over the real admin socket, the command ends only a stage that
// got IO because of its claim, and frees a claim only with the longer confirmation.
func TestCSIEndRefusedCommand(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	_, stop := startNFSServe(t, r.config)
	stage := r.stage().Stage
	if _, err := r.endRefused(stage, true); err == nil || !strings.Contains(err.Error(), csirecord.ErrNotRefused.Error()) {
		t.Fatal("a stage that serves:", err)
	}
	r.wantNFS("serves", 0)

	// One daemon sees the claim of another worker, the next one its own again.
	own := r.claims
	for _, claims := range []*csirecord.MemoryClaims{r.othersClaim(), own} {
		if err := stop(); err != nil {
			t.Fatal(err)
		}
		r.claims = claims
		_, stop = startNFSServe(t, r.config)
		r.refusing()
		r.wantNFS("claim lost", nfs3StatusIO)
	}

	for _, confirm := range []string{"", "yes", admin.CSIRefusedConfirmation(r.c.VolumeID, stage+1, true)} {
		err := Run(t.Context(), []string{"nfs-csi-end-refused", "--config", r.config, "--stage", strconv.FormatUint(stage, 10), "--confirm", confirm}, io.Discard, io.Discard)
		if err == nil || !strings.Contains(err.Error(), admin.CSIRefusedConfirmation(r.c.VolumeID, stage, false)) {
			t.Fatalf("%q: %v", confirm, err)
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
