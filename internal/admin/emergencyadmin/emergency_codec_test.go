package emergencyadmin

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/emergency"
)

const (
	tUUID1 = "11111111-1111-1111-1111-111111111111"
	tUUID2 = "22222222-2222-2222-2222-222222222222"
	tUUID3 = "33333333-3333-3333-3333-333333333333"
	tUUID4 = "44444444-4444-4444-4444-444444444444"
	tRealm = "5eed5eed-0000-4000-8000-000000000001"
)

var tHash = strings.Repeat("ab", 32)

// tPolicy lists daemon uid 1001 for read and control and the recovery
// administrator uid 2000 for read and recovery.
func tPolicy() admin.Policy {
	return admin.Policy{Schema: admin.PolicySchema, DaemonUID: 1001, Realm: tRealm,
		Read: []uint32{1001, 2000}, Control: []uint32{1001}, Recovery: []uint32{2000}}
}

// EM04 golden kind-2 objects (activation plans, 2.0 and 2.1).
func tPlanObject(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile("../../journal/emergency/testdata/control/" + name + ".hex")
	if err != nil {
		t.Fatal(err)
	}
	b, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func tPlanDoc(t *testing.T) ([]byte, EmergencyPlanDocument) {
	t.Helper()
	d, err := EmergencyPlanDocumentFor(tPlanObject(t, "plan_object"), emergency.Minor20)
	if err != nil {
		t.Fatal(err)
	}
	b, err := EncodeEmergencyPlan(d)
	if err != nil {
		t.Fatal(err)
	}
	return b, d
}

var tWindowStart = time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

func tPolicyDigest(t *testing.T) string {
	t.Helper()
	b, err := admin.EncodePolicy(tPolicy())
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func tEmergencyApproval(t *testing.T, plan EmergencyPlanDocument, nonce string, ordinal string) EmergencyApprovalDocument {
	t.Helper()
	return EmergencyApprovalDocument{Schema: EmergencyApprovalSchema, Registry: tUUID4, Cluster: plan.Cluster,
		Transition: plan.Transition, Plan: EmergencyObjectRef{Kind: 2, Length: uint32(len(plan.Object)), SHA256: plan.PlanSHA256},
		Action: plan.Action, Approver: EmergencyApprover{Realm: tRealm, Subject: "uid:2000"},
		AdminHost: tUUID1, AdminBoot: tUUID2, UID: 2000, Connection: tUUID3, PolicySHA256: tPolicyDigest(t),
		Nonce: nonce, NotBefore: tWindowStart.Format(time.RFC3339Nano), NotAfter: tWindowStart.Add(15 * time.Minute).Format(time.RFC3339Nano),
		AuditOrdinal: ordinal, KeyID: tUUID4, Signature: strings.Repeat("5a", 64)}
}

// strictNegatives derives the strict-JSON negatives of canonical bytes:
// duplicate, unknown, null, trailing data and whitespace.
func strictNegatives(b []byte, pair, arrayPair string) map[string][]byte {
	key := func(p string) string { return p[:strings.Index(p, ":")] }
	clone := func(extra string) []byte { return append(bytes.Clone(b), extra...) }
	return map[string][]byte{
		"duplicate":      bytes.Replace(b, []byte("{"), []byte("{"+pair+","), 1),
		"duplicate last": bytes.Replace(b, []byte("}"), []byte(","+pair+"}"), 1),
		"unknown":        bytes.Replace(b, []byte("{"), []byte(`{"zz_unknown":1,`), 1),
		"null":           bytes.Replace(b, []byte(pair), []byte(key(pair)+":null"), 1),
		"null array":     bytes.Replace(b, []byte(arrayPair), []byte(key(arrayPair)+":null"), 1),
		"trailing":       clone(" {}"),
		"trailing space": clone(" "),
		"whitespace":     bytes.Replace(b, []byte(":"), []byte(": "), 1),
	}
}

func TestEmergencyPlanDocumentMapsPlanObject(t *testing.T) {
	for _, c := range []struct {
		name  string
		minor uint16
	}{{"plan_object", emergency.Minor20}, {"plan21_object", emergency.Minor21}} {
		t.Run(c.name, func(t *testing.T) {
			obj := tPlanObject(t, c.name)
			d, err := EmergencyPlanDocumentFor(obj, c.minor)
			if err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256(obj)
			if d.Action != "activate" || d.Minor != c.minor || d.PlanSHA256 != hex.EncodeToString(sum[:]) || d.Peer == "" {
				t.Fatalf("plan summary: %+v", d)
			}
			b, err := EncodeEmergencyPlan(d)
			if err != nil {
				t.Fatal(err)
			}
			back, err := DecodeEmergencyPlan(b)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(back, d) {
				t.Fatal("plan document roundtrip changed")
			}
			want, err := emergency.DecodePlanObject(obj, c.minor)
			if err != nil {
				t.Fatal(err)
			}
			got, err := EmergencyPlanOf(back)
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("plan document does not map to the EM04 plan: %v", err)
			}
			ref := emergency.ObjectRef{Kind: emergency.KindPlan, Length: uint32(len(obj)), SHA256: sum}
			if c.minor == emergency.Minor20 {
				if r, err := emergency.RefOf(obj); err != nil || r != ref {
					t.Fatalf("RefOf disagrees: %v", err)
				}
			}
			if r, err := EmergencyPlanRef(back); err != nil || r != ref {
				t.Fatalf("plan ref %+v, want %+v (%v)", r, ref, err)
			}
		})
	}
}

func TestEmergencyPlanDocumentNegatives(t *testing.T) {
	b, d := tPlanDoc(t)
	for name, bad := range strictNegatives(b, `"minor":0`, `"closures":["`+d.Closures[0]+`"]`) {
		if _, err := DecodeEmergencyPlan(bad); err == nil {
			t.Fatalf("%s plan accepted", name)
		}
	}
	approvalObj := tPlanObject(t, "../approval_object")
	for _, test := range []struct {
		name   string
		mutate func(*EmergencyPlanDocument)
	}{
		{"schema", func(p *EmergencyPlanDocument) { p.Schema = "homelabfs.emergency-plan/2" }},
		{"action disagrees", func(p *EmergencyPlanDocument) { p.Action = "admit" }},
		{"transition disagrees", func(p *EmergencyPlanDocument) { p.Transition = tUUID4 }},
		{"digest disagrees", func(p *EmergencyPlanDocument) { p.PlanSHA256 = tHash }},
		{"peer dropped", func(p *EmergencyPlanDocument) { p.Peer = "" }},
		{"closure dropped", func(p *EmergencyPlanDocument) { p.Closures = []string{} }},
		{"minor disagrees", func(p *EmergencyPlanDocument) { p.Minor = emergency.Minor21 }},
		{"corrupt object", func(p *EmergencyPlanDocument) { p.Object = bytes.Clone(p.Object); p.Object[40] ^= 1 }},
		{"approval object", func(p *EmergencyPlanDocument) { p.Object = approvalObj }},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := d
			test.mutate(&p)
			if _, err := EncodeEmergencyPlan(p); err == nil {
				t.Fatal("inconsistent plan document encoded")
			}
		})
	}
}

func TestEmergencyApprovalMapsApprovalObject(t *testing.T) {
	_, plan := tPlanDoc(t)
	d := tEmergencyApproval(t, plan, tUUID1, "1")
	b, err := EncodeEmergencyApproval(d)
	if err != nil {
		t.Fatal(err)
	}
	back, err := DecodeEmergencyApproval(b)
	if err != nil || !reflect.DeepEqual(back, d) {
		t.Fatalf("approval roundtrip: %v", err)
	}
	a, err := EmergencyApprovalToObject(back)
	if err != nil {
		t.Fatal(err)
	}
	if a.Action != emergency.ActionActivate || a.UID != 2000 || string(a.Approver.Subject) != "uid:2000" || a.NotBefore.Seconds != tWindowStart.Unix() {
		t.Fatalf("approval object fields: %+v", a)
	}
	obj, err := emergency.EncodeApprovalObject(a)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := emergency.DecodeApprovalObject(obj)
	if err != nil {
		t.Fatal(err)
	}
	again, err := EmergencyApprovalFromObject(decoded)
	if err != nil || !reflect.DeepEqual(again, d) {
		t.Fatalf("approval object roundtrip changed: %v", err)
	}
	foreign := decoded
	foreign.Approver.Subject = []byte("operator")
	if _, err := EmergencyApprovalFromObject(foreign); err == nil {
		t.Fatal("approval whose subject does not bind the kernel uid accepted")
	}
}

func TestEmergencyApprovalNegatives(t *testing.T) {
	_, plan := tPlanDoc(t)
	d := tEmergencyApproval(t, plan, tUUID1, "1")
	b, err := EncodeEmergencyApproval(d)
	if err != nil {
		t.Fatal(err)
	}
	for name, bad := range strictNegatives(b, `"uid":2000`, `"action":"activate"`) {
		if _, err := DecodeEmergencyApproval(bad); err == nil {
			t.Fatalf("%s approval accepted", name)
		}
	}
	for _, test := range []struct {
		name   string
		mutate func(*EmergencyApprovalDocument)
	}{
		{"schema", func(a *EmergencyApprovalDocument) { a.Schema = "homelabfs.emergency-approval/2" }},
		{"subject not the uid", func(a *EmergencyApprovalDocument) { a.Approver.Subject = "uid:2001" }},
		{"unknown action", func(a *EmergencyApprovalDocument) { a.Action = "yes" }},
		{"plan ref kind", func(a *EmergencyApprovalDocument) { a.Plan.Kind = 5 }},
		{"empty window", func(a *EmergencyApprovalDocument) { a.NotAfter = a.NotBefore }},
		{"non-UTC time", func(a *EmergencyApprovalDocument) { a.NotBefore = "2026-12-13T11:00:00+01:00" }},
		{"zero nonce", func(a *EmergencyApprovalDocument) { a.Nonce = "00000000-0000-0000-0000-000000000000" }},
		{"zero ordinal", func(a *EmergencyApprovalDocument) { a.AuditOrdinal = "0" }},
		{"padded ordinal", func(a *EmergencyApprovalDocument) { a.AuditOrdinal = "01" }},
		{"uppercase digest", func(a *EmergencyApprovalDocument) { a.PolicySHA256 = strings.ToUpper(a.PolicySHA256) }},
		{"short signature", func(a *EmergencyApprovalDocument) { a.Signature = tHash }},
	} {
		t.Run(test.name, func(t *testing.T) {
			a := d
			test.mutate(&a)
			if _, err := EncodeEmergencyApproval(a); err == nil {
				t.Fatal("invalid approval encoded")
			}
		})
	}
}

func TestEmergencyRequestCodec(t *testing.T) {
	planBytes, plan := tPlanDoc(t)
	approval, err := EncodeEmergencyApproval(tEmergencyApproval(t, plan, tUUID1, "1"))
	if err != nil {
		t.Fatal(err)
	}
	valid := []EmergencyRequest{
		{Version: 1, Operation: OpEmergencyStatus},
		{Version: 1, Operation: OpEmergencyStatus, Transition: tUUID3},
		{Version: 1, Operation: OpEmergencyPreviewActivate, Node: tUUID1, Closures: []string{tUUID2, tUUID3}},
		{Version: 1, Operation: OpEmergencyPreviewActivate, Node: tUUID1, Closures: []string{tUUID2}, Loss: true},
		{Version: 1, Operation: OpEmergencyPreviewAdmit, Node: tUUID1, Closures: []string{tUUID2}},
		{Version: 1, Operation: OpEmergencyPreviewExit, Node: tUUID1},
		{Version: 1, Operation: OpEmergencyApprove, Plan: planBytes, Confirm: EmergencyConfirmText(plan.Action, plan.PlanSHA256)},
		{Version: 1, Operation: OpEmergencyApply, Plan: planBytes, Approval: approval},
		{Version: 1, Operation: OpEmergencyResume, Transition: tUUID3},
		{Version: 1, Operation: OpEmergencyResume, Transition: tUUID3, Approval: approval},
	}
	for _, r := range valid {
		b, err := EncodeEmergencyRequest(r)
		if err != nil {
			t.Fatalf("%s: %v", r.Operation, err)
		}
		back, err := DecodeEmergencyRequest(b)
		if err != nil || !reflect.DeepEqual(back, r) {
			t.Fatalf("%s roundtrip: %v", r.Operation, err)
		}
	}
}

func TestEmergencyRequestStrictNegatives(t *testing.T) {
	planBytes, _ := tPlanDoc(t)
	for _, raw := range []string{
		`{"version":1,"operation":"emergency-status","operation":"emergency-apply"}`,
		`{"version":1,"operation":"emergency-status","transition":"` + tUUID1 + `","transition":"` + tUUID2 + `"}`,
		`{"version":1,"operation":"emergency-preview-exit","node":"` + tUUID1 + `","node":"` + tUUID2 + `"}`,
		`{"Version":1,"operation":"emergency-status"}`,
		`{"version":1,"operation":"emergency-status","forged_uid":0}`,
		`{"version":1,"operation":"emergency-status","transition":null}`,
		`{"version":1,"operation":"emergency-status"} {}`,
		`{"version":1,"operation":"emergency-status"}x`,
		`{"version":2,"operation":"emergency-status"}`,
		`{"version":1,"operation":"emergency-activate"}`,
		`{"version":1,"operation":"emergency-status","node":"` + tUUID1 + `"}`,
		`{"version":1,"operation":"emergency-preview-exit","node":"` + tUUID1 + `","closures":["` + tUUID2 + `"]}`,
		`{"version":1,"operation":"emergency-preview-admit","node":"` + tUUID1 + `","closures":["` + tUUID2 + `"],"loss":true}`,
		`{"version":1,"operation":"emergency-preview-activate","node":"` + tUUID1 + `","closures":["` + tUUID3 + `","` + tUUID2 + `"]}`,
		`{"version":1,"operation":"emergency-preview-activate","node":"` + tUUID1 + `","closures":[]}`,
		`{"version":1,"operation":"emergency-preview-activate","node":"` + tUUID1 + `","closures":["` + tUUID2 + `"],"loss":false}`,
		`{"version":1,"operation":"emergency-resume"}`,
		`{"version":1,"operation":"emergency-apply","plan":"e30="}`,
		`{"version":1,"operation":"emergency-approve","plan":"e30=","confirm":"--yes"}`,
		`{"version":1,"operation":"emergency-approve","plan":"e30=","approval":"e30=","confirm":"x"}`,
	} {
		if _, err := DecodeEmergencyRequest([]byte(raw)); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	wrongConfirm := EmergencyRequest{Version: 1, Operation: OpEmergencyApprove, Plan: planBytes, Confirm: "--approved-run"}
	if _, err := EncodeEmergencyRequest(wrongConfirm); err == nil {
		t.Fatal("generic confirmation substituted for the plan-bound text")
	}
}

func TestEmergencyOperationLevels(t *testing.T) {
	for op, want := range map[string]admin.Level{OpEmergencyStatus: admin.Read, OpEmergencyPreviewActivate: admin.Read,
		OpEmergencyPreviewAdmit: admin.Read, OpEmergencyPreviewExit: admin.Read,
		OpEmergencyApprove: admin.Recovery, OpEmergencyApply: admin.Recovery, OpEmergencyResume: admin.Recovery} {
		if l, ok := EmergencyOperationLevel(op); !ok || l != want {
			t.Fatalf("%s level %d, want %d", op, l, want)
		}
		if EmergencyAudited(op) != (want == admin.Recovery) {
			t.Fatalf("%s audited mismatch", op)
		}
	}
	if _, ok := EmergencyOperationLevel("emergency-activate"); ok {
		t.Fatal("undefined emergency operation has a level")
	}
}

type guardFixture struct {
	guard      *EmergencyApprovalGuard
	plan       []byte
	planDoc    EmergencyPlanDocument
	approve    func(nonce, ordinal string) []byte
	approveDoc func(mut func(*EmergencyApprovalDocument)) []byte
}

func newGuardFixture(t *testing.T, capacity int) guardFixture {
	t.Helper()
	g, err := NewEmergencyApprovalGuard(tPolicy(), capacity)
	if err != nil {
		t.Fatal(err)
	}
	planBytes, plan := tPlanDoc(t)
	f := guardFixture{guard: g, plan: planBytes, planDoc: plan}
	f.approveDoc = func(mut func(*EmergencyApprovalDocument)) []byte {
		a := tEmergencyApproval(t, plan, tUUID1, "1")
		mut(&a)
		b, err := EncodeEmergencyApproval(a)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	f.approve = func(nonce, ordinal string) []byte {
		return f.approveDoc(func(a *EmergencyApprovalDocument) { a.Nonce, a.AuditOrdinal = nonce, ordinal })
	}
	return f
}

var tInWindow = tWindowStart.Add(time.Minute)

func TestEmergencyApprovalGuardRefusesReplay(t *testing.T) {
	f := newGuardFixture(t, 8)
	first := f.approve(tUUID1, "1")
	if err := f.guard.Admit(OpEmergencyApply, f.plan, first, tInWindow); err != nil {
		t.Fatal(err)
	}
	if err := f.guard.Admit(OpEmergencyApply, f.plan, first, tInWindow); err == nil {
		t.Fatal("replayed approval admitted for a second apply")
	}
	if err := f.guard.Admit(OpEmergencyApply, f.plan, f.approve(tUUID2, "2"), tInWindow); err == nil {
		t.Fatal("second apply of one transition admitted; identical retries must resume")
	}
	if err := f.guard.Admit(OpEmergencyResume, f.plan, first, tInWindow); err != nil {
		t.Fatalf("resume of the same transition with its approval refused: %v", err)
	}
	if err := f.guard.Admit(OpEmergencyResume, f.plan, f.approve(tUUID3, "3"), tInWindow); err != nil {
		t.Fatalf("fresh approval of the same plan for resume refused: %v", err)
	}
	if err := f.guard.Admit(OpEmergencyResume, f.plan, f.approve(tUUID3, "4"), tInWindow); err == nil {
		t.Fatal("reused nonce with a different approval admitted")
	}
	if err := f.guard.Admit(OpEmergencyResume, f.plan, f.approve(tUUID4, "3"), tInWindow); err == nil {
		t.Fatal("non-increasing audit ordinal admitted")
	}
}

func TestEmergencyApprovalGuardBindsPlanPolicyAndWindow(t *testing.T) {
	for _, test := range []struct {
		name string
		op   string
		mut  func(*EmergencyApprovalDocument)
		now  time.Time
	}{
		{"before window", OpEmergencyApply, func(*EmergencyApprovalDocument) {}, tWindowStart.Add(-time.Second)},
		{"at window end", OpEmergencyApply, func(*EmergencyApprovalDocument) {}, tWindowStart.Add(15 * time.Minute)},
		{"other plan digest", OpEmergencyApply, func(a *EmergencyApprovalDocument) { a.Plan.SHA256 = tHash }, tInWindow},
		{"other plan length", OpEmergencyApply, func(a *EmergencyApprovalDocument) { a.Plan.Length++ }, tInWindow},
		{"other action", OpEmergencyApply, func(a *EmergencyApprovalDocument) { a.Action = "activate-with-loss" }, tInWindow},
		{"other transition", OpEmergencyApply, func(a *EmergencyApprovalDocument) { a.Transition = tUUID4 }, tInWindow},
		{"other cluster", OpEmergencyApply, func(a *EmergencyApprovalDocument) { a.Cluster = tUUID4 }, tInWindow},
		{"other policy", OpEmergencyApply, func(a *EmergencyApprovalDocument) { a.PolicySHA256 = tHash }, tInWindow},
		{"other realm", OpEmergencyApply, func(a *EmergencyApprovalDocument) { a.Approver.Realm = tUUID4 }, tInWindow},
		{"daemon uid approver", OpEmergencyApply, func(a *EmergencyApprovalDocument) { a.UID = 1001; a.Approver.Subject = "uid:1001" }, tInWindow},
		{"unlisted uid approver", OpEmergencyApply, func(a *EmergencyApprovalDocument) { a.UID = 0; a.Approver.Subject = "uid:0" }, tInWindow},
		{"status operation", OpEmergencyStatus, func(*EmergencyApprovalDocument) {}, tInWindow},
		{"resume before apply", OpEmergencyResume, func(*EmergencyApprovalDocument) {}, tInWindow},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newGuardFixture(t, 8)
			if err := f.guard.Admit(test.op, f.plan, f.approveDoc(test.mut), test.now); err == nil {
				t.Fatal("approval admitted")
			}
			// A refusal consumes nothing: the valid approval still applies.
			if err := f.guard.Admit(OpEmergencyApply, f.plan, f.approve(tUUID2, "1"), tInWindow); err != nil {
				t.Fatalf("refusal consumed state: %v", err)
			}
		})
	}
}

func TestEmergencyApprovalGuardIsBounded(t *testing.T) {
	f := newGuardFixture(t, 1)
	if err := f.guard.Admit(OpEmergencyApply, f.plan, f.approve(tUUID1, "1"), tInWindow); err != nil {
		t.Fatal(err)
	}
	if err := f.guard.Admit(OpEmergencyResume, f.plan, f.approve(tUUID2, "2"), tInWindow); err == nil {
		t.Fatal("guard grew past its capacity")
	}
	if err := f.guard.Admit(OpEmergencyResume, f.plan, f.approve(tUUID1, "1"), tInWindow); err != nil {
		t.Fatalf("full guard refused a recorded approval: %v", err)
	}
	if _, err := NewEmergencyApprovalGuard(admin.Policy{}, 1); err == nil {
		t.Fatal("guard built on an invalid policy")
	}
}

func tEmergencyEvent() EmergencyEvent {
	transition, action, plan, approval := tUUID3, "activate", tHash, strings.Repeat("cd", 32)
	nb, na := tWindowStart.Format(time.RFC3339Nano), tWindowStart.Add(time.Minute).Format(time.RFC3339Nano)
	return EmergencyEvent{Time: tInWindow, Peer: admin.Peer{UID: 2000, GID: 2000}, NodeID: tUUID1, Operation: OpEmergencyApply,
		Outcome: admin.LossApplied, Transition: &transition, Action: &action, PlanSHA256: &plan, ApprovalSHA256: &approval,
		Approver: &EmergencyAuditApprover{Realm: tRealm, Subject: "uid:2000", UID: 2000}, NotBefore: &nb, NotAfter: &na}
}

func TestEmergencyEventBindsApproverActionPlanAndWindow(t *testing.T) {
	if _, err := EncodeEmergencyEvent(tEmergencyEvent()); err != nil {
		t.Fatal(err)
	}
	denied := EmergencyEvent{Time: tInWindow, Peer: admin.Peer{UID: 7}, NodeID: tUUID1, Operation: OpEmergencyApply, Outcome: admin.LossDenied}
	if _, err := EncodeEmergencyEvent(denied); err != nil {
		t.Fatalf("denied event without bindings refused: %v", err)
	}
	approveRequested := EmergencyEvent{Time: tInWindow, Peer: admin.Peer{UID: 2000}, NodeID: tUUID1, Operation: OpEmergencyApprove,
		Outcome: admin.LossRequested, Transition: tEmergencyEvent().Transition, Action: tEmergencyEvent().Action, PlanSHA256: tEmergencyEvent().PlanSHA256}
	if _, err := EncodeEmergencyEvent(approveRequested); err != nil {
		t.Fatalf("approve intent refused: %v", err)
	}
	for _, test := range []struct {
		name   string
		mutate func(*EmergencyEvent)
	}{
		{"read operation", func(e *EmergencyEvent) { e.Operation = OpEmergencyStatus }},
		{"unknown outcome", func(e *EmergencyEvent) { e.Outcome = "uncertain" }},
		{"no approver", func(e *EmergencyEvent) { e.Approver = nil }},
		{"no plan digest", func(e *EmergencyEvent) { e.PlanSHA256 = nil }},
		{"no action", func(e *EmergencyEvent) { e.Action = nil }},
		{"no window", func(e *EmergencyEvent) { e.NotAfter = nil }},
		{"no approval digest", func(e *EmergencyEvent) { e.ApprovalSHA256 = nil }},
		{"empty window", func(e *EmergencyEvent) { e.NotAfter = e.NotBefore }},
		{"unknown action", func(e *EmergencyEvent) { a := "revoke"; e.Action = &a }},
		{"subject not the uid", func(e *EmergencyEvent) { e.Approver.Subject = "uid:1" }},
		{"approve by another uid", func(e *EmergencyEvent) { e.Operation = OpEmergencyApprove; e.Peer.UID = 3000 }},
		{"no node", func(e *EmergencyEvent) { e.NodeID = "" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			e := tEmergencyEvent()
			approver := *e.Approver
			e.Approver = &approver
			test.mutate(&e)
			if _, err := EncodeEmergencyEvent(e); err == nil {
				t.Fatal("invalid emergency event encoded")
			}
		})
	}
}

// One transition binds one plan: an approval of P2 is refused on a
// transition already applied with P1, for apply and for resume. The 2.1
// golden plan shares the 2.0 golden's transition with another digest.
func TestEmergencyApprovalGuardRefusesSecondPlanForTransition(t *testing.T) {
	f := newGuardFixture(t, 8)
	p2, err := EmergencyPlanDocumentFor(tPlanObject(t, "plan21_object"), emergency.Minor21)
	if err != nil {
		t.Fatal(err)
	}
	if p2.Transition != f.planDoc.Transition || p2.PlanSHA256 == f.planDoc.PlanSHA256 {
		t.Fatal("fixture plans do not share a transition with distinct digests")
	}
	p2Bytes, err := EncodeEmergencyPlan(p2)
	if err != nil {
		t.Fatal(err)
	}
	p2Approval := func(nonce, ordinal string) []byte {
		b, err := EncodeEmergencyApproval(tEmergencyApproval(t, p2, nonce, ordinal))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	if err := f.guard.Admit(OpEmergencyApply, f.plan, f.approve(tUUID1, "1"), tInWindow); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{OpEmergencyApply, OpEmergencyResume} {
		err := f.guard.Admit(op, p2Bytes, p2Approval(tUUID2, "2"), tInWindow)
		if err == nil || !strings.Contains(err.Error(), "another plan") {
			t.Fatalf("%s of a second plan for the transition: %v", op, err)
		}
	}
}
