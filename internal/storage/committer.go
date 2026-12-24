package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
)

// Cut and commit of the interval layer (storage step S4b, commit B4; plan
// 2.2, design 5.3 "Cut K" and "Committer"). The worker cuts after an apply
// that reaches a trigger: no I/O, the current layer becomes the closing one
// with a copy of the totals and set digests at the cut. A committer
// goroutine then does C4 (one index update: the layer's records and the
// checkpoint record; NoSync at S4, the index is a derived cache), C5 (reread
// the record and compare) and C6 (drop the closing layer, under the store
// mutex). C1-C3 and C7-C9 are S5's and S6's.
//
// If the next cut is due while the previous layer is uncommitted, the
// worker waits at twice the trigger (the memory bound; decision P7: no
// gradual delay before S5). A failed C4 or C5 blocks the store: it serves
// nothing until a restart rebuilds it from the journal. Close cuts once more
// and commits with clean set; the record is written and reread but trusted
// for nothing before S5.

// trigger is the cut trigger of design D7 scaled by the interval size I:
// I/2 bytes or I/1024 keys of layer (8 MiB or 16,384 keys at I = 16 MiB),
// or a layer older than 60 s at an apply. The hard limit is twice either.
type trigger struct {
	size, keys int
	dirty      time.Duration
}

// DefaultIntervalBytes is the interval size when Config.IntervalBytes is 0.
const DefaultIntervalBytes = 16 << 20

func triggerFor(interval int64) trigger {
	if interval <= 0 {
		interval = DefaultIntervalBytes
	}
	return trigger{size: int(max(interval/2, 1)), keys: int(max(interval/1024, 1)), dirty: time.Minute}
}

func (l *layered) due() bool {
	c := l.current
	return c.keys > 0 && (c.size >= l.trigger.size || c.keys >= l.trigger.keys || time.Since(c.since) >= l.trigger.dirty)
}

func (l *layered) atHardLimit() bool {
	c := l.current
	return c.size >= 2*l.trigger.size || c.keys >= 2*l.trigger.keys
}

// commitJob is the commit of one closing layer.
type commitJob struct {
	layer  *layer
	record index.Checkpoint
	hook   func(string) // the test hook at the cut, read off the worker
	// redo marks the one commit of a recovery (R8): C3 raises no floor
	// for it and T2 does not run after it (I7).
	redo bool
	// guard writes the S6b guard keys with the record (Reuse on, S6b);
	// closeEnd is the journal end of a clean stop (CloseClean), else 0.
	guard    bool
	closeEnd uint64
	// dropRedo deletes the redo bucket with the redo commit's record
	// (S6b, Lemma 5).
	dropRedo bool
	// lastRedo is the Meta value redo-unverified that the redo commit
	// puts with its record (S6b commit 7, rule 4).
	lastRedo []byte
	// blocked are the holders that kept the floor at C3 (status).
	blocked []Blocked
	// anchor is the redo commit's own floor (AnchorFloor), else zero.
	anchor index.Mark
	done   chan struct{}
	err    error
}

// cut moves the current layer to closing with the record of cut K (design
// C1-C3 are S5's). It refuses while the previous cut is uncommitted.
func (l *layered) cut(clean bool) (*commitJob, error) {
	if l.closing != nil {
		return nil, errCutPending
	}
	l.epoch++
	t := l.totals.clone()
	rec := index.Checkpoint{Epoch: l.epoch, Through: l.mark, Applied: l.mark.Frame, NextFloor: l.cutSeal, Totals: recordTotals(t), Clean: clean, Digests: l.digests}
	l.cutSeal = l.seal
	l.closing, l.current = l.current, newLayer()
	l.job = &commitJob{layer: l.closing, record: rec, done: make(chan struct{})}
	return l.job, nil
}

func recordTotals(t layerTotals) index.Totals {
	r := t.records
	n := func(b string) uint64 { return uint64(r[b]) }
	return index.Totals{Objects: n(index.Objects), Retired: n(index.Retired), Names: n(index.Entries), Removed: n(index.Tombs),
		Pins: n(index.Pins), ActivePins: uint64(t.activePins), Receipts: n(index.Receipts), Orphans: n(index.Orphans),
		LogicalBytes: index.Wide(t.bytes), OrphanBytes: index.Wide(t.orphanBytes)}
}

// commitIndexAfter is C4 and C5 for one job, off the worker: it reads
// only the closing layer, which nothing changes after its cut. With S5's
// switch on, before runs first (C1, C2) and a failure stops the commit.
func (l *layered) commitIndexAfter(job *commitJob, hook func(string), before func() error) error {
	if before != nil {
		if err := before(); err != nil {
			return err
		}
	}
	raw, err := index.EncodeCheckpoint(job.record)
	if err != nil {
		return err
	}
	err = l.ix.Update(func(w index.Writer) error {
		for bucket, t := range job.layer.buckets {
			var e error
			t.Ascend(func(r layerRec) bool {
				if r.value == nil {
					e = w.Delete(bucket, []byte(r.key))
				} else {
					e = w.Put(bucket, []byte(r.key), r.value)
				}
				return e == nil
			})
			if e != nil {
				return e
			}
		}
		hook("commit-pages")
		if e := w.Put(index.Meta, index.StateKey, raw); e != nil {
			return e
		}
		if job.dropRedo {
			if e := w.Put(index.Meta, index.RedoUnverifiedKey, job.lastRedo); e != nil {
				return e
			}
			if e := w.DeleteBucket(index.Redo); e != nil {
				return e
			}
		}
		if !job.guard {
			return nil
		}
		// S6b: the guard goes with the record, in the same transaction.
		return guardRecord(w, job.record, job.closeEnd)
	})
	if err != nil {
		return err
	}
	hook("commit-meta")
	var back []byte
	err = l.ix.View(func(r index.Reader) (e error) { back, _, e = r.Get(index.Meta, index.StateKey); return })
	hook("commit-reread")
	if err == nil && !bytes.Equal(back, raw) {
		err = fmt.Errorf("%w: checkpoint record %d reads back different", index.ErrCorrupt, job.record.Epoch)
	}
	return err
}

// OnStop sets f, which is told why the store stops serving for good, just before any caller can
// notice: after a failed index read, a failed commit or a failed export. Nobody waits for a
// commit, which runs beside the worker, so its failure would show only in the next call. f is
// called at once if the store has stopped already, may be called more than once, and must return soon
// and not call the store, whose mutex is held. A failed apply is not told: its caller has the
// error.
func (s *Store) OnStop(f func(error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cat.stopping = f
	if s.cat.err != nil {
		f(s.cat.err)
	}
}

// finish is C6, under the store mutex: drop the committed layer, or keep it
// and block the store on a failed commit.
func (s *Store) finish(job *commitJob, err error) {
	l := s.cat
	if err != nil {
		job.err = l.fail(fmt.Errorf("%w: index commit %d: %v", fsapi.IO, job.record.Epoch, err))
		s.ready = false
	} else if l.closing == job.layer {
		l.closing = nil
		rec := job.record
		s.committed.Store(&rec)
	}
	if l.job == job {
		l.job = nil
	}
}

// runCommit is the committer for one job.
func (s *Store) runCommit(job *commitJob) {
	var before func() error
	if s.config.Reuse {
		before = func() error { return s.beforeCommit(job) }
	}
	err := s.cat.commitIndexAfter(job, job.hook, before)
	s.mu.Lock()
	s.finish(job, err)
	job.hook("layer-dropped")
	trim := err == nil && s.config.Trim && s.config.Trimmer != nil && !job.redo && MarkSequence(job.record.Floor) != 0 && !s.trimStopped
	if trim {
		s.trims.Add(1)
	}
	s.mu.Unlock()
	close(job.done)
	if trim {
		s.runTrim(job.record.Floor)
	}
}

// runTrim is T2 for one committed floor (S6, design 5.5, plan 6.1), off
// the worker and after the commit's C5: the record that names the floor
// was reread before anything is unlinked. Trims run one at a time; a
// failed one leaves files for the next, whose floor is never lower.
func (s *Store) runTrim(floor index.Mark) {
	defer s.trims.Done()
	s.trimMu.Lock()
	defer s.trimMu.Unlock()
	_ = s.config.Trimmer.Trim(context.Background(), floor)
}

// StopTrim stops T2 for good and waits for a running trim: the service
// calls it before it closes, so no trim outlives the journal writer.
func (s *Store) StopTrim() {
	s.mu.Lock()
	s.trimStopped = true
	s.mu.Unlock()
	s.trims.Wait()
}

// hook returns the committer's test hook: the in-package hook, then the
// named failpoint "storage."+point (a no-op without either). Callers hold
// s.mu.
func (s *Store) hook() func(string) {
	h, fp := s.hooks.commit, s.config.Failpoints
	if h == nil && fp == nil {
		return func(string) {}
	}
	return func(point string) {
		if h != nil {
			h(point)
		}
		if fp != nil {
			_ = fp.Hit(context.Background(), failpoint.Name("storage."+point))
		}
	}
}

// point hits a named crash point of the harness (nil-safe).
func (s *Store) point(ctx context.Context, name failpoint.Name) error {
	if fp := s.config.Failpoints; fp != nil {
		return fp.Hit(ctx, name)
	}
	return nil
}

// startCommit cuts and starts the committer. Callers hold s.mu.
func (s *Store) startCommit(clean bool) (*commitJob, error) {
	if err := s.trimReceipts(); err != nil {
		return nil, err
	}
	job, err := s.cat.cut(clean)
	if err != nil {
		return nil, err
	}
	// The end of the last completed pass (plan 6); zero before the first.
	if last := s.PassStatus().Last.Finished; !last.IsZero() {
		job.record.LastPass = fsapi.Timestamp{Seconds: last.Unix(), Nanoseconds: uint32(last.Nanosecond())}
	}
	// The journal mark is S5's (A2): with Reuse off the record stays as at
	// S4b, with no mark (the default path unchanged).
	if !s.config.Reuse {
		job.record.Through, job.record.Applied, job.record.NextFloor = index.Mark{}, index.FrameRef{}, index.Mark{}
	}
	job.redo, s.redoCommit = s.redoCommit, false
	if job.redo {
		job.anchor, s.anchorFloor = s.anchorFloor, index.Mark{}
	}
	job.dropRedo = job.redo && s.rd.bucket
	if job.dropRedo {
		v, err := s.lastRedoValue(job.record.Epoch)
		if err != nil {
			return nil, indexErr(err)
		}
		job.lastRedo = v
	}
	job.guard = s.config.Reuse && !s.s6a(context.Background())
	if clean {
		job.closeEnd = s.closeEnd
	}
	job.hook = s.hook()
	job.hook("cut")
	go s.runCommit(job)
	return job, nil
}

// trimReceipts is C4's receipt window (S6, B5, D3): with Trim on, before
// the cut, it deletes the receipts and operation IDs at or below the floor
// slot of the last committed record, so the record this commit writes
// keeps receipts only above a floor no higher than its own (the floor
// never falls). Duplicates below the floor are the window's (apply's seen
// set and the store's contiguous positions refuse them). The redo commit
// deletes none (I7). Callers hold s.mu.
func (s *Store) trimReceipts() error {
	c := s.committed.Load()
	if !s.config.Trim || s.redoCommit || c == nil || c.Floor.Slots <= s.receiptFloor {
		return nil
	}
	l := s.cat
	for slot := s.receiptFloor + 1; slot <= c.Floor.Slots; slot++ {
		r, ok, err := l.receipt(slot)
		if err != nil {
			return err
		}
		if !ok {
			return l.fail(fmt.Errorf("%w: receipt %d below the floor slot %d is missing", fsapi.IO, slot, c.Floor.Slots))
		}
		l.write(index.Receipts, index.SlotKey(slot), nil)
		l.write(index.OperationIDs, index.UUIDKey(r.ID), nil)
	}
	if err := s.catalogErr(); err != nil {
		return err
	}
	s.receiptFloor = c.Floor.Slots
	return nil
}

// maybeCut cuts after an apply that reached a trigger, when the previous
// layer is committed. Callers hold s.mu.
func (s *Store) maybeCut() {
	if l := s.cat; !s.redo && l.closing == nil && l.err == nil && (l.due() || s.cutWanted && l.current.keys > 0) {
		if _, err := s.startCommit(false); err == nil {
			s.cutWanted = false
		}
	}
}

// RequestCut makes the next applied operation cut before its trigger, or
// the first one after a pending commit ended (task ub5: the service asks
// when the journal history grew by a share of a limit). Only a service with
// Trim on, or over a floor (task rc5), calls it.
func (s *Store) RequestCut() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cutWanted = true
}

// WaitTrimmed waits for a pending commit and the trim it started, without
// cutting. The caller applies the operations, so none starts meanwhile; it
// holds no lock the Trimmer takes.
func (s *Store) WaitTrimmed() {
	s.waitCommitted()
	s.trims.Wait()
}

// waitLayer is the hard-limit wait: while the current layer is at twice its
// trigger and the previous one is uncommitted, the worker waits for the
// commit. It holds no lock while it waits.
func (s *Store) waitLayer(ctx context.Context) error {
	for {
		s.mu.Lock()
		l := s.cat
		if l == nil || l.job == nil || !l.atHardLimit() {
			s.mu.Unlock()
			return nil
		}
		done, hook := l.job.done, s.hook()
		s.mu.Unlock()
		hook("hard-limit-wait")
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// flushLayer waits until every change is committed to the index: it waits
// for a pending commit, then cuts and commits what is left. With clean it
// always cuts once more and marks that record clean (Close). It holds no
// lock while it waits.
func (s *Store) flushLayer(ctx context.Context, clean bool) error {
	for {
		s.mu.Lock()
		l := s.cat
		if l.err != nil {
			s.mu.Unlock()
			return l.err
		}
		if l.job != nil {
			done := l.job.done
			s.mu.Unlock()
			if err := waitDone(ctx, done); err != nil {
				return err
			}
			continue
		}
		// A floor to take is written also if there was nothing to redo.
		if l.current.keys == 0 && !clean && MarkSequence(s.anchorFloor) == 0 {
			s.mu.Unlock()
			return nil
		}
		job, err := s.startCommit(clean)
		s.mu.Unlock()
		if err != nil {
			return err
		}
		if err = waitDone(ctx, job.done); err != nil {
			return err
		}
		return job.err
	}
}

func waitDone(ctx context.Context, done <-chan struct{}) error {
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// waitCommitted waits for a pending commit, without cutting.
func (s *Store) waitCommitted() {
	s.mu.Lock()
	var done chan struct{}
	if s.cat != nil && s.cat.job != nil {
		done = s.cat.job.done
	}
	s.mu.Unlock()
	if done != nil {
		<-done
	}
}

// beforeCommit is C1 and C2 of design 5.3 for one job when Reuse is on
// (storage step S5), off the worker. C1 (I2): every payload file written
// or truncated in the interval is fsynced by an fdatasync that begins
// after the cut, so after its last write of the interval; a file
// reclaimed since is gone and needs nothing (its directory was synced by
// the reclaim). Created objects need nothing here: create syncs the
// identity, payload and directories on the worker (S4 plan P11). The
// flusher of design F1-F3 (portions, read-back) is not built at S5 part 1:
// C1 does F1's fsync in line.
//
// C2: the record's journal mark only names frames the service has already
// read back and verified (the store is applied only after f55's read-back
// or a complete verification), so the tail covers T(K) by construction.
// What C2 checks here is that the mark never goes back: its slot count is
// at least the previous record's.
func (s *Store) beforeCommit(job *commitJob) error {
	ctx := context.Background()
	for id := range job.layer.payloads {
		p := objectPath(id) + "/payload"
		f, err := s.data.Open(ctx, p, os.O_RDONLY, 0)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		err = f.Sync(ctx)
		if e := f.Close(); err == nil {
			err = e
		}
		if err != nil {
			return fmt.Errorf("C1 payload sync %s: %w", p, err)
		}
	}
	s.payloadsSynced.Store(MarkSequence(job.record.Through))
	job.hook("commit-flushed")
	if prev := s.committed.Load(); prev != nil && job.record.Through.Slots < prev.Through.Slots {
		return fmt.Errorf("%w: C2: record %d marks slot %d behind record %d at %d", fsapi.IO, job.record.Epoch, job.record.Through.Slots, prev.Epoch, prev.Through.Slots)
	}
	job.hook("commit-tail-covered")
	s.chooseFloor(ctx, job)
	job.hook("commit-floor-chosen")
	return nil
}

// chooseFloor is C3 (storage step S6, design 5.5, plan 2): the record's
// floor and next_floor. Floor and next_floor of record K-1 are the
// previous committed record's. With Trim on, the floor becomes record
// K-1's next_floor if every holder lets it go (ChooseFloor), so a floor
// is always a SEAL with one more committed record above it than the
// record that first named it (D4); the redo commit of a recovery raises
// nothing and keeps the previous next_floor (I7), except that it takes the
// floor that a lost first trim left without a record (AnchorFloor).
//
// With Trim off both are carried unchanged. The journal may start after
// next_floor already: the commit that raised the floor to it, and allowed
// that trim, can be lost (D4). Then this record's next_floor is the only
// thing that lets the next start open the volume (review of rc5, B1). It
// stays true however long it is carried: it is at or below the mark of the
// record that first named it, and marks never go back (C2), so the store
// holds every frame up to it. A record written with Trim off names no new
// one, and no trim runs. A store that never had Trim on has none to carry.
func (s *Store) chooseFloor(ctx context.Context, job *commitJob) {
	var prev index.Checkpoint
	if p := s.committed.Load(); p != nil {
		prev = *p
	}
	rec := &job.record
	switch {
	case !s.config.Trim, job.redo:
		rec.Floor, rec.NextFloor = prev.Floor, prev.NextFloor
		if MarkSequence(rec.Floor) == 0 {
			rec.Floor = job.anchor
		}
	default:
		rec.Floor, job.blocked = ChooseFloor(ctx, prev.Floor, prev.NextFloor, s.config.Holders)
		if MarkSequence(rec.NextFloor) < MarkSequence(rec.Floor) {
			rec.NextFloor = rec.Floor
		}
	}
}
