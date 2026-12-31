package takeover

// The frames that one node of the pair has and the other lacks (S2; task ad5, T8b).

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/survey"
)

// mostFrames is the most that one batch of frames has: a node sends 4 MiB, or one frame.
const mostFrames = 4<<20 + record.MaxFrame + 4

// Bring gives the node of to every frame that the one of from has under the authority: those of its own journals up to
// the ends in its report s, and those of its copies of anybody else's. It returns once that node says that it has them.
// Nothing is brought if the two disks show that one lost a frame, or if
// both together are more than a report reads.
func (c Courier) Bring(ctx context.Context, s survey.Set, from, to record.Launch) error {
	there, err := c.holdings(ctx, from)
	if err != nil {
		return err
	}
	want := endsOf(s)
	for _, last := range there.Copies {
		if last.Stream.Origin != to.Node && last.Stream.Origin != from.Node {
			want = append(want, last)
		}
	}
	for again := false; ; again = true {
		here, err := c.holdings(ctx, to)
		if err == nil {
			err = errors.Join(more(s, here), fits(to, there, here))
		}
		if err != nil {
			return err
		}
		lacks, err := lacking(want, here)
		if err != nil || len(lacks) == 0 {
			return err
		}
		if again {
			return &passing{"frames:" + to.Node.String(), fmt.Errorf("%d journals are still not whole at node %s", len(lacks), to.Node)}
		}
		for _, l := range lacks {
			if err := c.carry(ctx, l, from, to); err != nil {
				return err
			}
		}
	}
}

// Says is what the node at says beside its report, for the other one of the pair, whose report is keeper. It is asked behind S2,
// so that its copies of the journals of the keeper are whole. One that has more is a conflict here too.
func (c Courier) Says(ctx context.Context, keeper survey.Set, at record.Launch) (said record.ReportSaid, err error) {
	has, err := c.holdings(ctx, at)
	if err == nil {
		err = more(keeper, has)
	}
	if err != nil {
		return said, err
	}
	return record.ReportSaid{Selected: has.Selected, Checkpoint: has.Checkpoint, Copies: survey.EndsOfCopies(keeper, has.Copies), Start: has.Start}, nil
}

// more finds what a node has of the reporter's own journals behind the ends in its report s. That node confirmed those frames
// once, so its disk was set back, and other writes can be gone without a trace. What only a recovery wrote is no work.
func more(s survey.Set, has record.ReportHoldings) error {
	behind := func(stream record.OriginStream, sequence uint64) bool {
		through, _ := s.Through(stream)
		return stream.Origin == s.Reporter().Node && sequence > through
	}
	const why = "its own node reports only %d: that disk was set back, keep both. A write that a client was told of can be missing there"
	for _, last := range append(slices.Clone(has.Copies), has.WorkEnds...) {
		if through, _ := s.Through(last.Stream); behind(last.Stream, last.Sequence) && !segment.RecoveryKind(last.Kind) {
			return conflict(last, fmt.Errorf(why, through))
		}
	}
	for _, c := range has.Checkpoint {
		if through, _ := s.Through(c.Stream); behind(c.Stream, c.Through) && (c.Last == nil || !segment.RecoveryKind(c.Last.Kind)) {
			return conflict(record.NormalRef{Stream: c.Stream, Sequence: c.Through}, fmt.Errorf(why+" (a checkpoint of the other node says it)", through))
		}
	}
	for _, f := range has.Began {
		through, named := s.Through(f.Stream)
		named = named || slices.ContainsFunc(s.Cuts(), func(c record.TornTail) bool { return c.Stream == f.Stream })
		if f.Kind == 0 && (!named || f.Stream == s.Stream) {
			continue // what comes behind the report in its journal, and in one that is newer than it, is of a recovery
		}
		if behind(f.Stream, f.Sequence) && !segment.RecoveryKind(f.Kind) {
			return conflict(record.NormalRef{Stream: f.Stream, Sequence: f.Sequence}, fmt.Errorf(why+" (the other node has the beginning of it, or the seal before it)", through))
		}
	}
	return nil
}

// fits counts what each node has once it has everything of the other one: of each journal the longer one of the two. A disk with more
// than a report reads could report never again, as nothing is trimmed under a closed authority.
func fits(to record.Launch, x, y record.ReportHoldings) error {
	if both, most := together(x.Work, y.Work), min(x.Most, y.Most); both > most {
		return person("report-too-large:"+to.Incarnation.String(), fmt.Errorf("both nodes together have %d bytes of frames, and a report reads %d. Nothing was brought", both, most))
	}
	return nil
}

func together(x, y []record.JournalWork) (sum uint64) {
	most := map[record.OriginStream]uint64{}
	for _, w := range append(slices.Clone(x), y...) {
		most[w.Stream] = max(most[w.Stream], w.Bytes)
	}
	for _, n := range most {
		sum += n
	}
	return sum
}

func (c Courier) holdings(ctx context.Context, at record.Launch) (h record.ReportHoldings, err error) {
	raw, err := c.pull(ctx, at, record.ReportAsk{What: record.ReportHolds}, 4<<20)
	if err == nil {
		h, err = record.DecodeReportHoldings(raw)
	}
	return h, asks(at.Node, at, err)
}

// endsOf are the last frames of the reporter's own journals.
func endsOf(s survey.Set) (out []record.NormalRef) {
	for _, r := range s.Records {
		for _, f := range r.Frontiers {
			for _, c := range f.Sources {
				if !slices.Contains(out, c.Last) {
					out = append(out, c.Last)
				}
			}
		}
	}
	return out
}

// lack is a journal of which a node wants the frames behind after, up to last.
type lack struct {
	after *record.NormalRef
	last  record.NormalRef
}

// lacking holds what a node has against what it should have. Another frame at the same place is a contradiction, which no
// frame that is brought would end.
func lacking(want []record.NormalRef, has record.ReportHoldings) (out []lack, err error) {
	for _, last := range want {
		if slices.ContainsFunc(has.Checkpoint, func(c record.SourceCut) bool { return c.Stream == last.Stream && c.Through >= last.Sequence }) {
			continue
		}
		i := slices.IndexFunc(has.Copies, func(r record.NormalRef) bool { return r.Stream == last.Stream })
		switch {
		case i < 0:
			out = append(out, lack{nil, last})
		case has.Copies[i].Sequence < last.Sequence:
			out = append(out, lack{&has.Copies[i], last})
		case has.Copies[i].Sequence == last.Sequence && has.Copies[i] != last:
			return nil, conflict(last, errors.New("the two nodes have another last frame"))
		}
	}
	return out, nil
}

func conflict(at record.NormalRef, err error) error {
	return &surveyEnd{participant.AskQuarantined, "conflict:" + at.Stream.Journal.String(), fmt.Errorf("journal %s, frame %d: %w", at.Stream.Journal, at.Sequence, err)}
}

// carry moves the frames of one journal, batch by batch. The node that gets them checks each, and they have to end with
// the very frame that was named.
func (c Courier) carry(ctx context.Context, l lack, from, to record.Launch) error {
	stream := l.last.Stream
	gives, takes := c, c
	gives.names = func(err error) error { return moves(from.Node, err) }
	takes.names = func(err error) error { return moves(to.Node, err) }
	for l.after == nil || *l.after != l.last {
		raw, err := gives.pull(ctx, from, record.ReportAsk{What: record.ReportRead, Stream: &stream, After: l.after, Through: l.last.Sequence}, mostFrames)
		if err != nil {
			return gives.names(err)
		}
		frames, err := framesOf(raw)
		if err == nil && len(frames) == 0 {
			err = errors.New("it sent none")
		}
		var end record.NormalRef
		if err == nil {
			end, err = record.NormalReference(frames[len(frames)-1])
		}
		if err != nil {
			return gives.names(err)
		}
		if end.Stream != stream || l.after != nil && end.Sequence <= l.after.Sequence || end.Sequence > l.last.Sequence || end.Sequence == l.last.Sequence && end != l.last {
			return conflict(l.last, fmt.Errorf("node %s sent frame %d in its place", from.Node, end.Sequence))
		}
		if _, err := takes.push(ctx, to, record.ReportAsk{What: record.ReportStore, Stream: &stream}, raw); err != nil {
			return takes.names(err)
		}
		l.after = &end
	}
	return nil
}

// moves is an error at node while frames move. It has a name of its own beside those of asks.
func moves(node record.UUID, err error) error {
	err = asks(node, record.Launch{Node: node}, err)
	if WaitReason(err) != "" && WaitReason(err) != noAnswerOf+node.String() {
		return &passing{"frames:" + node.String(), err}
	}
	return err
}

// surveysDiffer is why an attempt ends if the two disks do not make the same survey.
const surveysDiffer = "surveys-differ"

// Agree is S5 at both nodes: each makes the survey of the two from its own disk, and gives one digest of it. says is what
// each says beside its report (Says), with what S4 proved; the other one keeps it. There is a digest only if both gave the same.
func (c Courier) Agree(ctx context.Context, pair [2]record.Launch, says [2]record.ReportSaid) (record.Hash, error) {
	start, err := survey.Later(says[0].Start, says[1].Start)
	if err != nil {
		return record.Hash{}, &surveyEnd{participant.AskQuarantined, "conflict:starts", err}
	}
	says[0].Start, says[1].Start = start, start
	var got [2]record.Hash
	for i, at := range pair {
		other := says[1-i]
		left, err := c.question(ctx, record.ReportSurvey, at, func(look record.UUID) ([]byte, error) { other.Look = look; return record.EncodeReportSaid(other) })
		if err != nil {
			return record.Hash{}, asks(at.Node, at, err)
		}
		if len(left) != len(got[i]) || record.Hash(left) == (record.Hash{}) {
			return record.Hash{}, person("report-invalid:"+at.Node.String(), fmt.Errorf("%d bytes are no digest", len(left)))
		}
		got[i] = record.Hash(left)
	}
	if got[0] != got[1] {
		// What a person can do comes first, as a status shows only the first 128 bytes.
		return record.Hash{}, person(surveysDiffer, fmt.Errorf("give the command again, which brings a frame that came late. If it ends so again: keep both disks, one journal has two histories. "+
			"Node %s made survey %x, node %s %x", pair[0].Node, got[0][:8], pair[1].Node, got[1][:8]))
	}
	return got[0], nil
}
