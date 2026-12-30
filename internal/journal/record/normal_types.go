package record

// NormalMajor reserves the all-origin normal representation independently of
// v1 and the already specified emergency-capable 2.0 namespace.
const NormalMajor uint16 = 3

// Launch names a node and one daemon lifetime, never an authentication proof.
type Launch struct{ Node, Incarnation UUID }

// OriginStream separates durable origin history from sequencer order. Journal
// incarnation survives daemon restart only after external reconciliation.
type OriginStream struct {
	Cluster, Volume, Generation, Configuration UUID
	Epoch                                      uint64 `wire:"min=1"`
	Origin, Journal                            UUID
}

// NormalRef names exact immutable creator bytes; it never names a forwarder.
// Kind is one of NormalOpen through NormalLifetimeSealKind, the RC02
// transition kinds 17/18, the RC04 loss kind 19, the EM20 placement kinds
// 28/29, the RC05 kinds 32/33 or the SN21 transaction kinds 40-53; the other
// holes (16, 20..23, 27, 30, 31, 34..39) are unknown until a task defines them.
// Since 3.1 a 3.0 frame or HFSNCTL body may name 14/15/17/18 (since 3.2,
// 19/32/33; since 3.3, 28/29 and 40-53), which an older reader rejects (rr3).
type NormalRef struct {
	Stream   OriginStream
	Sequence uint64 `wire:"min=1"`
	Creator  Launch
	Kind     uint16 `wire:"enum=1:53"`
	SHA256   Hash
}

// NormalVolume binds one closure member's immutable history and placement.
type NormalVolume struct {
	Volume, Generation, Configuration UUID
	Epoch                             uint64 `wire:"min=1"`
	Replicas                          []UUID `wire:"min=3,max=4096,sort"`
}

// NormalAuthority is installed control evidence, not a serving grant. Admitted
// is the complete origin set S; it is deliberately independent of Replicas R.
type NormalAuthority struct {
	Cluster, Registry           UUID
	RegistryRevision            uint64 `wire:"min=1"`
	RecoveryGeneration, Closure UUID
	ManifestVersion             uint64 `wire:"min=1"`
	ManifestSHA256              Hash
	Admitted                    []UUID         `wire:"min=3,max=4096,sort"`
	Volumes                     []NormalVolume `wire:"min=1,max=64,sort"`
	Sequencer, OwnerPartner     Launch
	FenceLineage                []Hash `wire:"min=1,max=4096,sort"`
}

// OrderedSlot identifies one serial reservation in a closure authority.
type OrderedSlot struct {
	Authority Hash
	Sequencer Launch
	Serial    uint64 `wire:"min=1"`
}

// SelectedRef binds an exact earlier selection certificate to its ordered slot.
type SelectedRef struct {
	Slot        OrderedSlot
	Certificate NormalRef
}

// NormalCut is a per-volume selected cut, never an origin sequence offset.
type NormalCut struct {
	Volume   UUID
	Selected SelectedRef
}

// GrantResult fixes the exact terminal syscall output before durable choice.
// Objects and Data preserve operation-specific outputs without re-execution.
type GrantResult struct {
	Code          uint16     `wire:"max=15"`
	AcceptedBytes uint64     `wire:"max=9223372036854775807"`
	Objects       []ObjectID `wire:"max=256"`
	Data          []byte     `wire:"max=4194304"`
}

// NormalGrant is one exact immutable grant. The issuer is A; Origin is O;
// Recipient is M=A for O!=A, and M=B for O=A. Baseline and predecessor are
// explicit so neither serial zero nor absent result can mean a selected slot.
type NormalGrant struct {
	Authority      NormalAuthority
	Slot           OrderedSlot
	Predecessor    *SelectedRef
	Baseline       Hash
	Origin         OriginStream
	OriginLaunch   Launch
	Recipient      Launch
	Operation      UUID
	Document       RequestDocument
	Credentials    Credentials
	Mutation       Mutation
	Result         GrantResult
	NoEffectResult GrantResult
	Dependencies   []NormalRef `wire:"max=4096,sort"`
	Cuts           []NormalCut `wire:"max=64,sort"`
}

// OriginChoice is an irrevocable durable COMMIT (1) or DECLINE (2).
// Only COMMIT has Prepared; absence of a choice is neither value.
type OriginChoice struct {
	Grant    NormalRef
	Slot     OrderedSlot
	Choice   uint8 `wire:"enum=1:2"`
	Prepared *NormalRef
	Fragment []NormalRef `wire:"min=1,max=4096,sort"`
}

// OriginFragment owns the complete original sequencer grant bytes on O. The
// enclosed frame must be exactly a NormalGrant, never another fragment.
type OriginFragment struct {
	GrantBytes []byte `wire:"min=200,max=8388408"`
}

// MemoryAcceptance is retained evidence for prepared (1), choice (2), or
// result (3), including the exact distinct recipient and durable origin prefix.
type MemoryAcceptance struct {
	Grant          NormalRef
	Slot           OrderedSlot
	Origin         OriginStream
	Recipient      Launch
	Phase          uint8 `wire:"enum=1:3"`
	Target         NormalRef
	DurableThrough uint64
	Dependencies   []NormalRef `wire:"min=1,max=4096,sort"`
}

// SlotSelection resolves COMMIT (1) or NO_EFFECT (2) from exact choice and
// retained evidence. It is representation, not a runtime selection function.
type SlotSelection struct {
	Grant              NormalRef
	Slot               OrderedSlot
	Predecessor        *SelectedRef
	Outcome            uint8 `wire:"enum=1:2"`
	Choice, Acceptance NormalRef
	Volumes            []UUID `wire:"min=1,max=64,sort"`
}

// NormalResult preserves terminal output and its original grant/selection.
type NormalResult struct {
	Grant    NormalRef
	Selected SelectedRef
	Value    GrantResult
}

// SourceCoverage records an actual durable prefix on one named storage node.
// Memory acceptance is deliberately a different type, never source coverage.
type SourceCoverage struct {
	Stream       OriginStream
	Holder       Launch
	Through      uint64 `wire:"min=1"`
	Last         NormalRef
	Dependencies []NormalRef `wire:"max=4096,sort"`
}

// NormalFrontier separates received/durable origin prefixes from selected,
// visible, backing-installed and backing-durable cuts. Empty cuts mean unknown.
type NormalFrontier struct {
	Stream                                   OriginStream
	Received, Durable                        uint64
	Selected, Visible, Installed, Checkpoint *SelectedRef
	Sources                                  []SourceCoverage `wire:"max=4096,sort"`
	Acceptances                              []NormalRef      `wire:"max=4096,sort"`
}

// RecoveryNode enumerates one complete immutable fragment's transitive inputs.
// Presence and hash verification require the corresponding actual bytes.
type RecoveryNode struct {
	Frame        NormalRef
	Dependencies []NormalRef `wire:"max=4096,sort"`
}

// NormalRecovery represents the exact selected graph, unresolved grants and
// stable results. An unknown result remains explicit and does not negate COMMIT.
type NormalRecovery struct {
	Authority     NormalAuthority
	Predecessors  []NormalAuthority `wire:"max=4096,sort"`
	IssuedThrough uint64
	Selected      *SelectedRef
	Sources       []SourceCoverage    `wire:"max=4096,sort"`
	Graph         []RecoveryNode      `wire:"max=4096,sort"`
	Unresolved    []NormalRef         `wire:"max=4096,sort"`
	Results       []ResultObservation `wire:"max=4096,sort"`
	Reports       []OriginCloseReport `wire:"max=4096,sort"`
	Equivalents   []ReportEquivalent  `wire:"max=4096,sort"`
}

// TransitionPromise is nondecreasing control evidence. A decoder cannot install
// it or prove positive fencing; consumers compare it to retained predecessor.
type TransitionPromise struct {
	Transition                    UUID
	PredecessorAuthority          Hash
	RegistryRevision, Epoch, Term uint64      `wire:"min=1"`
	Exclusions                    []NormalRef `wire:"min=1,max=4096,sort"`
}

// OriginCloseReport makes UNKNOWN (1), SEALED_EMPTY (2), and COMPLETE (3)
// distinct. It closes one admitted origin lifetime's complete issued frontier,
// rather than inferring absence from selected/durable maxima.
type OriginCloseReport struct {
	Origin              Launch
	Reporter            Launch
	Promise             TransitionPromise
	State               uint8 `wire:"enum=1:3"`
	IssuedThrough       uint64
	Unresolved          []NormalRef      `wire:"max=4096,sort"`
	Frontiers           []NormalFrontier `wire:"max=4096,sort"`
	Retained            []NormalRef      `wire:"max=4096,sort"`
	Continuity, LostRAM bool
	Obligations         []NormalRef `wire:"max=4096,sort"`
	// Cuts are the cut ends of the reporter's own journals of which no word is on its disk (Takeover part 13, "An end that was
	// never written"). Only the record of the reporter itself has them. They stand behind the payload, in a frame of a minor
	// of its own (EncodeNormal), and a NormalRecovery takes no report with them.
	Cuts []TornTail `json:",omitempty" wire:"-"`
}

// ReportEquivalent names a missing origin/report and positively excluded old
// lifetime, complete issued frontier and exact replacement source obligations.
// Merely encoding it never establishes that equivalence was verified.
type ReportEquivalent struct {
	Missing       Launch
	Report        *NormalRef
	FrontierProof []NormalRef `wire:"min=1,max=4096,sort"`
	Promise       TransitionPromise
	IssuedThrough uint64
	Sources       []SourceCoverage `wire:"min=1,max=4096,sort"`
	Obligations   []NormalRef      `wire:"max=4096,sort"`
}

// ResultObservation distinguishes pending (1), indeterminate (2), terminal (3).
type ResultObservation struct {
	Grant  NormalRef
	State  uint8 `wire:"enum=1:3"`
	Result *NormalRef
}

// NormalBarrier protects a nonmutating all-origin cut without a recursive commit.
type NormalBarrier struct {
	Authority NormalAuthority
	Origin    OriginStream
	Recipient Launch
	Cuts      []NormalCut      `wire:"min=1,max=64,sort"`
	Sources   []SourceCoverage `wire:"min=1,max=4096,sort"`
	Result    GrantResult
}

// OriginOpen begins a new immutable segment in a v3 origin stream.
type OriginOpen struct {
	Segment      UUID
	Previous     *NormalRef
	MaximumBytes uint64 `wire:"min=1024,max=268435456"`
}

// OriginSeal binds every exact byte preceding it in its segment.
type OriginSeal struct {
	Segment            UUID
	First, Last, Bytes uint64 `wire:"min=1"`
	SHA256             Hash
}

// NormalRecord is an owned v3 creator record; transport identity is separate.
type NormalRecord struct {
	Stream    OriginStream
	Sequence  uint64 `wire:"min=1"`
	Operation UUID
	Creator   Launch
	Observed  Time
	Payload   any
}

// Normal record tags have meaning only in the 3.0 envelope.
const (
	NormalOpen uint16 = iota + 1
	NormalSeal
	NormalGrantKind
	NormalChoiceKind
	NormalAcceptanceKind
	NormalSelectionKind
	NormalResultKind
	NormalBarrierKind
	NormalFrontierKind
	NormalRecoveryKind
	NormalFragmentKind
	NormalCloseKind
	NormalPromiseKind
)

// ControlHeader binds a transport-only control body to the installed closure
// authority and the authenticated transport session. It is never evidence.
type ControlHeader struct {
	Authority        Hash
	Closure          UUID
	Sender, Receiver Launch
	Session          UUID
}

// NormalControl is one HFSNCTL 3.0 body. It has no creator prefix, occupies
// no stream position and is never named by a NormalRef.
type NormalControl struct {
	Header  ControlHeader
	Payload any
}

// SessionManifest declares one side's roles, coverage and credits for READY.
type SessionManifest struct {
	Capability                    [24]byte
	Roles                         uint8 `wire:"min=1,max=31"`
	Selected, Visible             *SelectedRef
	Sources                       []SourceCoverage `wire:"max=4096,sort"`
	Unresolved, Retained, Missing []NormalRef      `wire:"max=4096,sort"`
	CreditMessages                uint32           `wire:"max=1024"`
	CreditBytes                   uint64           `wire:"max=67108864"`
	CreditOperations              uint32           `wire:"max=1024"`
}

// SessionReady names the exact SHA-256 of both verified manifest frames.
type SessionReady struct{ Local, Peer Hash }

// Request submits one immutable claim from O to A. A selects the metadata.
type Request struct {
	Operation   UUID
	Origin      OriginStream
	Document    RequestDocument
	Credentials Credentials
}

// RequestReply states QUEUED (1), DENIED (2), BOUND (3), ID_CONFLICT (4),
// RETIRED_ID (5), BUSY (6) or UNSUPPORTED (7) for one submission.
type RequestReply struct {
	Operation   UUID
	State       uint8  `wire:"enum=1:7"`
	Code        uint16 `wire:"max=15"`
	Grant       *NormalRef
	Observation *ResultObservation
	Result      *GrantResult
}

// Cancel withdraws one queued submission; it is never a durable DECLINE.
type Cancel struct{ Operation UUID }

// CancelReply states WITHDRAWN (1), GRANTED (2) or UNKNOWN (3).
type CancelReply struct {
	Operation UUID
	State     uint8 `wire:"enum=1:3"`
	Grant     *NormalRef
}

// Durable is O's authenticated assertion of its synced prefix, not a proof.
type Durable struct {
	Stream  OriginStream
	Through uint64 `wire:"min=1"`
	Last    NormalRef
}

// Published tells O that A published the selected slot at Visible.
type Published struct {
	Grant      NormalRef
	Selected   SelectedRef
	Result     NormalRef
	Visible    SelectedRef
	Generation uint64 `wire:"min=1"`
}

// ReadRequest routes one committed observation to A. Kind is LOOKUP (1),
// GETATTR (2), READDIR (3), READ (4), ACCESS (5) or READLINK (6).
type ReadRequest struct {
	Read, Volume, View UUID
	Credentials        Credentials
	Kind               uint16 `wire:"enum=1:6"`
	Object             ObjectID
	Name               *string `wire:"name"`
	Offset             uint64
	Length             uint32 `wire:"max=1048576"`
	Cookie             uint64
	Mask               uint8 `wire:"max=7"`
	AtLeast            *SelectedRef
}

// DirectoryPageFlag in a READDIR cookie requests directory attributes,
// the serving generation and entry kinds. Older servers refuse any nonzero
// cookie. Every entry cookie in a page carries the same flag.
const DirectoryPageFlag uint64 = 1 << 63

// ReadEntry is one directory entry of a READDIR reply.
type ReadEntry struct {
	Name          string `wire:"name"`
	Object        ObjectID
	EntryRevision uint64 `wire:"min=1"`
	Cookie        uint64
}

// ReadReply names the exact selected cut and view generation it observed.
type ReadReply struct {
	Read       UUID
	Cut        SelectedRef
	Generation uint64 `wire:"min=1"`
	Code       uint16 `wire:"max=15"`
	Object     *ObjectID
	Attr       *Metadata
	Entries    []ReadEntry `wire:"max=1024,sort"`
	Data       []byte      `wire:"max=1048576"`
	EOF        bool
}

// Control kinds have meaning only in the HFSNCTL 3.0 envelope.
const (
	ControlManifestKind uint16 = iota + 1
	ControlReadyKind
	ControlRequestKind
	ControlRequestReplyKind
	ControlCancelKind
	ControlCancelReplyKind
	ControlDurableKind
	ControlPublishedKind
	ControlReadRequestKind
	ControlReadReplyKind
	ControlFormationVoteKind  // W1 authenticated first-start formation (z45)
	ControlSnapshotAskKind    // A asks B about the snapshot barrier's records (bb5)
	ControlSnapshotAnswerKind // B's answer
	ControlEarlierCheckedKind // a node tells A that it looked for earlier data (9d5, 6a)
	ControlBarrierRequestKind // a remote origin asks A for an all-origin cut
	ControlBarrierCutKind     // A returns the body to sync
	ControlBarrierDoneKind    // A attests the barrier or refuses it

	// Kinds 32 and 33 are ControlStageRequestKind and ControlStageChunkKind
	// (normal_stage_control.go).

	ControlPlacementSummaryKind uint16 = 20 // W6 placement counters (q15)
	ControlPlacementAckKind     uint16 = 23 // W6; 21 and 22 are the transfer messages

	ControlTransactionExecuteKind       uint16 = 40 // r15: O asks A (40-43)
	ControlTransactionCancelKind        uint16 = 41
	ControlTransactionStatusKind        uint16 = 42
	ControlTransactionSessionKind       uint16 = 43
	ControlTransactionAnswerKind        uint16 = 44 // r15: A answers O (44-46)
	ControlTransactionSessionAnswerKind uint16 = 45
	ControlTransactionRefusalKind       uint16 = 46

	ControlOrderKnownKind        uint16 = 47 // r15 4d-2: B tells A about their one order
	ControlOrderCertificatesKind uint16 = 48 // r15 4d-2: A gives B the slots that it lacks

	ControlStepAskKind     uint16 = 49 // ad5 T6: a takeover's controller asks a node for a step
	ControlStepAnswerKind  uint16 = 50 // the node's stored answer
	ControlStepRefusalKind uint16 = 51 // or its refusal

	ControlTakeoverQuestionKind uint16 = 52 // ad5 T9: a takeover's controller asks what a node has
	ControlTakeoverFactsKind    uint16 = 53 // and the node says it

	ControlReportAskKind  uint16 = 54 // ad5 T8b: a takeover's controller asks for a report or its frames, or brings them
	ControlReportPartKind uint16 = 55 // and the node answers with a part

	ControlFenceAskKind  uint16 = 56 // ad5 T12: a node brings or asks for what C3 has to find at two nodes
	ControlFenceSaidKind uint16 = 57 // and the other one answers

	ControlOrderStartKind       uint16 = 58 // r15 6d: A tells each node of a start that it made
	ControlOrderStartProvenKind uint16 = 59 // r15 6d: the node's own digest of it
)

// MaxPlacementSummary bounds a PlacementSummary's bytes. The largest valid one
// (16 domains, five buckets of 64 volumes) is below 8 KiB.
const MaxPlacementSummary = 16 << 10

// PlacementSummary is the body of a kind 20 control frame after its header.
// It is opaque here: package placement/count owns its layout and checks it,
// and refuses what it does not accept without harm to the session.
type PlacementSummary []byte

// PlacementAck is the collector's answer to a PlacementSummary it took from
// the session, counted or not: this lifetime of A exchanges summaries. It says
// nothing about the round.
type PlacementAck struct {
	Summary Hash // SHA-256 of the summary's complete control frame
}

// EarlierDataChecked is control kind 14, from a node to the sequencer A: before
// the sender installed the header's authority, it read its own journal root and
// found no data of the authority's volumes from another authority. A node that
// did not look sends nothing. Rule says under which key it looked: 1 the client path,
// 2 the gated checkpoint producer, 3 both. All look for the same. With 4 beside it the sender's control directory says that its
// journals may hold phase slots of transactions (cluster.Lifetime.MarkPhaseSlots).
type EarlierDataChecked struct {
	Rule uint8 `wire:"min=1,max=7"`
}

// FormationVote phases.
const (
	FormationPrepared  uint8 = 1
	FormationCommitted uint8 = 2
)

// FormationVote is one first-start formation vote (Replication-protocol.md,
// "Authenticated formation (W1, z45)"). PREPARED (phase 1) goes from a
// member other than the sequencer to A: its sender recorded the manifest
// with this SHA-256 under this formation. COMMITTED (phase 2) goes from A to
// a member: A holds every member's PREPARED vote. The vote names no member:
// its origin is the header's Sender, which the transport binds to the
// authenticated session, so no member can produce another member's vote.
type FormationVote struct {
	Formation UUID
	Manifest  Hash
	Phase     uint8 `wire:"min=1,max=2"`
}
