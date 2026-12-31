// Package compat negotiates one wire family and version per transport session
// under docs/spec/Versioning.md (EM07, rule G7): exact match only, no
// highest-common choice, no downgrade, no unknown feature, no fallback. It is a
// dependency of the optional Endpoint version gate. The default
// 1.0 greeting is unchanged.
package compat

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
)

// Family is the wire family a dialer's first HELLO selects. Its number is the
// HFST envelope protocol major of that family (Versioning rule 2).
type Family uint8

const (
	// FamilyLegacy is the live 1.0 greeting (journal 1.0, surface S10).
	FamilyLegacy Family = 1
	// FamilyEmergency is the HFSWIRE2 Hello (2.0 or 2.1, surface S13).
	FamilyEmergency Family = 2
	// FamilyNormal is the normal3 HFSNCAP descriptor (surfaces S11/S12).
	FamilyNormal Family = 3
)

// Descriptor is the version part of one side's HELLO. For FamilyNormal the
// four HFSNCAP components are all Major; Minor is 0. For FamilyLegacy Major
// and Minor are the greeting's journal version and Features is 0.
type Descriptor struct {
	Family       Family
	Major, Minor uint16
	Features     uint64
}

// supported lists every descriptor this build can bind. Emergency 2.0 has
// feature 1 (emergency-2); 2.1 has features 3 (adds normal3-composition,
// Emergency-format D1). Normal3 has features 1 (records), 3 (records plus
// tag 22 control, Normal-format "Transport and observation seams") 7 (its
// transaction kinds too), 15 (those of the one order too), 67 (the
// base runtime plus M1 frontend forwarding), or 79 (that and the one order).
var supported = map[Descriptor]bool{
	{FamilyLegacy, 1, 0, 0}:    true,
	{FamilyEmergency, 2, 0, 1}: true,
	{FamilyEmergency, 2, 1, 3}: true,
	{FamilyNormal, 3, 0, 1}:    true,
	{FamilyNormal, 3, 0, 3}:    true,
	{FamilyNormal, 3, 0, 7}:    true,
	{FamilyNormal, 3, 0, 15}:   true,
	{FamilyNormal, 3, 0, 67}:   true,
	{FamilyNormal, 3, 0, 79}:   true,
}

// knownFeatures is the union of feature bits each family defines.
var knownFeatures = map[Family]uint64{FamilyLegacy: 0, FamilyEmergency: 3, FamilyNormal: 15 | 64}

// Supported reports whether d is one exact descriptor this build binds.
func Supported(d Descriptor) bool { return supported[d] }

// Outcome is the Versioning "Refusal outcomes" classification.
type Outcome uint8

const (
	OutcomeSupported Outcome = iota + 1
	OutcomeUnsupportedVersion
	OutcomeForeign
	OutcomeCorrupt
)

// Reason says why a peer descriptor was refused.
type Reason uint8

const (
	// Disjoint: the peer speaks another family (or an unknown one).
	Disjoint Reason = iota + 1
	// UnknownMajor: same family, a major this family does not define.
	UnknownMajor
	// UnknownFeature: a feature bit the family does not define.
	UnknownFeature
	// Downgrade: the peer offers an older minor than the local unit's.
	Downgrade
	// NewerMinor: the peer offers a minor this build does not read.
	NewerMinor
	// FeatureMismatch: known features that differ from the local set.
	FeatureMismatch
	// Malformed: the descriptor bytes are not a descriptor of the family.
	Malformed
)

var reasonNames = map[Reason]string{
	Disjoint: "disjoint family", UnknownMajor: "unknown major", UnknownFeature: "unknown feature",
	Downgrade: "downgrade", NewerMinor: "newer minor", FeatureMismatch: "feature mismatch", Malformed: "malformed descriptor",
}

func (r Reason) String() string { return reasonNames[r] }

// Refusal is a classified negotiation failure. It names both descriptors so
// the reading side can record the found version (Versioning rule 4).
type Refusal struct {
	Reason      Reason
	Local, Peer Descriptor
}

func (r *Refusal) Error() string {
	return fmt.Sprintf("capability refused: %v (local %d:%d.%d/%d, peer %d:%d.%d/%d)", r.Reason,
		r.Local.Family, r.Local.Major, r.Local.Minor, r.Local.Features,
		r.Peer.Family, r.Peer.Major, r.Peer.Minor, r.Peer.Features)
}

// Outcome is CORRUPT for malformed bytes and UNSUPPORTED_VERSION otherwise.
func (r *Refusal) Outcome() Outcome {
	if r.Reason == Malformed {
		return OutcomeCorrupt
	}
	return OutcomeUnsupportedVersion
}

// Intersect returns the exact intersection of the local and peer descriptors.
// Because Versioning rule 3 forbids dropping a minor or feature, the
// intersection exists only when both are equal, and then it is the local
// descriptor. Every other pair is a *Refusal. An unsupported local descriptor
// is a configuration error, not a refusal.
func Intersect(local, peer Descriptor) (Descriptor, error) {
	if !supported[local] {
		return Descriptor{}, fmt.Errorf("unsupported local descriptor %+v", local)
	}
	refuse := func(r Reason) (Descriptor, error) { return Descriptor{}, &Refusal{r, local, peer} }
	switch {
	case peer.Family != local.Family:
		return refuse(Disjoint)
	case peer.Major != local.Major:
		return refuse(UnknownMajor)
	case peer.Features&^knownFeatures[local.Family] != 0:
		return refuse(UnknownFeature)
	case peer.Minor < local.Minor:
		return refuse(Downgrade)
	case peer.Minor > local.Minor:
		return refuse(NewerMinor)
	case peer.Features != local.Features:
		return refuse(FeatureMismatch)
	}
	return local, nil
}

const (
	legacySize    = 4
	normalSize    = 24
	emergencySize = 20
	normalMagic   = "HFSNCAP\x00"
	wireMagic     = "HFSWIRE2"
)

// Encode returns the exact descriptor bytes of a supported descriptor: the
// legacy greeting's leading journal major||minor (4 bytes), the whole 24-byte
// HFSNCAP, or the 20-byte HFSWIRE2 Hello prefix magic||major||minor||features.
func Encode(d Descriptor) ([]byte, error) {
	if !supported[d] {
		return nil, fmt.Errorf("unsupported descriptor %+v", d)
	}
	var b []byte
	switch d.Family {
	case FamilyLegacy:
		b = binary.BigEndian.AppendUint16(nil, d.Major)
	case FamilyNormal:
		b = []byte(normalMagic)
		for range 4 {
			b = binary.BigEndian.AppendUint16(b, d.Major)
		}
		return binary.BigEndian.AppendUint64(b, d.Features), nil
	case FamilyEmergency:
		b = binary.BigEndian.AppendUint16([]byte(wireMagic), d.Major)
	}
	b = binary.BigEndian.AppendUint16(b, d.Minor)
	if d.Family == FamilyEmergency {
		b = binary.BigEndian.AppendUint64(b, d.Features)
	}
	return b, nil
}

// Parse reads descriptor bytes in the family the session already selected.
// It accepts any well-formed version so a refusal can name it; only Intersect
// decides support. Bytes of another family are Malformed, never reinterpreted.
func Parse(f Family, b []byte) (Descriptor, error) {
	bad := &Refusal{Reason: Malformed, Peer: Descriptor{Family: f}}
	switch f {
	case FamilyLegacy:
		if len(b) != legacySize {
			return Descriptor{}, bad
		}
		return Descriptor{f, binary.BigEndian.Uint16(b), binary.BigEndian.Uint16(b[2:]), 0}, nil
	case FamilyNormal:
		if len(b) != normalSize || !bytes.Equal(b[:8], []byte(normalMagic)) {
			return Descriptor{}, bad
		}
		major := binary.BigEndian.Uint16(b[8:])
		for i := 10; i < 16; i += 2 {
			if binary.BigEndian.Uint16(b[i:]) != major {
				return Descriptor{}, bad // components that disagree name no version
			}
		}
		return Descriptor{f, major, 0, binary.BigEndian.Uint64(b[16:])}, nil
	case FamilyEmergency:
		if len(b) != emergencySize || !bytes.Equal(b[:8], []byte(wireMagic)) {
			return Descriptor{}, bad
		}
		return Descriptor{f, binary.BigEndian.Uint16(b[8:]), binary.BigEndian.Uint16(b[10:]), binary.BigEndian.Uint64(b[12:])}, nil
	}
	return Descriptor{}, bad
}

// Binding errors. A refused binding leaves every earlier binding unchanged.
var (
	ErrRebind           = errors.New("session already bound to another capability or peer")
	ErrStaleIncarnation = errors.New("peer incarnation was replaced")
	ErrBindingLimit     = errors.New("capability binding limit reached")
	ErrIdentity         = errors.New("incomplete peer identity or session")
)
