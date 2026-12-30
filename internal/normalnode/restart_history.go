package normalnode

import (
	"context"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
)

// Only local journals have this launch history. A received copy never
// enters the origin reports or this check.
type orderedLocalDisk struct {
	recovery.Disk
	order map[record.Launch]int
}

// PriorLaunches are the launches of this node before this one, numbered from 1.
func (n *Node) PriorLaunches() map[record.Launch]int {
	order := map[record.Launch]int{}
	for i, p := range n.lifetime.Earlier() {
		order[record.Launch{Node: p.Node, Incarnation: p.Incarnation}] = i + 1
	}
	return order
}

func (d orderedLocalDisk) Scan(ctx context.Context, s record.OriginStream) (recovery.Scan, error) {
	scan, err := d.Disk.Scan(ctx, s)
	if err != nil {
		return recovery.Scan{}, err
	}
	if err := d.checkAuthors(scan); err != nil {
		return recovery.Scan{}, err
	}
	return scan, ctx.Err()
}

// An older report can close a lifetime in BuildReports. It must name
// an earlier author, the actual preceding frame, and the complete lists
// of that author's fragments, choices and results in this stream.
func (d orderedLocalDisk) checkAuthors(scan recovery.Scan) error {
	seen := map[record.Launch]record.LifetimeReport{}
	var previous, lastOld int
	var batch record.LifetimeReport
	for i, f := range scan.Frames {
		author := f.Ref.Creator
		pos := d.order[author]
		if pos == 0 || pos < previous || author != f.Record.Creator || author.Node != scan.Stream.Origin {
			return fmt.Errorf("restart: impossible author at frame %d: %w", i+1, segment.ErrCorrupt)
		}
		p, report := f.Record.Payload.(record.LifetimeReport)
		if pos != previous {
			if i != 0 && !report {
				return fmt.Errorf("restart: no report before frame %d of a continuation: %w", i+1, segment.ErrCorrupt)
			}
			lastOld, batch = pos, p
		}
		if report {
			old := d.order[p.Old]
			if old == 0 || old >= lastOld || p.Successor != author || p.Torn != nil && (pos == previous || old != pos-1) ||
				p.Attempt != batch.Attempt || p.Authority != batch.Authority || p.Exclusion != batch.Exclusion ||
				!reportFits(p, seen[p.Old], scan.Frames[:i]) {
				return fmt.Errorf("restart: inconsistent lifetime report at frame %d: %w", i+1, segment.ErrCorrupt)
			}
			lastOld = old
		} else {
			lastOld = 0 // no more reports after this author's first non-report
		}
		previous = pos
		r := seen[author]
		switch f.Ref.Kind {
		case record.NormalFragmentKind:
			r.Fragments = append(r.Fragments, f.Ref)
		case record.NormalChoiceKind:
			r.Choices = append(r.Choices, f.Ref)
		case record.NormalResultKind:
			r.Results = append(r.Results, f.Ref)
		default:
			continue
		}
		seen[author] = r
	}
	return nil
}

func reportFits(p, seen record.LifetimeReport, prefix []recovery.Frame) bool {
	if p.VerifiedThrough != uint64(len(prefix)) || (p.Last == nil) != (len(prefix) == 0) {
		return false
	}
	if p.Last != nil && *p.Last != prefix[len(prefix)-1].Ref {
		return false
	}
	return slices.Equal(p.Fragments, seen.Fragments) && slices.Equal(p.Choices, seen.Choices) && slices.Equal(p.Results, seen.Results)
}
