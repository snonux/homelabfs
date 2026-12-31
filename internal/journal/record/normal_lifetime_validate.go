package record

import (
	"math"
)

// normalMinor is the only minor version a frame of this magic and kind may
// carry: 1 for the HFSNREC lifetime and transition kinds, 2 for the loss and
// RC05 kinds, 3 for the EM20 placement kinds 28/29 and the transaction
// kinds 40-53, 8 for what a partner kept (34), 9 for the journals of a lost sequencer (35), 0 for everything else.
func normalMinor(magic string, kind uint16) uint16 {
	if magic == "HFSNREC\x00" && (kind == NormalLifetimeReportKind || kind == NormalLifetimeSealKind || transitionKind(kind)) {
		return normalLifetimeMinor
	}
	if magic == "HFSNREC\x00" && (kind == NormalLossRecoveryKind || kind == NormalSourceReleaseKind || kind == NormalReplicaPolicyKind) {
		return normalRetentionMinor
	}
	if magic == "HFSNREC\x00" && placementKind(kind) {
		return normalPlacementMinor
	}
	if magic == "HFSNREC\x00" && snapshotKind(kind) {
		return normalSnapshotMinor
	}
	if magic == "HFSNREC\x00" && txnKind(kind) {
		return normalTxnMinor
	}
	if magic == "HFSNREC\x00" && kind == NormalPartnerKeptKind {
		return normalKeptMinor
	}
	if magic == "HFSNREC\x00" && kind == NormalSequencerJournalsKind {
		return normalJournalsMinor
	}
	return 0
}

// decodeFloored reads a report and the floor behind it, which has a fixed size.
func decodeFloored(body []byte) (any, error) {
	var p LifetimeReport
	at := max(len(body)-ReportFloorSize, 0)
	floor, err := DecodeReportFloor(body[at:])
	if err != nil {
		return nil, err
	}
	if err := unmarshal(body[:at], &p, false); err != nil {
		return nil, err
	}
	p.Floor = &floor
	return p, validateLifetimeReport(p)
}

func knownMinor(magic string, kind, minor uint16) bool {
	return minor == normalMinor(magic, kind) || magic == "HFSNREC\x00" &&
		(kind == NormalLifetimeReportKind && minor == normalFloorMinor || kind == NormalCloseKind && minor == normalCutsMinor)
}

// validateLifetimeReport checks the context-free report rules: one node, two
// distinct launches, Last exactly at VerifiedThrough, Torn exactly one past it,
// and listed refs that are Old's frames of their kind within the verified prefix,
// all in a single stream.
func validateLifetimeReport(v LifetimeReport) error {
	// For a record, VerifiedThrough == MaxUint64 is also rejected by the
	// context rule Sequence == VerifiedThrough+1; the guard keeps the payload
	// rule free of wraparound on its own.
	valid := v.Successor.Node == v.Old.Node && v.Successor != v.Old && v.VerifiedThrough < math.MaxUint64
	valid = valid && (v.Last != nil) == (v.VerifiedThrough > 0)
	var stream *OriginStream
	same := func(s OriginStream) bool {
		if stream == nil {
			stream = &s
		}
		return *stream == s
	}
	if v.Last != nil {
		valid = valid && v.Last.Sequence == v.VerifiedThrough && same(v.Last.Stream)
	}
	if v.Torn != nil {
		valid = valid && v.Torn.Sequence == v.VerifiedThrough+1 && same(v.Torn.Stream)
	}
	for kind, refs := range map[uint16][]NormalRef{NormalFragmentKind: v.Fragments, NormalChoiceKind: v.Choices, NormalResultKind: v.Results} {
		for _, ref := range refs {
			valid = valid && ref.Kind == kind && ref.Creator == v.Old && ref.Sequence > v.Floor.At() && ref.Sequence <= v.VerifiedThrough && same(ref.Stream)
		}
	}
	if f := v.Floor; f != nil {
		valid = valid && f.Through < v.VerifiedThrough && f.Last.Sequence == f.Through && same(f.Last.Stream) && f.Last.Creator.Node == v.Old.Node
	}
	if !valid {
		return failure("normal lifetime report launch/prefix/ref invariant")
	}
	return nil
}

// validateLifetimeSeal checks the context-free seal rules. Torn entries are
// matched to a listed report by stream and sequence here; equality with that
// report's bytes is a graph rule.
func validateLifetimeSeal(v LifetimeSeal) error {
	valid := v.Successor.Node == v.Old.Node && v.Successor != v.Old
	valid = valid && refKinds(v.Grants, NormalGrantKind) && refKinds(v.Unresolved, NormalGrantKind)
	valid = valid && refKinds(v.Retained, NormalAcceptanceKind) && refKinds(v.Reports, NormalLifetimeReportKind)
	if v.State == 1 {
		valid = valid && len(v.Grants)+len(v.Unresolved)+len(v.Retained) == 0
	}
	for _, ref := range v.Unresolved {
		valid = valid && containsRef(v.Grants, ref)
	}
	reports := make(map[OriginStream]uint64, len(v.Reports))
	for _, ref := range v.Reports {
		_, twice := reports[ref.Stream]
		valid = valid && ref.Creator == v.Successor && !twice
		reports[ref.Stream] = ref.Sequence
	}
	for _, torn := range v.Torn {
		sequence, ok := reports[torn.Stream]
		valid = valid && ok && sequence == torn.Sequence
	}
	if !valid {
		return failure("normal lifetime seal launch/state/ref invariant")
	}
	return nil
}

// lifetimeContext binds a lifetime record to its own creator header: a report
// is the successor's frame at VerifiedThrough+1 of the stream it describes; a
// seal is written by a node other than the sealed one.
func lifetimeContext(r NormalRecord) error {
	valid := true
	switch p := r.Payload.(type) {
	case LifetimeReport:
		valid = r.Creator == p.Successor && r.Sequence == p.VerifiedThrough+1
		if p.Last != nil {
			valid = valid && p.Last.Stream == r.Stream
		}
		if p.Torn != nil {
			valid = valid && p.Torn.Stream == r.Stream
		}
		if p.Floor != nil {
			valid = valid && p.Floor.Last.Stream == r.Stream
		}
		for _, refs := range [][]NormalRef{p.Fragments, p.Choices, p.Results} {
			for _, ref := range refs {
				valid = valid && ref.Stream == r.Stream
			}
		}
	case LifetimeSeal:
		valid = r.Creator.Node != p.Old.Node
	}
	if !valid {
		return failure("normal lifetime record creator/stream binding")
	}
	return nil
}

func containsRef(refs []NormalRef, ref NormalRef) bool {
	for _, candidate := range refs {
		if candidate == ref {
			return true
		}
	}
	return false
}

// ReportFloorSize is the exact encoded size of a ReportFloor: slot, place, reference, digest.
const ReportFloorSize = 8 + 8 + NormalRefSize + 32

// EncodeReportFloor returns the bytes of a valid floor, as they stand behind a report.
func EncodeReportFloor(f ReportFloor) ([]byte, error) { return marshal(f) }

// DecodeReportFloor decodes exactly one floor.
func DecodeReportFloor(data []byte) (ReportFloor, error) {
	var f ReportFloor
	if len(data) != ReportFloorSize {
		return ReportFloor{}, failure("normal lifetime report without its floor")
	}
	if err := unmarshal(data, &f, false); err != nil {
		return ReportFloor{}, err
	}
	return f, nil
}
