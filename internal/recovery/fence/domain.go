package fence

import (
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Kind is one of the four domain rows of P6.
type Kind uint8

const (
	// SequencerGate is the old A's grant gate.
	SequencerGate Kind = iota + 1
	// OriginChoice is one origin's choice right in an old S.
	OriginChoice
	// PartnerMemory is one used B incarnation's memory right.
	PartnerMemory
	// View is one reader/cache view domain (FUSE mount, 9p session, other
	// frontend view).
	View
)

var kindNames = map[Kind]string{SequencerGate: "sequencer-gate", OriginChoice: "origin-choice", PartnerMemory: "partner-memory", View: "view"}

func (k Kind) String() string {
	if s, ok := kindNames[k]; ok {
		return s
	}
	return fmt.Sprintf("kind(%d)", uint8(k))
}

// Key names one inventory domain: its kind, the exact launch that holds it
// under the predecessor, the view (View domains only) and the predecessor
// authority it is closed for.
type Key struct {
	Kind        Kind
	Launch      record.Launch
	View        record.UUID
	Predecessor record.Hash
}

func (k Key) String() string {
	return fmt.Sprintf("%s/%s/%s", k.Kind, k.Launch.Node, k.View)
}

// Valid reports whether k names a domain: a view exactly for the View kind.
func (k Key) Valid() bool { return Domain{Key: k}.valid() }

// Domain is one inventory entry. Mounted marks a view domain whose frontend
// holds a mounted cache: until G-08 defines its barrier it cannot close
// cooperatively.
type Domain struct {
	Key
	Mounted bool
}

func (d Domain) valid() bool {
	if d.Kind < SequencerGate || d.Kind > View || !d.Launch.Node.Valid() || !d.Launch.Incarnation.Valid() || d.Predecessor == (record.Hash{}) {
		return false
	}
	if d.Kind == View {
		return d.View.Valid()
	}
	return d.View == (record.UUID{}) && !d.Mounted
}

// Errors of the close machine and the gate.
var (
	// ErrInvalid: malformed input.
	ErrInvalid = errors.New("fence: invalid input")
	// ErrG08: a mounted cache domain cannot close cooperatively and nothing
	// may be published into it until gap G-08 is decided.
	ErrG08 = errors.New("fence: mounted cache domains wait for G-08")
	// ErrNotPositive: the evidence is not a positive close of this domain.
	ErrNotPositive = errors.New("fence: not positive close evidence")
	// ErrRediscover: a participant's floor is above the attempt.
	ErrRediscover = errors.New("fence: attempt superseded, rediscover")
	// ErrQuarantine: a participant holds different promise bytes at the
	// same counters.
	ErrQuarantine = errors.New("fence: conflicting promise, quarantine")
	// ErrGated: the serving gate refuses admission or completion.
	ErrGated = errors.New("fence: serving gate closed")
	// ErrFailed: a durable record could not be written; the object refuses
	// everything. A gate rebuilt over the same log derives its state from
	// the durable records, so a rebuild never reopens an unresolved request.
	ErrFailed = errors.New("fence: record write failed")
)

// CheckPublication refuses publication into a mounted cache domain (G-08).
// Empty (unmounted) view domains and the other kinds are not refused here.
func CheckPublication(d Domain) error {
	if d.Kind == View && d.Mounted {
		return fmt.Errorf("%w: publication into %s", ErrG08, d.Key)
	}
	return nil
}

// Attestation is a physical fence attestation of one execution domain: the
// exact launch that was stopped and the views its coverage encloses. Ref
// names the verified attestation bytes.
type Attestation struct {
	Ref    record.Hash
	Launch record.Launch
	Views  []record.UUID
}

// Covers reports whether the attestation's coverage encloses domain k. It
// never covers another launch of the same node.
func (a Attestation) Covers(k Key) bool {
	if a.Launch != k.Launch {
		return false
	}
	return k.Kind != View || slices.Contains(a.Views, k.View)
}

// Verifier checks an attestation as the native policy does (signature, guard
// continuity, coverage of the exact launch and views). Only a nil answer
// makes it an input to the close machine.
type Verifier interface {
	Verify(Attestation) error
}
