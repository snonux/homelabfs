package emergency

import (
	"crypto/sha256"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The builders below mirror testdata/control/control_fixture.py value for
// value. Each returns a fresh value, so tests may mutate it.

func ctlHash(b byte) [32]byte {
	var h [32]byte
	for i := range h {
		h[i] = b
	}
	return h
}

func ctlRef(kind Kind, length uint32, b byte) ObjectRef {
	return ObjectRef{Kind: kind, Length: length, SHA256: ctlHash(b)}
}

func ctlPos(vol, gen, cfg byte, epoch, seq uint64) Position {
	return Position{Volume: fill(vol), Generation: fill(gen), Configuration: fill(cfg), Epoch: epoch, Sequence: seq}
}

func ctlLaunch(node, inc, launch byte) NodeLaunch {
	return NodeLaunch{Node: fill(node), Incarnation: fill(inc), Launch: fill(launch)}
}

func ctlMembers() []UUID { return []UUID{fill(0x44), fill(0x55), fill(0x66)} }

func ctlClosure() ClosureKey {
	return ClosureKey{Closure: fill(0x99), Version: 1, Volumes: []UUID{fill(0x11)}}
}

func ctlScope() Scope { return Scope{Closures: []ClosureKey{ctlClosure()}} }

func ctlBudget() Budget {
	return Budget{
		TotalBytes:   1000,
		PerVolume:    []VolumeBudget{{Volume: fill(0x11), Ceiling: 500, StopAt: 400, Reserve: 50}},
		ReserveBytes: 10, QueueBytes: 10, GraphBytes: 10, ArchiveBytes: 10, StagingBytes: 10,
		Deadline: Time{Seconds: 1700000900},
	}
}

func ctlCoordination() Coordination {
	return Coordination{Lineage: fill(0x0c), Predecessors: []UUID{fill(0x0b)}, ConfigurationSHA256: ctlHash(0xcf)}
}

func ctlSegment() File {
	return File{Role: FileSegment, Home: fill(0x11), ID: fill(0x5f), Length: 4096, SHA256: ctlHash(0xd1)}
}

func ctlPlanRef() ObjectRef     { return ctlRef(KindPlan, 1800, 0xa2) }
func ctlControlRef() ObjectRef  { return ctlRef(KindControl, 600, 0xc4) }
func ctlPreviousRef() ObjectRef { return ctlRef(KindControl, 580, 0xc3) }
func ctlApprovalRef() ObjectRef { return ctlRef(KindApproval, 344, 0xa5) }
func ctlOldLaunch() NodeLaunch  { return ctlLaunch(0x55, 0x88, 0x89) }
func ctlNewLaunch() NodeLaunch  { return ctlLaunch(0x44, 0x79, 0x7a) }
func ctlPeer() NodeLaunch       { return ctlLaunch(0x66, 0x68, 0x69) }

func ctlHistory() History {
	suffix := RecordRef{Encoding: EncodingV1, Protection: ProtectionNormal, Frame: FrameRefV1{
		StreamKind: StreamOwner, Position: ctlPos(0x11, 0x22, 0x33, 7, 2), SHA256: ctlHash(0xaa)}}
	return History{Volume: fill(0x11), Selected: ctlPos(0x11, 0x22, 0x33, 7, 1), Suffix: []RecordRef{suffix}}
}

func ctlFencePred() PredecessorAuthority {
	return PredecessorAuthority{Volume: fill(0x11), Authority: AuthorityRef{Tag: AuthorityNormalV1, NormalV1: NormalAuthorityV1{
		Volume: fill(0x11), Generation: fill(0x22), Configuration: fill(0x33), Epoch: 7,
		Owner: fill(0x44), Partner: fill(0x55), Members: ctlMembers(), CoordinatorTerm: 9,
		OwnerIncarnation: fill(0x77), PartnerIncarnation: fill(0x88),
	}}}
}

func ctlSuccessor(pred PredecessorAuthority) SuccessorDescriptor {
	return SuccessorDescriptor{Tag: AuthorityEmergency, Emergency: EmergencySuccessor{
		Volume: fill(0x11), Cluster: fill(1), Run: fill(2), Generation: fill(0x23), Transition: fill(3),
		Designated: fill(0x44), Incarnation: fill(0x79), Launch: fill(0x7a), Closure: ctlClosure(),
		Histories: []Position{ctlPos(0x11, 0x23, 0x34, 8, 0)}, Members: ctlMembers(),
		Predecessors: []PredecessorAuthority{pred},
	}}
}

func ctlDomain() ViewDomain {
	return ViewDomain{Launch: ctlOldLaunch(), ServingGenerations: []UUID{fill(0x22)}, Views: []UUID{fill(0x5e)}}
}

// ctlPlan20 is the 2.0 activation Plan of plan_object.
func ctlPlan20() Plan {
	peer := ctlPeer()
	return Plan{
		Cluster: fill(1), Run: fill(2), Transition: fill(3), Action: ActionActivate,
		ExpectedControl: ctlControlRef(), Generation: fill(0x23), Designated: fill(0x44), Scope: ctlScope(),
		Predecessors: []History{ctlHistory()}, Members: ctlMembers(),
		OldLaunches: []NodeLaunch{ctlOldLaunch()}, OldDomains: []ViewDomain{ctlDomain()},
		PolicySHA256: ctlHash(0xb1), EnrollmentSHA256: ctlHash(0xb2), VerifierSHA256: ctlHash(0xb3),
		ProposedLaunches:  []NodeLaunch{ctlNewLaunch()},
		FencePredecessors: []PredecessorAuthority{ctlFencePred()},
		Successors:        []SuccessorDescriptor{ctlSuccessor(ctlFencePred())},
		Selected:          []Position{ctlPos(0x11, 0x22, 0x33, 7, 1)},
		Peer:              &peer, Coordination: ctlCoordination(), Budget: ctlBudget(),
		Preservation: []File{ctlSegment()}, RequiredFeatures: 1,
	}
}

func ctlStream() record.OriginStream {
	return record.OriginStream{Cluster: rfill(1), Volume: rfill(0x11), Generation: rfill(0x22),
		Configuration: rfill(0x33), Epoch: 7, Origin: rfill(0x66), Journal: rfill(0x67)}
}

func ctlNormalRef() record.NormalRef {
	return record.NormalRef{Stream: ctlStream(), Sequence: 4,
		Creator: record.Launch{Node: rfill(0x66), Incarnation: rfill(0x68)},
		Kind:    record.NormalChoiceKind, SHA256: record.Hash(ctlHash(0xab))}
}

func ctlCut3() Cut {
	cert := ctlStream()
	cert.Origin, cert.Journal = rfill(0x44), rfill(0x45)
	return Cut{Tag: CutNormal3, Selected: record.SelectedRef{
		Slot: record.OrderedSlot{Authority: record.Hash(ctlHash(0xa1)),
			Sequencer: record.Launch{Node: rfill(0x44), Incarnation: rfill(0x46)}, Serial: 3},
		Certificate: record.NormalRef{Stream: cert, Sequence: 9,
			Creator: record.Launch{Node: rfill(0x44), Incarnation: rfill(0x46)},
			Kind:    record.NormalSelectionKind, SHA256: record.Hash(ctlHash(0xac))},
	}}
}

// ctlHistory3 is the EM01 2.1 generator's history3 vector.
func ctlHistory3() History3 {
	last := ctlNormalRef()
	return History3{
		Volume: fill(0x11), Selected: ctlCut3(),
		Sources: []record.SourceCut{{Stream: ctlStream(), Anchor: 1, Through: 4, Last: &last}},
		Suffix:  []RecordRef{{Encoding: EncodingNormal3, Protection: ProtectionNormal, Normal: ctlNormalRef()}},
	}
}

func ctlFencePred3() PredecessorAuthority {
	return PredecessorAuthority{Volume: fill(0x11), Authority: AuthorityRef{
		Tag: AuthorityNormal3, VolumeID: fill(0x11),
		Normal3: NormalObjectRef{Kind: NormalObjectAuthority, Length: 404,
			SHA256: mustHex32("a9679eb3009a636456c10903aee5c1e90e69e98eae041c5f9b93bf1d0e8d19e5")},
	}}
}

// ctlPlan21 is the 2.1 activation Plan of plan21_object.
func ctlPlan21() Plan {
	p := ctlPlan20()
	p.Predecessors = nil
	p.Predecessors3 = []History3{ctlHistory3()}
	p.Origins = []UUID{fill(0x44), fill(0x55), fill(0x66), fill(0x77)}
	p.FencePredecessors = []PredecessorAuthority{ctlFencePred3()}
	p.Successors = []SuccessorDescriptor{ctlSuccessor(ctlFencePred3())}
	p.Selected = nil
	p.SelectedCuts = []Cut{ctlCut3()}
	p.Observed = PolicyObservation{RegistryRevision: 5, ModificationRevision: 41, PolicySHA256: ctlHash(0xbe),
		Source: ObservationLinearizable, Mode: PolicyModeNormal,
		LossHolds: []LossHold{{Closure: fill(0x98), Transition: fill(0x97)}}}
	p.RequiredFeatures = 3
	return p
}

func ctlSelection() Selection {
	return Selection{Plan: ctlPlanRef(), Control: ctlControlRef(), Closure: ctlClosure(),
		Histories: []History{ctlHistory()}, Homes: []UUID{fill(0x11)},
		Fences: []ObjectRef{ctlRef(KindLaunchEvidence, 900, 0xe8)}}
}

func ctlControl() Control {
	prev, plan, approval := ctlPreviousRef(), ctlPlanRef(), ctlApprovalRef()
	return Control{Registry: fill(0x0a), Cluster: fill(1), Run: fill(2), Revision: 2, Previous: &prev,
		Transition: fill(3), Generation: fill(0x23), Designated: fill(0x44), Phase: PhaseIntent,
		Plan: &plan, Approval: &approval, NamespaceSerial: 1, Scope: ctlScope(),
		Coordination: ctlCoordination(), Budget: ctlBudget()}
}

func ctlGrant() Grant {
	return Grant{Registry: fill(0x0a), Cluster: fill(1), Generation: fill(0x23), Grant: fill(0x60),
		Predecessor: ctlControlRef(), Plan: ctlPlanRef(), Approval: ctlApprovalRef(), Role: GrantRecoveryOnly,
		Launch: ctlPeer(), Scope: ctlScope(), Source: fill(0x44), Capabilities: CapRecoveryReceive | CapRecoveryReport,
		SessionRevision: 1, Staging: fill(0x61), Budget: ctlBudget()}
}

func ctlLossIdentity() LossIdentity {
	return LossIdentity{Registry: fill(0x0a), Cluster: fill(1), Transition: fill(3), Previous: ctlPreviousRef(),
		Plan: ctlPlanRef(), Approval: ctlApprovalRef(), Namespace: Namespace{Registry: fill(0x0a), Serial: 2},
		RejectV1: 1, ExcludedNamespaces: []Namespace{{Registry: fill(0x0a), Serial: 1}},
		Baseline: []ObjectRef{ctlRef(KindCheckpoint, 700, 0xca)},
		Excluded: []Position{ctlPos(0x11, 0x22, 0x33, 7, 3)}, UnknownOutcomes: 1,
		Preserved: []File{ctlSegment()}}
}

func ctlLaunchEvidence() LaunchEvidence {
	desc, err := ctlSuccessor(ctlFencePred()).Encode(Minor20)
	if err != nil {
		panic(err)
	}
	return LaunchEvidence{Registry: fill(0x0a), Cluster: fill(1), Transition: fill(3), Plan: ctlPlanRef(),
		PolicySHA256: ctlHash(0xb1), Node: ctlNewLaunch(), OldLaunches: []NodeLaunch{ctlOldLaunch()},
		ServingGenerations: []UUID{fill(0x22)}, Views: []UUID{fill(0x5e)}, GuardRevision: 4,
		GuardSHA256: ctlHash(0x9a), Mechanism: fill(0x31), RequestMajor: 2, RequestMinor: 0,
		CoverageForm:    CoverageProspective,
		SuccessorRefs:   []ProspectiveRef{{Index: 0, DescriptorSHA256: sha256.Sum256(desc)}},
		VerifierVersion: 2,
		Attestation:     ArtifactV1{Kind: ArtifactFenceAttestation, ID: fill(0x62), Length: 512, SHA256: ctlHash(0x5a)}}
}

func ctlRevocation() Revocation {
	return Revocation{Registry: fill(0x0a), Cluster: fill(1), Generation: fill(0x23),
		Grant: ctlRef(KindGrant, 400, 0x6a), Predecessor: ctlControlRef(), Plan: ctlPlanRef(),
		Approval: ctlApprovalRef(), SessionRevision: 2, Reason: RevokeAdministrator,
		ExcludedLaunch: ctlPeer(), Evidence: ctlRef(KindLaunchEvidence, 900, 0xe8)}
}

func ctlFrontier() RegistryFrontier {
	var sig [64]byte
	for i := range sig {
		sig[i] = 0x5f
	}
	return RegistryFrontier{Registry: fill(0x0a), Cluster: fill(1), Run: fill(2), Ordinal: 1,
		Control: ctlControlRef(), Revision: 2, NamespaceSerial: 1, GuardRevision: 4,
		GuardSHA256: ctlHash(0x9a), HostBoot: fill(0x63), KeyID: fill(0x5e), Signature: sig}
}
