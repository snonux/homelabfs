package barrier

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Records is where a Machine keeps the kind 24-26 records of its closure. In
// the daemon they are frames of A's origin stream with a copy on B
// (internal/snapshot/book). A Records belongs to one install of an authority
// and is not safe for concurrent use.
type Records interface {
	// Entries returns every known record: those of all earlier sequencers of
	// the closure and those appended. The order means nothing.
	Entries() []Entry
	// Append makes one record durable on A and returns its ref.
	Append(ctx context.Context, creator record.Launch, kind uint16, body []byte) (record.NormalRef, error)
	// Settle returns nil once B durably holds every known record. The Machine
	// calls it before every effect of a barrier. After ErrUncertain or
	// ErrRefused it fails.
	Settle(ctx context.Context) error
	// Decide returns nil once B and then A durably hold the terminal payload
	// end as the decision of this authority for its set. B records it only
	// while it has not promised the authority away, and one per set. A set
	// that was decided before is decided only the same way again. An error
	// leaves open whether B holds it. Asking again with the same end is
	// harmless.
	Decide(ctx context.Context, end []byte) error
	// Decided returns the terminal payload the latest sequencer decided for
	// set, as far as A and B know, or nil. It is no end until this sequencer
	// decided it too.
	Decided(set record.UUID) []byte
	// DecideRelease is Decide for the kind 26 payload release. A set has two
	// places for one: REPLACE or DISCARD, and RETIRE. Each is decided by itself.
	DecideRelease(ctx context.Context, release []byte) error
	// DecidedRelease is Decided for one of the two places of set.
	DecidedRelease(set record.UUID, retire bool) []byte
}

var _ Records = (*Log)(nil)

// Settle returns nil: a Log alone has no partner. The daemon does not run a
// Machine over one.
func (l *Log) Settle(context.Context) error { return nil }

// Decide returns nil: nothing can supersede the only holder of the records.
func (l *Log) Decide(context.Context, []byte) error { return nil }

// Decided returns nil: Decide records nothing.
func (l *Log) Decided(record.UUID) []byte { return nil }

// DecideRelease returns nil, like Decide.
func (l *Log) DecideRelease(context.Context, []byte) error { return nil }

// DecidedRelease returns nil, like Decided.
func (l *Log) DecidedRelease(record.UUID, bool) []byte { return nil }

// ErrUncertain marks an error of a Records after a write to A's own stream
// that may or may not be durable. It decides and appends nothing any more; the
// next install of a new epoch finds out. Admission stays closed until then.
var ErrUncertain = errors.New("barrier: a record may or may not be durable in A's stream (admission stays closed until an authority with a new epoch is installed)")

// ErrRefused marks an error of a Records whose record A's own stream refused for
// want of room. Nothing was written and the stream goes on, but this Records
// ends like after ErrUncertain, only until the next install. Admission is as the
// refusal found it: open before the gate closed, else closed.
var ErrRefused = errors.New("barrier: A's stream has no room for a record, nothing was written (no barrier works, and admission stays closed if it was, until the next install; that needs room, from a trim or in the new stream of a new epoch)")

// ErrNoSetRoom marks an error of a Records whose REQUESTED A's own stream refused
// for want of room for the whole set. Nothing was written or changed, admission
// stays open, and this Records goes on: a DISCARD or RETIRE of an earlier set
// may be what makes room.
var ErrNoSetRoom = errors.New("barrier: A's stream has no room for the records of a whole set, nothing was written")

// errPartner marks a step that waits for B: the records are durable on A.
var errPartner = errors.New("barrier: B has not confirmed")

// ownStream reports whether err is about A's own stream, and lasts at least
// until the next install.
func ownStream(err error) bool { return errors.Is(err, ErrUncertain) || errors.Is(err, ErrRefused) }

// partner marks an error of Settle or Decide as B's, unless it is A's own.
func partner(err error) error {
	if ownStream(err) {
		return err
	}
	return fmt.Errorf("%w: %w", errPartner, err)
}
