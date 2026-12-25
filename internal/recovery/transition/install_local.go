package transition

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// LocalAuthorizer is a node's incarnation authorizer; *authz.Authorizer
// implements it. Install refuses an authority the node's promise floor closes
// (RC07), so a successful Install shows the node's durable promise matches.
type LocalAuthorizer interface {
	Install(record.NormalAuthority) error
	ExpectIncarnation(record.Launch) error
}

// ReplacedSeeder is a replaced A's fresh sequencer; *sequencer.Machine
// implements it.
type ReplacedSeeder interface {
	SeedReplacedA(predecessors []record.NormalAuthority, sources []record.SourceCoverage) error
}

// Truster is a replaced A's verifier bound to the successor authority;
// *verify.Verifier implements it.
type Truster interface {
	Trust(record.SelectedRef) error
}

// Roles is one node's local replication state that I3 installs. Sequencer
// and Verifier are required only at the successor A when A was replaced.
type Roles struct {
	Local     record.Launch
	Authz     LocalAuthorizer
	Sequencer ReplacedSeeder
	Verifier  Truster
}

// InstallLocal is the I3 participant side at one node of the new S. The
// installation must name this node's exact launch (a restarted node, for
// example one back with a shorter disk and a new UUID, is a new incarnation
// and is refused before anything is installed). It installs the successor
// authority, then calls authz.ExpectIncarnation for every other expected
// launch outside A and B. At the successor A, when A was replaced (no
// predecessor names its launch as sequencer), it seeds the fresh sequencer
// with the recovery's origin coverage and re-seeds the verifier's trusted
// cut, which exists only when the successor already selected slots (a fresh
// successor starts at serial 1 with none; a predecessor's cut is refused).
// It returns the acknowledgement digest. A retry repeats the same calls,
// which are idempotent for the same installation: authz.Install of the same
// authority only drops session bindings again, ExpectIncarnation of the same
// launch keeps it, and sequencer.SeedReplacedA accepts an identical re-seed
// while the Machine holds nothing else (tested with a real Machine).
func InstallLocal(r Roles, inst Installation) (record.Hash, error) {
	if r.Authz == nil || !slices.Contains(inst.Expected, r.Local) {
		return record.Hash{}, fmt.Errorf("%w: installation does not name launch %v", ErrInstallLocal, r.Local)
	}
	a := inst.Authority
	if err := r.Authz.Install(a); err != nil { // by its name: one that passes by itself is tried again
		return record.Hash{}, fmt.Errorf("%w: %w", ErrInstallLocal, err)
	}
	for _, l := range inst.Expected {
		if l.Node == r.Local.Node || l.Node == a.Sequencer.Node || l.Node == a.OwnerPartner.Node {
			continue
		}
		if err := r.Authz.ExpectIncarnation(l); err != nil {
			return record.Hash{}, fmt.Errorf("%w: %v", ErrInstallLocal, err)
		}
	}
	if r.Local == a.Sequencer && replaced(a, inst.Predecessors) {
		if err := seedReplaced(r, inst); err != nil {
			return record.Hash{}, err
		}
	}
	return InstallationDigest(inst)
}

func replaced(a record.NormalAuthority, preds []record.NormalAuthority) bool {
	for _, p := range preds {
		if p.Sequencer == a.Sequencer {
			return false
		}
	}
	return true
}

// seedReplaced re-seeds a replaced A: sequencer coverage, then the trusted
// cut of the successor authority if any.
func seedReplaced(r Roles, inst Installation) error {
	if r.Sequencer == nil || r.Verifier == nil {
		return fmt.Errorf("%w: replaced A without sequencer or verifier", ErrInstallLocal)
	}
	if err := r.Sequencer.SeedReplacedA(inst.Predecessors, inst.Sources); err != nil {
		return fmt.Errorf("%w: %v", ErrInstallLocal, err)
	}
	if inst.Trusted == nil {
		return nil
	}
	h, err := record.NormalAuthorityHash(inst.Authority)
	if err != nil || inst.Trusted.Slot.Authority != h {
		return fmt.Errorf("%w: trusted cut not of the successor authority", ErrInstallLocal)
	}
	if err := r.Verifier.Trust(*inst.Trusted); err != nil {
		return fmt.Errorf("%w: %v", ErrInstallLocal, err)
	}
	return nil
}

// InstallationDigest binds every field of an installation; the participant
// returns it and the controller checks it (I3 evidence). An authority or
// promise that does not encode is an error, never a zero hash.
func InstallationDigest(inst Installation) (record.Hash, error) {
	b := append([]byte("hfs-rc12-install\x00"), inst.Attempt[:]...)
	for _, a := range append([]record.NormalAuthority{inst.Authority}, inst.Predecessors...) {
		h, err := record.NormalAuthorityHash(a)
		if err != nil {
			return record.Hash{}, fmt.Errorf("%w: installation authority: %v", ErrInstallLocal, err)
		}
		b = append(b, h[:]...)
	}
	p, err := record.EncodeTransitionPromise(inst.Promise)
	if err != nil {
		return record.Hash{}, fmt.Errorf("%w: installation promise: %v", ErrInstallLocal, err)
	}
	b = appendBytes(b, p)
	for _, ref := range sortedRefs(inst.Manifests) {
		b = append(b, encodeRef(ref)...)
	}
	launches := slices.Clone(inst.Expected)
	slices.SortFunc(launches, func(x, y record.Launch) int { return bytes.Compare(launchBytes(x), launchBytes(y)) })
	for _, l := range launches {
		b = append(b, launchBytes(l)...)
	}
	for _, s := range inst.Sources {
		b = append(append(b, encodeRef(s.Last)...), launchBytes(s.Holder)...)
		b = binary.BigEndian.AppendUint64(b, s.Through)
	}
	b = appendPresent(b, inst.Trusted != nil)
	if t := inst.Trusted; t != nil {
		b = append(append(b, t.Slot.Authority[:]...), encodeRef(t.Certificate)...)
		b = binary.BigEndian.AppendUint64(append(b, launchBytes(t.Slot.Sequencer)...), t.Slot.Serial)
	}
	return sha256.Sum256(b), nil
}
