package normalnode

// The disk of a node as its report has it (step S1, task ad5, T8;
// docs/spec/Takeover/13-building-the-messages.md, "The report of a node"). It is what a takeover plan reads, held to
// more: each own journal is named, all of it is durable, and nothing that is only not known is taken for a loss.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// ErrReportDisk: the disk cannot be read whole now, so no report is written. Another try, or a new start, can end it,
// but not more frames of work than a report reads (survey.ErrTooLarge).
var ErrReportDisk = errors.New("normalnode: no report is made of this node's disk")

// errAllReleased: only the checkpoint knows what they said. A report on that base is not built.
var errAllReleased = errors.New("it had frames, and every one was released")

// reportDisk is one look. whole are the reports that are on it, torn the ends of own journals that a cut left, and seals
// those of every attempt.
type reportDisk struct {
	disk  survey.Disk
	whole []survey.Set
	torn  []*segment.OwnCutEnd
	seals []keptSeal
	left  int64 // what may still be read of work (record.WorkOf)
	room  int64 // what may still be kept of the reports and seals of this attempt
	names int64 // and of the names of what earlier attempts left
}

// mostWork is how much work this node reads for a report, counted by record.WorkOf.
func (r *nodeReport) mostWork() int64 {
	return cmp.Or(r.most, record.MaxReportWork+record.ReportWorkMargin)
}

// errReportRoom: the reports on this disk are more than this node takes into its memory. That is not its work, and no
// other limit counts them. Three reports that each passed maxReport always have room: only they count, each as its reporter
// made it. The frame around each frame of another node's report counts nowhere, as record.MaxReportStarts bounds these.
var errReportRoom = fmt.Errorf("%w: more than %d MiB of reports and their seals", survey.ErrTooLarge, maxSealed>>20)

// maxNames is the most that a look keeps in memory of what earlier attempts left. It is found at S1, never at S2. No plan counts
// it: whoever has any of it has closed the authority already.
const maxNames = 64 << 20

var errReportNames = fmt.Errorf("%w: earlier attempts left more than %d MiB of names", survey.ErrTooLarge, maxNames>>20)

// nameRoom is about what a name of a frame takes in memory.
const nameRoom = 320

func (d *reportDisk) takes(bytes int) error {
	if d.room -= int64(bytes); d.room < 0 {
		return errReportRoom
	}
	return nil
}

func (d *reportDisk) takesNames(bytes int) error {
	if d.names -= int64(bytes); d.names < 0 {
		return errReportNames
	}
	return nil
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
	out := &reportDisk{disk: survey.Disk{Reporter: r.self, Lifetimes: r.lifetimes, LostRAM: r.lostRAM}, left: r.mostWork(), room: cmp.Or(r.mostReports, 3*r.most, maxSealed), names: cmp.Or(r.mostNames, maxNames)}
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
	// A round of a serving node has its own journal last, and a report lists them in order.
	slices.SortFunc(out.disk.Journals, func(x, y survey.Journal) int { return compareStreams(x.Stream, y.Stream) })
	return out, r.mark(ctx, d.lost, own, out)
}

func stillLooks(busy bool) error {
	if busy {
		return errors.New("another look at it still runs")
	}
	return nil
}

// readTorn finds the own journals with a cut end, which has to be the one that the look had.
func (r *nodeReport) readTorn(ctx context.Context, d planDisk, out *reportDisk) error {
	for _, s := range d.streams {
		if s.stream.Origin != r.self.Node || s.cut == nil || !onlyErrors(s.err, errOwnCut) {
			continue
		}
		end, err := segment.FindOwnCutEnd(ctx, r.journals.backend, s.stream, r.journals.limits)
		if err != nil || end == nil || end.TornTail != s.cut.TornTail {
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
	if err := r.durable(ctx, dir); err != nil {
		return err
	}
	j, err := r.framesOf(ctx, s, out)
	if err != nil {
		return err
	}
	if next, err := s.src.NextWithin(ctx); err != nil || len(j.Frames)+len(j.Left) == 0 && next > 1 {
		return errors.Join(err, errAllReleased)
	}
	out.disk.Journals = append(out.disk.Journals, j)
	if s.stream.Origin != r.self.Node {
		return nil
	}
	sets, err := survey.Find(r.authority, r.promise, j.Frames)
	out.whole = append(out.whole, sets...)
	return err
}

// framesOf reads a stream. Of the reports of other attempts it keeps the names alone.
func (r *nodeReport) framesOf(ctx context.Context, s planStream, out *reportDisk) (survey.Journal, error) {
	j := survey.Journal{Stream: s.stream}
	leaver, err := survey.NewLeaver(r.authority)
	if err != nil {
		return j, err
	}
	_, err = s.src.EachBack(ctx, func(raw []byte, ref record.NormalRef) (bool, error) {
		if !segment.RecoveryKind(ref.Kind) { // a report must not keep its own repeat away, nor another one that is kept
			if out.left -= record.WorkOf(raw); out.left < 0 {
				return false, fmt.Errorf("%w: more than %d bytes of work, each frame with 1 KiB more", survey.ErrTooLarge, r.mostWork())
			}
			j.Frames = append(j.Frames, raw)
			return true, nil
		}
		attempt, size, report, err := survey.AttemptOf(raw)
		if err != nil {
			return false, err
		}
		switch {
		case !report:
			j.Frames = append(j.Frames, raw)
			return true, out.takesNames(len(raw))
		case attempt == r.promise.Transition:
			j.Frames = append(j.Frames, raw)
			return true, out.takes(size)
		}
		l, size, err := leaver.Leave(raw)
		if err != nil {
			return false, err
		}
		j.Left = append(j.Left, l)
		return true, out.takesNames(size)
	})
	slices.Reverse(j.Frames)
	slices.Reverse(j.Left)
	return j, err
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

// durable syncs the files of a journal once in a launch. What an earlier launch did not sync is synced then, and what
// this one writes it syncs itself.
func (r *nodeReport) durable(ctx context.Context, dir string) error {
	m := r.memory()
	if m.synced[dir] {
		return nil
	}
	if err := segment.SyncDirectory(ctx, r.journals.backend, dir); err != nil {
		return err
	}
	m.synced[dir] = true
	return nil
}

// mark says what makes the report UNKNOWN: the disk may have lost an own frame that somebody was told of. A person
// clears it, and no repair takes it away (docs/spec/Takeover/01, "A seal can end too early").
func (r *nodeReport) mark(ctx context.Context, lost bool, own []record.OriginStream, out *reportDisk) (err error) {
	if out.seals, err = r.sealed(ctx, out); err != nil {
		return err
	}
	if lost {
		out.disk.Mark = "this disk lost frames once"
		return nil
	}
	takes := r.journals.cuts.Load()
	for _, end := range out.torn {
		if out.noWork(end.Stream, end.Sequence) {
			continue
		}
		if !takes {
			out.disk.Mark = fmt.Sprintf("the last write to journal %s was cut off at frame %d", end.Stream.Journal, end.Sequence)
			return nil
		}
		out.disk.Cuts = append(out.disk.Cuts, end.TornTail)
	}
	slices.SortFunc(out.disk.Cuts, func(x, y record.TornTail) int { return compareStreams(x.Stream, y.Stream) })
	if out.disk.Mark = cmp.Or(out.cutsSince(), out.behindASeal()); out.disk.Mark != "" {
		return nil
	}
	for _, stream := range own {
		if out.disk.Mark, err = r.aside(ctx, stream, out); err != nil || out.disk.Mark != "" {
			return err
		}
	}
	return nil
}

// behindASeal holds each seal of this node against the disk: a report said that these frames are there, and no trim
// runs under an authority that is closed. A disk that has less was set back.
func (d *reportDisk) behindASeal() string {
	for _, s := range d.seals {
		for _, last := range endsOf(s.set) {
			if !d.holds(last) {
				return fmt.Sprintf("a report of attempt %s has journal %s up to frame %d, and this disk has not: it was set back", s.attempt, last.Stream.Journal, last.Sequence)
			}
		}
	}
	return ""
}

// evidenceDisk is a disk as far as names are read from it.
type evidenceDisk interface {
	OpenDir(context.Context, string) (vfs.Dir, error)
}

// evidenceOf are the two directories for the ends of a journal that somebody set aside.
func evidenceOf(stream record.OriginStream) []string {
	return []string{segment.TornEvidenceDirectory(stream), segment.SuffixEvidenceDirectory(stream)}
}

// aside is the mark of an own journal of which an end was set aside, by the repair or by an emergency tool. The name
// of a cut frame has its place; that of a cut seal has not, and says enough where only a report can be behind the work.
func (r *nodeReport) aside(ctx context.Context, stream record.OriginStream, out *reportDisk) (string, error) {
	for _, dir := range evidenceOf(stream) {
		names, err := namesIn(ctx, r.journals.backend, dir)
		if err != nil {
			return "", fmt.Errorf("%w: %w", ErrReportDisk, err)
		}
		for _, name := range names {
			place, ok := segment.AsidePlace(name)
			if !ok || dir != segment.TornEvidenceDirectory(stream) || !out.noWork(stream, place) {
				return fmt.Sprintf("an end of journal %s was set aside", stream.Journal), nil
			}
		}
	}
	return "", nil
}

// noWork reports whether what a cut left at this place of an own journal is surely no work. Only the launch of a journal
// writes there. When it made a seal the journal ended before the first frame of that, and took no more work, whatever
// attempt it was for: what lies behind is what is left of a report. So is all of a journal that a whole report
// does not name, as a later launch made it.
func (d *reportDisk) noWork(stream record.OriginStream, place uint64) bool {
	for _, s := range d.whole {
		_, named := s.Through(stream)
		named = named || slices.ContainsFunc(s.Cuts(), func(c record.TornTail) bool { return c.Stream == stream })
		if s.Stream == stream || !named {
			return s.Stream != stream || place >= s.First
		}
	}
	return slices.ContainsFunc(d.seals, func(s keptSeal) bool { return s.set.Stream == stream && place >= s.set.First })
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
