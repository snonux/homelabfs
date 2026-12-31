package record

import "encoding/binary"

// JournalWork is how much one disk has of a journal, counted as for MaxReportWork, without what a recovery wrote.
type JournalWork struct {
	Stream OriginStream
	Bytes  uint64
}

// WorkOf is what frame counts for in MaxReportWork.
func WorkOf(frame []byte) int64 { return int64(len(frame)) + ReportFrameRoom }

// ReportHoldings are what a node has of the journals of others, for S2 of a takeover (ReportHolds). It is no evidence
// and is stored nowhere: with it a controller finds which frames the other node of the pair lacks.
type ReportHoldings struct {
	Copies     []NormalRef `wire:"max=4096"` // the last frame of each copy that has one
	Selected   uint64      // the slot of the closure checkpoint, 0 for none
	Checkpoint []SourceCut `wire:"max=4096"` // and what that covers
	// Work is of each journal here that has any, the node's own ones too. Most is how much a report of this node reads.
	Work []JournalWork `wire:"max=8192"`
	Most uint64
	// WorkEnds is the last frame of work of each copy. A report of an earlier attempt can stand behind it.
	WorkEnds []NormalRef `wire:"max=4096"`
	// Began is of each copy the last frame of which only the beginning came, at its end or set aside since. The seal that comes before a
	// frame counts as an empty beginning of it.
	Began []BegunFrame `wire:"max=8192"`
	// Start is the last start of this authority of which this node noted that all agree on it.
	Start *AgreedStart
}

// AgreedStart names a start for transactions on which all nodes of the authority agreed. Each keeps it, and may have trimmed its journals
// below it.
type AgreedStart struct {
	Serial uint64 `wire:"min=1"`
	Digest Hash
}

// BegunFrame is a frame of which a power cut left the beginning in a copy. Its creator had it on its disk, or it would not have sent it.
// Kind is 0 if the beginning is too short to have one, and if only the seal before the frame came.
type BegunFrame struct {
	Stream   OriginStream
	Sequence uint64 `wire:"min=1"`
	Kind     uint16
}

// frameKindAt is where a frame of this format has its kind.
const frameKindAt = 12

// Begun gives the frame that starts with data, the file of a copy at that place.
func Begun(stream OriginStream, sequence uint64, data []byte) BegunFrame {
	out := BegunFrame{Stream: stream, Sequence: sequence}
	if len(data) >= frameKindAt+2 {
		out.Kind = binary.BigEndian.Uint16(data[frameKindAt:])
	}
	return out
}

// EncodeReportHoldings gives the canonical bytes of h.
func EncodeReportHoldings(h ReportHoldings) ([]byte, error) { return marshal(h) }

// DecodeReportHoldings takes exactly one.
func DecodeReportHoldings(data []byte) (h ReportHoldings, err error) {
	if err = unmarshal(data, &h, false); err != nil {
		return ReportHoldings{}, err
	}
	return h, nil
}

// ReportSaid is what one node of the pair keeps for the survey beside the two reports (ReportSurvey): what the other one says
// outside of its report, and what S4 proved. Look is new for each time that the controller wants the survey, so that no node
// answers with what its disk made earlier. It stays while a node only says BUSY (takeover.Looks).
type ReportSaid struct {
	Look       UUID
	Selected   uint64
	Checkpoint []SourceCut `wire:"max=4096"`
	Copies     []NormalRef `wire:"max=4096"` // the ends of the other node's copies of the journals of the one that keeps this
	// GivenUp are the launches that have no report and never will, and Own what is proven of the own clients of such a sequencer
	// (selection.OwnWrites). Both nodes get the same.
	GivenUp []Launch `wire:"max=4096"`
	Own     uint8    `wire:"enum=0:3"`
	// Start is where the survey begins, at both nodes, nil for the first frame of each journal. It stands behind the rest, and only if
	// there is one: a node keeps these bytes, and an attempt can go on under a later build.
	Start *AgreedStart `wire:"-"`
}

// EncodeReportSaid gives the canonical bytes of s.
func EncodeReportSaid(s ReportSaid) ([]byte, error) {
	raw, err := marshal(s)
	if err != nil || s.Start == nil {
		return raw, err
	}
	start, err := marshal(*s.Start)
	return append(raw, start...), err
}

// startBytes is what a start takes there.
const startBytes = 8 + 32

// DecodeReportSaid takes exactly one.
func DecodeReportSaid(data []byte) (s ReportSaid, err error) {
	if err = unmarshal(data, &s, false); err == nil {
		return s, nil
	}
	if n := len(data) - startBytes; n > 0 { // the bytes before are whole by themselves, so none is both
		var out ReportSaid
		var start AgreedStart
		if unmarshal(data[:n], &out, false) == nil && unmarshal(data[n:], &start, false) == nil {
			out.Start = &start
			return out, nil
		}
	}
	return ReportSaid{}, err
}
