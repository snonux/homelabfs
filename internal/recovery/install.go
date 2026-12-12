package recovery

import (
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// ErrInstall reports a refused successor installation; nothing changed.
var ErrInstall = errors.New("recovery: successor installation refused")

// Expecter is A's incarnation installer. *authz.Authorizer implements it;
// ExpectIncarnation is the only way a changed incarnation becomes acceptable.
type Expecter interface {
	ExpectIncarnation(record.Launch) error
	Expected(record.UUID) (record.Launch, bool)
}

// Install installs the successor at A explicitly, after every seal of the
// attempt is durable in A's stream. The seals must name one successor,
// attempt and exclusion, and attestation must be the exact exclusion
// attestation they name. A's currently expected incarnation of the node must
// be one of the sealed old launches, the attested previous lifetime (a
// successor that crashed before appending its report wrote nothing and needs
// no seal of its own: Takeover.md, worked example variant), or already the
// successor (a retry). The successor is never inferred from arrival order or
// from a session.
func Install(a Expecter, seals []record.LifetimeSeal, attestation []byte, durable bool) error {
	if !durable {
		return fmt.Errorf("%w: seal not durable at A", ErrInstall)
	}
	if len(seals) == 0 {
		return fmt.Errorf("%w: no seal", ErrInstall)
	}
	att, err := segment.DecodeExclusionAttestation(attestation)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInstall, err)
	}
	exclusion, err := segment.ExclusionAttestationHash(att)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInstall, err)
	}
	successor, attempt := seals[0].Successor, seals[0].Attempt
	allowed := map[record.Launch]bool{successor: true, att.Old: true}
	for _, s := range seals {
		if s.Successor != successor || s.Attempt != attempt || s.Exclusion != exclusion || s.Old.Node != successor.Node || s.Old == successor {
			return fmt.Errorf("%w: seals disagree on successor, attempt or exclusion", ErrInstall)
		}
		allowed[s.Old] = true
	}
	if att.Successor != successor {
		return fmt.Errorf("%w: attestation names another successor", ErrInstall)
	}
	if cur, ok := a.Expected(successor.Node); !ok || !allowed[cur] {
		return fmt.Errorf("%w: another lifetime is installed", ErrInstall)
	}
	if err := a.ExpectIncarnation(successor); err != nil {
		return fmt.Errorf("%w: %v", ErrInstall, err)
	}
	return nil
}

// Coverage is the durable coverage of a continued stream under its successor
// holder: the prefix through last, which the successor verified and then
// extended with its reports and choices. A seeds the sequencer's barrier
// coverage with it (sequencer coverage is otherwise recorded only since that
// Machine started), so later barriers name the current holder.
func Coverage(holder record.Launch, last record.NormalRef) record.SourceCoverage {
	return record.SourceCoverage{Stream: last.Stream, Holder: holder, Through: last.Sequence, Last: last}
}
