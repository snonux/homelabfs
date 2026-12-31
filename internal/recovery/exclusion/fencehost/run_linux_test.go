package fencehost

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/brokerend"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fencebroker/filestore"
	"git.buetow.org/homelabfs/internal/fencebroker/grantrun"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/approvals"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/brokerfiles"
	"git.buetow.org/homelabfs/internal/transport"
)

// A run of broker-run over a VM that lives: the ask of a node, the approval of a person, one press of the power button, and the signed answer. The VM starts
// again only under a grant, though no broker holds the store any more.
func TestARunOverAVM(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	if err := r.store.Close(); err != nil {
		t.Fatal(err)
	}
	r.store, r.broker, r.cfg.Read = nil, nil, filestore.ReadUnprivileged
	dir, a := t.TempDir(), r.target(0)
	var targets []fencebroker.PlanTarget
	for _, g := range r.guests {
		targets = append(targets, fencebroker.PlanTarget{VM: g.id, Collateral: g.member.Roles})
	}
	plans, sum, err := brokerend.EncodePlan(id(20), id(21), targets)
	if err != nil {
		t.Fatal(err)
	}
	paper, err := json.Marshal(approvals.Approval{Version: 1, Attempt: id(21).String(), Number: 1, Run: id(20).String(), PlanSHA256: hex.EncodeToString(sum[:]), Target: approvals.TargetOf(a)})
	if err != nil {
		t.Fatal(err)
	}
	p, err := approvals.Read(paper, id(21), 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Mkdir(dir+"/approvals", 0o700), os.WriteFile(filepath.Join(dir, "approvals", approvals.FileName(id(21), 1)), paper, 0o600), os.WriteFile(dir+"/plans", plans, 0o600)); err != nil {
		t.Fatal(err)
	}
	node, err := brokerfiles.NewClient(t.Context(), dir+"/calls", transport.WallClock())
	if err != nil {
		t.Fatal(err)
	}
	q := r.request(a, false)
	q.Form1.PlanSHA256, q.Authorization = sum, p.Authorization
	raw, err := codec.EncodeRequest(q)
	if err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := node.Submit(short, raw); !errors.Is(err, exclusion.ErrStillAsked) {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := r.Run(t.Context(), &out, dir+"/plans", dir+"/calls", dir+"/approvals"); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if res, err := node.Submit(t.Context(), raw); err != nil || res.Unknown || len(res.Attestation) == 0 || r.pressed(0) != 1 || r.pressed(1)+r.pressed(2) != 0 {
		t.Fatalf("%+v, %v, pressed %d\n%s", res, err, r.pressed(0), out.String())
	}
	if _, err := r.Start(t.Context(), r.guests[0].name); !errors.Is(err, fencebroker.ErrInhibited) {
		t.Fatal("a stopped guest starts without a grant: ", err)
	}
	over, fenced, err := r.Fenced(r.guests[0].name)
	if err != nil || !fenced || over != a {
		t.Fatal(over, fenced, err)
	}
	grant, err := json.Marshal(grantrun.Approval{Version: 1, ID: id(22).String(), Over: approvals.TargetOf(over), By: "tester"})
	if err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := r.Grant(t.Context(), &out, grant); err != nil {
		t.Fatal(err)
	}
	if again := r.start(0); again.Launch == a.Launch || !strings.Contains(out.String(), again.Launch.Launch.String()) {
		t.Errorf("not the launch that was granted: %v\n%s", again, out.String())
	}
	s, err := filestore.ReadUnprivileged(filepath.Join(r.cfg.Dir, "store"), filepath.Join(r.cfg.Dir, "copy"))
	if err != nil {
		t.Fatal(err)
	}
	if err := fencebroker.PermitLaunch(s, a.VM, a.Launch); !errors.Is(err, fencebroker.ErrInhibited) {
		t.Error("the stopped launch may run again: ", err)
	}
}
