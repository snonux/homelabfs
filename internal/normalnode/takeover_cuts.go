package normalnode

// The cut ends of the journals of earlier launches (task ad5, T15; docs/spec/Takeover/13-building-the-messages.md, "An end that was
// never written"). A guest that loses its power in an append leaves the beginning of a frame, or of a seal. With the keys of a
// takeover such an end is taken for a frame that is not there: its append never returned, so nobody was told of it. All that rests on
// the journals of this node begins here, and what is not surely such an end stays damage (segment.FindOwnCutEnd). The end stays where it
// is, and nobody goes on behind it: each launch has a journal of its own.

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/replication/delivery"
)

// ownCut is one of them, with what is whole before it.
type ownCut struct {
	src *segment.OriginSource
	end *segment.OwnCutEnd
}

// takesCuts is asked before the catch-up reads any journal. Only a node with the keys of a whole takeover does.
func (n *Node) takesCuts() bool { return n.takeover != nil && n.takeover.fence != nil }

// cutEnds explains unknown, the error of Earlier for the same streams: if nothing but cut ends is behind it, it gives them and no
// error. Else it gives unknown and none of them, as one journal that is damaged makes all of them doubtful.
func (s *SharedJournals) cutEnds(ctx context.Context, a record.NormalAuthority, node, current record.UUID, unknown error) (cuts []ownCut, left error) {
	if unknown == nil || !s.cuts.Load() {
		return nil, unknown
	}
	streams, err := EarlierStreams(ctx, s.backend, a, node, current)
	if err != nil {
		return nil, errors.Join(unknown, err)
	}
	for _, stream := range streams {
		if s.isOpen(stream) {
			continue
		}
		cut, err := s.cutEnd(ctx, stream)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", unknown, err)
		}
		if cut != nil {
			cuts = append(cuts, *cut)
		}
	}
	if len(cuts) == 0 {
		return nil, unknown
	}
	return cuts, nil
}

// cutEnd is nil for a journal without a frame, which Earlier leaves out too.
func (s *SharedJournals) cutEnd(ctx context.Context, stream record.OriginStream) (*ownCut, error) {
	src, end, err := segment.OpenCutOwn(ctx, s.backend, stream, s.limits)
	if err != nil {
		return nil, err
	}
	if end != nil {
		_, _, err = end.Creator()
		return &ownCut{src, end}, err
	}
	src, end, err = segment.LookAtOriginSource(ctx, s.backend, stream, s.limits)
	if err == nil && (end != nil || src.Next() != 1) {
		err = fmt.Errorf("normalnode: journal %s did not open, and now it is whole", stream.Journal)
	}
	return nil, err
}

// earlierSource is a journal of an earlier launch that can be read, whole or up to its cut end.
type earlierSource struct {
	*segment.OriginSource
	stream record.OriginStream
}

// earlierSources are all of them, in the order of Earlier. With an error these are those that opened.
func (s *SharedJournals) earlierSources(ctx context.Context, a record.NormalAuthority, node, current record.UUID) (out []earlierSource, err error) {
	journals, err := s.Earlier(ctx, a, node, current)
	for _, j := range journals {
		out = append(out, earlierSource{j.OriginSource, j.stream})
	}
	cuts, err := s.cutEnds(ctx, a, node, current, err)
	for _, c := range cuts {
		out = append(out, earlierSource{c.src, c.end.Stream})
	}
	slices.SortFunc(out, func(x, y earlierSource) int { return compareStreams(x.stream, y.stream) })
	return out, err
}

// heldOf are the frames before the cut ends, which can be sent.
func heldOf(cuts []ownCut) (out []delivery.Held) {
	for _, c := range cuts {
		if c.src.Next() > 1 {
			out = append(out, delivery.Held{Stream: c.end.Stream, Source: c.src})
		}
	}
	return out
}

// cutDenied: a word on this disk says that the journal had the cut frame. So the disk lost what it had synced.
type cutDenied struct{ why string }

func (e *cutDenied) Error() string { return e.why }
func (e *cutDenied) Unwrap() error { return errOwnCut }

// factDenial is a word of a frame that denies the cut end.
type factDenial struct {
	cut     record.TornTail
	through uint64
}

// deniesCuts looks in one frame for such words. It is asked only while there is a cut end.
func (d *planDisk) deniesCuts(raw []byte) (out []factDenial, err error) {
	for _, cut := range d.cuts {
		through, err := d.longest(raw, cut.Stream)
		if err != nil {
			return nil, err
		}
		if through >= cut.Sequence {
			out = append(out, factDenial{cut, through})
		}
	}
	return out, nil
}

// beginCuts notes the cut ends before a frame is read, as each frame is asked about them.
func (d *planDisk) beginCuts() {
	for _, s := range d.streams {
		if s.cut != nil {
			d.cuts = append(d.cuts, s.cut.TornTail)
		}
	}
	if d.kept.about(d.cuts); len(d.cuts) == 0 {
		return
	}
	var err error
	if d.longest, err = survey.LongestNamed(d.authority); err != nil {
		d.unknown = errors.Join(d.unknown, err)
		d.longest = func([]byte, record.OriginStream) (uint64, error) { return 0, err }
	}
}

// holdCuts puts what denies a cut end against its journal: a word in a frame here, or in the checkpoint of this node.
func (d *planDisk) holdCuts() {
	for i := range d.streams {
		s := &d.streams[i]
		if s.cut == nil {
			continue
		}
		through := uint64(0)
		for _, from := range d.streams {
			for _, x := range from.facts.denials {
				if x.cut == s.cut.TornTail {
					through = max(through, x.through)
				}
			}
		}
		if d.checkpoint != nil {
			for _, c := range d.checkpoint.sources {
				if c.Stream == s.stream && c.Through >= s.cut.Sequence {
					through = max(through, c.Through)
				}
			}
		}
		if through > 0 {
			s.err = errors.Join(s.err, &cutDenied{survey.CutDenied(s.cut.TornTail, through)})
		}
	}
}

// about drops what was read while other cut ends were known: those frames were asked about other ones.
func (k *planKept) about(cuts []record.TornTail) {
	if !slices.Equal(k.cuts, cuts) {
		k.cuts = slices.Clone(cuts)
		for stream := range k.streams {
			k.drops(stream)
		}
	}
}

// cutsSince holds the cut ends against what earlier reports of this node said of the same journals. Only its own launch writes to a
// journal, so nothing at its end can change once another launch has reported.
func (d *reportDisk) cutsSince() string {
	for _, s := range d.seals {
		if s.set.Unknown() {
			continue // it says nothing of them
		}
		for _, was := range s.set.Cuts() {
			if !slices.Contains(d.disk.Cuts, was) {
				return fmt.Sprintf("a report of attempt %s has a cut end of journal %s at frame %d, and this disk has it no more", s.attempt, was.Stream.Journal, was.Sequence)
			}
		}
		for _, now := range d.disk.Cuts {
			if _, named := s.set.Through(now.Stream); named && now.Stream != s.set.Stream && !slices.Contains(s.set.Cuts(), now) {
				return fmt.Sprintf("a report of attempt %s has journal %s without the cut end at frame %d that is there now", s.attempt, now.Stream.Journal, now.Sequence)
			}
		}
	}
	return ""
}
