package emergency

import (
	"errors"
	"testing"
)

func expectErr(t *testing.T, name string, err, want error) {
	t.Helper()
	if err == nil {
		t.Errorf("%s: accepted", name)
		return
	}
	if want != nil && !errors.Is(err, want) {
		t.Errorf("%s: got %v, want %v", name, err, want)
	}
}

type planCase struct {
	name  string
	minor uint16
	edit  func(*Plan)
	want  error
}

func planCasesLoss() []planCase {
	return []planCase{
		{"loss=1 with action 1", Minor20, func(p *Plan) { p.Loss, p.UnknownOutcomes = 1, 1 }, ErrValue},
		{"action 2 without loss", Minor20, func(p *Plan) { p.Action = ActionActivateWithLoss }, ErrValue},
		{"loss=1 with action 3", Minor20, func(p *Plan) { p.Action, p.Loss, p.UnknownOutcomes = ActionAdmit, 1, 1 }, ErrValue},
		{"loss without unknown outcomes", Minor20, func(p *Plan) { p.Action, p.Loss = ActionActivateWithLoss, 1 }, ErrValue},
		{"loss byte 2", Minor20, func(p *Plan) { p.Loss = 2 }, ErrValue},
		{"excluded cut without loss", Minor20, func(p *Plan) { p.Excluded = []Position{ctlPos(0x11, 0x22, 0x33, 7, 3)} }, ErrValue},
		{"2.1 exclusion without loss", Minor21, func(p *Plan) {
			p.Exclusions = []Exclusion{{Tag: CutNormal3, Stream: ctlStream(), After: 4}}
		}, ErrValue},
		{"unavailable volume in a closure", Minor20, func(p *Plan) { p.Scope.Unavailable = []UUID{fill(0x11)} }, ErrDuplicate},
		{"volume in two closures", Minor20, func(p *Plan) {
			p.Scope.Closures = append(p.Scope.Closures, ClosureKey{Closure: fill(0x9a), Version: 1, Volumes: []UUID{fill(0x11)}})
		}, ErrDuplicate},
		{"missing budget volume", Minor20, func(p *Plan) { p.Scope.Unavailable = []UUID{fill(0x12)} }, ErrBudget},
	}
}

func planCasesAuthority() []planCase {
	return []planCase{
		{"successor names a later authority", Minor20, func(p *Plan) {
			later := PredecessorAuthority{Volume: fill(0x11), Authority: AuthorityRef{Tag: AuthorityEmergency,
				VolumeID: fill(0x11), Emergency: ctlRef(KindEmergencyAuthority, 700, 0xe1)}}
			p.Successors = []SuccessorDescriptor{ctlSuccessor(later)}
		}, ErrValue},
		{"successor launch not proposed", Minor20, func(p *Plan) { p.Successors[0].Emergency.Launch = fill(0x7b) }, ErrValue},
		{"successor of another transition", Minor20, func(p *Plan) { p.Successors[0].Emergency.Transition = fill(4) }, ErrValue},
		{"successor of a non-scope closure", Minor20, func(p *Plan) { p.Successors[0].Emergency.Closure.Version = 2 }, ErrValue},
		{"fence predecessor outside scope", Minor20, func(p *Plan) {
			f := ctlFencePred()
			f.Volume, f.Authority.NormalV1.Volume = fill(0x12), fill(0x12)
			p.FencePredecessors = append(p.FencePredecessors, f)
		}, ErrValue},
		{"designated not a member", Minor20, func(p *Plan) { p.Designated = fill(0x45) }, ErrValue},
		{"two members", Minor20, func(p *Plan) { p.Members = p.Members[:2] }, ErrBound},
		{"peer is designated", Minor20, func(p *Plan) { peer := ctlLaunch(0x44, 0x68, 0x69); p.Peer = &peer }, ErrValue},
		{"old launch without domain", Minor20, func(p *Plan) { p.OldDomains = nil }, ErrValue},
		{"proposed launch of non-member", Minor20, func(p *Plan) {
			p.ProposedLaunches = append(p.ProposedLaunches, ctlLaunch(0x77, 1, 2))
		}, ErrValue},
	}
}

func planCasesHistory() []planCase {
	return []planCase{
		{"history of another volume", Minor20, func(p *Plan) { p.Predecessors[0].Volume = fill(0x12) }, ErrValue},
		{"missing history", Minor20, func(p *Plan) { p.Predecessors = nil }, ErrValue},
		{"suffix gap", Minor20, func(p *Plan) {
			r := p.Predecessors[0].Suffix[0]
			r.Frame.Position.Sequence = 4
			p.Predecessors[0].Suffix = append(p.Predecessors[0].Suffix, r)
		}, ErrValue},
		{"baseline of kind 4", Minor20, func(p *Plan) { r := ctlControlRef(); p.Predecessors[0].Baseline = &r }, ErrKindMismatch},
		{"selected cut outside closure", Minor20, func(p *Plan) { p.Selected = []Position{ctlPos(0x12, 0x22, 0x33, 7, 1)} }, ErrValue},
		{"2.1 field in 2.0", Minor20, func(p *Plan) { p.Origins = ctlMembers() }, ErrValue},
		{"observation in 2.0", Minor20, func(p *Plan) { p.Observed.RegistryRevision = 5 }, ErrValue},
		{"features 3 in 2.0", Minor20, func(p *Plan) { p.RequiredFeatures = 3 }, ErrVersion},
		{"features 1 in 2.1", Minor21, func(p *Plan) { p.RequiredFeatures = 1 }, ErrVersion},
		{"2.0 field in 2.1", Minor21, func(p *Plan) { p.Selected = []Position{ctlPos(0x11, 0x22, 0x33, 7, 1)} }, ErrValue},
		{"origins omit a member", Minor21, func(p *Plan) { p.Origins = []UUID{fill(0x44), fill(0x55), fill(0x77)} }, ErrValue},
		{"hold on scope closure", Minor21, func(p *Plan) {
			p.Observed.LossHolds = []LossHold{{Closure: fill(0x99), Transition: fill(0x97)}}
		}, ErrPreview},
		{"activation under emergency policy", Minor21, func(p *Plan) { p.Observed.Mode = PolicyModeEmergency }, ErrPreview},
		{"unknown observation source", Minor21, func(p *Plan) { p.Observed.Source = 3 }, ErrValue},
		{"unsorted holds", Minor21, func(p *Plan) {
			p.Observed.LossHolds = []LossHold{{fill(0x98), fill(0x97)}, {fill(0x97), fill(0x97)}}
		}, ErrUnsorted},
		{"tag-2 cut with sources", Minor21, func(p *Plan) {
			p.Predecessors3[0].Selected = Cut{Tag: CutEmergency, Position: ctlPos(0x11, 0x23, 0x34, 8, 1)}
		}, ErrValue},
		{"source last not at through", Minor21, func(p *Plan) { p.Predecessors3[0].Sources[0].Through = 5 }, ErrValue},
		{"normal3 cut of another volume", Minor21, func(p *Plan) { p.Predecessors3[0].Volume = fill(0x12) }, ErrValue},
		{"tag-1 fence predecessor in 2.1", Minor21, func(p *Plan) { p.FencePredecessors = []PredecessorAuthority{ctlFencePred()} }, ErrUnsupportedTag},
	}
}

func TestPlanNegatives(t *testing.T) {
	cases := append(append(planCasesLoss(), planCasesAuthority()...), planCasesHistory()...)
	for _, c := range cases {
		p := ctlPlan20()
		if c.minor == Minor21 {
			p = ctlPlan21()
		}
		c.edit(&p)
		_, err := EncodePlan(p, c.minor)
		expectErr(t, c.name, err, c.want)
	}
}

// TestPlanLossAccepted pins the positive loss shape: action 2, loss 1,
// unknown outcomes 1 and an excluded cut round trip.
func TestPlanLossAccepted(t *testing.T) {
	p := ctlPlan20()
	p.Action, p.Loss, p.UnknownOutcomes = ActionActivateWithLoss, 1, 1
	p.Excluded = []Position{ctlPos(0x11, 0x22, 0x33, 7, 3)}
	b, err := EncodePlanObject(p, Minor20)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodePlanObject(b, Minor20); err != nil {
		t.Fatal(err)
	}
}

// TestPreviewObservationTable copies every plan_admissible assert of the
// EM01 2.1 generator (Emergency-format.md D9 golden block).
func TestPreviewObservationTable(t *testing.T) {
	member := Scope{Closures: []ClosureKey{ctlClosure()}}
	other := []LossHold{{Closure: fill(0x98), Transition: fill(0x97)}}
	known := map[UUID]UUID{fill(0x12): fill(0x98)}
	with := func(unavailable ...byte) Scope {
		s := member
		for _, u := range unavailable {
			s.Unavailable = append(s.Unavailable, fill(u))
		}
		return s
	}
	obs := func(source, mode uint8, holds []LossHold) PolicyObservation {
		return PolicyObservation{RegistryRevision: 5, ModificationRevision: 41, PolicySHA256: ctlHash(0xbe),
			Source: source, Mode: mode, LossHolds: holds}
	}
	rows := []struct {
		o          PolicyObservation
		scope      Scope
		closureOf  map[UUID]UUID
		ack, clean bool
		ok         bool
	}{
		{obs(1, 1, other), member, nil, false, false, true},
		{obs(1, 1, []LossHold{{fill(0x99), fill(0x97)}}), member, nil, false, false, false},
		{obs(1, 2, nil), member, nil, false, false, false},
		{obs(1, 1, other), with(0x12), known, false, false, false},
		{obs(1, 1, nil), with(0x13), known, false, false, false},
		{obs(1, 1, nil), with(0x12), known, false, false, true},
		{obs(2, 1, nil), member, nil, false, true, false},
		{obs(2, 1, nil), member, nil, true, false, false},
		{obs(2, 1, nil), member, nil, true, true, true},
		{obs(3, 1, nil), member, nil, true, true, false},
	}
	for i, r := range rows {
		err := PreviewObservation(r.o, ActionActivate, r.scope, r.closureOf, r.ack, r.clean)
		if (err == nil) != r.ok {
			t.Errorf("row %d: err %v, want ok=%v", i, err, r.ok)
		}
		if err != nil && !errors.Is(err, ErrPreview) {
			t.Errorf("row %d: %v is not a preview refusal", i, err)
		}
	}
	if err := ctlPlan21().Preview(nil, false, false); err != nil {
		t.Fatalf("golden 2.1 plan preview: %v", err)
	}
}

func TestSelectionNegatives(t *testing.T) {
	cases := []struct {
		name string
		edit func(*Selection)
		want error
	}{
		{"fence of kind 6", func(s *Selection) { s.Fences = []ObjectRef{ctlRef(KindGrant, 400, 1)} }, ErrKindMismatch},
		{"loss of kind 6", func(s *Selection) { r := ctlRef(KindGrant, 400, 1); s.Loss = &r }, ErrKindMismatch},
		{"missing history", func(s *Selection) { s.Histories = nil }, ErrValue},
		{"plan of kind 4", func(s *Selection) { s.Plan = ctlControlRef() }, ErrKindMismatch},
		{"unsorted homes", func(s *Selection) { s.Homes = []UUID{fill(2), fill(1)} }, ErrUnsorted},
	}
	for _, c := range cases {
		s := ctlSelection()
		c.edit(&s)
		_, err := EncodeSelection(s, Minor20)
		expectErr(t, c.name, err, c.want)
	}
	s := ctlSelection()
	s.Histories, s.Histories3 = nil, []History3{ctlHistory3()}
	if _, err := EncodeSelection(s, Minor21); err != nil {
		t.Fatalf("2.1 selection: %v", err)
	}
	s.Affinity = []RecordRef{ctlHistory3().Suffix[0]}
	expectErr(t, "2.1 affinity", func() error { _, err := EncodeSelection(s, Minor21); return err }(), ErrValue)
	s.Affinity, s.Anchors = nil, []RecordRef{ctlHistory3().Suffix[0]}
	expectErr(t, "2.1 normal3 anchor", func() error { _, err := EncodeSelection(s, Minor21); return err }(), ErrModeConfusion)
}

func TestControlRecordNegatives(t *testing.T) {
	cases := []struct {
		name string
		edit func(*Control)
		want error
	}{
		{"phase 12", func(c *Control) { c.Phase = 12 }, ErrValue},
		{"revision 0", func(c *Control) { c.Revision = 0 }, ErrValue},
		{"revision 1 in INTENT", func(c *Control) { c.Revision, c.Previous = 1, nil }, ErrValue},
		{"later record looks ENROLLED", func(c *Control) { c.Phase = PhaseEnrolled }, ErrValue},
		{"later record without previous", func(c *Control) { c.Previous = nil }, ErrValue},
		{"later record without approval", func(c *Control) { c.Approval = nil }, ErrValue},
		{"incomplete bars", func(c *Control) { c.NamespaceSerial, c.DenyV1 = 3, 1 }, ErrValue},
		{"serial 2 without deny_v1", func(c *Control) {
			c.NamespaceSerial, c.NamespaceBars = 2, []Namespace{{Registry: fill(0x0a), Serial: 1}}
		}, ErrValue},
		{"bar of another registry", func(c *Control) {
			c.NamespaceSerial, c.DenyV1, c.NamespaceBars = 2, 1, []Namespace{{Registry: fill(0x0b), Serial: 1}}
		}, ErrValue},
		{"evidence of kind 2", func(c *Control) { c.Evidence = []ObjectRef{ctlPlanRef()} }, ErrKindMismatch},
		{"evidence of kind 17", func(c *Control) { c.Evidence = []ObjectRef{ctlRef(KindExitCommitted, 300, 1)} }, ErrKindMismatch},
		{"exit in INTENT", func(c *Control) { r := ctlRef(KindExitCommitted, 300, 1); c.Exit = &r }, ErrValue},
		{"EXIT_COMMITTED without exit", func(c *Control) { c.Phase = PhaseExitCommitted }, ErrValue},
		{"current launch of another node", func(c *Control) { l := ctlPeer(); c.Current = &l }, ErrValue},
		{"grant of kind 9", func(c *Control) { c.Grants = []ObjectRef{ctlRef(KindRevocation, 300, 1)} }, ErrKindMismatch},
		{"deny_v1 2", func(c *Control) { c.DenyV1 = 2 }, ErrValue},
	}
	for _, c := range cases {
		ctl := ctlControl()
		c.edit(&ctl)
		_, err := EncodeControl(ctl, Minor20)
		expectErr(t, c.name, err, c.want)
	}
	genesis := ctlControl()
	genesis.Revision, genesis.Previous, genesis.Phase = 1, nil, PhaseEnrolled
	genesis.Plan, genesis.Approval, genesis.NamespaceSerial = nil, nil, 0
	if _, err := EncodeControl(genesis, Minor20); err != nil {
		t.Fatalf("ENROLLED genesis: %v", err)
	}
	genesis.NamespaceSerial = 1
	expectErr(t, "ENROLLED with a namespace", func() error { _, err := EncodeControl(genesis, Minor20); return err }(), ErrValue)
}

func TestGrantRevocationNegatives(t *testing.T) {
	grants := []struct {
		name string
		edit func(*Grant)
	}{
		{"recovery-only with workload", func(g *Grant) { g.Capabilities |= CapWorkloadServe }},
		{"recovery-only without report", func(g *Grant) { g.Capabilities = CapRecoveryReceive }},
		{"serving without workload", func(g *Grant) { g.Role = GrantDesignatedServing }},
		{"unknown bit", func(g *Grant) { g.Role, g.Capabilities = GrantDesignatedServing, CapWorkloadServe|1<<3 }},
		{"role 3", func(g *Grant) { g.Role = 3 }},
		{"session revision 0", func(g *Grant) { g.SessionRevision = 0 }},
		{"zero staging", func(g *Grant) { g.Staging = UUID{} }},
	}
	for _, c := range grants {
		g := ctlGrant()
		c.edit(&g)
		_, err := EncodeGrant(g, Minor20)
		expectErr(t, c.name, err, nil)
	}
	g := ctlGrant()
	g.Role, g.Capabilities = GrantDesignatedServing, CapWorkloadServe|CapRecoveryReport
	if _, err := EncodeGrant(g, Minor20); err != nil {
		t.Fatalf("serving grant: %v", err)
	}
	revs := []struct {
		name string
		edit func(*Revocation)
	}{
		{"reason 4", func(v *Revocation) { v.Reason = 4 }},
		{"reason 0", func(v *Revocation) { v.Reason = 0 }},
		{"session revision 1", func(v *Revocation) { v.SessionRevision = 1 }},
		{"evidence of kind 7", func(v *Revocation) { v.Evidence = ctlRef(KindLossIdentity, 300, 1) }},
	}
	for _, c := range revs {
		v := ctlRevocation()
		c.edit(&v)
		_, err := EncodeRevocation(v, Minor20)
		expectErr(t, c.name, err, nil)
	}
}

func TestLossIdentityNegatives(t *testing.T) {
	cases := []struct {
		name string
		edit func(*LossIdentity)
	}{
		{"reject_v1 0", func(l *LossIdentity) { l.RejectV1 = 0 }},
		{"unknown outcomes 0", func(l *LossIdentity) { l.UnknownOutcomes = 0 }},
		{"missing excluded namespace", func(l *LossIdentity) { l.ExcludedNamespaces = nil }},
		{"namespace of another registry", func(l *LossIdentity) { l.Namespace.Registry = fill(0x0b) }},
		{"serial 0", func(l *LossIdentity) { l.Namespace.Serial = 0 }},
		{"baseline of kind 4", func(l *LossIdentity) { l.Baseline = []ObjectRef{ctlControlRef()} }},
		{"two exclusions of one stream", func(l *LossIdentity) {
			l.Excluded = append(l.Excluded, ctlPos(0x11, 0x22, 0x33, 7, 4))
		}},
		{"2.1 exclusions in 2.0", func(l *LossIdentity) {
			l.Exclusions = []Exclusion{{Tag: CutNormal3, Stream: ctlStream(), After: 1}}
		}},
	}
	for _, c := range cases {
		l := ctlLossIdentity()
		c.edit(&l)
		_, err := EncodeLossIdentity(l, Minor20)
		expectErr(t, c.name, err, nil)
	}
	l := ctlLossIdentity()
	l.Excluded = nil
	l.Exclusions = []Exclusion{{Tag: CutEmergency, Position: ctlPos(0x11, 0x23, 0x34, 8, 2)},
		{Tag: CutNormal3, Stream: ctlStream(), After: 4}}
	b, err := EncodeLossIdentityObject(l, Minor21)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeLossIdentityObject(b, Minor21); err != nil {
		t.Fatal(err)
	}
}

func TestLaunchEvidenceNegatives(t *testing.T) {
	cases := []struct {
		name  string
		minor uint16
		edit  func(*LaunchEvidence)
	}{
		{"form 2 without successor refs", Minor20, func(e *LaunchEvidence) { e.SuccessorRefs = nil }},
		{"form 2 with request 1.0", Minor20, func(e *LaunchEvidence) { e.RequestMajor = 1 }},
		{"form 2 with verifier 1", Minor20, func(e *LaunchEvidence) { e.VerifierVersion = 1 }},
		{"form 1 with successor refs", Minor20, func(e *LaunchEvidence) { e.CoverageForm, e.RequestMajor = 1, 1 }},
		{"form 1 in 2.1", Minor21, func(e *LaunchEvidence) {
			e.CoverageForm, e.RequestMajor, e.SuccessorRefs = 1, 1, nil
		}},
		{"form 3", Minor20, func(e *LaunchEvidence) { e.CoverageForm = 3 }},
		{"attestation of kind 1", Minor20, func(e *LaunchEvidence) { e.Attestation.Kind = ArtifactCatalog }},
		{"guard revision 0", Minor20, func(e *LaunchEvidence) { e.GuardRevision = 0 }},
		{"duplicate successor index", Minor20, func(e *LaunchEvidence) {
			e.SuccessorRefs = append(e.SuccessorRefs, e.SuccessorRefs[0])
		}},
	}
	for _, c := range cases {
		e := ctlLaunchEvidence()
		c.edit(&e)
		_, err := EncodeLaunchEvidence(e, c.minor)
		expectErr(t, c.name, err, nil)
	}
	flat := ctlLaunchEvidence()
	flat.CoverageForm, flat.RequestMajor, flat.SuccessorRefs, flat.VerifierVersion = 1, 1, nil, 1
	if _, err := EncodeLaunchEvidence(flat, Minor20); err != nil {
		t.Fatalf("form 1: %v", err)
	}
}

type acceptingVerifier struct{ called bool }

func (a *acceptingVerifier) VerifyLaunchEvidence(LaunchEvidence, Plan, uint16) error {
	a.called = true
	return nil
}

// TestLaunchEvidenceDefaultVerifierRefuses: with every local binding
// correct, the production default (nil or explicit) refuses; only a
// test double accepts.
func TestLaunchEvidenceDefaultVerifierRefuses(t *testing.T) {
	planObject, err := EncodePlanObject(ctlPlan20(), Minor20)
	if err != nil {
		t.Fatal(err)
	}
	e := ctlLaunchEvidence()
	ref, err := RefOf(planObject)
	if err != nil {
		t.Fatal(err)
	}
	e.Plan = ref
	for _, v := range []LaunchEvidenceVerifier{nil, DefaultLaunchEvidenceVerifier()} {
		expectErr(t, "default verifier", CheckLaunchEvidence(e, planObject, Minor20, v), ErrVerifierUnimplemented)
	}
	double := &acceptingVerifier{}
	if err := CheckLaunchEvidence(e, planObject, Minor20, double); err != nil || !double.called {
		t.Fatalf("test double: %v called=%v", err, double.called)
	}
	bad := e
	bad.SuccessorRefs = []ProspectiveRef{{Index: 0, DescriptorSHA256: ctlHash(1)}}
	expectErr(t, "successor hash", CheckLaunchEvidence(bad, planObject, Minor20, double), ErrRefMismatch)
	bad = e
	bad.SuccessorRefs = []ProspectiveRef{{Index: 1, DescriptorSHA256: e.SuccessorRefs[0].DescriptorSHA256}}
	expectErr(t, "successor index", CheckLaunchEvidence(bad, planObject, Minor20, double), ErrBound)
	bad = e
	bad.Plan = ctlPlanRef()
	expectErr(t, "other plan", CheckLaunchEvidence(bad, planObject, Minor20, double), ErrRefMismatch)
	bad = e
	bad.Node = ctlLaunch(0x44, 0x79, 0x7b)
	expectErr(t, "unproposed node", CheckLaunchEvidence(bad, planObject, Minor20, double), ErrValue)
}

func TestFrontierNegatives(t *testing.T) {
	prev := ctlRef(KindRegistryFrontier, 276, 0xf1)
	cases := []struct {
		name string
		edit func(*RegistryFrontier)
	}{
		{"ordinal 0", func(f *RegistryFrontier) { f.Ordinal = 0 }},
		{"ordinal 1 with previous", func(f *RegistryFrontier) { f.Previous = &prev }},
		{"ordinal 2 without previous", func(f *RegistryFrontier) { f.Ordinal = 2 }},
		{"previous of kind 4", func(f *RegistryFrontier) { r := ctlControlRef(); f.Ordinal, f.Previous = 2, &r }},
		{"control of kind 21", func(f *RegistryFrontier) { f.Control = prev }},
		{"incomplete bars", func(f *RegistryFrontier) { f.NamespaceSerial, f.DenyV1 = 2, 1 }},
		{"revision 0", func(f *RegistryFrontier) { f.Revision = 0 }},
	}
	for _, c := range cases {
		f := ctlFrontier()
		c.edit(&f)
		_, err := EncodeRegistryFrontier(f, Minor20)
		expectErr(t, c.name, err, nil)
	}
	f, c := ctlFrontier(), ctlControl()
	if err := CheckFrontierControl(f, c, ctlControlRef(), Minor20); err != nil {
		t.Fatalf("matching frontier: %v", err)
	}
	f.Revision = 3
	expectErr(t, "frontier behind control", CheckFrontierControl(f, c, ctlControlRef(), Minor20), ErrValue)
	expectErr(t, "frontier of another control", CheckFrontierControl(ctlFrontier(), c, ctlPreviousRef(), Minor20), ErrRefMismatch)
}

func TestPointerNegatives(t *testing.T) {
	good := golden(t, "control/control_pointer")
	for _, k := range []Kind{KindPublication, KindRegistryFrontier} {
		b, err := EncodePointer(ctlRef(k, 300, 0x19))
		if err != nil {
			t.Fatal(err)
		}
		if ref, err := DecodePointer(b, k); err != nil || ref.Kind != k {
			t.Fatalf("kind %d pointer: %v", k, err)
		}
	}
	_, err := EncodePointer(ctlPlanRef())
	expectErr(t, "plan target", err, ErrKindMismatch)
	_, err = DecodePointer(good, KindPublication)
	expectErr(t, "read as kind 19", err, ErrKindMismatch)
	_, err = DecodePointer(good, KindPlan)
	expectErr(t, "read as kind 2", err, ErrKindMismatch)
	_, err = DecodePointer(good[:49], KindControl)
	expectErr(t, "49 bytes", err, ErrLength)
	_, err = DecodePointer(append(append([]byte(nil), good...), 0), KindControl)
	expectErr(t, "51 bytes", err, ErrLength)
	bad := append([]byte(nil), good...)
	bad[3] ^= 1
	_, err = DecodePointer(bad, KindControl)
	expectErr(t, "magic", err, ErrMagic)
	bad = append([]byte(nil), good...)
	bad[20] ^= 1
	_, err = DecodePointer(bad, KindControl)
	expectErr(t, "crc", err, ErrCRC)
	bad = append([]byte(nil), good...)
	bad[10], bad[11], bad[12], bad[13] = 0, 0, 0, 1 // length 1 below 24
	resealed := append(bad[:46:46], 0, 0, 0, 0)
	c := crc32c(resealed[:46])
	resealed[46], resealed[47], resealed[48], resealed[49] = byte(c>>24), byte(c>>16), byte(c>>8), byte(c)
	_, err = DecodePointer(resealed, KindControl)
	expectErr(t, "ref length 1", err, ErrLength)
}

// TestControlTruncationsFail: every proper prefix and every one-byte
// extension of each golden object is rejected.
func TestControlTruncationsFail(t *testing.T) {
	for _, c := range controlCases() {
		b := golden(t, "control/"+c.name)
		for n := 0; n < len(b); n++ {
			if _, err := c.decode(b[:n], c.minor); err == nil {
				t.Fatalf("%s: prefix %d accepted", c.name, n)
			}
		}
		if _, err := c.decode(append(append([]byte(nil), b...), 0), c.minor); err == nil {
			t.Fatalf("%s: extension accepted", c.name)
		}
	}
}
