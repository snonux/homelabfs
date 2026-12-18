package loss

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// w2Socket serves w.cmd on a real admin socket the way the daemon wires it
// (W2): the kernel-observed peer, the daemon UID, the volume ID that the
// operator must type back, and the canonical lines in a real audit file.
type w2Socket struct {
	path, audit string
}

func serveW2(t *testing.T, w *r08) w2Socket {
	t.Helper()
	dir, err := os.MkdirTemp("", "hfl-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	s := w2Socket{path: filepath.Join(dir, "admin.sock"), audit: filepath.Join(dir, "audit.jsonl")}
	log, err := admin.OpenAudit(t.Context(), s.audit)
	if err != nil {
		t.Fatal(err)
	}
	w.cmd.DaemonUID, w.cmd.Authorize, w.cmd.VolumeID = uint32(os.Geteuid()), nil, volumeID.String()
	w.cmd.Audit = log.RecordLine
	server, err := admin.Listen(t.Context(), admin.Config{SocketPath: s.path, NodeID: w.cmd.NodeID, VolumeID: volumeID.String(), Generation: "g",
		Status: func(context.Context) (admin.Status, error) { return admin.Status{}, nil },
		Audit:  log.Record, Loss: w.cmd.Serve})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close(); _ = log.Close() })
	return s
}

// events returns operation:outcome[:step] of every audit line; reopening
// the file validates each line.
func (s w2Socket) events(t *testing.T) []string {
	t.Helper()
	log, err := admin.OpenAudit(t.Context(), s.audit)
	if err != nil {
		t.Fatalf("audit does not reopen: %v", err)
	}
	_ = log.Close()
	raw, _ := os.ReadFile(s.audit)
	var out []string
	for line := range strings.SplitSeq(strings.TrimSuffix(string(raw), "\n"), "\n") {
		if line == "" {
			continue
		}
		var e struct {
			Operation, Outcome string
			Step               *string
		}
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatal(err)
		}
		v := e.Operation + ":" + e.Outcome
		if e.Step != nil {
			v += ":" + *e.Step
		}
		out = append(out, v)
	}
	return out
}

func typedBack(w *r08, r admin.LossRequest, plan []byte) admin.LossRequest {
	p, _ := DecodePlan(plan)
	r.ConfirmVolume, r.ConfirmEvidence = volumeID.String(), hex.EncodeToString(p.Evidence[:])
	return r
}

// W2 end to end over the admin socket: reading the evidence changes
// nothing; loss-approve and accept-loss each need the volume ID and the
// evidence digest typed back and are audited before and after; the
// accepted loss runs to L7 only on an explicit accept-loss.
func TestW2AcceptLossOverAdminSocket(t *testing.T) {
	w := newR08(t)
	w.offer()
	s := serveW2(t, w)
	reply, err := admin.CallLoss(t.Context(), s.path, admin.LossRequest{Version: 1, Operation: admin.OpRecoveryEvidence, Closure: closureID.String()})
	if err != nil || string(reply.Evidence) != string(w.report) {
		t.Fatalf("recovery-evidence: %v", err)
	}
	plan := w.plan(1, 0)
	if _, err := admin.CallLoss(t.Context(), s.path, w.request(admin.OpLossStatus, plan, nil, "")); err == nil {
		t.Fatal("status of an attempt that does not exist")
	}
	w.untouched()
	if got := s.events(t); len(got) != 0 {
		t.Fatalf("reads audited: %v", got)
	}

	approve := typedBack(w, w.request(admin.OpLossApprove, plan, nil, confirmFor(plan)), plan)
	reply, err = admin.CallLoss(t.Context(), s.path, approve)
	if err != nil || reply.Approval == nil {
		t.Fatalf("approve: %v", err)
	}
	accept := typedBack(w, w.request(admin.OpAcceptLoss, plan, reply.Approval, ""), plan)
	reply, err = admin.CallLoss(t.Context(), s.path, accept)
	if err != nil || !reply.Serving || reply.Reached == nil || *reply.Reached != "L7" {
		t.Fatalf("accept-loss: %+v %v", reply, err)
	}
	reply, err = admin.CallLoss(t.Context(), s.path, w.request(admin.OpLossStatus, plan, nil, ""))
	if err != nil || reply.Reached == nil || *reply.Reached != "L7" {
		t.Fatalf("status: %+v %v", reply, err)
	}
	want := []string{"loss-approve:requested", "loss-approve:applied", "accept-loss:requested", "accept-loss:applied:L7"}
	if got := s.events(t); !slices.Equal(got, want) {
		t.Fatalf("audit %v, want %v", got, want)
	}
}

// W2: a served command refuses, with requested then rejected and no
// effect, any loss-approve, accept-loss or loss-resume whose typed-back
// volume ID or evidence digest is absent or differs, and an approval of a
// plan whose report no longer shows what is lost.
func TestW2TypedBackRefusals(t *testing.T) {
	w := newR08(t)
	w.offer()
	plan := w.plan(1, 0)
	approval := w.approve(plan) // in-process, before the socket is served
	s := serveW2(t, w)
	p, _ := DecodePlan(plan)
	evidence := hex.EncodeToString(p.Evidence[:])
	other := strings.Repeat("0", 64)
	cases := map[string]admin.LossRequest{}
	for _, op := range []string{admin.OpLossApprove, admin.OpAcceptLoss, admin.OpLossResume} {
		r := w.request(op, plan, approval, "")
		if op == admin.OpLossApprove {
			r = w.request(op, plan, nil, confirmFor(plan))
		}
		for name, set := range map[string][2]string{
			"none": {"", ""}, "no volume": {"", evidence}, "no evidence": {volumeID.String(), ""},
			"other volume": {record.UUID{0: 0x0F, 15: 9}.String(), evidence}, "other evidence": {volumeID.String(), other},
			"upper evidence": {volumeID.String(), strings.ToUpper(evidence)}, "closure as volume": {closureID.String(), evidence},
		} {
			r.ConfirmVolume, r.ConfirmEvidence = set[0], set[1]
			cases[op+" "+name] = r
		}
	}
	var want []string
	for name, r := range cases {
		if reply, err := admin.CallLoss(t.Context(), s.path, r); err == nil || reply.Approval != nil || reply.Reached != nil {
			t.Fatalf("%s: accepted %+v", name, reply)
		}
		want = append(want, r.Operation+":requested", r.Operation+":rejected")
	}
	// The report changes (the offer is withdrawn): the plan binds a report
	// that no longer shows the loss, so approval is refused.
	w.restart()
	r := typedBack(w, w.request(admin.OpLossApprove, plan, nil, confirmFor(plan)), plan)
	if reply, err := admin.CallLoss(t.Context(), s.path, r); err == nil || reply.Approval != nil {
		t.Fatalf("approval without the offer: %+v", reply)
	}
	want = append(want, "loss-approve:requested", "loss-approve:rejected")
	if got := s.events(t); !slices.Equal(got, want) {
		t.Fatalf("audit %v, want %v", got, want)
	}
	w.untouched()
	if entries, _ := w.store.Load(ctx, p.Transition); len(entries) != 0 {
		t.Fatalf("step store written: %+v", entries)
	}
}

// W2: a command with no evidence source, no step store and no side
// effects (the daemon today) answers every operation with a refusal,
// audits the Recovery-level ones and never panics.
func TestW2UnwiredCommandRefuses(t *testing.T) {
	var lines [][]byte
	c := &Command{NodeID: "n", DaemonUID: daemonUID, VolumeID: volumeID.String(), Now: func() time.Time { return at }, Nonce: func() [32]byte { return [32]byte{} },
		Audit:  func(_ context.Context, l []byte) error { lines = append(lines, l); return nil },
		Report: func(context.Context) ([]byte, error) { return nil, ErrNoEvidence }}
	w := newR08(t)
	w.offer()
	plan := w.plan(1, 0)
	approval := w.approve(plan)
	for _, r := range []admin.LossRequest{
		{Version: 1, Operation: admin.OpRecoveryEvidence, Closure: closureID.String()},
		w.request(admin.OpLossStatus, plan, nil, ""),
		w.request(admin.OpLossPreview, plan, nil, ""),
		typedBack(w, w.request(admin.OpLossApprove, plan, nil, confirmFor(plan)), plan),
		typedBack(w, w.request(admin.OpAcceptLoss, plan, approval, ""), plan),
		typedBack(w, w.request(admin.OpLossResume, plan, approval, ""), plan),
	} {
		reply, err := c.Serve(t.Context(), operator, r)
		if err == nil || reply.Evidence != nil || reply.Approval != nil || reply.Reached != nil {
			t.Fatalf("%s answered %+v", r.Operation, reply)
		}
	}
	if len(lines) != 6 {
		t.Fatalf("audit lines %d", len(lines))
	}
}

// W2 review round 1: the typed-back values may match the command and still
// be refused when the plan does not cut the command's volume; and Serve
// refuses outright when the command has no VolumeID (typed-back would
// otherwise be skipped).
func TestW2PlanMustCutServedVolume(t *testing.T) {
	w := newR08(t)
	w.offer()
	plan := w.plan(1, 0)
	other := record.UUID{0: 0x0F, 15: 9}.String()
	w.cmd.VolumeID = other
	r := typedBack(w, w.request(admin.OpLossApprove, plan, nil, confirmFor(plan)), plan)
	r.ConfirmVolume = other
	w.audit = nil
	if reply, err := w.cmd.Serve(t.Context(), operator, r); err == nil || !strings.Contains(err.Error(), "does not cut this volume") || reply.Approval != nil {
		t.Fatalf("plan without the volume: %+v %v", reply, err)
	}
	if got := w.events(); !slices.Equal(got, []string{"loss-approve:requested", "loss-approve:rejected"}) {
		t.Fatalf("audit %v", got)
	}
	w.cmd.VolumeID = ""
	w.audit = nil
	if _, err := w.cmd.Serve(t.Context(), operator, typedBack(w, w.request(admin.OpLossApprove, plan, nil, confirmFor(plan)), plan)); err == nil {
		t.Fatal("served without a volume ID")
	}
	if len(w.audit) != 0 {
		t.Fatalf("refused Serve audited: %v", w.events())
	}
	w.untouched()
}
