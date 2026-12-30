package normalnode

// What the next authority is chosen from, at one node of the pair (task ad5, T8b; docs/spec/Takeover/19-the-successor.md,
// "The survey"). A library: nothing calls it before the selection is built.

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/survey"
)

// SurveyedPair gives the disks and reports of both nodes of the pair under p, read from the disk of this node alone. Behind
// S2 the other node gets the same ones. said is what that node's holdings say beside its journals.
func (n *Node) SurveyedPair(ctx context.Context, p record.TransitionPromise, said survey.Said) ([]survey.Disk, []survey.Report, error) {
	r, done, err := n.reportFor(ctx, p)
	if err != nil {
		return nil, nil, err
	}
	defer done()
	return r.pair(ctx, said)
}

func (r *nodeReport) pair(ctx context.Context, said survey.Said) ([]survey.Disk, []survey.Report, error) {
	d, own, err := r.standing(ctx)
	if err != nil {
		return nil, nil, err
	}
	other, err := r.keptSet(d.disk)
	if err != nil {
		return nil, nil, err
	}
	return survey.Pair(r.authority, d.disk, own.Set, other, said)
}

// keptSet is the report of the other node, out of the frames in which this one keeps it. ReadSet finds a part of one,
// and frames of two nodes.
func (r *nodeReport) keptSet(d survey.Disk) (none survey.Set, err error) {
	var kept []record.ForwardedReport
	for _, j := range d.Journals {
		if j.Stream.Origin != r.self.Node {
			continue
		}
		for _, raw := range j.Frames {
			ref, err := record.NormalReference(raw)
			if err != nil {
				return none, err
			}
			if ref.Kind != record.NormalForwardedReportKind {
				continue
			}
			f, err := record.DecodeNormal(raw)
			if err != nil {
				return none, err
			}
			if p, ok := f.Payload.(record.ForwardedReport); ok && p.Transition == r.promise.Transition {
				kept = append(kept, p)
			}
		}
	}
	if len(kept) == 0 {
		return none, fmt.Errorf("%w: this node keeps no report of another one", ErrReportEarly)
	}
	slices.SortFunc(kept, func(x, y record.ForwardedReport) int { return cmp.Compare(x.Original.Sequence, y.Original.Sequence) })
	var frames [][]byte
	for i, k := range kept {
		if i == 0 || k.Original != kept[i-1].Original { // a launch that was cut off kept some, and the next one all
			frames = append(frames, k.Frame)
		}
	}
	return survey.ReadSet(r.authority, r.promise, frames)
}
