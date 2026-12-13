package emergency

import "crypto/sha256"

// The builders below mirror testdata/checkpoint/checkpoint_fixture.py value
// for value. Each returns a fresh value, so tests may mutate it.

func ckEPos(seq uint64) Position { return ctlPos(0x11, 0x23, 0x34, 8, seq) }

func ckERef(seq uint64, b byte, protection uint8) RecordRef {
	return RecordRef{Encoding: EncodingV2, Protection: protection,
		Frame: FrameRefV1{StreamKind: StreamOwner, Position: ckEPos(seq), SHA256: ctlHash(b)}}
}

func ckFile(role uint8, home, id byte, length uint64, b byte) File {
	return File{Role: role, Home: fill(home), ID: fill(id), Length: length, SHA256: ctlHash(b)}
}

func ckCheckpointRef() ObjectRef  { return ctlRef(KindCheckpoint, 700, 0xca) }
func ckPublicationRef() ObjectRef { return ctlRef(KindPublication, 500, 0x19) }
func ckNamespace() Namespace      { return Namespace{Registry: fill(0x0a), Serial: 1} }
func ckLaunch44() NodeLaunch      { return ctlLaunch(0x44, 0x79, 0x7a) }
func ckLaunch55() NodeLaunch      { return ctlLaunch(0x55, 0x89, 0x8a) }
func ckRecordRef3() RecordRef {
	return RecordRef{Encoding: EncodingNormal3, Protection: ProtectionNormal, Normal: ctlNormalRef()}
}

func ckEAuthority() AuthorityRef {
	return AuthorityRef{Tag: AuthorityEmergency, VolumeID: fill(0x11), Emergency: ctlRef(KindEmergencyAuthority, 637, 0xe1)}
}

func ckVisibility() Visibility {
	return Visibility{Affinity: AffinityRef{Closure: fill(0x99), ManifestVersion: 1, ManifestSHA256: ctlHash(0xcc)}, Generation: 1}
}

func ckCheckpoint(suffix []RecordRef) Checkpoint {
	return Checkpoint{
		Checkpoint: fill(0xc1), Cluster: fill(1), Generation: fill(0x23), Closure: ctlClosure(),
		Authorities: []AuthorityRef{ckEAuthority()},
		Roots:       []ObjectID{{Home: fill(0x11), Allocation: fill(0x77)}},
		Committed:   []Position{ckEPos(5)}, Applied: []Position{ckEPos(5)}, Visibility: ckVisibility(),
		Catalogs:       []File{ckFile(FileCatalog, 0x11, 0xc1, 2048, 0xd2)},
		Payloads:       []File{ckFile(FilePayloadBase, 0x11, 0x77, 100, 0xd3)},
		Semantics:      []RecordRef{ckERef(3, 0xaa, ProtectionEmergency)},
		Replacements:   []ObjectRef{ctlRef(KindReplacement, 300, 0x18)},
		RequiredSuffix: suffix, Control: ctlControlRef(), Namespaces: []Namespace{ckNamespace()},
	}
}

func ckArchive() Archive {
	return Archive{Archive: fill(0xa1), Plan: ctlPlanRef(), ExactFrames: []File{ctlSegment()},
		SourceHistories: []History{ctlHistory()}, Destination: fill(0xde), DestinationBinding: ctlHash(0xdb),
		Holds: []UUID{fill(0x48)}, KeyIDs: []UUID{fill(0x4b)}, Verified: ctlRef(KindRetrieval, 400, 0x13),
		Obligations: []UUID{fill(0x55)}, RetainedBytes: 4096}
}

func ckArchive21() Archive {
	a := ckArchive()
	a.SourceHistories, a.SourceHistories3 = nil, []History3{ctlHistory3()}
	return a
}

func ckSnapshot() Snapshot {
	return Snapshot{Snapshot: fill(0x5a), Plan: ctlPlanRef(), Checkpoint: ckCheckpointRef(),
		Datasets: []SnapshotDataset{
			{Volume: fill(0x11), Role: DatasetData, DatasetGUID: 101, SnapshotGUID: 201, Hold: fill(0x48)},
			{Volume: fill(0x11), Role: DatasetJournal, DatasetGUID: 102, SnapshotGUID: 202, Hold: fill(0x48)},
		},
		Control: ctlControlRef(), Coordination: ctlCoordination(), Holds: []UUID{fill(0x48)}}
}

func ckRetrieval() Retrieval {
	return Retrieval{Verification: fill(0x13), Plan: ctlPlanRef(), Destination: fill(0xde),
		DestinationBinding: ctlHash(0xdb), Files: []File{ctlSegment()}, Holds: []UUID{fill(0x48)},
		KeyIDs: []UUID{fill(0x4b)}, RetrievedBytes: 4096, Verifier: ckLaunch44(),
		Completed: Time{Seconds: 1700001000}}
}

func ckAcceptance() CheckpointAcceptance {
	return CheckpointAcceptance{Tag: AcceptanceEmergency, Volume: fill(0x11), Checkpoint: fill(0xc1),
		Manifest: ckCheckpointRef(), Acceptance: ckERef(6, 0xab, ProtectionEmergency),
		Protection: ckERef(7, 0xac, ProtectionEmergency)}
}

func ckCoverage() Coverage2 {
	return Coverage2{Replica: fill(0x55), Incarnation: fill(0x88), Method: CoverageCheckpoint,
		Through: []Position{ckEPos(5)}, Source: ckCheckpointRef()}
}

func ckObligation() Obligation {
	return Obligation{Replica: fill(0x55), Histories: []History{ctlHistory()}, Coverage: []Coverage2{ckCoverage()}}
}

func ckObligation21() Obligation {
	o := ckObligation()
	o.Histories, o.Histories3 = nil, []History3{ctlHistory3()}
	return o
}

func ckRetention(o Obligation) Retention {
	return Retention{Retention: fill(0xe4), Plan: ctlPlanRef(), Checkpoint: ckCheckpointRef(),
		Acceptances: []CheckpointAcceptance{ckAcceptance()}, Published: []ObjectRef{ckPublicationRef()},
		ReclaimThrough: []Position{ckEPos(4)}, Obligations: []Obligation{o}, Control: ctlControlRef(),
		Budget: ctlBudget()}
}

func ckReceipt(node NodeLaunch) PairReceipt {
	return PairReceipt{Node: node, Durable: []Position{ckEPos(9)},
		Records: []RecordRef{ckERef(9, 0xa9, ProtectionEmergency)}, Files: []File{ctlSegment()},
		Checkpoint: ckCheckpointRef()}
}

func ckReceipts() []PairReceipt {
	return []PairReceipt{ckReceipt(ckLaunch44()), ckReceipt(ckLaunch55())}
}

func ckFinalCut() FinalCut {
	return FinalCut{Exit: fill(0xf1), Plan: ctlPlanRef(), Control: ctlControlRef(), Cut: []Position{ckEPos(9)},
		Closures: []ClosureKey{ctlClosure()}, Authorities: []AuthorityRef{ckEAuthority()},
		Receipts: ckReceipts(), Obligations: []Obligation{ckObligation()},
		Fences: []ObjectRef{ctlRef(KindLaunchEvidence, 900, 0xe8)}, Coordination: ctlCoordination()}
}

func ckExitPrepare() ExitPrepare {
	succ := AuthorityRef{Tag: AuthorityNormalV1, NormalV1: NormalAuthorityV1{
		Volume: fill(0x11), Generation: fill(0x23), Configuration: fill(0x35), Epoch: 9,
		Owner: fill(0x44), Partner: fill(0x55), Members: ctlMembers(), CoordinatorTerm: 10,
		OwnerIncarnation: fill(0x79), PartnerIncarnation: fill(0x89)}}
	return ExitPrepare{Exit: fill(0xf1), Plan: ctlPlanRef(), Final: ctlRef(KindFinalCut, 2000, 0x15),
		Successors: []AuthorityRef{succ}, Coordination: ctlCoordination(), Visibility: []Visibility{ckVisibility()},
		Grants: []ObjectRef{ctlRef(KindGrant, 400, 0x6a)}, Revocations: []ObjectRef{ctlRef(KindRevocation, 400, 0x9a)}}
}

func ckExitPrepare21() ExitPrepare {
	e := ckExitPrepare()
	e.Successors = []AuthorityRef{ctlFencePred3().Authority}
	e.Barred = []UUID{fill(0x66)}
	return e
}

func ckExitCommitted() ExitCommitted {
	return ExitCommitted{Exit: fill(0xf1), Prepared: ctlRef(KindExitPrepare, 800, 0x16),
		NormalRequired: []RecordRef{ckERef(10, 0xa0, ProtectionNormal)}, Receipts: ckReceipts(),
		Publications: []ObjectRef{ckPublicationRef()}, PredecessorControl: ctlControlRef()}
}

func ckExitCommitted21() ExitCommitted {
	e := ckExitCommitted()
	e.NormalRequired = []RecordRef{ckERef(10, 0xa0, ProtectionEmergency)}
	e.NormalProtection = []RecordRef{ckRecordRef3()}
	return e
}

func ckPublication() Publication {
	return Publication{Publication: fill(0x19), Cluster: fill(1), Closure: ctlClosure(), Volume: fill(0x11),
		Checkpoint: ckCheckpointRef(), Acceptance: ckAcceptance(), DataRoot: fill(0xd0), JournalRoot: fill(0xd8),
		DataGUID: 301, JournalGUID: 302, Manifest: ckCheckpointRef(), Applied: ckEPos(5), Visibility: ckVisibility()}
}

func ckEmbedded() []byte {
	b := []byte(frameMagicE2)
	for i := 0; i < 40; i++ {
		b = append(b, 0x5e)
	}
	return b
}

func ckReplacement() Replacement {
	rec := ckEmbedded()
	src := ckERef(6, 0, ProtectionEmergency)
	src.Frame.SHA256 = sha256.Sum256(rec)
	return Replacement{Replacement: fill(0x18), Closure: ctlClosure(), Records: [][]byte{rec},
		Source: []RecordRef{src}, Namespaces: []Namespace{ckNamespace()}}
}

func ckReader(component uint8, minor uint16) Reader {
	return Reader{Component: component, Identity: fill(0x44), Incarnation: fill(0x79), Major: 2, Minor: minor,
		Features: Features(minor), ImplementationSHA256: ctlHash(0x30 + component)}
}

func ckMigration(minor uint16, pins []RecordRef) Migration {
	return Migration{Migration: fill(0x20), Cluster: fill(1), Run: fill(2),
		Predecessor: []File{ckFile(FileSnapshot, 0x01, 0x2f, 1000, 0xe5)}, Scope: ctlScope(),
		TargetMajor: 2, TargetMinor: minor, RequiredFeatures: Features(minor),
		Readers: []Reader{ckReader(ReaderDaemon, minor), ckReader(ReaderStore, minor)},
		Control: ctlControlRef(), Checkpoint: ckCheckpointRef(), OldPins: pins, Complete: 1}
}

func ckMarker(role string, minor uint16) FormatMarker {
	return FormatMarker{Minor: minor, Role: role, Volume: fill(0x11), Root: ObjectID{Home: fill(0x11), Allocation: fill(0x77)}}
}
