package normalnode

// The disk of a node as its report has it (step S1, task ad5, T8;
// docs/spec/Takeover/13-building-the-messages.md, "The report of a node"). It is what a takeover plan reads, held to
// more: each own journal is named, all of it is durable, and nothing that is only not known is taken for a loss.

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// ErrReportDisk: the disk cannot be read whole now, so no report is written. Another try, or a new start, can end it.
var ErrReportDisk = errors.New("normalnode: no report is made of this node's disk")

// errAllReleased: only the checkpoint knows what they said, and a report on that base is of T8b.
var errAllReleased = errors.New("it had frames, and every one was released")

// reportDisk is one look. whole are the reports that are on it, torn the ends of own journals that a cut left.
type reportDisk struct {
	disk  survey.Disk
	whole []survey.Set
	torn  []*segment.OwnCutEnd
	left  int64 // what may still be read
}

// read looks at the disk and gives it with the mark that it deserves.
func (r *nodeReport) read(ctx context.Context) (*reportDisk, error) {
	d := r.look(ctx)
	if err := errors.Join(d.hangs, d.unknown, d.checkpointErr); err != nil || d.busy {
		return nil, fmt.Errorf("%w: %w", ErrReportDisk, errors.Join(err, stillLooks(d.busy)))
	}
	own, err := EarlierStreams(ctx, segment.ReadOnly(r.journals.backend), r.authority, r.self.Node, record.UUID{})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrReportDisk, err)
	}
	out := &reportDisk{disk: survey.Disk{Reporter: r.self, Lifetimes: r.lifetimes, LostRAM: r.lostRAM}, left: maxHistory}
	if err := r.readTorn(ctx, d, out); err != nil {
		return nil, err
	}
	for _, s := range d.streams {
		if err := r.readStream(ctx, s, out); err != nil {
			return nil, fmt.Errorf("%w: journal %s of node %s: %w", ErrReportDisk, s.stream.Journal, s.stream.Origin, err)
		}
	}
	if err := r.nameAll(ctx, own, out); err != nil {
		return nil, err
	}
	if d.checkpoint != nil {
		out.disk.Selected = d.checkpoint.slot
		for _, c := range d.checkpoint.sources {
			out.disk.Statements = append(out.disk.Statements, selection.Statement{Stream: c.Stream, Through: c.Through, Frame: c.Last})
		}
	}
	return out, r.mark(ctx, d.lost, own, out)
}

func stillLooks(busy bool) error {
	if busy {
		return errors.New("another look at it still runs")
	}
	return nil
}

// readTorn finds the own journals with a cut end.
func (r *nodeReport) readTorn(ctx context.Context, d planDisk, out *reportDisk) error {
	for _, s := range d.streams {
		if s.stream.Origin != r.self.Node || !onlyErrors(s.err, errOwnCut) || s.err == nil {
			continue
		}
		end, err := segment.FindOwnCutEnd(ctx, r.journals.backend, s.stream, r.journals.limits)
		if err != nil || end == nil {
			return fmt.Errorf("%w: the end of journal %s was cut off, and now it is not: %w", ErrReportDisk, s.stream.Journal, errors.Join(err, errLookedBeside))
		}
		out.torn = append(out.torn, end)
	}
	return nil
}

// readStream takes one stream of the look, whole and durable. A copy is in doubt beside a torn own journal, which can
// have confirmed more of it. That adds nothing here: the torn end is a mark on all of the disk, or no work at all.
func (r *nodeReport) readStream(ctx context.Context, s planStream, out *reportDisk) error {
	if !s.stream.Journal.Valid() {
		return nil // a node without a copy here, only a line of the plan
	}
	dir, may := segment.OriginDirectory(s.stream), errOwnCut
	if s.stream.Origin != r.self.Node {
		dir, may = receiver.CopyDirectory(s.stream), errOwnUnknown
	}
	if s.err != nil && (len(out.torn) == 0 || !onlyErrors(s.err, may)) {
		return s.err
	}
	if s.src == nil {
		return errors.New("there is no way to read it")
	}
	if err := segment.SyncDirectory(ctx, r.journals.backend, dir); err != nil {
		return err
	}
	j := survey.Journal{Stream: s.stream}
	_, err := s.src.EachBack(ctx, func(raw []byte, _ record.NormalRef) (bool, error) {
		if out.left -= int64(len(raw)); out.left < 0 {
			return false, fmt.Errorf("%w: more than %d bytes of frames", survey.ErrTooLarge, int64(maxHistory))
		}
		j.Frames = append(j.Frames, raw)
		return true, nil
	})
	if err != nil {
		return err
	}
	if next, err := s.src.NextWithin(ctx); err != nil || len(j.Frames) == 0 && next > 1 {
		return errors.Join(err, errAllReleased)
	}
	slices.Reverse(j.Frames)
	out.disk.Journals = append(out.disk.Journals, j)
	if s.stream.Origin != r.self.Node {
		return nil
	}
	sets, err := survey.Find(r.authority, r.promise, j.Frames)
	out.whole = append(out.whole, sets...)
	return err
}

// nameAll adds the own journals that the look left out, which a round of the catch-up does with those that have no
// frame. A report that does not name one cannot tell later whether it was there.
func (r *nodeReport) nameAll(ctx context.Context, own []record.OriginStream, out *reportDisk) error {
	for _, stream := range own {
		if slices.ContainsFunc(out.disk.Journals, func(j survey.Journal) bool { return j.Stream == stream }) {
			continue
		}
		s, end, err := segment.LookAtOriginSource(ctx, r.journals.backend, stream, r.journals.limits)
		if err != nil || end != nil || s.Next() != 1 {
			return fmt.Errorf("%w: journal %s is here and the look did not have it. A new start of this daemon reads all: %w", ErrReportDisk, stream.Journal, errors.Join(err, errLookedBeside))
		}
		out.disk.Journals = append(out.disk.Journals, survey.Journal{Stream: stream})
	}
	return nil
}

// mark says what makes the report UNKNOWN: the disk may have lost an own frame that somebody was told of. A person
// clears it, and no repair takes it away (docs/spec/Takeover/01, "A seal can end too early").
func (r *nodeReport) mark(ctx context.Context, lost bool, own []record.OriginStream, out *reportDisk) error {
	if lost {
		out.disk.Mark = "this disk lost frames once"
		return nil
	}
	seals, err := r.sealed(ctx)
	if err != nil {
		return err
	}
	for _, end := range out.torn {
		if !r.behindTheSeal(end, out.whole, seals) {
			out.disk.Mark = fmt.Sprintf("the last write to journal %s was cut off at frame %d", end.Stream.Journal, end.Sequence)
			return nil
		}
	}
	for _, stream := range own {
		for _, dir := range []string{segment.TornEvidenceDirectory(stream), segment.SuffixEvidenceDirectory(stream)} {
			kept, err := namesIn(ctx, r.journals.backend, dir)
			if err != nil {
				return fmt.Errorf("%w: %w", ErrReportDisk, err)
			}
			if len(kept) > 0 {
				out.disk.Mark = fmt.Sprintf("an end of journal %s was set aside", stream.Journal)
				return nil
			}
		}
	}
	return nil
}

// behindTheSeal reports whether a cut end is surely no work. Only the launch of a journal writes there. When it made its
// seal the journal ended before the first frame of that, and took no more work: whatever lies at the place of a frame
// of the seal is what is left of that frame. The same goes for what comes behind a whole report.
func (r *nodeReport) behindTheSeal(end *segment.OwnCutEnd, whole []survey.Set, seals map[record.UUID]survey.Set) bool {
	for _, s := range whole {
		if s.Stream == end.Stream {
			return end.Sequence >= s.After()
		}
		if _, named := s.Through(end.Stream); !named {
			return true // of a later launch
		}
	}
	return slices.ContainsFunc(slices.Collect(maps.Values(seals)), func(s survey.Set) bool {
		return s.Stream == end.Stream && end.Sequence >= s.First && end.Sequence < s.After()
	})
}

// sealed are the seals of this attempt at this node. One that is no report of it is damage, and refused.
func (r *nodeReport) sealed(ctx context.Context) (map[record.UUID]survey.Set, error) {
	all, err := r.seals.all(ctx)
	if err != nil {
		return nil, err
	}
	out := map[record.UUID]survey.Set{}
	for launch, frames := range all {
		s, err := survey.ReadSet(r.authority, r.promise, frames)
		if err == nil && s.Reporter() != (record.Launch{Node: r.self.Node, Incarnation: launch}) {
			err = errors.New("it is of another launch")
		}
		if err != nil {
			return nil, fmt.Errorf("%w: launch %s: %w", errSealDamaged, launch, err)
		}
		out[launch] = s
	}
	return out, nil
}

// onlyErrors reports whether err is made of nothing but is, or nil. errors.Is would find it beside others.
func onlyErrors(err, is error) bool {
	if err == nil || err == is {
		return true
	}
	switch e := err.(type) {
	case interface{ Unwrap() []error }:
		all := e.Unwrap()
		return len(all) > 0 && !slices.ContainsFunc(all, func(err error) bool { return !onlyErrors(err, is) })
	case interface{ Unwrap() error }:
		inner := e.Unwrap()
		return inner != nil && onlyErrors(inner, is)
	}
	return false
}
