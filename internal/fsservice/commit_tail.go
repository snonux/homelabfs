package fsservice

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"git.buetow.org/homelabfs/internal/apply"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// Task f55: the commit path keeps a verified journal tail instead of
// rereading the whole journal for every commit.
//
// Per commit the service appends, fsyncs (Flush), then reads back from the
// segment file only the frames appended since the verified tail
// (segment.Cursor.Extend: same decode, sequence, digest, OPEN/SEAL and
// filename checks as a complete read), checks they continue the tail and the
// applied history (apply.AdvanceAppended: readHistory's checks, the history
// digest continued from its carried state), and advances both.
//
// The complete verification (a fresh segment.Reader through Recover and
// apply.Advance, which compares every frame with the applied history, then a
// complete rebuild of the tail) still runs:
//   - at every open or restart, before the first serve (New: Replay, then
//     rebuildTail);
//   - after any append, sync or read-back error: the service blocks (as
//     before) and the cursor is invalidated, so nothing continues from the
//     tail, and the next open verifies everything; a read-back error or an
//     unexpected tail on an otherwise healthy commit falls back to the
//     complete verification at once;
//   - whenever the tail segment's file identity or size is not what the tail
//     expects (segment.Cursor.Extend refuses);
//   - when the writer or the authority differs from the one the tail was
//     verified for (takeover; tailBound);
//   - before a checkpoint relies on the prefix: SuspendControlled's restart
//     capture (apply.SuspendRestart) reads and compares the complete history.
//     It refuses with Storage.Trim on (refuseTrimmed). A trim itself relies on
//     the checkpoint that names its floor, not on this tail (trim.go).
//
// What is weaker: damage to OLD journal bytes while the service runs is no
// longer found by the next commit, but by the background check below (within
// two passes; a pass takes at most max(Pass, pieces*BusyInterval) +
// BusyInterval, idle or under load, and a little more if the open segment grows
// late in it) or by the next complete verification. See docs/spec/Durability.md "Journal prefix verification".

// DefaultPrefixCheckPass is the default target time for one complete
// background pass over the verified journal. 5 minutes: at the default
// journal ceiling (segment Limits.Bytes, 1 GiB) that is about 3.6 MB/s of
// sequential reads and one SHA-256 per byte, a few percent of one core and
// of a homelab disk; for a typical journal of a few MiB it is a few hundred
// 64 KiB reads per pass. Old-byte damage on an idle volume is found within
// two passes (10 minutes).
const DefaultPrefixCheckPass = 5 * time.Minute

// DefaultPrefixCheckBusyInterval is the default guaranteed share under
// load: one 64 KiB piece per 100 ms (640 KiB/s, a fixed rate whatever the
// journal size), so a steady load cannot starve the check. Under such a load
// a pass takes at most max(Pass, pieces*BusyInterval) + BusyInterval: about
// 27 minutes at the 1 GiB journal ceiling, one Pass up to about 190 MiB.
const DefaultPrefixCheckBusyInterval = 100 * time.Millisecond

// DefaultPrefixCheckPieceBytes bounds one background read.
const DefaultPrefixCheckPieceBytes = 64 << 10

// PrefixCheck configures the background recheck of the verified journal
// prefix. The check cannot be turned off: it is what bounds how long damage to
// old journal bytes can stay unnoticed while the service runs.
type PrefixCheck struct {
	// Pass is the target time for one complete pass (zero: the default).
	// Pieces are spread evenly over it; a pass that fell behind while
	// commits were running spreads the rest over the time left (passPace).
	Pass time.Duration
	// PieceBytes bounds one read (zero: the default; at most 16 MiB).
	PieceBytes int
	// BusyInterval is the guaranteed share under load: while commands run
	// or wait, the check still reads one piece per BusyInterval once a
	// piece is due (zero: the default). It bounds both the cost under load
	// (PieceBytes per BusyInterval) and the pass time under load.
	BusyInterval time.Duration
}

func (p *PrefixCheck) normalize() bool {
	if p.Pass < 0 || p.PieceBytes < 0 || p.PieceBytes > 16<<20 || p.BusyInterval < 0 {
		return false
	}
	if p.BusyInterval == 0 {
		p.BusyInterval = DefaultPrefixCheckBusyInterval
	}
	if p.Pass == 0 {
		p.Pass = DefaultPrefixCheckPass
	}
	if p.PieceBytes == 0 {
		p.PieceBytes = DefaultPrefixCheckPieceBytes
	}
	return true
}

// commitTail is the verified journal tail and the background check's state.
type commitTail struct {
	mu        sync.Mutex
	cursor    *segment.Cursor
	writer    *segment.Writer
	authority record.Authority
	// complete counts complete verifications: at open and on the commit
	// path, whether they succeed or not.
	complete atomic.Uint64
	// busy counts commands the worker is executing; the background check
	// yields while it is nonzero or commands are queued.
	busy   atomic.Int32
	passes atomic.Uint64
	pieces atomic.Int64 // pieces (of at most PieceBytes) the check read
	shares atomic.Int64 // of those, pieces read while commands ran or waited
	// lastPieces and lastTook describe the latest complete pass: its size
	// in pieces, taken when it started, and its duration. Set before
	// passes is incremented.
	lastPieces atomic.Int64
	lastTook   atomic.Int64
	failure    atomic.Pointer[string]
	stop       chan struct{}
	done       chan struct{}
	once       sync.Once
	// stage is a test seam for crash injection between append, sync,
	// read-back and advance; nil in production.
	stage func(string) error
}

func (t *commitTail) hit(stage string) error {
	if t.stage == nil {
		return nil
	}
	return t.stage(stage)
}

// tailBound reports whether the tail may be continued: it is verified (a
// background failure invalidates it) and it was verified for this very
// writer and authority. t.mu is held.
func (s *Service) tailBound() bool {
	t := &s.tail
	return t.cursor != nil && t.cursor.Valid() && t.writer == s.writer && sameAuthority(t.authority, s.config.Authority)
}

func sameAuthority(a, b record.Authority) bool { return reflect.DeepEqual(a, b) }

// rebuildTail runs the complete segment verification and pins the result as
// the new tail. t.mu is held.
func (s *Service) rebuildTail(ctx context.Context) error {
	t := &s.tail
	t.cursor = segment.NewCursor(s.config.Source, s.config.Stream, s.recovery())
	t.writer, t.authority = nil, record.Authority{}
	// Pin only bytes equal to the applied history, which the complete
	// verification (Replay or Advance) has just compared with the journal:
	// bytes that changed in between are refused here, not pinned for the
	// background check to compare against. A trimmed journal starts after
	// the anchor, as the applied history does (S6).
	base, last := s.applied.HistorySpan()
	n := uint64(0)
	err := t.cursor.Refresh(ctx, func() { n = 0 }, func(e segment.Entry) error {
		if seq := e.Reference.Position.Sequence; seq != base+n+1 || !s.applied.HistoryFrameMatches(seq, e.Bytes) {
			return fmt.Errorf("%w: frame %d differs from the applied history", segment.ErrPrefixChanged, seq)
		}
		n++
		return nil
	})
	if err == nil && base+n != last {
		err = fmt.Errorf("%w: frames through %d, applied history through %d", segment.ErrPrefixChanged, base+n, last)
	}
	if err != nil {
		t.cursor.Invalidate()
		return err
	}
	a := s.config.Authority
	a.Members = slices.Clone(a.Members)
	t.writer, t.authority = s.writer, a
	return nil
}

// advanceSource reads back the frames the caller just appended and synced,
// verifies them and applies the selection (journalProtected). Errors leave
// the tail invalid; the caller blocks the service.
func (s *Service) advanceSource(ctx context.Context, selection apply.Selection) error {
	t := &s.tail
	t.mu.Lock()
	defer t.mu.Unlock()
	if s.tailBound() {
		var appended []segment.Entry
		err := t.cursor.Extend(ctx, func(e segment.Entry) error { appended = append(appended, e); return nil })
		if err == nil {
			if err = t.hit("read-back"); err != nil {
				t.cursor.Invalidate()
				return err
			}
			err = s.applied.AdvanceAppended(ctx, appended, selection)
			if !errors.Is(err, apply.ErrNeedsComplete) {
				if err != nil {
					t.cursor.Invalidate()
				}
				return err
			}
		}
		// The tail is not as expected, read-back failed, or the selection
		// reaches before the appended frames: verify completely.
	}
	return s.advanceComplete(ctx, selection)
}

// advanceComplete is the pre-f55 commit path, then a tail rebuild.
func (s *Service) advanceComplete(ctx context.Context, selection apply.Selection) error {
	t := &s.tail
	t.complete.Add(1)
	if t.cursor != nil {
		t.cursor.Invalidate()
	}
	reader, err := s.reader(ctx)
	if err != nil {
		return err
	}
	err = s.applied.Advance(ctx, reader, selection)
	closeErr := reader.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = t.hit("read-back"); err != nil {
		return err
	}
	return s.rebuildTail(ctx)
}

// startPrefixCheck launches the background check (New, after the first
// complete verification); stopPrefixCheck joins it (Close).
func (s *Service) startPrefixCheck() {
	t := &s.tail
	t.stop, t.done = make(chan struct{}), make(chan struct{})
	go s.runPrefixCheck()
}

func (s *Service) stopPrefixCheck() {
	t := &s.tail
	if t.stop == nil {
		return
	}
	t.once.Do(func() { close(t.stop) })
	<-t.done
}

var errPrefixCheckStopped = errors.New("prefix check stopped")

func (s *Service) runPrefixCheck() {
	t := &s.tail
	defer close(t.done)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-t.stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	for {
		start := time.Now()
		pieces, done, err := s.prefixPass(ctx, start)
		if err != nil {
			if ctx.Err() == nil && !errors.Is(err, errPrefixCheckStopped) {
				s.prefixFailed(err)
			}
			return
		}
		if done {
			t.lastPieces.Store(pieces)
			t.lastTook.Store(int64(time.Since(start)))
			t.passes.Add(1)
		}
		// One pass per Pass period, also on an idle volume.
		if err = sleepUntil(ctx, start.Add(s.config.PrefixCheck.Pass)); err != nil {
			return
		}
	}
}

// prefixPass rereads once every segment that is verified when it begins, less
// those that a trim takes meanwhile, and returns the pieces it planned. done is
// false when there was no verified tail to check (it is being rebuilt). It goes
// by first sequences: a trim moves the segments to lower numbers in the cursor,
// and a pass that counted would leave out as many as were trimmed behind it.
func (s *Service) prefixPass(ctx context.Context, start time.Time) (int64, bool, error) {
	return s.prefixPassBy(ctx, start, wallClock)
}

func (s *Service) prefixPassBy(ctx context.Context, start time.Time, clock passClock) (int64, bool, error) {
	segments, pieces := s.passSize()
	if len(segments) == 0 {
		return 0, false, nil
	}
	pace := passPace{s: s, clock: clock, end: start.Add(s.config.PrefixCheck.Pass), last: start}
	for i, first := range segments {
		pace.plan(s.piecesOf(segments[i:]))
		if err := s.checkSegment(ctx, first, pace.before); err != nil {
			return 0, false, err
		}
	}
	return pieces, true, nil
}

// passSize returns the first sequences of the verified segments, in order, and the
// pieces one pass reads,
// counted per segment (CheckVerified reads each segment in its own pieces).
func (s *Service) passSize() ([]uint64, int64) {
	t := &s.tail
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cursor == nil {
		return nil, 0
	}
	var segments []uint64
	pieces := int64(0)
	for i := range t.cursor.VerifiedSegments() {
		v, _ := t.cursor.Verified(i)
		segments = append(segments, v.First)
		pieces += s.piecesIn(v)
	}
	return segments, max(1, pieces)
}

// piecesOf returns the pieces of those of the segments that are still verified, at
// their size of now.
func (s *Service) piecesOf(segments []uint64) (pieces int64) {
	for _, first := range segments {
		if v, ok := s.tail.pinned(first); ok {
			pieces += s.piecesIn(v)
		}
	}
	return pieces
}

func (s *Service) piecesIn(v segment.VerifiedSegment) int64 {
	piece := int64(s.config.PrefixCheck.PieceBytes)
	return max(1, (v.Size+piece-1)/piece)
}

// passClock is the time of one pass: the wall clock, or a test's own.
type passClock struct {
	now   func() time.Time
	until func(context.Context, time.Time) error
}

var wallClock = passClock{now: time.Now, until: sleepUntil}

// passPace spreads the pieces of one pass over its period. Before each piece it
// divides the time that is left by the pieces that are left, so the first piece
// is read one interval after the start (nothing right after the complete
// verification at open) and the last one at the end of the period. What a pass
// has to read is not fixed at its start: the open segment grows until the pass
// comes to it, and a trim takes segments away. So the pieces left are counted
// again before each segment (plan).
//
// A pass that is late, after a load or because the process had no processor,
// does not read what it owes at once beside a client's commits: two reads of a
// pass are never closer than least. The delay goes evenly into the time left,
// or, if there is not enough, into the end of the pass.
type passPace struct {
	s     *Service
	clock passClock
	end   time.Time
	last  time.Time // the last read, at first the start of the pass
	read  int64     // pieces read
	left  int64     // pieces left, as planned before the current segment
}

func (p *passPace) plan(left int64) { p.left = left }

// least is the smallest time between two reads: BusyInterval, or the interval of
// a pass of this size, if that is smaller. A journal so large that its pass has to
// read faster than the guaranteed share still can, on an idle volume.
func (p *passPace) least() time.Duration {
	c := p.s.config.PrefixCheck
	return min(c.BusyInterval, c.Pass/time.Duration(max(1, p.read+p.left)))
}

// next is when the next piece is due.
func (p *passPace) next() time.Time {
	return p.last.Add(max(p.end.Sub(p.last)/time.Duration(max(1, p.left)), p.least()))
}

// before waits until the next piece is due, and then for the worker.
func (p *passPace) before(ctx context.Context) error {
	t := &p.s.tail
	if p.s.stopReason.Load() != nil {
		return errPrefixCheckStopped
	}
	if err := p.clock.until(ctx, p.next()); err != nil {
		return err
	}
	shared, err := p.yield(ctx)
	if err != nil {
		return err
	}
	if shared {
		t.shares.Add(1)
	}
	p.last = p.clock.now()
	p.read++
	p.left--
	t.pieces.Add(1)
	return nil
}

// yield waits while the worker runs a command or commands wait, but at
// most until BusyInterval after the last read (the guaranteed share): a
// steady load cannot starve the check, and its cost under load is a fixed
// rate, independent of journal size. shared reports a read under load.
func (p *passPace) yield(ctx context.Context) (bool, error) {
	t := &p.s.tail
	for t.busy.Load() > 0 || len(p.s.queue) > 0 {
		now, share := p.clock.now(), p.last.Add(p.s.config.PrefixCheck.BusyInterval)
		if !now.Before(share) {
			return true, nil
		}
		next := now.Add(time.Millisecond)
		if share.Before(next) {
			next = share
		}
		if err := p.clock.until(ctx, next); err != nil {
			return false, err
		}
	}
	return false, nil
}

// pinned returns the cursor's pin of the verified segment that starts at first.
func (t *commitTail) pinned(first uint64) (segment.VerifiedSegment, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cursor == nil {
		return segment.VerifiedSegment{}, false
	}
	return t.cursor.VerifiedFrom(first)
}

// checkSegment rechecks the verified segment that starts at first. Between
// the look at the cursor and the read, a SEAL publication may rename the file
// and a trim may unlink it. Both happen, as seen by whoever holds sourceCut, in
// one step with the cursor: a commit renames in its append and moves the cursor
// at its advance, a trim unlinks and then drops the segments (trimTo), each
// under one hold of the write side. So a missing file is decided under the read
// side: it is a failure if the cursor still names that very file, and only then.
//
// Otherwise the check goes on with what the cursor names now: the sealed name,
// or nothing once the segment is trimmed. It ends, however slow it is, for each
// round needs a new name in the cursor, and a segment gets one new name in its
// life, that of its SEAL.
func (s *Service) checkSegment(ctx context.Context, first uint64, before func(context.Context) error) error {
	for {
		v, ok := s.tail.pinned(first)
		if !ok {
			// Trimmed, or the cursor is invalid: then a complete verification
			// failed and the volume stops.
			return nil
		}
		err := segment.CheckVerified(ctx, s.config.Source, v, s.config.PrefixCheck.PieceBytes, before)
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		s.sourceCut.RLock()
		now, ok := s.tail.pinned(first)
		s.sourceCut.RUnlock()
		if ok && now.Name == v.Name {
			return fmt.Errorf("%w: %s missing", segment.ErrPrefixChanged, v.Name)
		}
	}
}

// prefixFailed fails closed: the service stops serving and the tail may not
// be continued; only a new service (complete verification) serves again.
func (s *Service) prefixFailed(err error) {
	t := &s.tail
	msg := err.Error()
	t.failure.Store(&msg)
	s.stopFor("journal-prefix-check-failed")
	t.mu.Lock()
	if t.cursor != nil {
		t.cursor.Invalidate()
	}
	t.mu.Unlock()
}

func sleepUntil(ctx context.Context, at time.Time) error {
	d := time.Until(at)
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
