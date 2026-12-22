package barrier

import (
	"context"
	"errors"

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
	// calls it before every effect of a barrier.
	Settle(ctx context.Context) error
	// Permit returns nil once B durably holds the RELEASED payload body as
	// permitted. B records it only while it has not promised the authority
	// away, and an install at B comes after it or prevents it. So the next
	// sequencer finds either the permit or no RELEASED record at all. An
	// error leaves open whether B holds it. Asking again is harmless.
	Permit(ctx context.Context, released []byte) error
	// Permitted returns the RELEASED payload B permitted for set, or nil.
	Permitted(set record.UUID) []byte
	// PermitRelease is Permit for a kind 26 payload. B also refuses one that
	// contradicts what it knows of the set.
	PermitRelease(ctx context.Context, release []byte) error
	// PermittedReleases returns every kind 26 payload permitted for set, those
	// whose record exists included.
	PermittedReleases(set record.UUID) [][]byte
}

var _ Records = (*Log)(nil)

// Settle returns nil: a Log alone has no partner. The daemon does not run a
// Machine over one.
func (l *Log) Settle(context.Context) error { return nil }

// Permit returns nil: nothing can supersede the only holder of the records.
func (l *Log) Permit(context.Context, []byte) error { return nil }

// Permitted returns nil: Permit records nothing.
func (l *Log) Permitted(record.UUID) []byte { return nil }

// PermitRelease returns nil, as Permit does.
func (l *Log) PermitRelease(context.Context, []byte) error { return nil }

// PermittedReleases returns nil: PermitRelease records nothing.
func (l *Log) PermittedReleases(record.UUID) [][]byte { return nil }

// errPartner marks a step that waits for B: the records are durable on A.
var errPartner = errors.New("barrier: B has not confirmed")
