package admin

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

const (
	tUUID1 = "11111111-1111-1111-1111-111111111111"
	tUUID2 = "22222222-2222-2222-2222-222222222222"
	tUUID3 = "33333333-3333-3333-3333-333333333333"
	tUUID4 = "44444444-4444-4444-4444-444444444444"
)

var tHash = strings.Repeat("ab", 32)

func tLaunch(n, i string) EvidenceLaunch { return EvidenceLaunch{Node: n, Incarnation: i} }

func tStream() EvidenceStream {
	return EvidenceStream{Cluster: tUUID1, Volume: tUUID2, Generation: tUUID3, Configuration: tUUID4, Epoch: "7", Origin: tUUID1, Journal: tUUID2}
}

func tRef(seq string, kind uint16) EvidenceRef {
	return EvidenceRef{Stream: tStream(), Sequence: seq, Creator: tLaunch(tUUID1, tUUID3), Kind: kind, SHA256: tHash}
}

func tPlan() LossPlan {
	last := tRef("5", 6)
	return LossPlan{Schema: LossPlanSchema, Evidence: tHash, Cluster: tUUID1, Closure: tUUID2, Transition: tUUID3,
		ExpectedRegistryRevision: "4", ExpectedPolicyRevision: "9", Emergency: LossEmergency{Revision: "2"},
		Predecessors: []string{tHash},
		Cuts:         []LossCut{{Volume: tUUID2, Authority: tHash, Sequencer: tLaunch(tUUID1, tUUID3), Serial: "2", Certificate: tRef("5", 6)}},
		Suffixes:     []EvidenceSuffix{{Stream: tStream(), After: "5"}},
		Uncertain:    []EvidenceRef{tRef("6", 3)},
		Preserve:     []LossPreserve{{Holder: tLaunch(tUUID3, tUUID4), Stream: tStream(), Through: "5", Last: &last}},
		Former:       []LossFormer{{Launch: tLaunch(tUUID1, tUUID3), Route: "host-boot-succession", Attestation: tHash}},
		Prospective:  LossPair{A: tLaunch(tUUID1, tUUID4), B: tLaunch(tUUID2, tUUID4)}, ObservedMaxSerial: "0"}
}

func tApproval() LossApproval {
	pid := int32(42)
	return LossApproval{Schema: LossApprovalSchema, Action: "accept-loss", PlanSHA256: tHash, Closure: tUUID2, Transition: tUUID3,
		ExpectedRegistryRevision: "4", EvidenceSHA256: tHash,
		Acknowledged: LossAcknowledged{ExcludedSlots: "1", UnknownOutcomes: true, ExcludedSuffixes: "1"},
		Approver:     LossApprover{UID: 1000, GID: 1000, PID: &pid}, Nonce: strings.Repeat("0f", 32)}
}

func TestLossPlanCanonicalRoundTrip(t *testing.T) {
	b, err := EncodeLossPlan(tPlan())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(b, []byte(`{"baselines":[],"closure":`)) {
		t.Fatalf("keys not sorted or empty arrays not []: %s", b[:40])
	}
	back, err := DecodeLossPlan(b)
	if err != nil {
		t.Fatal(err)
	}
	again, err := EncodeLossPlan(back)
	if err != nil || !bytes.Equal(again, b) {
		t.Fatalf("roundtrip changed: %v", err)
	}
	for _, bad := range [][]byte{
		append(append([]byte{}, b...), ' '),
		bytes.Replace(b, []byte(`"observed_max_serial":"0"`), []byte(`"observed_max_serial":0`), 1),
		bytes.Replace(b, []byte(`"baselines":[]`), []byte(`"baselines":null`), 1),
		bytes.Replace(b, []byte(`{"baselines":[],`), []byte(`{"baselines":[],"extra":1,`), 1),
	} {
		if _, err := DecodeLossPlan(bad); err == nil {
			t.Fatalf("noncanonical plan accepted: %s", bad[:60])
		}
	}
}

// The terms are of a rollback alone. A plan without them has the bytes that it had before there were any.
func TestLossPlanTerms(t *testing.T) {
	old, err := EncodeLossPlan(tPlan())
	if err != nil || bytes.Contains(old, []byte("terms")) {
		t.Fatalf("%s, %v", old, err)
	}
	p := tPlan()
	p.Baselines, p.Terms = []string{tHash}, tHash
	b, err := EncodeLossPlan(p)
	if err != nil || !bytes.Contains(b, []byte(`"terms_sha256":"`+tHash+`"`)) {
		t.Fatalf("%s, %v", b, err)
	}
	if back, err := DecodeLossPlan(b); err != nil || back.Terms != tHash {
		t.Fatalf("%+v, %v", back, err)
	}
	for name, bad := range map[string]func(*LossPlan){
		"no hash": func(p *LossPlan) { p.Terms = "x" }, "zero": func(p *LossPlan) { p.Terms = strings.Repeat("0", 64) },
		"no baseline": func(p *LossPlan) { p.Baselines = nil },
	} {
		q := p
		bad(&q)
		if _, err := EncodeLossPlan(q); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	for name, raw := range map[string][]byte{"null": bytes.Replace(b, []byte(`"`+tHash+`","transition"`), []byte(`null,"transition"`), 1), "empty": bytes.Replace(old, []byte(`"transition"`), []byte(`"terms_sha256":"","transition"`), 1)} {
		if _, err := DecodeLossPlan(raw); err == nil || bytes.Equal(raw, b) || bytes.Equal(raw, old) {
			t.Errorf("%s was taken: %v", name, err)
		}
	}
}

func TestLossPlanValidation(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(*LossPlan)
	}{
		{"schema", func(p *LossPlan) { p.Schema = "homelabfs.loss-plan/2" }},
		{"emergency intent observed", func(p *LossPlan) { p.Emergency.Intents = []string{tUUID1} }},
		{"emergency generation active", func(p *LossPlan) { p.Emergency.Active = []string{tUUID1} }},
		{"former launch unexcluded", func(p *LossPlan) { p.Former[0].Route = "none" }},
		{"unknown route", func(p *LossPlan) { p.Former[0].Route = "reported-reboot" }},
		{"no former launch", func(p *LossPlan) { p.Former = nil }},
		{"no cut", func(p *LossPlan) { p.Cuts = nil }},
		{"no predecessor", func(p *LossPlan) { p.Predecessors = nil }},
		{"nothing to preserve", func(p *LossPlan) { p.Preserve = nil }},
		{"cut authority not a predecessor", func(p *LossPlan) { p.Cuts[0].Authority = strings.Repeat("cd", 32) }},
		{"one node as A and B", func(p *LossPlan) { p.Prospective.B = p.Prospective.A }},
		{"preserved last without prefix", func(p *LossPlan) { p.Preserve[0].Through = "0" }},
		{"zero registry revision", func(p *LossPlan) { p.ExpectedRegistryRevision = "0" }},
		{"uppercase hash", func(p *LossPlan) { p.Evidence = strings.ToUpper(tHash) }},
		{"duplicate cut volume", func(p *LossPlan) { p.Cuts = append(p.Cuts, p.Cuts[0]) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := tPlan()
			test.mutate(&p)
			if _, err := EncodeLossPlan(p); err == nil {
				t.Fatal("invalid plan encoded")
			}
		})
	}
}

func TestLossApprovalCodec(t *testing.T) {
	b, err := EncodeLossApproval(tApproval())
	if err != nil {
		t.Fatal(err)
	}
	back, err := DecodeLossApproval(b)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := EncodeLossApproval(back); !bytes.Equal(again, b) {
		t.Fatal("approval roundtrip changed")
	}
	if LossDigest(b) == LossDigest(append(b, ' ')) {
		t.Fatal("digest ignores bytes")
	}
	for _, test := range []struct {
		name   string
		mutate func(*LossApproval)
	}{
		{"generic action", func(a *LossApproval) { a.Action = "approved-run" }},
		{"emergency approval", func(a *LossApproval) { a.Schema = "homelabfs.emergency-approval/1" }},
		{"unknown outcomes not acknowledged", func(a *LossApproval) { a.Acknowledged.UnknownOutcomes = false }},
		{"short nonce", func(a *LossApproval) { a.Nonce = "0f" }},
		{"zero nonce", func(a *LossApproval) { a.Nonce = strings.Repeat("00", 32) }},
		{"missing plan digest", func(a *LossApproval) { a.PlanSHA256 = "" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			a := tApproval()
			test.mutate(&a)
			if _, err := EncodeLossApproval(a); err == nil {
				t.Fatal("invalid approval encoded")
			}
		})
	}
}

func TestLossConfirmText(t *testing.T) {
	want := "accept-loss " + tUUID2 + " " + tHash[:16]
	if got := LossConfirmText(tUUID2, tHash); got != want {
		t.Fatalf("confirm text %q", got)
	}
	for _, bad := range []string{"--yes", "--approved-run", "accept-loss " + tUUID2, strings.ToUpper(want), want + " "} {
		if CheckLossConfirm(bad, tUUID2, tHash) == nil {
			t.Fatalf("confirm %q accepted", bad)
		}
	}
	if err := CheckLossConfirm(want, tUUID2, tHash); err != nil {
		t.Fatal(err)
	}
}

func TestLossOperationLevels(t *testing.T) {
	want := map[string]Level{OpRecoveryEvidence: Read, OpLossPreview: Read, OpLossStatus: Read,
		OpLossApprove: Recovery, OpAcceptLoss: Recovery, OpLossResume: Recovery}
	for op, level := range want {
		if got, ok := LossOperationLevel(op); !ok || got != level {
			t.Fatalf("%s: %v %v", op, got, ok)
		}
	}
	if _, ok := LossOperationLevel("test-fault"); ok {
		t.Fatal("test-fault is not a loss operation")
	}
	if !LossAudited(OpAcceptLoss) || LossAudited(OpLossStatus) || LossAudited(OpLossPreview) {
		t.Fatal("audited set wrong")
	}
}

func TestLossRequestAndEventCodec(t *testing.T) {
	r := LossRequest{Version: protocolVersion, Operation: OpAcceptLoss, Closure: tUUID2, Transition: tUUID3, Plan: []byte(`{"x":1}`), Approval: []byte(`{"y":2}`)}
	b, err := EncodeLossRequest(r)
	if err != nil {
		t.Fatal(err)
	}
	back, err := DecodeLossRequest(b)
	if err != nil || back.Operation != OpAcceptLoss || !bytes.Equal(back.Plan, r.Plan) {
		t.Fatalf("request roundtrip %+v: %v", back, err)
	}
	for _, bad := range []LossRequest{{Version: 2, Operation: OpAcceptLoss}, {Version: protocolVersion, Operation: "test-fault"}} {
		if _, err := EncodeLossRequest(bad); err == nil {
			t.Fatalf("bad request %+v encoded", bad)
		}
	}
	step := "L4"
	e := LossEvent{Time: time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC), Peer: Peer{UID: 1000, GID: 1000}, NodeID: tUUID1, Operation: OpAcceptLoss,
		Outcome: "rejected", Closure: tUUID2, PlanSHA256: &tHash, ApprovalSHA256: &tHash, Transition: &r.Transition, Step: &step}
	eb, err := EncodeLossEvent(e)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(eb, []byte(`"step":"L4"`)) {
		t.Fatalf("event %s", eb)
	}
	e.Step, e.PlanSHA256 = nil, nil
	eb, err = EncodeLossEvent(e)
	if err != nil || !bytes.Contains(eb, []byte(`"step":null`)) || !bytes.Contains(eb, []byte(`"plan_sha256":null`)) {
		t.Fatalf("unreached step not null: %s %v", eb, err)
	}
	for _, bad := range []func(*LossEvent){
		func(e *LossEvent) { e.Outcome = "uncertain" },
		func(e *LossEvent) { e.Operation = OpLossStatus },
		func(e *LossEvent) { s := "L9"; e.Step = &s },
	} {
		x := e
		bad(&x)
		if _, err := EncodeLossEvent(x); err == nil {
			t.Fatalf("bad event %+v encoded", x)
		}
	}
}
