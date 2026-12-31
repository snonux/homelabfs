package survey

import (
	"bytes"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// ErrSet refuses frames that are not one whole report of a node.
var ErrSet = errors.New("survey: these frames are not the whole report of one node")

// ErrBroken: a disk does not have any more what the report on it says, or has work behind it.
var ErrBroken = errors.New("survey: the disk does not agree with the report that is on it")

// Set is the report of one node as it is on its disk and travels (task ad5, T8): one close report for each of its
// lifetimes, as frames that follow each other in the journal of the launch that reports. The record of that
// launch itself is the last one and ends the set, so that a part of a set is never taken for the whole.
type Set struct {
	Stream  record.OriginStream
	First   uint64
	Records []record.OriginCloseReport
	Refs    []record.NormalRef
	Frames  [][]byte
}

// Reporter is the launch that made the set.
func (s Set) Reporter() record.Launch { return s.Refs[len(s.Refs)-1].Creator }

// After is the sequence behind the set.
func (s Set) After() uint64 { return s.First + uint64(len(s.Refs)) }

// Unknown reports whether the disk had a mark: such a report proves nothing, and the closure waits.
func (s Set) Unknown() bool { return s.Records[len(s.Records)-1].State == 1 }

// lostRAM is what the launch that reports says of its own RAM. The records before the last one are of earlier starts.
func (s Set) lostRAM() bool { return s.Records[len(s.Records)-1].LostRAM }

// Through is how far the set has the own journal stream, false if it does not name it. A set without any
// frontier has only empty journals.
func (s Set) Through(stream record.OriginStream) (uint64, bool) {
	for _, r := range s.Records {
		for _, f := range r.Frontiers {
			if f.Stream == stream {
				return f.Durable, true
			}
		}
	}
	return 0, false
}

// Encode makes the set of r as the frames of stream from first on.
func Encode(stream record.OriginStream, first uint64, at record.Time, r Report) (Set, error) {
	last := func(c record.OriginCloseReport) bool { return c.Origin == c.Reporter }
	records := slices.DeleteFunc(slices.Clone(r.Records), last)
	i := slices.IndexFunc(r.Records, last)
	if i < 0 {
		return Set{}, fmt.Errorf("%w: the launch that reports has no record of itself", ErrInput)
	}
	out := Set{Stream: stream, First: first, Records: append(records, r.Records[i])}
	for i, c := range out.Records {
		raw, err := record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: first + uint64(i), Operation: c.Promise.Transition, Creator: c.Reporter, Observed: at, Payload: c})
		if err != nil {
			return Set{}, fmt.Errorf("the report of launch %s: %w", c.Origin.Incarnation, err)
		}
		if len(raw) > record.MaxForwardedFrame {
			return Set{}, fmt.Errorf("%w: launch %s, %d bytes, and no node could keep it for another", ErrTooLarge, c.Origin.Incarnation, len(raw))
		}
		ref, err := record.NormalReference(raw)
		if err != nil {
			return Set{}, err
		}
		out.Refs, out.Frames = append(out.Refs, ref), append(out.Frames, raw)
	}
	return out, nil
}

// ReadSet takes frames as the whole report of one admitted node of a under p, and nothing less or more. It shows
// that they belong together, not that they are true: whose disk said it is the sender's word.
func ReadSet(a record.NormalAuthority, p record.TransitionPromise, frames [][]byte) (Set, error) {
	c, err := scopeOf(a)
	if err != nil {
		return Set{}, err
	}
	want, err := record.EncodeTransitionPromise(p)
	if err != nil || p.PredecessorAuthority != c.hash {
		return Set{}, fmt.Errorf("%w: the promise is of another authority", ErrInput)
	}
	var s Set
	for i, raw := range frames {
		r, ref, err := decode(raw)
		if err != nil {
			return Set{}, fmt.Errorf("%w: frame %d: %w", ErrSet, i+1, err)
		}
		report, ok := r.Payload.(record.OriginCloseReport)
		if !ok {
			return Set{}, fmt.Errorf("%w: frame %d is no close report", ErrSet, i+1)
		}
		if got, err := record.EncodeTransitionPromise(report.Promise); err != nil || !bytes.Equal(got, want) {
			return Set{}, fmt.Errorf("%w: frame %d is under another promise", ErrSet, i+1)
		}
		if i == 0 {
			s.Stream, s.First = ref.Stream, ref.Sequence
		}
		s.Records, s.Refs, s.Frames = append(s.Records, report), append(s.Refs, ref), append(s.Frames, raw)
	}
	return s, s.check(c)
}

// check is what the frames of a set owe each other.
func (s Set) check(c scope) error {
	if len(s.Refs) == 0 || !c.journal(s.Stream) {
		return fmt.Errorf("%w: no frame of a journal of this authority", ErrSet)
	}
	seen := map[record.Launch]bool{}
	for i, r := range s.Records {
		ref, last := s.Refs[i], i == len(s.Records)-1
		switch {
		case ref.Stream != s.Stream || ref.Sequence != s.First+uint64(i):
			return fmt.Errorf("%w: frame %d does not follow the one before", ErrSet, i+1)
		case r.Reporter != ref.Creator || r.Reporter != s.Reporter() || r.Reporter.Node != s.Stream.Origin:
			return fmt.Errorf("%w: frame %d is of another reporter", ErrSet, i+1)
		case seen[r.Origin]:
			return fmt.Errorf("%w: launch %s twice", ErrSet, r.Origin.Incarnation)
		case (r.Origin == r.Reporter) != last:
			return fmt.Errorf("%w: it does not end with the record of the launch that reports", ErrSet)
		case (r.State == 1) != s.Unknown():
			return fmt.Errorf("%w: one disk, and only some of its records are UNKNOWN", ErrSet)
		}
		seen[r.Origin] = true
	}
	if err := s.checkCuts(); err != nil {
		return err
	}
	if through, _ := s.Through(s.Stream); through+1 != s.First { // the beginning of the set is missing
		return fmt.Errorf("%w: it begins at frame %d and has its own journal up to frame %d", ErrSet, s.First, through)
	}
	return nil
}

// Find gives the whole sets under p in the frames of one journal, in order. What is there of a set that a crash
// ended is passed over. Of the other frames it reads the headers alone: they come from a reader that decoded each one.
func Find(a record.NormalAuthority, p record.TransitionPromise, frames [][]byte) ([]Set, error) {
	var out []Set
	begin, before, by := -1, uint64(0), record.Launch{}
	for i, raw := range frames {
		at, err := record.PlaceOf(raw)
		if err != nil {
			return nil, err
		}
		if at.Sequence != before+1 { // what lay between is not here (Journal.Left)
			begin = -1
		}
		if before = at.Sequence; at.Kind != record.NormalCloseKind {
			begin = -1
			continue
		}
		r, err := record.DecodeNormal(raw)
		if err != nil {
			return nil, err
		}
		c, ok := r.Payload.(record.OriginCloseReport)
		if !ok || c.Promise.Transition != p.Transition {
			begin = -1
			continue
		}
		if begin < 0 || c.Reporter != by { // the next launch goes on in this journal, behind what a cut left of the report before
			begin, by = i, c.Reporter
		}
		if c.Origin != c.Reporter {
			continue
		}
		s, err := ReadSet(a, p, frames[begin:i+1])
		if err != nil {
			return nil, err
		}
		out, begin = append(out, s), -1
	}
	return out, nil
}

// Confirm holds the set against the disk that it is on, read again, and gives the report that it was made of. The
// disk has to have exactly what the set says, its cut ends too, and behind it nothing but what a recovery writes. d.Mark is of
// now: a set that was sealed without one does not stand beside it.
func (s Set) Confirm(a record.NormalAuthority, d Disk) (Report, error) {
	var journals []Journal
	for _, j := range d.Journals {
		if j.Stream.Origin != s.Reporter().Node {
			journals = append(journals, j)
			continue
		}
		cut, named, err := s.cut(j)
		if err != nil {
			return Report{}, err
		}
		if named {
			journals = append(journals, cut)
		}
	}
	r, err := s.resealer(a, d, journals)
	if err != nil {
		return Report{}, err
	}
	readFor(journals, r)
	return s.same(r, d, nil)
}

// resealer seals s once more, of d with journals, which have nothing of its reporter behind the set (cut).
func (s Set) resealer(a record.NormalAuthority, d Disk, journals []Journal) (*sealer, error) {
	sealed := Disk{Reporter: s.Reporter(), LostRAM: s.lostRAM(), Unread: d.Unread, Mark: d.Mark, Statements: d.Statements, Selected: d.Selected, Cuts: d.Cuts, Journals: journals}
	if s.Unknown() && d.Mark == "" {
		sealed.Mark = "the report was sealed with a mark"
	}
	for _, r := range s.Records {
		sealed.Lifetimes = append(sealed.Lifetimes, r.Origin)
	}
	return sealerOf(a, s.Records[0].Promise, sealed)
}

// same is the report that again makes, if it is s byte for byte. With a start, again has nothing of what lies below it, and what s says of
// that is taken from s.
func (s Set) same(again *sealer, d Disk, start *Start) (Report, error) {
	r, err := again.report(s.Records[0].Promise)
	if err != nil {
		return Report{}, err
	}
	start.restores(s.Records, r.Records, again.frontiers())
	first, err := record.DecodeNormal(s.Frames[0])
	if err != nil {
		return Report{}, err
	}
	now, err := Encode(s.Stream, s.First, first.Observed, r)
	if err != nil {
		return Report{}, err
	}
	if !slices.EqualFunc(now.Frames, s.Frames, bytes.Equal) {
		return Report{}, fmt.Errorf("%w: sealed again it is another report. The disk was set back, lost frames or got others (now: %s%s)", ErrBroken, r.Disk.Unread, d.Mark)
	}
	return r, nil
}

// cut is j as it was when the set was sealed. named is false for a journal that was empty, or not there yet. It reads the
// headers alone: what stays in j is decoded by the seal, and what does not was decoded by the reader of the disk.
func (s Set) cut(j Journal) (out Journal, named bool, err error) {
	through, named := s.Through(j.Stream)
	out.Stream = j.Stream
	for _, raw := range j.Frames {
		ref, err := record.PlaceOf(raw)
		if err != nil {
			return out, named, err
		}
		if ref.Sequence <= through {
			out.Frames = append(out.Frames, raw)
		} else if !segment.RecoveryKind(ref.Kind) {
			return out, named, fmt.Errorf("%w: frame %d of journal %s is work behind the seal", ErrBroken, ref.Sequence, j.Stream.Journal)
		}
	}
	for _, l := range j.Left { // none is work
		if l.Ref.Sequence <= through {
			out.Left = append(out.Left, l)
		}
	}
	return out, named, nil
}
