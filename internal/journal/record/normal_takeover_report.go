package record

import "unicode"

// The messages of S1 and S2 of a takeover (docs/spec/Takeover/13-building-the-messages.md, "The messages of S1 and
// S2"; task ad5, T8b): the controller has a node seal its report, brings it to the other node of the pair, and then
// brings each of them the frames that it lacks. Only a takeover session carries them. What is larger than one message
// goes in parts, each of which names the whole by its digest. A decoded body proves nothing.

// The limits of the two bodies.
const (
	MaxReportPart  = 512 << 10 // Bytes of one message
	MaxReportWhole = 64 << 20  // all parts of one thing: a report, or a batch of frames
	MaxReportText  = 128       // ReportPart.Detail
	// MaxReportStarts is the most frames of one report, which has one for each start of its node: where they are kept has to
	// fit one part.
	MaxReportStarts = MaxReportPart / NormalRefSize
	// MaxReportWork is the most work that the disk of a node may have when a takeover begins, with what S2 brings from the other
	// one: the bytes of its frames, and ReportFrameRoom for each. A report has all of them in memory, and of a small frame its
	// name takes more there than its bytes. So a node with 2 GiB makes one, whatever the size of the frames.
	MaxReportWork   = 256 << 20
	ReportFrameRoom = 1 << 10
	// ReportWorkMargin is what a report takes above that. The old authority serves up to C1, so there can be more work by then than
	// anybody counted who looked before a step stopped both nodes of the pair. Behind that step only ReportWorkUnderWay of it is needed.
	ReportWorkMargin = 32 << 20
	// ReportWorkUnderWay is what both stopped nodes leave of the margin. A can live, and what it has comes in as copies until
	// S2: the one slot that it may still open, and all by which the copies of its stream are behind. Nothing bounds the second: this
	// is some 750 small writes, or 15 seconds of a delivery of 256 frames in each (part 13, "What a report takes").
	ReportWorkUnderWay = 8 << 20
)

// What a ReportAsk wants. ReportSeal, ReportHolds and ReportRead get bytes from the node, the others bring it some.
const (
	ReportSeal      uint8 = iota + 1 // S1: the node's own report, sealed first if it is not
	ReportKeep                       // S2: keep this report of another node; the answer has where it is kept
	ReportHolds                      // what the node has of the journals of others
	ReportRead                       // the frames of Stream behind After, through sequence Through
	ReportStore                      // put these frames of Stream into the copy
	ReportSurvey                     // S5: keep this ReportSaid of the other node, and give the digest of the survey that this disk makes
	ReportSelect                     // L1, L2: say what follows from this ReportChoice (ReportChosen). Nothing is written
	ReportRecover                    // M2, M3: the same, and the recovery is made durable first
	ReportView                       // M4: the same, and the recovery has to be there
	ReportManifest                   // I2: put this manifest (ReportInstall) behind the recovery that it names, or say whether it is there
	ReportStored                     // I3: store the authority of that recovery beside the installed one, or say whether it is there
	ReportActivated                  // I5: keep this activation (ReportActive), for good
	ReportServe                      // V1: serve that authority, and say what is served (ReportServing)
)

// ReportLast is the highest of them.
const ReportLast = ReportServe

// AsksLast is what a node of this build says before anything is closed (TakeoverFacts.Asks). Behind the asks of kind 54 it counts
// those of kind 56 as one more, as another one that a node says it in its facts if it can serve no successor, and as a third one that it
// takes the trigger of a cold start in a manifest: a build before that has every ask of one, and refuses its I2 with the volume closed. The
// fourth one is that it reads a report with cut ends (OriginCloseReport.Cuts), the fifth one that it says of which frames its copies have
// only the beginning (ReportHoldings.Began), the sixth one that I3 also prepares what the next takeover reads, the seventh one that it
// reads what a partner kept in memory (PartnerKept), and the eighth one that the frame behind a seal at the end of a copy is among those
// beginnings. The eighth stands also for an end of a guest launch that its later start proves (the answer of form 2 in C3 and C4).
// The ninth one is that it says what its disks have room for and what its journals take there (FactsSpace): the facts of a node without it
// would pass for one with room for all that S2 brings. The tenth one is that it says the last agreed start for transactions, and begins the
// survey at the one that it is told (ReportHoldings.Start, ReportSaid.Start): two nodes of which one does not know them would make two.
// The eleventh one is that it takes the asks of an attempt in which the sequencer stays and the partner alone is replaced (trigger 7 of StepAsk),
// and a report of the pair that gives the partner up: it would refuse D3 of one, with A already stopped.
// The twelfth one is that it reads the word that the copies have all journals of the sequencer (SequencerJournals).
// The thirteenth one is that it says which launches of its own ended before it (FenceEnded): found behind C1, a build that does not would
// leave the attempt waiting for an end that the node knows.
// The fourteenth one is that it recovers transactions without the partner of an authority whose sequencer stayed, and reads the evidence of
// it (the third version of what origintxn/keepstore writes): a build before that refuses its L1, with the volume closed.
// The fifteenth one is that it takes the asks of an attempt in which both the sequencer and the partner stay and the third node is given up
// (trigger 8 of StepAsk), and reads the evidence of it (the fourth version of what origintxn/keepstore writes).
// The sixteenth one is that it takes a successor that gives the copy of the lost node to the fourth one (docs/design/Fourth-node.md, slice 6), and gives
// the third node up beside a fourth one: a build before that refuses its L1, with the volume closed.
// Whoever changes what an ask means, or adds a record that a survey has to read, raises it.
const AsksLast = ReportLast + 16

// ReportAsk is kind 54, controller to node. Ask is as in StepAsk. Promise is the SHA-256 of the promise that the node
// gave the attempt, and its predecessor is the authority of the header. Digest and Total are of the whole of which Bytes
// is the part at Offset. Where bytes are wanted both are zero until the first part said them.
type ReportAsk struct {
	Ask     UUID
	Attempt UUID
	Promise Hash
	To      Launch
	What    uint8 `wire:"enum=1:13"`
	Stream  *OriginStream
	After   *NormalRef
	Through uint64
	Digest  Hash
	Total   uint64
	Offset  uint64
	Bytes   []byte `wire:"max=524288"`
}

// Gives reports whether the ask brings bytes to the node.
func (a ReportAsk) Gives() bool {
	return a.What == ReportKeep || a.What >= ReportStore
}

// ReportPart is kind 55, node to controller. By is the launch that answers.
type ReportPart struct {
	Ask    UUID
	State  uint8 `wire:"enum=1:7"`
	By     Launch
	Digest Hash
	Total  uint64
	Offset uint64
	Bytes  []byte `wire:"max=524288"`
	Detail string `wire:"max=128"`
}

// The states of a ReportPart. Only the first two have anything of the whole.
const (
	ReportTold     uint8 = iota + 1 // Bytes is the part at Offset; the thing that came is done, and this is what it left
	ReportMore                      // of what comes the node has Offset bytes, and wants the next ones
	ReportBusy                      // the node is at work, on this or on another ask: ask again
	ReportRefused                   // the asker is not the controller: that is all it is told
	ReportNotSaid                   // the node cannot say it now, for the reason in Detail: ask again
	ReportTooLarge                  // it does not fit, now or later
	ReportPerson                    // only a person can end what Detail says
)

func validateReportAsk(v ReportAsk) error {
	bad := func(what string) error { return failure("ReportAsk." + what) }
	end := v.Offset + uint64(len(v.Bytes))
	switch frames := v.What == ReportRead || v.What == ReportStore; {
	case v.Promise == Hash{}:
		return bad("Promise: zero")
	case frames != (v.Stream != nil):
		return bad("Stream: not of what is asked")
	case (v.What == ReportRead) != (v.Through != 0):
		return bad("Through: not of what is asked")
	case v.After != nil && (v.What != ReportRead || v.After.Stream != *v.Stream || v.After.Sequence >= v.Through):
		return bad("After: not before what is asked")
	case (v.Digest == Hash{}) != (v.Total == 0) || v.Total > MaxReportWhole:
		return bad("Total: not that of a whole")
	case v.Offset > v.Total || end > v.Total:
		return bad("Offset: behind the end")
	case v.Gives() != (len(v.Bytes) > 0):
		return bad("Bytes: not of what is asked")
	}
	return nil
}

func validateReportPart(v ReportPart) error {
	bad := func(what string) error { return failure("ReportPart." + what) }
	for _, r := range v.Detail {
		if unicode.IsControl(r) || r > unicode.MaxASCII {
			return bad("Detail: not plain text")
		}
	}
	whole := v.State == ReportTold || v.State == ReportMore
	switch {
	case !whole && (v.Digest != Hash{} || v.Total|v.Offset != 0 || len(v.Bytes) > 0):
		return bad("State: a part of a node that told none")
	case v.Detail != "" && (whole || v.State == ReportRefused):
		return bad("Detail: not of this state")
	case !whole:
		return nil
	case v.Total > MaxReportWhole || v.Offset > v.Total || v.Offset+uint64(len(v.Bytes)) > v.Total:
		return bad("Offset: behind the end")
	case v.Digest == Hash{}:
		return bad("Digest: zero")
	case v.State == ReportMore && (len(v.Bytes) > 0 || v.Offset == v.Total):
		return bad("State: more of a whole that is there")
	case v.State == ReportTold && len(v.Bytes) == 0 && v.Offset < v.Total:
		return bad("Bytes: missing")
	}
	return nil
}

// CheckReport checks an answer against the exact ask that it answers: on the same session, in the other direction,
// under the same header, of the launch that sends it, and about the same whole.
func CheckReport(ask, answer NormalControl) (ReportPart, error) {
	q, ok := ask.Payload.(ReportAsk)
	a, also := answer.Payload.(ReportPart)
	h, r := ask.Header, answer.Header
	bad := func(what string) (ReportPart, error) { return ReportPart{}, failure("takeover report: " + what) }
	switch {
	case !ok || !also:
		return bad("not an ask and its answer")
	case r != ControlHeader{Authority: h.Authority, Closure: h.Closure, Session: h.Session, Sender: h.Receiver, Receiver: h.Sender}:
		return bad("ControlHeader differs")
	case a.Ask != q.Ask:
		return bad("ReportPart.Ask differs")
	case a.By != r.Sender:
		return bad("ReportPart.By is not the launch that answers")
	case (a.State == ReportTold || a.State == ReportMore) && a.By != q.To:
		return bad("ReportPart.By is not the launch that was asked")
	}
	return a, a.of(q)
}

// of holds the whole that a names against the one that q asked about.
func (a ReportPart) of(q ReportAsk) error {
	same := a.Digest == q.Digest && a.Total == q.Total
	switch {
	case a.State == ReportMore && (!q.Gives() || !same):
		return failure("takeover report: ReportPart.State: more of another whole")
	case a.State != ReportTold:
		return nil
	case q.Gives(): // the answer is a whole of its own, in one part
		if a.Offset != 0 || uint64(len(a.Bytes)) != a.Total {
			return failure("takeover report: ReportPart.Bytes: not all that was left")
		}
	case a.Offset != q.Offset || q.Total != 0 && !same:
		return failure("takeover report: ReportPart.Offset: another part, or of another whole")
	}
	return nil
}
