package record

// Normal 3.3 transaction kinds (minor 3) of the SN20 addendum
// (docs/spec/Normal-format.md, "Transaction kinds 40 to 54"). Each is a phase
// grant: A orders it in one slot of the closure's single sequencer chain and
// the unchanged kinds 4-7 and 11 protect it. Kind 54 (anchor retirement) is
// reserved without a layout and stays an unknown kind, as do 34..39 and 55.
// The legacy v1 transaction payloads (kinds 16-55 of the v1.0 envelope) are a
// separate number space and are never reused here.
const (
	TxnSessionKind     uint16 = 40
	TxnFloorKind       uint16 = 41
	TxnClaimKind       uint16 = 42
	TxnBindKind        uint16 = 43
	TxnResultKind      uint16 = 44
	TxnAffinityKind    uint16 = 45
	TxnHomeKind        uint16 = 46
	TxnLifetimeKind    uint16 = 47
	TxnBeginKind       uint16 = 48
	TxnPreparedKind    uint16 = 49
	TxnDecisionKind    uint16 = 50
	TxnInstallKind     uint16 = 51
	TxnViewBarrierKind uint16 = 52
	TxnCompleteKind    uint16 = 53
)

// normalTxnMinor is the HFSNREC minor version of the transaction kinds.
const normalTxnMinor uint16 = 3

// Field values of the transaction kinds. The semantic values keep the Txn
// prefix so they never read as a normal acceptance phase or a slot outcome.
const (
	TxnSessionOpen   uint8 = 1
	TxnSessionClosed uint8 = 2

	TxnRoleCoordinator uint8 = 1
	TxnRoleParticipant uint8 = 2

	TxnCommit uint8 = 1
	TxnAbort  uint8 = 2

	TxnRejected  uint8 = 1
	TxnCommitted uint8 = 2
	TxnAborted   uint8 = 3

	TxnDomainReader uint8 = 1
	TxnDomainCache  uint8 = 2
	TxnDomainView   uint8 = 3

	TxnHomeAdd    uint8 = 1
	TxnHomeRemove uint8 = 2

	TxnLinked      uint8 = 1
	TxnPinned      uint8 = 2
	TxnReclaimable uint8 = 3

	// txnAbortRequested is fsapi.AbortRequested, the code of the Cancel path.
	txnAbortRequested uint16 = 17
)

// TxnSlot is the header of every phase grant. Its fields keep the NormalGrant
// rules of the same name; Result is empty and the API outcome of a
// transaction lives in the body, never in GrantResult.
type TxnSlot struct {
	Authority      NormalAuthority
	Slot           OrderedSlot
	Predecessor    *SelectedRef
	Baseline       Hash
	Origin         OriginStream
	OriginLaunch   Launch
	Recipient      Launch
	Result         GrantResult
	NoEffectResult GrantResult
	Dependencies   []NormalRef `wire:"max=4096,sort"`
	Cuts           []NormalCut `wire:"max=64,sort"`
}

// TxnID is the anchored request and the digest of its canonical original.
type TxnID struct {
	Request RequestID
	Digest  Hash
}

// TxnPrepareRef names one participant's protected prepare. Sets sort by Volume.
type TxnPrepareRef struct {
	Volume     UUID
	Prepared   NormalRef
	Selected   SelectedRef
	RedoSHA256 Hash
}

// TxnInstallRef names one participant's protected install. Sets sort by Volume.
type TxnInstallRef struct {
	Volume   UUID
	Install  NormalRef
	Selected SelectedRef
}

// TxnDomain is one positive barrier acknowledgement. Sets sort by Domain.
type TxnDomain struct {
	Domain   UUID
	Kind     uint8 `wire:"enum=1:3"`
	Evidence Hash
}

// HomeEdit is one foreign reference added to or removed from an object home.
// Sets sort by (Object, Volume, Parent, Name).
type HomeEdit struct {
	Object        ObjectID
	Action        uint8 `wire:"enum=1:2"`
	Volume        UUID
	Parent        ObjectID
	Name          string `wire:"name"`
	EntryRevision uint64 `wire:"min=1"`
}

// TxnOutcome is a protected REJECTED, COMMITTED or ABORTED outcome. PENDING
// and INDETERMINATE are observations and never encoded.
type TxnOutcome struct {
	Outcome     uint8  `wire:"enum=1:3"`
	Code        uint16 `wire:"max=17"`
	Source      *ObjectID
	Replacement *ObjectID
	Committed   []NormalCut `wire:"max=64,sort"`
	Generation  uint64
}

// TxnSession registers (OPEN) or tombstones (CLOSED) one anchored session.
type TxnSession struct {
	Header        TxnSlot
	Principal     Principal
	Anchor, Nonce UUID
	State         uint8 `wire:"enum=1:2"`
	Floor         uint64
	Previous      *NormalRef
	Credentials   Credentials
}

// TxnFloor advances a session's retirement floor.
type TxnFloor struct {
	Header                  TxnSlot
	Session                 NormalRef
	Previous                NormalRef
	PreviousFloor, NewFloor uint64
	Terminal                []NormalRef `wire:"max=1024,sort"`
}

// TxnClaim is REQUEST_CLAIM: the anchor's claim of one canonical request.
type TxnClaim struct {
	Header      TxnSlot
	ID          TxnID
	Session     NormalRef
	Original    OriginalRequest
	Credentials Credentials
}

// TxnBind is REQUEST_BIND: the resolved intent and the bound affinity.
type TxnBind struct {
	Header         TxnSlot
	ID             TxnID
	Claim          NormalRef
	Affinity       NormalRef
	Coordinator    UUID
	Participants   []UUID `wire:"min=1,max=64,sort"`
	Intent         Intent
	Authorizations []Authorization `wire:"max=4096,sort"`
	Credentials    Credentials
}

// TxnResult is REQUEST_RESULT: the anchor's index of the protected outcome.
type TxnResult struct {
	Header   TxnSlot
	ID       TxnID
	Claim    NormalRef
	Bind     *NormalRef
	Complete *NormalRef
	Outcome  TxnOutcome
}

// TxnAffinity is one member's byte-equal copy of a closure manifest version.
type TxnAffinity struct {
	Header          TxnSlot
	Closure         UUID
	ManifestVersion uint64           `wire:"min=1"`
	Members         []UUID           `wire:"min=1,max=64,sort"`
	Cuts            []NormalCut      `wire:"min=1,max=64,sort"`
	Sources         []SourceCoverage `wire:"max=4096,sort"`
	Predecessors    []Hash           `wire:"max=64,sort"`
	Previous        *NormalRef
}

// TxnHome is the object home's ledger of foreign references after an install.
type TxnHome struct {
	Header  TxnSlot
	Install NormalRef
	Edits   []HomeEdit `wire:"min=1,max=256,sort"`
}

// TxnLifetime is one object's link count, handle pins and holds.
type TxnLifetime struct {
	Header   TxnSlot
	Object   ObjectID
	State    uint8  `wire:"enum=1:3"`
	Nlink    uint64 `wire:"max=4096"`
	Pins     []UUID `wire:"max=4096,sort"`
	Holds    []Hash `wire:"max=4096,sort"`
	Cause    NormalRef
	Previous *NormalRef
}

// TxnBegin is BEGIN at the coordinator or a participant anchor.
type TxnBegin struct {
	Header         TxnSlot
	ID             TxnID
	Bind           NormalRef
	Role           uint8 `wire:"enum=1:2"`
	Coordinator    UUID
	Term           uint64 `wire:"min=1"`
	Participants   []UUID `wire:"min=1,max=64,sort"`
	Affinity       NormalRef
	Begin          *NormalRef
	Authorizations []Authorization `wire:"max=4096,sort"`
}

// TxnPrepared is one participant's PREPARED redo.
type TxnPrepared struct {
	Header         TxnSlot
	ID             TxnID
	Begin          NormalRef
	Coordinator    UUID
	Term           uint64 `wire:"min=1"`
	Redo           Redo
	RedoSHA256     Hash
	Authorizations []Authorization `wire:"max=4096,sort"`
	Staging        []NormalRef     `wire:"max=4096,sort"`
}

// TxnDecision is the coordinator's DECISION(COMMIT or ABORT) for one term.
type TxnDecision struct {
	Header   TxnSlot
	ID       TxnID
	Begin    NormalRef
	Term     uint64          `wire:"min=1"`
	Outcome  uint8           `wire:"enum=1:2"`
	Code     uint16          `wire:"max=17"`
	Prepares []TxnPrepareRef `wire:"max=64,sort"`
	Adopted  *NormalRef
}

// TxnInstall is one participant's INSTALL of the coordinator's decision.
type TxnInstall struct {
	Header           TxnSlot
	ID               TxnID
	Decision         NormalRef
	DecisionSelected SelectedRef
	DecisionResult   NormalRef
	Outcome          uint8 `wire:"enum=1:2"`
	Prepared         *NormalRef
}

// TxnViewBarrier is the coordinator's VIEW_BARRIER over every install.
type TxnViewBarrier struct {
	Header     TxnSlot
	ID         TxnID
	Decision   NormalRef
	Installs   []TxnInstallRef `wire:"min=1,max=64,sort"`
	Cuts       []NormalCut     `wire:"min=1,max=64,sort"`
	Domains    []TxnDomain     `wire:"min=1,max=4096,sort"`
	Generation uint64          `wire:"min=1"`
}

// TxnComplete is the coordinator's COMPLETE, protected before publication.
type TxnComplete struct {
	Header   TxnSlot
	ID       TxnID
	Decision NormalRef
	Barrier  NormalRef
	Outcome  TxnOutcome
}

// txnPhase is implemented by every phase-grant payload.
type txnPhase interface{ txnHeader() TxnSlot }

func (p TxnSession) txnHeader() TxnSlot     { return p.Header }
func (p TxnFloor) txnHeader() TxnSlot       { return p.Header }
func (p TxnClaim) txnHeader() TxnSlot       { return p.Header }
func (p TxnBind) txnHeader() TxnSlot        { return p.Header }
func (p TxnResult) txnHeader() TxnSlot      { return p.Header }
func (p TxnAffinity) txnHeader() TxnSlot    { return p.Header }
func (p TxnHome) txnHeader() TxnSlot        { return p.Header }
func (p TxnLifetime) txnHeader() TxnSlot    { return p.Header }
func (p TxnBegin) txnHeader() TxnSlot       { return p.Header }
func (p TxnPrepared) txnHeader() TxnSlot    { return p.Header }
func (p TxnDecision) txnHeader() TxnSlot    { return p.Header }
func (p TxnInstall) txnHeader() TxnSlot     { return p.Header }
func (p TxnViewBarrier) txnHeader() TxnSlot { return p.Header }
func (p TxnComplete) txnHeader() TxnSlot    { return p.Header }

// txnKind reports whether kind is a defined transaction phase-grant kind.
func txnKind(kind uint16) bool { return kind >= TxnSessionKind && kind <= TxnCompleteKind }

// txnRangeKind reports whether kind lies in the 8w3 range VerifyNormalGraph
// refuses as Unsupported, including the reserved kind 54.
func txnRangeKind(kind uint16) bool { return kind >= TxnSessionKind && kind <= 54 }

// grantKind reports whether a ref of this kind may stand where a grant is
// named: a kind 3 NormalGrant or a kind 40-53 phase grant.
func grantKind(kind uint16) bool { return kind == NormalGrantKind || txnKind(kind) }

func txnPayload(kind uint16) any {
	switch kind {
	case TxnSessionKind:
		return TxnSession{}
	case TxnFloorKind:
		return TxnFloor{}
	case TxnClaimKind:
		return TxnClaim{}
	case TxnBindKind:
		return TxnBind{}
	case TxnResultKind:
		return TxnResult{}
	case TxnAffinityKind:
		return TxnAffinity{}
	case TxnHomeKind:
		return TxnHome{}
	case TxnLifetimeKind:
		return TxnLifetime{}
	case TxnBeginKind:
		return TxnBegin{}
	case TxnPreparedKind:
		return TxnPrepared{}
	case TxnDecisionKind:
		return TxnDecision{}
	case TxnInstallKind:
		return TxnInstall{}
	case TxnViewBarrierKind:
		return TxnViewBarrier{}
	case TxnCompleteKind:
		return TxnComplete{}
	}
	return nil
}

// grantOf returns the grant view of a kind 3 grant or of a phase grant, so the
// unchanged kinds 4-7 and 11 bind either one. A phase grant's operation is its
// creator prefix's operation UUID.
func grantOf(r NormalRecord) (NormalGrant, bool) {
	if g, ok := r.Payload.(NormalGrant); ok {
		return g, true
	}
	p, ok := r.Payload.(txnPhase)
	if !ok {
		return NormalGrant{}, false
	}
	h := p.txnHeader()
	return NormalGrant{Authority: h.Authority, Slot: h.Slot, Predecessor: h.Predecessor, Baseline: h.Baseline, Origin: h.Origin, OriginLaunch: h.OriginLaunch, Recipient: h.Recipient, Operation: r.Operation, Result: h.Result, NoEffectResult: h.NoEffectResult, Dependencies: h.Dependencies, Cuts: h.Cuts}, true
}
