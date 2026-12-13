package record

// Normal 3.3 placement transition kinds of the EM20 addendum
// (docs/spec/Normal-format.md, "Placement transition kinds 28 and 29 (EM20
// addendum)"). X01 reserved 28-29 for nr3; the profile is a new kind, never a
// cast of the closed kind-18 trigger enum.
const (
	NormalPlacementTransitionKind uint16 = 28
	NormalPlacementReadinessKind  uint16 = 29
)

// normalPlacementMinor is the next free minor after the RC05/RC04 minor 2.
const normalPlacementMinor uint16 = 3

// Placement profiles (PlacementTransition.Profile). REINSTALL is the
// trigger-PLACEMENT re-install that supersedes a placement attempt stuck after
// its I6 (Takeover.md, crash table of the joint admission section).
const (
	PlacementMove uint8 = iota + 1
	PlacementAdmit
	PlacementReinstall
)

// PlacementMoveSpec names the one volume V whose replica set changes and the
// leaving replica X. The arriving replica is PlacementTransition.Target.
type PlacementMoveSpec struct {
	Volume, Leaving UUID
}

// PlacementTransition is kind 28: the manifest A and B append at I2 of a
// placement, admit or re-install attempt. It binds the activated predecessor
// and the successor authority, the closure reservation, the unchanged pair,
// the target D, the install boundary b (one selected cut per closure member,
// at most 32 as in the RC10 attempt record,
// all under the predecessor and below A's quiesced issued frontier), the
// promises of the required instances and, for a move, D's readiness record.
// Encoding it proves byte-graph shape only, never activation (I4 is the
// commit point).
type PlacementTransition struct {
	Transition          UUID
	Profile             uint8 `wire:"enum=1:3"`
	Predecessor         Hash
	Successor           Hash
	Reservation         Hash
	ReservationRevision uint64 `wire:"min=1"`
	Sequencer, Partner  Launch
	Target              *Launch
	Move                *PlacementMoveSpec
	Supersedes          []UUID      `wire:"max=32,sort"`
	Boundary            []NormalCut `wire:"min=1,max=32,sort"`
	IssuedThrough       uint64      `wire:"min=1"`
	Promises            []NormalRef `wire:"min=2,max=3,sort"`
	Readiness           *NormalRef
	Frontend            UUID
}

// PlacementReadiness is kind 29: D's readiness record for one move. D's
// current incarnation (the creator) durably holds the verified closure
// checkpoint at c0 (Base) and V's selected suffix through b (Through), the
// replay matched the selected cut hashes (Replay digest), and Reserve bytes
// of capacity are held. A new D incarnation voids it.
type PlacementReadiness struct {
	Transition, Volume UUID
	Predecessor        Hash
	Checkpoint         Hash
	Base, Through      NormalCut
	Replay             Hash
	Reserve            uint64 `wire:"min=1"`
}

func placementKind(kind uint16) bool {
	return kind == NormalPlacementTransitionKind || kind == NormalPlacementReadinessKind
}
