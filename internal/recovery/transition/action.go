package transition

import (
	"context"
	"errors"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Request is one step's identical request. Its idempotency key is (Attempt,
// Step.Code, Instance): a retry after a crash or a lost reply sends the same
// key, never a new one, so a participant answers it from persisted state. Only C3 may
// follow a broker's UNKNOWN with a new request, for which it writes a further INTENT (ByteSender).
type Request struct {
	Attempt  record.UUID
	Header   AttemptHeader
	Step     Step
	Instance *record.UUID
}

// Outcome is an action's answer. Exactly one of these applies: Superseded
// ends the attempt; a Hold other than Running keeps the step open with
// Reason; otherwise Evidence is the step's COMPLETE evidence, which the
// controller still checks against the step's classes and re-verifies.
// Members is the discovered closure for D1 and D5. Source and BytesRemaining
// feed the status only; they are observations, never authority.
type Outcome struct {
	Evidence       []Evidence
	Members        []record.UUID
	Hold           Hold
	Reason         string
	Superseded     bool
	Source         *record.Launch
	BytesRemaining *uint64
}

// Action is the shared contract of every phase action.
//
// Participants returns the required instances of a per-participant step (it
// is not asked for central steps). Perform runs, or idempotently resends, the
// side effect of one request; after an uncertain outcome it queries actual
// state by the idempotency key and never assumes rollback. Verify re-reads
// the bytes behind recorded evidence and re-verifies them; it has no side
// effect. A digest whose bytes cannot be found is not verified.
type Action interface {
	Participants(ctx context.Context, r Request) ([]record.UUID, error)
	Perform(ctx context.Context, r Request) (Outcome, error)
	Verify(ctx context.Context, r Request, evidence []Evidence) (bool, error)
}

// IntentGuard is optionally implemented by an Action. The controller asks it
// immediately before it writes the first INTENT of a step instance, and never
// again for that instance. ends ends the attempt as superseded and no INTENT
// is written; an error leaves the log as it is. It is for an attempt that may
// still end by itself before a step, and not once that step has begun.
type IntentGuard interface {
	BeforeIntent(ctx context.Context, r Request) (ends bool, err error)
}

// Orderer is optionally implemented by an Action with a step whose instances have an order of their own: at V1 the partner serves before
// the sequencer. Every other step takes its participants by their IDs.
type Orderer interface {
	// InOrder: the instances of the step begin in the order that Participants gives, which has to be the same each time.
	InOrder(Step) bool
}

// ErrBytes: the bytes of a step that sends stored bytes are missing, or they are other ones than its
// INTENT names. The attempt is QUARANTINED: built again, a promise can differ at equal counters.
var ErrBytes = errors.New("transition: the stored bytes of the step are missing or other ones")

// ByteSender is optionally implemented by an Action with steps that send bytes which have to be
// the same for ever (docs/spec/Takeover/08-rc01-close-and-notes.md, "Bytes first"). StoredBytes gives
// the SHA-256 of each, rising, and none for any other step. The bytes are synced when it returns; it
// builds them only if none were ever named in an INTENT, else it says ErrBytes. The controller asks
// before the first INTENT, which carries the digests, and before each repeat, which has to have the same. At C3 alone
// there may be more of them later, as whether a guest has to be stopped is only known once the broker was asked, and as
// a new request may follow UNKNOWN. The controller then writes a further INTENT with all of them before it goes on, so
// what C3 has just stored it sends in a later Perform. One that an INTENT named and that is gone is ErrBytes there too.
type ByteSender interface {
	StoredBytes(ctx context.Context, r Request) ([]record.Hash, error)
}

// Discoverer runs D1–D5: closure discovery, the closure reservation, gates,
// RAM preservation and the recheck under the reservation.
type Discoverer interface{ Action }

// Closer runs C1–C4: promises, rights close, domain close, close verification.
type Closer interface{ Action }

// Surveyor runs S1–S5: close reports, forwarded reports, exclusion,
// equivalents and survey closure.
type Surveyor interface{ Action }

// Selector runs L1–L2: the issued-grant frontier and slot resolution (RC11).
type Selector interface{ Action }

// Materializer runs M1–M4: pair choice, durable writes at A and B, verify.
type Materializer interface{ Action }

// Installer runs I1–I5 and V1: successor authority, manifest, participants,
// activation, barriers and opening service.
type Installer interface{ Action }
