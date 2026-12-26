package fsservice

import (
	"context"
	"fmt"
	"sync"

	"git.buetow.org/homelabfs/internal/apply"
	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/storage"
)

// Journal trim (storage step S6, task k55 part 2;
// docs/design/Storage-core-S5-plan.md 4, 6.1 and 7). With Storage.Trim on
// (it requires Reuse), the store's committer chooses a floor for every
// record (C3) and, after the record is reread (C5), calls Trim here: T2.
// Trim takes the source lock, so no append, read-back or complete
// verification runs while segments go, and unlinks
// the closed segments at or below the floor, oldest first, a directory
// sync after each (segment.TrimClosed). The background recheck does run
// meanwhile: it takes the lock only to decide a missing file (checkSegment). The writer, the verified tail and
// the start position of every later read move to the floor. The worker
// then drops the applied history, the selection, the operation IDs and the
// release citations at or below it before its next journal command
// (syncWindow), so memory follows the retained journal.
//
// A start reads the floor of the kept record first (startAnchor): a
// trimmed journal is read from the floor, or from the record's next_floor
// when the commit that raised the floor to it was lost (D4, R2), skipping
// leftovers of an interrupted trim. A trimmed volume has no genesis: a
// refused reuse fails closed instead of rebuilding.

// TrimStatus reports the journal trim of this service.
type TrimStatus struct {
	// Enabled is Storage.Trim.
	Enabled bool
	// Anchor is the journal floor the retained journal starts after (zero
	// for genesis); Trims counts trims that unlinked segments and Removed
	// the segments they unlinked; Failures counts refused or failed trims
	// and Last is the last such error ("" if none). A failed trim leaves
	// files behind for the next one; it does not stop serving.
	Anchor index.Mark
	// Window is the sequence the applied history and selection start
	// after: the worker drops them to Anchor before its next journal
	// command.
	Window uint64
	// Synced is the number of segment files J0 synced at this start (S6b
	// plan section 6: at most the suffix's segments; every segment when the
	// start replays from genesis). Its last run counts.
	Synced   int
	Trims    int
	Removed  int
	Failures int
	Last     string
}

// trimState is the service side of T2.
type trimState struct {
	mu     sync.Mutex
	status TrimStatus
	// ready opens T2 once the service serves: commits of the start's
	// replay or redo raise floors but unlink nothing. Then the start
	// itself trims to its anchor (trimLeftovers).
	ready bool
}

// Trim reports the journal trim.
func (s *Service) Trim() TrimStatus {
	s.trim.mu.Lock()
	defer s.trim.mu.Unlock()
	st := s.trim.status
	st.Enabled = s.config.Storage.Trim
	return st
}

// trimmer is the service's storage.TrimmedJournal.
type trimmer struct{ s *Service }

func (t trimmer) Trim(ctx context.Context, floor index.Mark) error {
	err := t.s.trimJournal(ctx, floor)
	if t.s.history != nil {
		t.s.copyHistory(nil)
	}
	return err
}

// trimJournal is T2 for one committed floor.
func (s *Service) trimJournal(ctx context.Context, floor index.Mark) error {
	s.trim.mu.Lock()
	ready := s.trim.ready
	s.trim.mu.Unlock()
	if !ready || storage.MarkSequence(floor) == 0 {
		return nil
	}
	s.sourceCut.Lock()
	defer s.sourceCut.Unlock()
	return s.trimTo(ctx, floor)
}

// trimTo is trimJournal under the source lock, which the caller holds.
func (s *Service) trimTo(ctx context.Context, floor index.Mark) error {
	ref := apply.FrameOf(floor)
	fp := s.config.Storage.Failpoints
	fail := func(stage string) error {
		if fp == nil {
			return nil
		}
		return fp.Hit(ctx, failpoint.Name("storage."+stage))
	}
	removed, err := segment.TrimClosed(ctx, s.config.Source, s.config.Stream, s.config.Segment.Recovery.Limits, ref, fail)
	if len(removed) > 0 {
		s.writer.Released(removed)
	}
	if err == nil || len(removed) > 0 {
		if storage.MarkSequence(floor) > storage.MarkSequence(s.anchor) {
			s.anchor = floor
		}
		s.tail.mu.Lock()
		if s.tail.cursor != nil {
			s.tail.cursor.DropThrough(ref)
		}
		s.tail.mu.Unlock()
	}
	s.trim.mu.Lock()
	defer s.trim.mu.Unlock()
	s.trim.status.Anchor = s.anchor
	if len(removed) > 0 {
		s.trim.status.Trims++
		s.trim.status.Removed += len(removed)
	}
	if err != nil {
		s.trim.status.Failures++
		s.trim.status.Last = err.Error()
	}
	return err
}

// Window defaults with Trim on (S6, B6; design 4.1, 5.3): 8 MiB segments
// (D7, I/2) and a retained journal of at most 512 MiB. The window's frame
// count is bounded by those bytes; no separate frame limit is added at S6.
const (
	trimSegmentBytes = 8 << 20
	trimWindowBytes  = 512 << 20
)

// refuseTrimmed is K9 (S6, B6): the controlled cut, its journal info and
// the controlled suspend read, export or rebuild from the complete history
// and the catalog image 1.0, which a trimmed journal and receipt window no
// longer have. They refuse while Trim is on: the design's minimal
// fail-closed guard for the controlled hooks that the removed 9p path left.
// A volume that was trimmed before lacks the same history with Trim off now.
func (s *Service) refuseTrimmed() error {
	if s.config.Storage.Trim {
		return fmt.Errorf("%w: the controlled paths need the complete journal; Storage.Trim is on (S6, K9)", fsapi.Unavailable)
	}
	if s.trimmedStart {
		return fmt.Errorf("%w: the controlled paths need the complete journal; this one was trimmed (S6, K9)", fsapi.Unavailable)
	}
	return nil
}

// openTrim lets T2 unlink (New, once serving) or stops it for good and
// waits for a running trim (Close, before it takes the source lock).
func (s *Service) openTrim() {
	s.trim.mu.Lock()
	s.trim.ready = true
	s.trim.mu.Unlock()
}

// trimLeftovers unlinks, before the first command, what is left below the
// start's anchor: a clean stop commits a floor and unlinks nothing, and a
// killed trim leaves files too. They count against the journal's limits
// (segment.Writer.Usage). In a volume near a limit they would refuse the
// commands whose commits lead to the next trim. The kept record names the
// anchor, so this is the trim that the last run did not finish. A failure
// is one of a trim: it is reported (TrimStatus), and the files still count.
// The start sweep's last commit may trim at the same time and move the anchor,
// so it is read under the source lock.
func (s *Service) trimLeftovers(ctx context.Context) {
	if !s.config.Storage.Trim {
		return
	}
	s.sourceCut.Lock()
	defer s.sourceCut.Unlock()
	if storage.MarkSequence(s.anchor) != 0 {
		_ = s.trimTo(ctx, s.anchor)
	}
}

func (s *Service) closeTrim() {
	s.trim.mu.Lock()
	s.trim.ready = false
	s.trim.mu.Unlock()
	if s.applied.Store != nil {
		s.applied.Store.StopTrim()
	}
}

// startAnchor (S6, B3) chooses where a start reads the journal from: after
// the kept record's floor when it names one, or after its next_floor when
// the files up to the floor are gone and the first one left starts right
// after the next_floor (a lost commit, D4), also when there is no floor yet.
// Genesis otherwise. Any other start of the journal fails closed: the kept
// index is stale.
//
// After a lost first trim the redo of this start has no floor and so no guard
// (S6b): a torn block refuses it. Its commit takes the floor, so later redos have
// one (storage.AnchorFloor).
//
// Every start also runs J0 here (syncSuffix), before the first frame is
// read: with Reuse off, with no store or record, and over a kept record with
// a floor or without (task gc5).
func (s *Service) startAnchor(ctx context.Context) error {
	s.anchor = index.Mark{}
	var data storage.Filesystem
	if s.config.Storage.Reuse {
		data = s.config.Workspace.Data
	}
	a, err := chooseAnchor(ctx, &s.config, data, keptRecord)
	s.trimmedStart = storage.MarkSequence(a.record.Floor) != 0 || storage.MarkSequence(a.mark) != 0
	if err != nil {
		return err
	}
	if !s.trimmedStart {
		return s.syncSuffix(ctx, a.record)
	}
	s.anchor = a.mark
	if s.config.Validation == nil {
		return fmt.Errorf("%w: a trimmed journal is served only by the disposable validation profile at S6", fsapi.Unavailable)
	}
	s.trim.status.Anchor = s.anchor
	return s.syncSuffix(ctx, a.record)
}

// anchorChoice is where a read of the journal begins: after mark, or at genesis
// if it is zero. record is the kept one, zero without one.
type anchorChoice struct {
	record index.Checkpoint
	mark   index.Mark
}

// recordReader reads the kept record of a data root.
type recordReader func(context.Context, storage.Filesystem) (index.Checkpoint, bool, error)

// keptRecord is the start's reader: a record that cannot be read is none, and the
// reuse decides later what that means.
func keptRecord(ctx context.Context, data storage.Filesystem) (index.Checkpoint, bool, error) {
	kept, err := holdsStore(ctx, data)
	if err != nil || !kept {
		return index.Checkpoint{}, false, err
	}
	return storage.KeptRecord(ctx, data)
}

// chooseAnchor is startAnchor's choice, without J0. The torn tail repair (task
// 9c5) makes the same one with a reader that does not guess. data is the root of
// the workspace that is reused, nil for none. It changes nothing.
func chooseAnchor(ctx context.Context, c *Config, data storage.Filesystem, read recordReader) (a anchorChoice, err error) {
	if data == nil {
		return a, nil
	}
	rec, found, err := read(ctx, data)
	if err != nil || !found {
		return a, err
	}
	a.record = rec
	floor, next := storage.MarkSequence(rec.Floor), storage.MarkSequence(rec.NextFloor)
	if floor == 0 && next == 0 {
		return a, nil
	}
	first, err := segment.FirstRetained(ctx, c.Source, c.Stream, c.Segment.Recovery.Limits)
	if err != nil {
		return a, err
	}
	switch {
	case first != 0 && first <= floor+1:
		a.mark = rec.Floor // none before the first trim: genesis
	case next != 0 && (first == next+1 || floor == 0 && first != 0 && first <= next):
		// The commit that raised the floor to next was lost, and its trim was not.
		// The very first trim is no exception, although its record has no floor yet
		// (review of rc5, N1); it drops many segments, so it may also have been
		// interrupted. next is at or below the record's mark, so the store holds
		// what is missing, and the OPEN after it has to name that SEAL.
		a.mark = rec.NextFloor
	case floor == 0:
		// Read from genesis, where the missing first frame refuses the start.
	default:
		return a, fmt.Errorf("%w: %w: the journal starts at %d, after neither the floor %d nor the next floor %d of the kept checkpoint: stale index", fsapi.IO, storage.ErrReuseRefused, first, floor, next)
	}
	return a, nil
}

// syncSuffix is J0 of storage step S6b (task m65, plan section 2): every
// segment that may hold a frame after the kept record's mark (every
// segment for a zero record), and the journal directory, are synced before
// the start reads a frame. A frame the killed run wrote but did not sync is
// then durable before any redo depends on it, and every later start reads
// the same suffix (Lemma 0). A failed sync fails the start.
//
// Task gc5: it runs at every start, not only over a floor. A redo or a
// replay commits index records before NewWriter syncs the open segment, so
// without J0 a power cut could leave a kept record that names a frame the
// journal lost. The rebuild after a refused reuse runs it once more from
// genesis (replayOrReuse): a refused record's mark proves nothing. A
// workspace built with Reuse off is not reused today (its record names no
// mark); J0 runs there too, so that no start depends on that.
func (s *Service) syncSuffix(ctx context.Context, rec index.Checkpoint) error {
	synced, err := segment.SyncAfter(ctx, s.config.Source, s.config.Stream, s.config.Segment.Recovery.Limits, storage.MarkSequence(rec.Through))
	if err != nil {
		return fmt.Errorf("%w: %w", fsapi.IO, err)
	}
	s.trim.mu.Lock()
	s.trim.status.Synced = synced
	s.trim.mu.Unlock()
	if fp := s.config.Storage.Failpoints; fp != nil {
		return fp.Hit(ctx, failpoint.RecoverJournalSynced)
	}
	return nil
}

// recovery is the journal recovery options of every read: anchored at the
// current floor of a trimmed journal.
func (s *Service) recovery() segment.RecoveryOptions {
	return recoveryFrom(s.config.Segment.Recovery, s.anchor)
}

func recoveryFrom(o segment.RecoveryOptions, anchor index.Mark) segment.RecoveryOptions {
	if storage.MarkSequence(anchor) != 0 {
		ref := apply.FrameOf(anchor)
		o.PreviousSeal, o.Trimmed = &ref, true
	}
	return o
}

// syncWindow drops what the worker keeps of the journal at and below the
// floor of the last trim (B4): the applied history and selection, the
// operation IDs and the release citations. It runs on the worker under
// the source lock, before a journal command reads the selection.
func (s *Service) syncWindow() error {
	if storage.MarkSequence(s.anchor) <= storage.MarkSequence(s.selection.Anchor) {
		return nil
	}
	dropped, err := s.applied.DropTo(s.anchor)
	if err != nil {
		return s.block(err)
	}
	s.selection = s.applied.Selection()
	s.trim.mu.Lock()
	s.trim.status.Window = storage.MarkSequence(s.anchor)
	s.trim.mu.Unlock()
	s.forgetIDs(dropped)
	at := storage.MarkSequence(s.anchor)
	for object, refs := range s.releases {
		kept := refs[:0]
		for _, r := range refs {
			if r.Position.Sequence > at {
				kept = append(kept, r)
			}
		}
		if len(kept) == 0 {
			delete(s.releases, object)
		} else {
			s.releases[object] = kept
		}
	}
	return nil
}

// preparedHolder is k55's floor holder (plan 2, K14): an unresolved
// PREPARED frame in the retained journal keeps the floor below it. The
// service writes none today; discover records those it reads.
type preparedHolder struct {
	mu      sync.Mutex
	pending map[uint64]bool
	broken  error
}

func (*preparedHolder) Name() string { return "prepared" }

func (p *preparedHolder) Keep(_ context.Context, candidate index.Mark) (storage.Need, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.broken != nil {
		return storage.Need{Unknown: true}, nil
	}
	var oldest uint64
	for seq := range p.pending {
		if oldest == 0 || seq < oldest {
			oldest = seq
		}
	}
	if oldest == 0 || oldest > storage.MarkSequence(candidate) {
		return storage.Need{None: true}, nil
	}
	var f index.FrameRef
	f.Position.Sequence = oldest
	return storage.Need{From: f}, nil
}

// see records one journal frame for the holder.
func (p *preparedHolder) see(e segment.Entry) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.pending == nil {
		p.pending = map[uint64]bool{}
	}
	switch v := e.Record.Payload.(type) {
	case record.Prepared:
		p.pending[e.Reference.Position.Sequence] = true
	case record.Install:
		if v.Prepare != nil {
			delete(p.pending, v.Prepare.Prepare.Position.Sequence)
		}
	}
}
