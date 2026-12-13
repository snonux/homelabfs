package handoff

import (
	"bytes"
	"errors"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// UUID, Hash and Launch are the journal record types.
type (
	UUID   = record.UUID
	Hash   = record.Hash
	Launch = record.Launch
)

// Phase is one of the five cooperative transition phases
// (Preferred-owner.md, "One resumable cooperative transition per closure").
type Phase uint8

const (
	Reserve  Phase = iota + 1 // reserve and gate
	Close                     // close and survey
	Transfer                  // reconcile and transfer
	Install                   // install
	Reopen                    // reopen
)

// Phases lists the phases in order.
var Phases = []Phase{Reserve, Close, Transfer, Install, Reopen}

var phaseNames = map[Phase]string{Reserve: "reserve", Close: "close", Transfer: "transfer", Install: "install", Reopen: "reopen"}

func (p Phase) String() string {
	if s, ok := phaseNames[p]; ok {
		return s
	}
	return "none"
}

// Record types of PlacementRecord.
const (
	TypeAttempt uint8 = iota + 1
	TypeIntent
	TypeComplete
	TypeHold
	TypeResume
	TypeCanceled
	TypeSuperseded
	TypeFinished
)

// Hold is a phase's hold, as in the transition record.
type Hold uint8

const (
	Running       Hold = iota // no hold
	Waiting                   // retried with backoff
	NeedsOperator             // stops the controller
	Quarantined               // recorded evidence no longer verifies
)

var holdNames = map[Hold]string{Running: "", Waiting: "WAITING", NeedsOperator: "NEEDS_OPERATOR", Quarantined: "QUARANTINED"}

func (h Hold) String() string { return holdNames[h] }

// HostCount is one host's unique request count in a round.
type HostCount struct {
	Node     UUID
	Requests uint64
}

// Round is one consumed collector round (PlacementRound): the summaries it
// consumed, one count per host of S, and its winner.
type Round struct {
	Round, Last uint64
	Summaries   []Hash
	Counts      []HostCount
	Winner      UUID
}

// Header is the ATTEMPT record's PlacementHeader: the three confirming
// rounds, the predecessor authority, the closure, the installed and the exact
// target pairs, the etcd reservation, the allocated counters and the
// reserved capacity.
type Header struct {
	Rounds                                 []Round
	Predecessor                            Hash
	Members                                []UUID
	Source, Partner, Target, TargetPartner Launch
	Reservation                            Hash
	ReservationRevision                    uint64
	Epoch, Term                            uint64
	ReserveBytes, ReserveRecords           uint64
	PartnerBytes                           uint64
}

// Record is one PlacementRecord.
type Record struct {
	Cluster    UUID
	Closure    UUID
	Attempt    UUID
	Ordinal    uint64
	Previous   *Hash
	Controller Launch
	Type       uint8
	Phase      Phase
	Hold       Hold
	Reason     string
	Header     *Header
	Evidence   []Hash
}

// ErrCorrupt reports a record or log that violates the codec or log rules.
var ErrCorrupt = errors.New("handoff: corrupt placement record")

func compareHash(a, b Hash) int { return bytes.Compare(a[:], b[:]) }
func compareUUID(a, b UUID) int { return bytes.Compare(a[:], b[:]) }
