package fsservice

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"

	"git.buetow.org/homelabfs/internal/apply"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// The pace of the journal history with Trim on (task ub5; the argument is
// docs/spec/Durability/03-reuse-trim-performance.md, "The pace of the
// history").
//
// A trim needs a SEAL and three checkpoints after it. The writer seals by
// segment bytes and the store checkpoints by catalog bytes and keys, while
// the history limits count frames, journal bytes, receipts and segments. No
// fixed pair of sizes fits them all: 4,096 frames of small writes are 2 MiB
// of journal, and 64 MiB of large writes are 2 MiB of catalog. So the limits
// themselves set the pace: whenever the history grew by 1/16 of any of them,
// the service takes a step. It waits for the previous step's checkpoint and
// trim, closes the segment, and has the store cut at the next applied
// operation. The sizes still cut and rotate earlier where they are smaller.
//
// At the cut of step k the floor is at the SEAL of step k-3 or later, so the
// journal and the receipts hold at most paceHeld steps, each longer by at
// most one command. trimLimits names the limits in which that does not fit.
//
// A volume that was trimmed once and runs with Trim off now (task rc5) keeps the
// part of the pace that the redo bound needs, and nothing else: see pacesRedo.

const (
	// paceShare: a step is due each 1/paceShare of a limit.
	paceShare = 16
	// lateShare replaces paceShare while more than half of a limit is used:
	// after a start on a history that Trim off, or runs too short for a
	// step, had filled.
	lateShare = 256
	// paceHeld bounds the steps whose history is retained.
	paceHeld = 5
	// paceFrames is the most frames one append of a batch and the rotations
	// around it add: MUTATION, COMMIT, the step's rotation and the batch's.
	paceFrames = 2 + 2*segment.RotationFrames
	// paceBytes is what a batch adds beside its data: headers, metadata, a
	// symlink's text and two rotations.
	paceBytes = 8<<10 + 2*segment.RotationBytes
)

// history is an amount of journal history, by the limits that count it.
type history struct{ frames, bytes, effects, segments int64 }

// anyOf reports whether f holds for one of the four amounts of h and o.
func (h history) anyOf(o history, f func(a, b int64) bool) bool {
	return f(h.frames, o.frames) || f(h.bytes, o.bytes) || f(h.effects, o.effects) || f(h.segments, o.segments)
}

// historyPace is the worker's account of the history since the last step.
type historyPace struct{ limits, grown history }

// historyLimits are the limits after configure filled the defaults.
func (c *Config) historyLimits() history {
	l := history{frames: int64(c.Apply.MaxFrames), bytes: min(c.Apply.MaxBytes, c.Segment.Recovery.Limits.Bytes), effects: int64(c.Storage.Limits.Operations), segments: int64(c.Segment.Recovery.Limits.Segments)}
	if l.effects == 0 {
		l.effects = 16384 // storage's default
	}
	if l.segments == 0 {
		l.segments = 1024 // segment's default
	}
	return l
}

// paceStep is the growth after which a step is due.
func paceStep(limit, share int64) int64 { return max(1, limit/share) }

// trimLimits returns one line for each limit in which, with Trim on, a
// growing command could meet the limit before the trim that makes room. It
// names the smallest value from which none does. The start logs the lines and
// goes on: such a volume is as safe as with Trim off, where the same limits
// hold and nothing makes room (docs, "Small limits").
func (c *Config) trimLimits() []string {
	l := c.historyLimits()
	growing := func(limit int64) int64 { return limit - limit/8 } // growingTier's share
	segments := func(limit int64) int64 { return int64(growingTier.segmentsFor(int(limit))) }
	var short []string
	for _, v := range []struct {
		name           string
		limit, command int64
		share          func(int64) int64
	}{
		{"Apply.MaxFrames", l.frames, paceFrames, growing},
		{journalBytes, l.bytes, int64(c.Limits.IOBytes) + paceBytes, growing},
		{"Storage.Limits.Operations", l.effects, 1, growing},
		{"Segment.Recovery.Limits.Segments", l.segments, 1, segments},
	} {
		if enough := roomFor(v.command, v.share); v.limit < enough {
			short = append(short, fmt.Sprintf("%s: below %d a command can get NO_SPACE before a trim makes room", c.limitsBelow(v.name, v.limit, enough), enough))
		}
	}
	return short
}

// journalBytes stands for the two limits of journal bytes.
const journalBytes = "journal bytes"

// limitsBelow says what the named limit is. Two limits count the journal's
// bytes: each one below enough is named, because raising one alone would not
// help.
func (c *Config) limitsBelow(name string, limit, enough int64) string {
	if name != journalBytes {
		return fmt.Sprintf("%s is %d", name, limit)
	}
	var names []string
	if n := c.Apply.MaxBytes; n < enough {
		names = append(names, fmt.Sprintf("Apply.MaxBytes is %d", n))
	}
	if n := c.Segment.Recovery.Limits.Bytes; n < enough {
		names = append(names, fmt.Sprintf("Segment.Recovery.Limits.Bytes is %d", n))
	}
	return strings.Join(names, " and ")
}

// roomFor is the smallest limit from which on the share holds paceHeld steps,
// each longer by one command. 7/8 of a limit less paceHeld/paceShare of it is
// 9/16 of it, so every limit from the first value on is enough: the 32 covers
// what the divisions and the segments' share round off.
func roomFor(command int64, share func(int64) int64) int64 {
	limit := paceHeld*command*16/9 + 32
	for paceHeld*(paceStep(limit-1, paceShare)+command) <= share(limit-1) {
		limit--
	}
	return limit
}

// logHistory logs at a start with Trim on how much of the history is used,
// and which limits leave no room for the steps before the next trim. A volume
// that Trim off had filled, its removes included, then stays full: a step
// needs a SEAL, a new segment and a command, and removes may use a limit to
// its end. Only a larger limit gets it going. The line names one that is
// enough for small commands, and when the old one is safe again: too early it
// would refuse the start. It is caution: such a volume may also recover by
// itself. A log line refuses no start, so without the counts there is none.
func (s *Service) logHistory(ctx context.Context) {
	if !s.config.Storage.Trim {
		return
	}
	held, err := s.heldHistory(ctx)
	if err != nil {
		return
	}
	s.logAtStart(fmt.Sprintf("history used: Apply.MaxFrames %d, %s %d, Storage.Limits.Operations %d, Segment.Recovery.Limits.Segments %d", held.frames, journalBytes, held.bytes, held.effects, held.segments))
	l := s.pace.limits
	for _, v := range []struct {
		name               string
		used, limit, small int64 // small: a step's frames and a small command
	}{
		{"Apply.MaxFrames", held.frames, l.frames, paceFrames},
		{journalBytes, held.bytes, l.bytes, paceBytes},
		{"Storage.Limits.Operations", held.effects, l.effects, 2},
		{"Segment.Recovery.Limits.Segments", held.segments, l.segments, 1},
	} {
		// While the history is long a step is due each 1/lateShare.
		need := v.used + (paceHeld-1)*(paceStep(v.limit, lateShare)+v.small)
		if need > v.limit && v.used > v.limit/2 {
			enough := need + need/4
			s.logTrim(fmt.Sprintf("%s; %d are used: the history is full or nearly so, and a trim may never come. To free it, start with %d or more and keep that until a start logs at most %d of them used; with the old value before that the volume may not start", s.config.limitsBelow(v.name, v.limit, enough), v.used, enough, v.limit/2))
		}
	}
}

func (s *Service) logTrim(line string) { s.logAtStart("Storage.Trim: " + line) }

func (s *Service) logAtStart(line string) {
	s.logf("start: %s", line)
}

func (s *Service) logf(format string, args ...any) {
	logf := s.config.Logf
	if logf == nil {
		logf = log.Printf
	}
	logf("fsservice: "+format, args...)
}

// pacesRedo reports whether the journal, by its bytes and frames, forces
// checkpoints: with Trim on, and with Trim off on a volume whose journal no
// longer goes back to genesis. There a start whose suffix is over the redo bound
// has nothing to rebuild from and fails closed, whatever the switch says. A
// volume that still has its genesis only loses the reuse, so it is not paced.
func (s *Service) pacesRedo() bool { return s.config.Storage.Trim || s.trimmedStart }

// startPace opens the account at a start: everything retained counts as
// grown, so runs shorter than a step still take steps. With Trim off only the
// suffix counts, and the start has just committed that.
func (s *Service) startPace(ctx context.Context) error {
	if !s.config.Storage.Trim {
		return nil
	}
	for _, line := range s.config.trimLimits() {
		s.logTrim(line)
	}
	held, err := s.heldHistory(ctx)
	s.pace = historyPace{limits: s.config.historyLimits(), grown: held}
	return err
}

func (s *Service) heldHistory(ctx context.Context) (history, error) {
	totals, err := s.applied.Store.Totals(ctx)
	u := s.writer.Usage()
	return history{u.Frames, u.Bytes, int64(totals.Receipts), int64(u.Segments)}, err
}

// historyDue reports whether the next batch takes a step. A step waits for
// the checkpoint and the trim of the one before, so commands cannot outrun
// the committer. The trim takes the source lock: the caller must not hold it.
func (s *Service) historyDue(ctx context.Context) (bool, error) {
	if !s.config.Storage.Trim {
		due := s.pacesRedo() && s.redoDue()
		if due {
			s.applied.Store.WaitTrimmed()
		}
		return due, nil
	}
	held, err := s.heldHistory(ctx)
	if err != nil {
		return false, err
	}
	share := int64(paceShare)
	if held.anyOf(s.pace.limits, func(used, limit int64) bool { return used > limit/2 }) {
		share = lateShare
	}
	due := s.pace.grown.anyOf(s.pace.limits, func(grown, limit int64) bool { return grown >= paceStep(limit, share) }) || s.redoDue()
	if due {
		s.applied.Store.WaitTrimmed()
	}
	return due, nil
}

// redoDue keeps the suffix a crash leaves within the redo bound (R5): a start
// over a floor that meets a longer one fails closed. The suffix is at most
// two steps: the next one waits for the commit of the first. A step is less
// than a quarter of the bound and one command; a command of a quarter or more
// is a step alone. So two steps fit while a command, with the step's SEAL, is
// at most half the bound, five checkpoint intervals. Counting the SEAL is
// extra caution, which no test holds: the first batch of the older step lies
// before the mark, is larger than a SEAL and counts too.
func (s *Service) redoDue() bool {
	frames, bytes := apply.RedoBound(s.config.Storage)
	return s.pace.grown.frames >= frames/4 || s.pace.grown.bytes >= bytes/4
}

// admitPaced is admitJournal for a batch before which a step is due. Near a
// limit the step's own rotation may not fit; a batch that fits without it
// then goes on without the step. The suffix grows by less than one segment that
// way: without a rotation nothing is admitted past the end of the open one. A
// step with Trim off rotates nothing and so never gives way.
func (s *Service) admitPaced(ctx context.Context, step bool, tier journalTier, id fsapi.UUID, payloads, later []any) (bool, error) {
	if !s.config.Storage.Trim {
		return step, s.admitJournal(ctx, tier, id, payloads, later, false)
	}
	err := s.admitJournal(ctx, tier, id, payloads, later, step)
	if step && errors.Is(err, fsapi.NoSpace) {
		return false, s.admitJournal(ctx, tier, id, payloads, later, false)
	}
	return step, err
}

// takeStep closes the segment, asks for the cut and starts the growth anew:
// the SEAL and the batch that follows are the first of the new step and
// count (grew). The SEAL precedes the batch's frames, so the cut at the
// batch's first applied operation is above it. The caller holds the source
// lock and has admitted the rotation. With Trim off there is no SEAL: only a
// trim needs one, and each would use up a segment that nothing gives back.
func (s *Service) takeStep(ctx context.Context) error {
	if s.config.Storage.Trim {
		if err := s.writer.Seal(ctx); err != nil {
			return err
		}
	}
	s.applied.Store.RequestCut()
	// The next append opens the segment after the SEAL. It is the step's own:
	// counted as growth, it would make the next step due at once under a
	// small limit of segments.
	s.pace.grown = history{segments: -1}
	return nil
}

// grew accounts one appended batch. No trim ran since before was read: the
// caller holds the source lock.
func (s *Service) grew(before segment.Usage, effects int) {
	if !s.pacesRedo() {
		return
	}
	u, g := s.writer.Usage(), &s.pace.grown
	g.frames += u.Frames - before.Frames
	g.bytes += u.Bytes - before.Bytes
	g.segments += int64(u.Segments - before.Segments)
	g.effects += int64(effects)
}
