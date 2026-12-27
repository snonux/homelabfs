package record

import (
	"bytes"
	"crypto/sha256"
)

// EncodeClosureCheckpoint serializes a closure checkpoint manifest as an
// HFSNOBJ 3.0 object of kind 2. It checks only context-free field and set
// rules; it proves no authority, coverage, durability or referenced bytes.
func EncodeClosureCheckpoint(m ClosureCheckpoint) ([]byte, error) {
	b, err := closurePayload(m)
	if err != nil {
		return nil, err
	}
	return normalEnvelope("HFSNOBJ\x00", ClosureCheckpointObject, b)
}

// DecodeClosureCheckpoint accepts exactly one closure checkpoint object and
// rejects every other object kind (the authority is kind 1).
func DecodeClosureCheckpoint(data []byte) (ClosureCheckpoint, error) {
	var m ClosureCheckpoint
	kind, body, err := normalBody(data, "HFSNOBJ\x00")
	if err != nil {
		return m, err
	}
	if kind != ClosureCheckpointObject {
		return m, &Error{Unsupported, "normal object kind"}
	}
	if err := unmarshal(body, &m, false); err != nil {
		return ClosureCheckpoint{}, err
	}
	if err := validateClosureCheckpoint(m); err != nil {
		return ClosureCheckpoint{}, err
	}
	return m, nil
}

// ClosureCheckpointDigest returns D, the SHA-256 of the exact canonical
// payload (excluding the object envelope), like the authority hash.
func ClosureCheckpointDigest(m ClosureCheckpoint) (Hash, error) {
	b, err := closurePayload(m)
	if err != nil {
		return Hash{}, err
	}
	return sha256.Sum256(b), nil
}

func closurePayload(m ClosureCheckpoint) ([]byte, error) {
	b, err := marshal(m)
	if err != nil {
		return nil, err
	}
	if err := validateClosureCheckpoint(m); err != nil {
		return nil, err
	}
	return b, nil
}

// validateClosureCheckpoint checks the per-field and set rules of E6 that do
// not need the installed authority or other manifests: element shapes,
// sorted unique sets and ref kinds.
func validateClosureCheckpoint(m ClosureCheckpoint) error {
	if m.Promise != nil && m.Promise.Kind != NormalPromiseKind {
		return failure("closure promise kind")
	}
	// SN24: Decisions name typed transaction phase grants only. Their
	// meaning is checked by the closure verifier through VerifyJournalTxnGraph.
	for _, d := range m.Decisions {
		if !txnKind(d.Kind) {
			return failure("closure decision is not a transaction phase grant")
		}
	}
	if !validArtifact(m.Baseline) {
		return failure("closure baseline artifact")
	}
	checks := []struct {
		ok     bool
		detail string
	}{
		{closureSorted(m.Volumes, func(v VolumeCut) any { return v.Volume }), "closure volume set"},
		{closureSorted(m.Sources, func(s SourceCut) any { return s.Stream }), "closure source set"},
		{closureSorted(m.Slots, func(s SlotMapping) any { return s.Serial }), "closure slot set"},
		{closureSorted(m.Pins, func(p RetentionPin) any { return p }), "closure pin set"},
		{closureSorted(m.Archive, func(a ArchiveRef) any {
			return struct {
				Stream OriginStream
				Index  uint64
			}{a.Stream, a.FirstIndex}
		}), "closure archive set"},
		{allValid(m.Sources, validSourceCut), "closure source cut"},
		{allValid(m.Slots, validSlotMapping), "closure slot mapping"},
		{allValid(m.Archive, validArchiveRef), "closure archive ref"},
		{disjointArchive(m.Archive), "closure archive overlap"},
	}
	for _, c := range checks {
		if !c.ok {
			return failure(c.detail)
		}
	}
	return nil
}

// closureSorted requires strictly ascending canonical keys (no duplicates).
func closureSorted[T any](items []T, key func(T) any) bool {
	var previous []byte
	for i, item := range items {
		k, err := marshal(key(item))
		if err != nil || i > 0 && bytes.Compare(previous, k) >= 0 {
			return false
		}
		previous = k
	}
	return true
}

func allValid[T any](items []T, valid func(T) bool) bool {
	for _, item := range items {
		if !valid(item) {
			return false
		}
	}
	return true
}

func validSourceCut(s SourceCut) bool {
	if s.Anchor > s.Through+1 || (s.Last != nil) != (s.Through > 0) {
		return false
	}
	return s.Last == nil || s.Last.Stream == s.Stream && s.Last.Sequence == s.Through
}

func validSlotMapping(s SlotMapping) bool {
	return s.Selection.Kind == NormalSelectionKind && grantKind(s.Grant.Kind) && s.Fragment.Kind == NormalFragmentKind &&
		s.Choice.Kind == NormalChoiceKind && (s.Result == nil || s.Result.Kind == NormalResultKind)
}

func validArchiveRef(a ArchiveRef) bool {
	return a.FirstIndex <= a.LastIndex && a.First <= a.Last && validArtifact(a.Artifact)
}

// disjointArchive requires the ranges of one stream to be ascending and
// disjoint in both instance index and frame sequence (input already sorted).
func disjointArchive(archive []ArchiveRef) bool {
	for i := 1; i < len(archive); i++ {
		p, a := archive[i-1], archive[i]
		if p.Stream == a.Stream && (a.FirstIndex <= p.LastIndex || a.First <= p.Last) {
			return false
		}
	}
	return true
}

func validArtifact(a ArtifactRef) bool {
	if a.ChunkSize != ClosureChunkSize || len(a.Name) < 1 || len(a.Name) > 64 {
		return false
	}
	for _, c := range []byte(a.Name) {
		// Names are [a-z0-9-] only (Normal-format.md closure checkpoint object).
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}
