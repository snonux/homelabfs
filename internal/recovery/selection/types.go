package selection

import (
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// FrontierBasis names the positive evidence for a complete issued-grant
// frontier. The zero value is no basis: a selected maximum, an archive hash
// or a placement majority.
type FrontierBasis uint8

const (
	FrontierUnproven      FrontierBasis = iota
	FrontierSealedLedger                // A's continuously retained, durably sealed grant ledger
	FrontierManifest                    // an already complete durable closure manifest
	FrontierSurvey                      // a complete sealed survey of every used sequencer/partner ledger
	FrontierLostSequencer               // the disk of every admitted node but the sequencer's, which is lost (Input.Lost)
	FrontierLostPartner                 // the report of the sequencer that lives, and the disk of every admitted node but one, the owner partner's or that of a node without a role, which is lost (Input.LostPartner)
	FrontierNoCopy                      // a node without a copy, whose choices count only on the disk of one that has one (Input.NoCopy). It stands for that node alone, and for no frontier
)

// Frontier is the verified last issued serial of the closure.
type Frontier struct {
	Through uint64
	Basis   FrontierBasis
}

// Grant is one exact issued grant. Predecessor is the serial it follows
// (zero: the baseline).
type Grant struct {
	Ref          record.NormalRef
	Serial       uint64
	Predecessor  uint64
	Origin       record.Launch
	Dependencies []record.NormalRef
}

// GrantOf adapts a verified NormalGrant frame.
func GrantOf(ref record.NormalRef, g record.NormalGrant) Grant {
	out := Grant{Ref: ref, Serial: g.Slot.Serial, Origin: g.OriginLaunch, Dependencies: g.Dependencies}
	if g.Predecessor != nil {
		out.Predecessor = g.Predecessor.Slot.Serial
	}
	return out
}

// Choice is one exact durable COMMIT or DECLINE frame of an origin.
type Choice struct {
	Ref       record.NormalRef
	Grant     record.NormalRef
	Commit    bool
	Fragments []record.NormalRef
}

// ChoiceOf adapts a verified OriginChoice frame.
func ChoiceOf(ref record.NormalRef, c record.OriginChoice) Choice {
	return Choice{Ref: ref, Grant: c.Grant, Commit: c.Choice == 1, Fragments: c.Fragment}
}

// Adoption is what a verified LifetimeSeal of the sequencer says of one ordinary grant: which
// launch of the origin's node may have chosen, the one that got it or the next one.
type Adoption struct {
	Grant   record.NormalRef
	Slot    record.OrderedSlot
	By      *record.Adoption
	Reports []record.NormalRef // of the seal: the next launch chooses only behind the one in its stream
}

// Selection is one exact earlier selection certificate.
type Selection struct {
	Ref    record.NormalRef
	Grant  record.NormalRef
	Choice record.NormalRef
	Commit bool
}

// SelectionOf adapts a verified SlotSelection frame.
func SelectionOf(ref record.NormalRef, s record.SlotSelection) Selection {
	return Selection{Ref: ref, Grant: s.Grant, Choice: s.Choice, Commit: s.Outcome == 1}
}

// Result is one exact protected result frame.
type Result struct {
	Ref   record.NormalRef
	Grant record.NormalRef
}

// ResultOf adapts a verified NormalResult frame.
func ResultOf(ref record.NormalRef, r record.NormalResult) Result {
	return Result{Ref: ref, Grant: r.Grant}
}

// CloseState is what a report proves about its origin lifetime.
type CloseState uint8

const (
	CloseUnknown  CloseState = iota // proves nothing
	CloseEmpty                      // sealed: the lifetime has no choices
	CloseComplete                   // sealed: every choice is in the evidence
)

// Coverage is the normalized content of one verified sealed report.
type Coverage struct {
	Origin        record.Launch
	State         CloseState
	IssuedThrough uint64
	Sources       []record.SourceCoverage
}

// Report is one verified sealed close statement. The forwarded report kind
// of RC02 implements it as well.
type Report interface{ Coverage() Coverage }

// CloseReport is an origin's own OriginCloseReport. A reporter other than
// the origin's node proves nothing (Takeover.md:214-218).
type CloseReport struct{ record.OriginCloseReport }

// Coverage implements Report.
func (r CloseReport) Coverage() Coverage {
	c := Coverage{Origin: r.Origin, IssuedThrough: r.IssuedThrough}
	if r.Reporter.Node != r.Origin.Node {
		return c
	}
	switch r.State {
	case 2:
		c.State = CloseEmpty
	case 3:
		c.State = CloseComplete
	}
	for _, f := range r.Frontiers {
		c.Sources = append(c.Sources, f.Sources...)
	}
	return c
}

// SealReport is A's LifetimeSeal of an old origin lifetime. COMPLETE closes
// the lifetime only with the successor's reports named; EMPTY always does.
type SealReport struct{ record.LifetimeSeal }

// Coverage implements Report.
func (r SealReport) Coverage() Coverage {
	c := Coverage{Origin: r.Old, IssuedThrough: r.IssuedThrough}
	switch {
	case r.State == 1:
		c.State = CloseEmpty
	case r.State == 2 && len(r.Reports) > 0:
		c.State = CloseComplete
	}
	return c
}

// Equivalent replaces a missing report. Proof is the frontier basis that
// independently covers the missing lifetime; FrontierUnproven rejects it.
type Equivalent struct {
	Missing       record.Launch
	IssuedThrough uint64
	Proof         FrontierBasis
	Own           OwnWrites // with FrontierLostSequencer: on what its own clients rest
	Sources       []record.SourceCoverage
}

// EquivalentOf adapts a ReportEquivalent whose frontier proof the caller
// verified against the named basis.
func EquivalentOf(e record.ReportEquivalent, proof FrontierBasis) Equivalent {
	return Equivalent{Missing: e.Missing, IssuedThrough: e.IssuedThrough, Proof: proof, Sources: e.Sources}
}

// Input is the verified survey of one closure.
type Input struct {
	// Authority is the hash of the one whose slots these are. Select has no use for it. Who
	// repeats the cut must see that it is the authority he means: a survey of another one over
	// the same disks has no slot and no block.
	Authority record.Hash
	// Base is the last serial already installed by the predecessor manifest.
	Base        uint64
	Frontier    Frontier
	Origins     []record.Launch // every old origin lifetime that must be closed
	Excluded    []record.Launch // positively excluded lifetimes
	Grants      []Grant
	Choices     []Choice
	Adoptions   []Adoption
	Selections  []Selection
	Results     []Result
	Reports     []Report
	Equivalents []Equivalent
	Sources     []record.SourceCoverage // durable prefixes the survey preserved
	// Admitted is the authority's whole set S, Disks what the sealed disk of each of them
	// says. Without them no missing choice counts as absent.
	Admitted []record.UUID
	Disks    []Disk
	// Lost is set with FrontierLostSequencer only.
	Lost *LostSequencer
	// LostPartner is the node that is lost beside a sequencer that lives, set with FrontierLostPartner only: that of the owner partner, or one
	// without a role (docs/spec/Takeover/25-a-third-node-given-up.md). The rule is the same for both, as the sequencer is the memory holder of both.
	LostPartner *record.UUID
	// NoCopy are the admitted nodes that keep no copy of the volume (no_copy.go). Their disks can be missing.
	NoCopy []record.UUID
}

// Outcome is a slot's selected outcome.
type Outcome uint8

const (
	OutcomeCommit Outcome = iota + 1
	OutcomeNoEffect
)

// Basis is the evidence that resolved a slot.
type Basis uint8

const (
	BasisSelected      Basis = iota + 1 // an exact earlier selection certificate
	BasisCommit                         // an exact durable COMMIT, adopted
	BasisDecline                        // an exact durable DECLINE
	BasisClosedAbsence                  // the origin's sealed report proves no choice
)

// Slot is one resolved position of the cut.
type Slot struct {
	Serial    uint64
	Grant     record.NormalRef
	Origin    record.Launch
	Outcome   Outcome
	Basis     Basis
	Class     recovery.Class
	Choice    *record.NormalRef
	Protected bool // a result frame exists; otherwise the grant's fixed result is protected next
	Sources   []record.SourceCoverage
}

// Reason is a typed block reason.
type Reason string

const (
	ReasonUnknownFrontier   Reason = "unknown-frontier"
	ReasonMissingReport     Reason = "missing-report"
	ReasonUnknownChoice     Reason = "unknown-choice"
	ReasonUnknownSource     Reason = "unknown-source"
	ReasonUnknownDependency Reason = "unknown-dependency"
	ReasonDoubtfulDisk      Reason = "doubtful-disk"      // not read whole, or a mark of loss
	ReasonOwnWrites         Reason = "own-writes-unknown" // of the lost sequencer's own clients
	ReasonContradiction     Reason = "contradiction"
)

// Block is one reason the cut cannot be selected. Serial is zero for a
// closure-wide or per-origin block.
type Block struct {
	Reason Reason
	Serial uint64
	Origin record.Launch
	Detail string
}

// Decision is Select's result: a cut only when nothing blocks.
type Decision struct {
	Cut    []Slot
	Blocks []Block
}

// Ready reports whether the cut is selected.
func (d Decision) Ready() bool { return len(d.Blocks) == 0 }

// Quarantined reports whether a contradiction quarantines the closure.
func (d Decision) Quarantined() bool {
	for _, b := range d.Blocks {
		if b.Reason == ReasonContradiction {
			return true
		}
	}
	return false
}
