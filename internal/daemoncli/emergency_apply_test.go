package daemoncli

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/admin/emergencyadmin"
	"git.buetow.org/homelabfs/internal/emergency/hostreg"
	"git.buetow.org/homelabfs/internal/emergency/hostreg/hostregtest"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// acceptApproval is a test double for the broker-key approval verifier
// the daemon does not have.
type acceptApproval struct{}

func (acceptApproval) VerifyApproval(em.Approval, em.Plan) error { return nil }

// refuseApproval is a verifier that finds every signature bad.
type refuseApproval struct{}

var errBadSignature = errors.New("approval signature does not verify")

func (refuseApproval) VerifyApproval(em.Approval, em.Plan) error { return errBadSignature }

// applyRig is an enrolled registry, an admin audit file and what one
// daemon lifetime builds over them. start() is a new lifetime over the
// same files.
type applyRig struct {
	t         *testing.T
	f         *hostregtest.Fixture
	auditFile string
	plan      []byte
	planDoc   emergencyadmin.EmergencyPlanDocument
	effects   int
	effectErr error
	now       time.Time
}

func newApplyRig(t *testing.T) *applyRig {
	t.Helper()
	f := hostregtest.New(t)
	f.Enroll()
	r := &applyRig{t: t, f: f, auditFile: filepath.Join(privateTempDir(t), "audit.jsonl"), now: time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)}
	cmd := controlCommand(t, f)
	reply, err := cmd.Serve(t.Context(), admin.Peer{UID: uint32(os.Geteuid())}, mustFrame(t, emergencyadmin.EmergencyRequest{
		Operation: emergencyadmin.OpEmergencyPreviewActivate, Node: hostregtest.UUIDString(hostregtest.ID(0x44)),
		Closures: []string{hostregtest.UUIDString(hostregtest.ID(0x99))}}))
	if err != nil {
		t.Fatal(err)
	}
	r.plan = reply
	if r.planDoc, err = emergencyadmin.DecodeEmergencyPlan(reply); err != nil {
		t.Fatal(err)
	}
	return r
}

// start is one daemon lifetime with the apply key: the audit file is
// reopened (which validates every line in it) and the guard is loaded
// from the replay directory. The verifier and the effect are the seams.
func (r *applyRig) start() *emergencyCommand {
	r.t.Helper()
	audit, err := admin.OpenAudit(r.t.Context(), r.auditFile)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { _ = audit.Close() })
	in, err := hostreg.Open(r.t.Context(), r.f.Binding, r.f.Policy)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { _ = in.Close() })
	// The daemon's own wiring of the key, then the two seams it leaves nil.
	c := Config{NodeID: "n", VolumeID: "v", AllOriginAdmin: true, AllOriginEmergency: true, AllOriginEmergencyApply: true,
		AllOriginAdminPolicy: writePolicy(r.t, ew1Policy(), 0o600)}
	var config admin.Config
	if err := applyAdminPolicy(c, &config, audit, in); err != nil {
		r.t.Fatal(err)
	}
	cmd := config.Emergency.(*emergencyCommand)
	if cmd.apply == nil || cmd.apply.approvals != nil || cmd.apply.effect != nil {
		r.t.Fatalf("the daemon wired %+v", cmd.apply)
	}
	cmd.apply.now, cmd.apply.approvals = func() time.Time { return r.now }, acceptApproval{}
	cmd.apply.effect = func(context.Context, string, emergencyadmin.EmergencyPlanDocument, emergencyadmin.EmergencyApprovalDocument) error {
		r.effects++
		return r.effectErr
	}
	return cmd
}

func (r *applyRig) approval(nonce byte, ordinal string, mut func(*emergencyadmin.EmergencyApprovalDocument)) []byte {
	r.t.Helper()
	p := ew1Policy()
	raw, err := admin.EncodePolicy(p)
	if err != nil {
		r.t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	uid := p.Recovery[0]
	d := emergencyadmin.EmergencyApprovalDocument{Schema: emergencyadmin.EmergencyApprovalSchema,
		Registry: hostregtest.UUIDString(hostregtest.ID(0x0a)), Cluster: r.planDoc.Cluster, Transition: r.planDoc.Transition,
		Plan:   emergencyadmin.EmergencyObjectRef{Kind: 2, Length: uint32(len(r.planDoc.Object)), SHA256: r.planDoc.PlanSHA256},
		Action: r.planDoc.Action, Approver: emergencyadmin.EmergencyApprover{Realm: p.Realm, Subject: admin.ApproverSubject(uid)},
		AdminHost: hostregtest.UUIDString(hostregtest.ID(0x71)), AdminBoot: hostregtest.UUIDString(hostregtest.ID(0x72)), UID: uid,
		Connection: hostregtest.UUIDString(hostregtest.ID(0x73)), PolicySHA256: hex.EncodeToString(sum[:]),
		Nonce:     hostregtest.UUIDString(hostregtest.ID(nonce)),
		NotBefore: r.now.Add(-time.Minute).Format(time.RFC3339Nano), NotAfter: r.now.Add(10 * time.Minute).Format(time.RFC3339Nano),
		AuditOrdinal: ordinal, KeyID: hostregtest.UUIDString(hostregtest.ID(0x74)), Signature: strings.Repeat("5a", 64)}
	if mut != nil {
		mut(&d)
	}
	b, err := emergencyadmin.EncodeEmergencyApproval(d)
	if err != nil {
		r.t.Fatal(err)
	}
	return b
}

func (r *applyRig) apply(cmd *emergencyCommand, approval []byte) (json.RawMessage, error) {
	r.t.Helper()
	return cmd.Serve(r.t.Context(), admin.Peer{UID: ew1Policy().Recovery[0]},
		mustFrame(r.t, emergencyadmin.EmergencyRequest{Operation: emergencyadmin.OpEmergencyApply, Plan: r.plan, Approval: approval}))
}

// lines returns "operation outcome" of every audit line, each decoded as
// the strict EmergencyEvent line the audit file accepts.
func (r *applyRig) lines() []string {
	r.t.Helper()
	raw, err := os.ReadFile(r.auditFile)
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		if err := emergencyadmin.ValidateEmergencyEventLine(sc.Bytes()); err != nil {
			r.t.Fatalf("audit line %s: %v", sc.Bytes(), err)
		}
		var e emergencyadmin.EmergencyEvent
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			r.t.Fatal(err)
		}
		out = append(out, e.Operation+" "+e.Outcome)
	}
	return out
}

// records lists the consumed approvals on disk.
func (r *applyRig) records() int {
	r.t.Helper()
	recs, err := hostreg.NewReplayStore(r.f.Binding.Witness, uint32(os.Geteuid())).Load()
	if err != nil {
		r.t.Fatal(err)
	}
	return len(recs)
}

func wantLines(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("audit lines %q, want %q", got, want)
	}
}

// An admitted apply writes "requested" before the effect and "applied"
// after it, binding the plan, the approval, the approver and the window.
func TestApplyAuditsRequestedThenOutcome(t *testing.T) {
	r := newApplyRig(t)
	cmd := r.start()
	cmd.apply.effect = func(context.Context, string, emergencyadmin.EmergencyPlanDocument, emergencyadmin.EmergencyApprovalDocument) error {
		r.effects++
		wantLines(t, r.lines(), "emergency-apply requested")
		if r.records() != 1 {
			t.Fatal("the effect ran before the replay record was durable")
		}
		return nil
	}
	reply, err := r.apply(cmd, r.approval(0x81, "1", nil))
	if err != nil || string(reply) != `{"applied":true}` {
		t.Fatalf("apply: %s, %v", reply, err)
	}
	wantLines(t, r.lines(), "emergency-apply requested", "emergency-apply applied")
	raw, _ := os.ReadFile(r.auditFile)
	var e emergencyadmin.EmergencyEvent
	if err := json.Unmarshal(bytes.SplitN(raw, []byte("\n"), 2)[0], &e); err != nil {
		t.Fatal(err)
	}
	if *e.Transition != r.planDoc.Transition || *e.PlanSHA256 != r.planDoc.PlanSHA256 || *e.Action != "activate" ||
		e.Approver.UID != ew1Policy().Recovery[0] || e.Peer.UID != ew1Policy().Recovery[0] || e.ApprovalSHA256 == nil || e.NotAfter == nil {
		t.Fatalf("requested line binds %+v", e)
	}
	if r.effects != 1 {
		t.Fatalf("%d effects", r.effects)
	}
}

// A consumed approval is refused by the next daemon lifetime: the replay
// state is on disk, not in the process.
func TestApplyReplayRefusedAfterRestart(t *testing.T) {
	r := newApplyRig(t)
	first := r.approval(0x81, "1", nil)
	if _, err := r.apply(r.start(), first); err != nil {
		t.Fatal(err)
	}
	cmd := r.start() // the restart
	if _, err := r.apply(cmd, first); err == nil {
		t.Fatal("a consumed approval was applied again after a restart")
	}
	if _, err := r.apply(cmd, r.approval(0x82, "2", nil)); err == nil || !strings.Contains(err.Error(), "resume it") {
		t.Fatalf("second apply of the transition after a restart: %v", err)
	}
	if r.effects != 1 || r.records() != 1 {
		t.Fatalf("%d effects, %d records, want 1 and 1", r.effects, r.records())
	}
	wantLines(t, r.lines(), "emergency-apply requested", "emergency-apply applied",
		"emergency-apply requested", "emergency-apply rejected", "emergency-apply requested", "emergency-apply rejected")
}

// Audit before effect: when the "requested" line cannot be appended the
// request is denied, nothing is consumed and nothing is done.
func TestAuditUnavailableDeniesEffect(t *testing.T) {
	r := newApplyRig(t)
	cmd := r.start()
	cmd.apply.auditLine = func(context.Context, []byte) error { return errors.New("disk full") }
	if _, err := r.apply(cmd, r.approval(0x81, "1", nil)); !errors.Is(err, errAuditUnavailable) {
		t.Fatalf("apply without audit: %v", err)
	}
	for _, op := range []emergencyadmin.EmergencyRequest{
		{Operation: emergencyadmin.OpEmergencyResume, Transition: r.planDoc.Transition},
		{Operation: emergencyadmin.OpEmergencyApprove, Plan: r.plan, Confirm: emergencyadmin.EmergencyConfirmText(r.planDoc.Action, r.planDoc.PlanSHA256)},
	} {
		if _, err := cmd.Serve(t.Context(), admin.Peer{UID: ew1Policy().Recovery[0]}, mustFrame(t, op)); !errors.Is(err, errAuditUnavailable) {
			t.Fatalf("%s without audit: %v", op.Operation, err)
		}
	}
	if r.effects != 0 || r.records() != 0 {
		t.Fatalf("%d effects, %d records without an audit line", r.effects, r.records())
	}
}

// The replay record is synced before the effect: a process that dies in
// the effect leaves the approval consumed, and the next lifetime admits
// no second apply.
func TestReplayRecordSyncedBeforeEffect(t *testing.T) {
	r := newApplyRig(t)
	r.effectErr = errors.New("killed in the effect")
	first := r.approval(0x81, "1", nil)
	if _, err := r.apply(r.start(), first); err == nil {
		t.Fatal("the killed effect reported success")
	}
	if r.records() != 1 {
		t.Fatal("no replay record although the effect had started")
	}
	r.effectErr = nil
	cmd := r.start()
	for _, a := range [][]byte{first, r.approval(0x82, "2", nil)} {
		if _, err := r.apply(cmd, a); err == nil {
			t.Fatal("a second apply was admitted after the restart")
		}
	}
	if r.effects != 1 || r.records() != 1 {
		t.Fatalf("%d effects, %d records, want 1 and 1", r.effects, r.records())
	}
}

// Every refusal leaves the replay state and the registry as they were,
// and is audited: requested then rejected, or one denied line.
func TestApplyRefusals(t *testing.T) {
	recovery := admin.Peer{UID: ew1Policy().Recovery[0]}
	type doc = emergencyadmin.EmergencyApprovalDocument
	for _, tc := range []struct {
		name  string
		setup func(r *applyRig, cmd *emergencyCommand)
		mut   func(r *applyRig, d *doc)
		want  string
		lines []string
	}{
		{"no approval verifier (the daemon's state)", func(_ *applyRig, c *emergencyCommand) { c.apply.approvals = nil }, nil,
			errNoApprovalVerifier.Error(), []string{"emergency-apply requested", "emergency-apply rejected"}},
		{"no activation controller (the daemon's state)", func(_ *applyRig, c *emergencyCommand) { c.apply.effect = nil }, nil,
			errNoActivationController.Error(), []string{"emergency-apply requested", "emergency-apply rejected"}},
		{"verifier refuses the signature", func(_ *applyRig, c *emergencyCommand) { c.apply.approvals = refuseApproval{} }, nil,
			errBadSignature.Error(), []string{"emergency-apply requested", "emergency-apply rejected"}},
		{"expired window", nil, func(r *applyRig, d *doc) {
			d.NotBefore, d.NotAfter = r.now.Add(-time.Hour).Format(time.RFC3339Nano), r.now.Format(time.RFC3339Nano)
		}, "outside its execution window", []string{"emergency-apply requested", "emergency-apply rejected"}},
		{"window not yet open", nil, func(r *applyRig, d *doc) { d.NotBefore = r.now.Add(time.Second).Format(time.RFC3339Nano) },
			"outside its execution window", []string{"emergency-apply requested", "emergency-apply rejected"}},
		{"policy digest changed since approval", nil, func(_ *applyRig, d *doc) { d.PolicySHA256 = strings.Repeat("11", 32) },
			"another policy or realm", []string{"emergency-apply requested", "emergency-apply rejected"}},
		{"approver not listed for recovery", nil, func(_ *applyRig, d *doc) {
			d.UID = ew1Policy().Recovery[0] + 7
			d.Approver.Subject = admin.ApproverSubject(d.UID)
		}, "lacks the recovery privilege", []string{"emergency-apply requested", "emergency-apply rejected"}},
		{"approver is the daemon uid", nil, func(_ *applyRig, d *doc) {
			d.UID = ew1Policy().DaemonUID
			d.Approver.Subject = admin.ApproverSubject(d.UID)
		}, "lacks the recovery privilege", []string{"emergency-apply requested", "emergency-apply rejected"}},
		{"approval of another transition", nil, func(_ *applyRig, d *doc) { d.Transition = hostregtest.UUIDString(hostregtest.ID(0x75)) },
			"does not bind this plan", []string{"emergency-apply requested", "emergency-apply rejected"}},
		{"replay ordinal missing", func(r *applyRig, _ *emergencyCommand) {
			must2(r.t, os.Remove(filepath.Join(r.f.Binding.Witness, hostreg.ReplayDir, hostreg.ReplayOrdinal)))
		}, nil, "replay ordinal", []string{"emergency-apply requested", "emergency-apply rejected"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newApplyRig(t)
			if tc.name == "replay ordinal missing" {
				tc.setup(r, nil) // before the lifetime starts: the guard cannot open
			}
			before := controlTree(t, filepath.Dir(r.f.BindingFile))
			cmd := r.start()
			if tc.setup != nil && tc.name != "replay ordinal missing" {
				tc.setup(r, cmd)
			}
			var mut func(*doc)
			if tc.mut != nil {
				mut = func(d *doc) { tc.mut(r, d) }
			}
			if _, err := r.apply(cmd, r.approval(0x81, "1", mut)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
			wantLines(t, r.lines(), tc.lines...)
			if r.effects != 0 {
				t.Fatal("a refused apply had an effect")
			}
			if after := controlTree(t, filepath.Dir(r.f.BindingFile)); !reflect.DeepEqual(before, after) {
				t.Fatal("a refused apply changed the registry or the replay state")
			}
		})
	}
	// One denied line each: a peer without the recovery privilege, approve
	// (this process signs nothing) and resume (no controller).
	r := newApplyRig(t)
	cmd := r.start()
	if _, err := cmd.Serve(t.Context(), admin.Peer{UID: uint32(os.Geteuid())},
		mustFrame(t, emergencyadmin.EmergencyRequest{Operation: emergencyadmin.OpEmergencyApply, Plan: r.plan, Approval: r.approval(0x81, "1", nil)})); err == nil || err.Error() != "control denied or unsupported" {
		t.Fatalf("apply by the daemon uid: %v", err)
	}
	approve := emergencyadmin.EmergencyRequest{Operation: emergencyadmin.OpEmergencyApprove, Plan: r.plan,
		Confirm: emergencyadmin.EmergencyConfirmText(r.planDoc.Action, r.planDoc.PlanSHA256)}
	if _, err := cmd.Serve(t.Context(), recovery, mustFrame(t, approve)); !errors.Is(err, errNoApprovalSigner) {
		t.Fatalf("approve: %v", err)
	}
	resume := emergencyadmin.EmergencyRequest{Operation: emergencyadmin.OpEmergencyResume, Transition: r.planDoc.Transition}
	if _, err := cmd.Serve(t.Context(), recovery, mustFrame(t, resume)); !errors.Is(err, errNoActivationController) {
		t.Fatalf("resume: %v", err)
	}
	wantLines(t, r.lines(), "emergency-apply denied", "emergency-approve denied", "emergency-resume denied")
	if r.effects != 0 || r.records() != 0 {
		t.Fatalf("%d effects, %d records after denials", r.effects, r.records())
	}
}

func must2(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// The key: absent, the command has no apply state and a recovery request
// is denied exactly as C2 left it; present, the daemon builds the durable
// guard and audit lines but no verifier and no effect.
func TestApplyKeyWiring(t *testing.T) {
	f := hostregtest.New(t)
	f.Enroll()
	in, err := hostreg.Open(t.Context(), f.Binding, f.Policy)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close() }()
	audit, err := admin.OpenAudit(t.Context(), filepath.Join(privateTempDir(t), "audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = audit.Close() }()
	c := Config{NodeID: "n", VolumeID: "v", AllOriginAdmin: true, AllOriginEmergency: true, AllOriginAdminPolicy: writePolicy(t, ew1Policy(), 0o600)}
	build := func(c Config) *emergencyCommand {
		t.Helper()
		var config admin.Config
		if err := applyAdminPolicy(c, &config, audit, in); err != nil {
			t.Fatal(err)
		}
		return config.Emergency.(*emergencyCommand)
	}
	if cmd := build(c); cmd.apply != nil {
		t.Fatal("apply state without the key")
	}
	c.AllOriginEmergencyApply = true
	cmd := build(c)
	if cmd.apply == nil || cmd.apply.guard == nil || cmd.apply.guardErr != nil || cmd.apply.approvals != nil || cmd.apply.effect != nil {
		t.Fatalf("apply state with the key: %+v", cmd.apply)
	}
}
