package record

// Normal 3.1 record kinds (minor 1) of the R17 restart addendum
// (docs/spec/Takeover.md, "Codec dependency for R02"). A 3.0 envelope never
// carries them, and a 3.1 envelope carries nothing else.
const (
	NormalLifetimeReportKind uint16 = NormalPromiseKind + 1 + iota
	NormalLifetimeSealKind
)

// normalLifetimeMinor is the HFSNREC minor version of the lifetime kinds.
const normalLifetimeMinor uint16 = 1

// normalFloorMinor is that of a LifetimeReport with a Floor.
const normalFloorMinor uint16 = 6

// TornTail is evidence of one partial final frame left in place: its stream,
// sequence, byte length and SHA-256. It is never a durable choice.
type TornTail struct {
	Stream   OriginStream
	Sequence uint64 `wire:"min=1"`
	Length   uint64
	SHA256   Hash
}

// LifetimeReport is the successor's first frame in one continued origin
// stream: what it verified of the Old launch's frames, read-only, before A
// seals that lifetime. Its sequence is VerifiedThrough+1; Torn, when present,
// is the partial frame at that same sequence.
type LifetimeReport struct {
	Authority                   Hash
	Old, Successor              Launch
	Attempt                     UUID
	VerifiedThrough             uint64
	Last                        *NormalRef
	Torn                        *TornTail
	Fragments, Choices, Results []NormalRef `wire:"max=4096,sort"`
	Exclusion                   Hash
	// Floor, if not nil: the lists name only frames above it (Takeover part 20). It stands
	// behind the payload, in a frame of a minor of its own (EncodeNormal).
	Floor *ReportFloor `json:",omitempty" wire:"-"`
}

// ReportFloor is where a LifetimeReport starts, by the sequencer's word: right before the
// fragment of Slot. Last is the frame at Through, and Prefix the SHA-256 over the SHA-256
// of each frame of the stream up to there, in order.
type ReportFloor struct {
	Slot    uint64 `wire:"min=2"`
	Through uint64 `wire:"min=1"`
	Last    NormalRef
	Prefix  Hash
}

// At is how far the floor covers the stream; 0 without one.
func (f *ReportFloor) At() uint64 {
	if f == nil {
		return 0
	}
	return f.Through
}

// Equal reports whether both are the same floor, or both none.
func (f *ReportFloor) Equal(g *ReportFloor) bool {
	return f == g || f != nil && g != nil && *f == *g
}

// LifetimeSeal is A's durable per-lifetime seal of its grant and acceptance
// ledger for node O's Old launch, naming the successor's reports exactly. It
// is not a transition promise. EMPTY (1) or COMPLETE (2).
type LifetimeSeal struct {
	Authority          Hash
	Old, Successor     Launch
	Attempt            UUID
	State              uint8 `wire:"enum=1:2"`
	IssuedThrough      uint64
	Grants, Unresolved []NormalRef `wire:"max=4096,sort"`
	Retained           []NormalRef `wire:"max=4096,sort"`
	Reports            []NormalRef `wire:"max=4096,sort"`
	Torn               []TornTail  `wire:"max=4096,sort"`
	Exclusion          Hash
}
