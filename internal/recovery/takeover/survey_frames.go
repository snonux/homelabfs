package takeover

// The frames that one node of the pair has and the other lacks (S2; task ad5, T8b).

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/survey"
)

// mostFrames is the most that one batch of frames has: a node sends 4 MiB, or one frame.
const mostFrames = 4<<20 + record.MaxFrame + 4

// Bring gives the node of to every frame that the one of from has under the authority: those of its own journals up to
// the ends in its report s, and those of its copies of anybody else's. It returns once that node says that it has them.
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
	for l.after == nil || *l.after != l.last {
		raw, err := c.pull(ctx, from, record.ReportAsk{What: record.ReportRead, Stream: &stream, After: l.after, Through: l.last.Sequence}, mostFrames)
		if err != nil {
			return moves(from.Node, err)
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
			return moves(from.Node, err)
		}
		if end.Stream != stream || l.after != nil && end.Sequence <= l.after.Sequence || end.Sequence > l.last.Sequence || end.Sequence == l.last.Sequence && end != l.last {
			return conflict(l.last, fmt.Errorf("node %s sent frame %d in its place", from.Node, end.Sequence))
		}
		if _, err := c.push(ctx, to, record.ReportAsk{What: record.ReportStore, Stream: &stream}, raw); err != nil {
			return moves(to.Node, err)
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
