package record

import "reflect"

// Normal 3.4 snapshot barrier kinds (docs/spec/Backup-policy.md, "Normal3
// records (kinds 24-26)"). Kind 27 of the same range stays unknown.
const (
	NormalSnapshotBarrierKind uint16 = 24
	NormalSnapshotHoldAckKind uint16 = 25
	NormalBackupReleaseKind   uint16 = 26
)

// normalSnapshotMinor is the next free minor after the EM20/SN21 minor 3.
const normalSnapshotMinor uint16 = 4

// SnapshotPhase is the durable kind 24 phase.
type SnapshotPhase uint8

// Durable barrier phases.
const (
	SnapshotRequested SnapshotPhase = iota + 1
	SnapshotCutTaken
	SnapshotReleased
	SnapshotAborted
)

var snapshotPhaseNames = []string{"", "REQUESTED", "CUT", "RELEASED", "ABORTED"}

func (p SnapshotPhase) String() string {
	if int(p) < len(snapshotPhaseNames) && p > 0 {
		return snapshotPhaseNames[p]
	}
	return "UNKNOWN"
}

// Terminal reports whether p ends a set.
func (p SnapshotPhase) Terminal() bool { return p == SnapshotReleased || p == SnapshotAborted }

// SnapshotReason is the kind 24 abort reason; 0 is none.
type SnapshotReason uint8

var snapshotReasonNames = []string{"", "gate-timeout", "cut-timeout", "hold-timeout", "operator", "transition", "ack-refused", "restart"}

func (r SnapshotReason) String() string {
	if int(r) < len(snapshotReasonNames) {
		return snapshotReasonNames[r]
	}
	return "unknown"
}

// SnapshotReleaseMode is the kind 26 release mode.
type SnapshotReleaseMode uint8

// Release modes.
const (
	ReleaseReplace SnapshotReleaseMode = iota + 1
	ReleaseDiscard
	ReleaseRetire
)

// SnapshotFloor is the SNAPSHOT (or BACKUP) floor of one stream.
type SnapshotFloor struct {
	Stream OriginStream
	Floor  uint64 `wire:"min=1"`
}

// SnapshotChild is one descendant of a volume-parent snapshot.
type SnapshotChild struct {
	Dataset      string `wire:"text,min=1,max=255"`
	DatasetGUID  uint64
	SnapshotGUID uint64
}

// InventoryRef names one record of the external transfer inventory.
type InventoryRef struct {
	Sequence uint64 `wire:"min=1"`
	Digest   Hash
}

// SnapshotBarrier is kind 24. Every record of a set repeats the REQUESTED
// values Request through HoldMS. Checkpoint, Cuts and Floors are present
// exactly on CUT, Acks exactly on RELEASED and a non-zero Reason exactly on
// ABORTED (decided 2026-12-13 under the owner's delegation).
type SnapshotBarrier struct {
	Closure, Set             UUID
	Phase                    SnapshotPhase `wire:"enum=1:4"`
	Previous                 *NormalRef
	Request, Allowlist, Plan Hash
	Authority                Hash
	GateMS                   uint32 `wire:"min=1,max=30000"`
	CutMS                    uint32 `wire:"min=1,max=30000"`
	HoldMS                   uint32 `wire:"min=1,max=120000"`
	Checkpoint               *Hash
	Cuts                     []NormalCut     `wire:"max=64,sort"`
	Floors                   []SnapshotFloor `wire:"max=4096,sort"`
	Acks                     []NormalRef     `wire:"max=256,sort"`
	Reason                   SnapshotReason  `wire:"max=7"`
}

// SnapshotHoldAck is kind 25, the verified external hold-ack of one allowlist
// entry. Barrier names the set's CUT record.
type SnapshotHoldAck struct {
	Closure, Set, Node UUID
	Barrier            NormalRef
	Dataset            string `wire:"text,min=1,max=255"`
	DatasetGUID        uint64
	Snapshot           string `wire:"text,min=1,max=512"`
	SnapshotGUID       uint64
	CreateTXG          uint64
	HoldTag            string          `wire:"text,min=1,max=255"`
	Holder             string          `wire:"text,min=1,max=255"`
	Children           []SnapshotChild `wire:"max=64,sort"`
	Entry              Hash
}

// BackupRelease is kind 26, the only record that drops a set's SNAPSHOT or
// BACKUP pins.
type BackupRelease struct {
	Closure, Set        UUID
	Mode                SnapshotReleaseMode `wire:"enum=1:3"`
	Barrier             NormalRef
	SetDigest           *Hash
	Inventory           *InventoryRef
	Released, Installed []SnapshotFloor `wire:"max=4096,sort"`
	Approval            *Hash
	Previous            *NormalRef
}

// SnapshotAsk operations. A keeps the records of kinds 24 to 26 in its own
// stream; B holds a copy of each and, before A writes the end of a set, the
// decision for that end.
const (
	// SnapshotFetch asks for the item at Index of what B holds.
	SnapshotFetch uint8 = iota + 1
	// SnapshotStore has B hold Body durably; Index is how many items B must hold to serve.
	SnapshotStore
	// SnapshotDecide asks B to record Body, a SnapshotDecision of the asking
	// authority. B does so durably, and only while that authority is
	// installed there and B has not promised it away.
	SnapshotDecide
	// SnapshotDecideRelease is SnapshotDecide for a kind 26 record; Body is a
	// SnapshotReleaseDecision.
	SnapshotDecideRelease
)

// Items of a SnapshotAsk or SnapshotAnswer body.
const (
	SnapshotItemRecord          uint8 = iota + 1 // an exact HFSNREC frame of kind 24 to 26
	SnapshotItemDecision                         // an encoded SnapshotDecision
	SnapshotItemReleaseDecision                  // an encoded SnapshotReleaseDecision
)

// SnapshotDecision is how the sequencer of Authority ends a set: End is the
// exact terminal payload. Epoch is the authority's epoch of the volume. Of
// several decisions for one set the one with the highest epoch counts. A
// decision is not an end by itself: A writes and reports End only once A and B
// both hold the decision.
type SnapshotDecision struct {
	Epoch     uint64 `wire:"min=1"`
	Authority Hash
	End       SnapshotBarrier
}

// SnapshotReleaseDecision is how the sequencer of Authority releases a set:
// Release is the exact kind 26 payload. A set has two places for a release, the
// first (REPLACE or DISCARD) and RETIRE. Each is decided by itself, with the
// rules of SnapshotDecision.
type SnapshotReleaseDecision struct {
	Epoch     uint64 `wire:"min=1"`
	Authority Hash
	Release   BackupRelease
}

// SnapshotAnswer states. Only SnapshotOK says that what was asked holds.
const (
	SnapshotOK   uint8 = iota + 1
	SnapshotEnd        // SnapshotFetch: no item at Index
	SnapshotBusy       // not done; it proves nothing and A may ask again
	// SnapshotLost: B's book lacks records that B's own streams let go. A FETCH or
	// a decision is not done. The item of a STORE is taken, but B confirms nothing
	// while more is missing. A sends B what it has, then fetches again.
	SnapshotLost
)

// SnapshotAsk is control kind 12, from the sequencer A to its owner partner B.
type SnapshotAsk struct {
	Nonce UUID
	Op    uint8 `wire:"enum=1:4"`
	Index uint64
	Item  uint8  `wire:"max=3"`
	Body  []byte `wire:"max=983040"`
}

// SnapshotAnswer is control kind 13, B's answer to the ask with Nonce. Count
// is how many items B holds or was told to hold, the larger of the two.
type SnapshotAnswer struct {
	Nonce UUID
	State uint8 `wire:"enum=1:4"`
	Count uint64
	Item  uint8  `wire:"max=3"`
	Body  []byte `wire:"max=983040"`
}

func snapshotKind(kind uint16) bool {
	return kind >= NormalSnapshotBarrierKind && kind <= NormalBackupReleaseKind
}

// EncodeSnapshotPayload returns the kind 24, 25 or 26 payload bytes of v.
func EncodeSnapshotPayload(v any) ([]byte, error) {
	if !snapshotKind(normalKind(v)) {
		return nil, &Error{Unsupported, "snapshot payload type"}
	}
	return marshal(v)
}

// DecodeSnapshotPayload decodes exact payload bytes of kind 24, 25 or 26.
func DecodeSnapshotPayload(kind uint16, b []byte) (any, error) {
	if !snapshotKind(kind) {
		return nil, &Error{Unsupported, "snapshot payload kind"}
	}
	v := reflect.New(reflect.TypeOf(normalPayload(kind)))
	if err := unmarshal(b, v.Interface(), false); err != nil {
		return nil, err
	}
	return v.Elem().Interface(), nil
}

// EncodeSnapshotDecision returns the canonical bytes of d.
func EncodeSnapshotDecision(d SnapshotDecision) ([]byte, error) { return marshal(d) }

// DecodeSnapshotDecision decodes exact decision bytes.
func DecodeSnapshotDecision(b []byte) (SnapshotDecision, error) {
	var d SnapshotDecision
	if err := unmarshal(b, &d, false); err != nil {
		return SnapshotDecision{}, err
	}
	return d, nil
}

// EncodeSnapshotReleaseDecision returns the canonical bytes of d.
func EncodeSnapshotReleaseDecision(d SnapshotReleaseDecision) ([]byte, error) { return marshal(d) }

// DecodeSnapshotReleaseDecision decodes exact decision bytes.
func DecodeSnapshotReleaseDecision(b []byte) (SnapshotReleaseDecision, error) {
	var d SnapshotReleaseDecision
	if err := unmarshal(b, &d, false); err != nil {
		return SnapshotReleaseDecision{}, err
	}
	return d, nil
}
