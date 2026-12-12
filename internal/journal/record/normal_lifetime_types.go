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
