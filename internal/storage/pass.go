package storage

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
)

// The background pass (design section 6, step S3). It never runs on the
// worker, and the worker never takes its mutex. It walks the sum bucket in
// key order in slices of at most 256 records: one slice is one short read
// transaction under the pass mutex that reads index records only and checks
// their CRC (the index part). Then, per group and outside any transaction,
// the payload part:
//
//  1. skip a group that is open or whose object's sequence is odd;
//  2. read the group's record in a short read transaction of its own;
//  3. read the group's blocks from the payload file;
//  4. look again: the group open, the sequence changed, the object gone or
//     the record changed means skip;
//  5. only then compare. A mismatch blocks the store only after a second
//     read under the same rules confirms it.
//
// It checks that every sum record belongs to a live regular file and lies
// within its size. Since S4b the index part also recounts the committed
// catalog against the checkpoint record's totals and set digests
// (passCatalog, plan section 6); the sum records are not in the record at
// S4, so their check stays the payload part's.
//
// Pacing: SlicePause between slices; while an operation was applied within
// BusyWindow the pass waits BusyPause at a time, up to MaxBusyWait per slice
// so a busy volume is still covered. Pass time is about
// (records / SliceRecords) x SlicePause plus the time to read every stored
// block once: with the defaults, 10 ms per 64 MiB of payload, so 1 TiB takes
// under 3 minutes of pauses plus one read of the data. A pass longer than
// Target (24 h, D7) sets the overdue alert in PassStatus, and so do
// MaxCatalogSkips passes in a row whose catalog check was skipped.

// PassOptions pace the background pass. Zero fields take the defaults.
type PassOptions struct {
	SliceRecords int           // records per slice, at most 256 (default 256)
	SlicePause   time.Duration // pause after each slice (default 10 ms)
	BusyWindow   time.Duration // an apply this recent counts as load (default 50 ms)
	BusyPause    time.Duration // wait while under load (default 100 ms)
	MaxBusyWait  time.Duration // most a slice waits for load to end (default 2 s)
	Target       time.Duration // alert when a pass takes longer (default 24 h)
	Interval     time.Duration // RunPass: pause between passes (default 1 min)
	// MaxCatalogSkips: consecutive passes whose catalog check met a
	// commit on every attempt before the report is overdue (default 3).
	MaxCatalogSkips int
	// Blocking, if set, is told why just before the pass blocks the store, so before a read
	// fails because of it (task mc5).
	Blocking func(reason string)

	// betweenLooks runs between the read of a group's blocks and the
	// second look (tests).
	betweenLooks func(fsapi.ObjectID, uint64)
	// duringCatalog runs between the catalog recount and the second read
	// of the checkpoint record (tests).
	duringCatalog func()
}

func (o *PassOptions) defaults() {
	if o.SliceRecords <= 0 || o.SliceRecords > 256 {
		o.SliceRecords = 256
	}
	if o.SlicePause == 0 {
		o.SlicePause = 10 * time.Millisecond
	}
	if o.BusyWindow == 0 {
		o.BusyWindow = 50 * time.Millisecond
	}
	if o.BusyPause == 0 {
		o.BusyPause = 100 * time.Millisecond
	}
	if o.MaxBusyWait == 0 {
		o.MaxBusyWait = 2 * time.Second
	}
	if o.Target == 0 {
		o.Target = 24 * time.Hour
	}
	if o.Interval == 0 {
		o.Interval = time.Minute
	}
	if o.MaxCatalogSkips <= 0 {
		o.MaxCatalogSkips = 3
	}
}

// PassReport describes one full pass.
type PassReport struct {
	Started, Finished time.Time
	Records           int // sum records read (index part)
	Verified          int // groups compared
	Skipped           int // groups skipped: open, changed or gone
	BusyWaits         int // pauses under load
	Overdue           bool
	// CatalogEpoch is the checkpoint record whose totals and set digests
	// the pass matched with a recount of the index (S4b); 0 when every
	// attempt met a commit (CatalogSkipped) or the index had no record.
	CatalogEpoch   uint64
	CatalogSkipped bool
}

// PassStatus is the state the volume reports.
type PassStatus struct {
	Last    PassReport
	Passes  int
	Blocked string // set when a confirmed mismatch blocked the store
	// CatalogSkips counts the consecutive passes whose catalog check was
	// skipped (CatalogSkipped); a completed check resets it.
	CatalogSkips int
}

type passState struct {
	mu     sync.Mutex // the pass mutex: one slice, never the worker
	status sync.Mutex
	last   PassReport
	passes int
	block  string
	skips  int // consecutive skipped catalog checks
}

// ErrBlocked reports a store the pass blocked after a confirmed mismatch.
var ErrBlocked = fmt.Errorf("%w: store blocked by a confirmed integrity mismatch", fsapi.IO)

// PassStatus returns the last completed pass and the block reason, if any.
func (s *Store) PassStatus() PassStatus {
	s.pass.status.Lock()
	defer s.pass.status.Unlock()
	return PassStatus{s.pass.last, s.pass.passes, s.pass.block, s.pass.skips}
}

// RunPass runs passes until ctx ends. It returns the error that blocked the
// store, or ctx's error.
func (s *Store) RunPass(ctx context.Context, o PassOptions) error {
	o.defaults()
	for {
		if _, err := s.VerifyPass(ctx, o); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(o.Interval):
		}
	}
}

// VerifyPass runs one full pass. A confirmed mismatch blocks the store and
// returns ErrBlocked.
func (s *Store) VerifyPass(ctx context.Context, o PassOptions) (PassReport, error) {
	o.defaults()
	r := PassReport{Started: time.Now()}
	var from []byte
	for {
		if err := s.pace(ctx, o, &r); err != nil {
			return r, err
		}
		slice, err := s.passSlice(from, o.SliceRecords)
		if err != nil {
			if errors.Is(err, index.ErrCorrupt) {
				err = s.confirmIndex(from, o, err)
			}
			return r, err
		}
		r.Records += len(slice)
		for _, rec := range slice {
			if err = s.checkGroup(ctx, rec.key, o, &r); err != nil {
				return r, err
			}
		}
		if len(slice) < o.SliceRecords {
			break
		}
		from = append(bytes.Clone(slice[len(slice)-1].key), 0)
	}
	if err := s.passCatalog(o, &r); err != nil {
		return r, err
	}
	r.Finished = time.Now()
	r.Overdue = r.Finished.Sub(r.Started) > o.Target
	s.pass.status.Lock()
	switch {
	case r.CatalogSkipped:
		s.pass.skips++
	case r.CatalogEpoch != 0:
		s.pass.skips = 0
	}
	// A catalog check skipped pass after pass is overdue too: an index
	// fault outside the sealed values would go unseen (review s4b2).
	r.Overdue = r.Overdue || s.pass.skips >= o.MaxCatalogSkips
	s.pass.last, s.pass.passes = r, s.pass.passes+1
	s.pass.status.Unlock()
	return r, nil
}

func (s *Store) pace(ctx context.Context, o PassOptions, r *PassReport) error {
	waited := time.Duration(0)
	for waited < o.MaxBusyWait && time.Since(time.Unix(0, s.lastApply.Load())) < o.BusyWindow {
		r.BusyWaits++
		if err := sleep(ctx, o.BusyPause); err != nil {
			return err
		}
		waited += o.BusyPause
	}
	if r.Records > 0 {
		return sleep(ctx, o.SlicePause)
	}
	return ctx.Err()
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

type sliceRecord struct{ key []byte }

// passSlice is the index part: one short read transaction under the pass
// mutex, at most limit records after from, CRC checked by the index.
func (s *Store) passSlice(from []byte, limit int) ([]sliceRecord, error) {
	s.pass.mu.Lock()
	defer s.pass.mu.Unlock()
	ix, err := s.passIndex()
	if err != nil {
		return nil, err
	}
	var out []sliceRecord
	err = ix.View(func(r index.Reader) error {
		return r.Scan(index.Sum, nil, from, limit, func(k, v []byte) error {
			if len(k) != 24 || len(v) != recordBytes {
				return fmt.Errorf("%w: malformed sum record", index.ErrCorrupt)
			}
			out = append(out, sliceRecord{k})
			return nil
		})
	})
	return out, err
}

func (s *Store) passIndex() (index.Index, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.idx == nil || s.pass.blocked() {
		return nil, fsapi.Unavailable
	}
	return s.idx, nil
}

func (p *passState) blocked() bool {
	p.status.Lock()
	defer p.status.Unlock()
	return p.block != ""
}

// confirmIndex reads a slice that failed its CRC a second time. A record
// changed by a commit in between reads clean the second time.
func (s *Store) confirmIndex(from []byte, o PassOptions, first error) error {
	if _, err := s.passSlice(from, o.SliceRecords); err == nil || !errors.Is(err, index.ErrCorrupt) {
		return err
	}
	return s.blockStore(o, fmt.Sprintf("index record: %v", first))
}

// catalogAttempts bounds the recounts of one pass that may meet a commit.
const catalogAttempts = 3

// passCatalog is the catalog half of the index part (S4b B7, plan 6): a
// recount of the committed catalog in the index alone, in slices of at
// most 256 records, against the checkpoint record's totals and set
// digests. It is optimistic: a commit during the recount (the record's
// epoch moved) means try again, up to catalogAttempts, then skip until
// the next pass. A mismatch blocks the store only when a second recount
// of the same epoch confirms it; the block reason starts with "index
// record", which the service reports as index-check-failed.
func (s *Store) passCatalog(o PassOptions, r *PassReport) error {
	for range catalogAttempts {
		rec, err := s.checkCommitted(o)
		switch {
		case err == nil:
			r.CatalogEpoch = rec.Epoch
			return nil
		case errors.Is(err, errNoRecord):
			return nil // nothing committed yet: nothing to check
		case errors.Is(err, errIndexMoved):
			continue
		case !mismatch(err):
			return err
		}
		again, err := s.checkCommitted(o)
		switch {
		case err == nil, errors.Is(err, errIndexMoved), again.Epoch != rec.Epoch:
			continue // the index moved on: what failed is gone
		case !mismatch(err):
			return err
		}
		return s.blockStore(o, fmt.Sprintf("index record: %v", err))
	}
	r.CatalogSkipped = true
	return nil
}

// mismatch tells a failed check (IO, a corrupt record) from other errors.
func mismatch(err error) bool {
	return errors.Is(err, fsapi.IO) || errors.Is(err, index.ErrCorrupt)
}

// checkCommitted runs checkIndex under the pass mutex.
func (s *Store) checkCommitted(o PassOptions) (index.Checkpoint, error) {
	s.pass.mu.Lock()
	defer s.pass.mu.Unlock()
	ix, err := s.passIndex()
	if err != nil {
		return index.Checkpoint{}, err
	}
	return checkIndex(ix, s.config.Volume, s.config.Root, o.duringCatalog)
}

// objectFor finds the regular file a sum key names.
func (s *Store) objectFor(key []byte) (Object, bool) {
	var id fsapi.ObjectID
	id.Home = s.config.Volume
	copy(id.Allocation[:], key[:16])
	s.mu.Lock()
	defer s.mu.Unlock()
	o, ok := s.object(id)
	return o, ok && o.Attr.Kind == fsapi.Regular
}

type groupLook struct {
	seq    uint64
	size   int64
	record []byte
}

// look is one look at a group: closed, its object live, its record. ok is
// false when the group must be skipped.
func (s *Store) look(id fsapi.ObjectID, key []byte, group uint64) (groupLook, bool, error) {
	seq, open := s.guard.look(id, group)
	if open {
		return groupLook{}, false, nil
	}
	o, live := s.objectFor(key)
	if !live {
		return groupLook{}, false, nil
	}
	ix, err := s.passIndex()
	if err != nil {
		return groupLook{}, false, err
	}
	var v []byte
	var found bool
	err = ix.View(func(r index.Reader) (e error) { v, found, e = r.Get(index.Sum, key); return })
	if err != nil {
		return groupLook{}, false, err
	}
	if !found {
		return groupLook{}, false, nil
	}
	return groupLook{seq, o.Attr.Size, v}, true, nil
}

// checkGroup is the payload part for one group.
func (s *Store) checkGroup(ctx context.Context, key []byte, o PassOptions, r *PassReport) error {
	group := binary.BigEndian.Uint64(key[16:])
	id := fsapi.ObjectID{Home: s.config.Volume}
	copy(id.Allocation[:], key[:16])
	mismatch, ok, err := s.readGroupOnce(ctx, id, key, group, o)
	if err != nil || !ok {
		if err == nil {
			r.Skipped++
		}
		return err
	}
	r.Verified++
	if mismatch == nil {
		return nil
	}
	// Confirm by a second read under the same rules.
	again, ok, err := s.readGroupOnce(ctx, id, key, group, PassOptions{})
	if err != nil || !ok || again == nil {
		return err
	}
	return s.blockStore(o, again.Error())
}

// readGroupOnce reads a group between two looks. ok is false when the group
// changed or is open; mismatch is the comparison result otherwise.
func (s *Store) readGroupOnce(ctx context.Context, id fsapi.ObjectID, key []byte, group uint64, o PassOptions) (mismatch error, ok bool, err error) {
	before, ok, err := s.look(id, key, group)
	if err != nil || !ok {
		return nil, false, err
	}
	rec, err := decodeGroup(before.record)
	if err != nil {
		return nil, false, err
	}
	if group >= groups(before.size) {
		// A record beyond the size of a closed group is an orphan; confirm
		// it like a block mismatch.
		after, same, e := s.look(id, key, group)
		if e != nil || !same || after.seq != before.seq || after.size != before.size || !bytes.Equal(after.record, before.record) {
			return nil, false, e
		}
		return fmt.Errorf("%w: sum record beyond the size of %s", ErrIntegrity, id.Allocation), true, nil
	}
	buf, readErr := s.readGroupBlocks(ctx, id, group, before.size)
	if o.betweenLooks != nil {
		o.betweenLooks(id, group)
	}
	after, same, err := s.look(id, key, group)
	if err != nil || !same || after.seq != before.seq || after.size != before.size || !bytes.Equal(after.record, before.record) {
		return nil, false, err
	}
	if readErr != nil {
		if errors.Is(readErr, ErrIntegrity) {
			return readErr, true, nil
		}
		return nil, false, readErr
	}
	return verifyBlocks(buf, group*GroupBlocks, before.size, map[uint64]*groupRecord{group: &rec}), true, nil
}

func (s *Store) readGroupBlocks(ctx context.Context, id fsapi.ObjectID, group uint64, size int64) ([]byte, error) {
	f, err := s.data.Open(ctx, objectPath(id)+"/payload", os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	start := int64(group) * groupBytes
	n := min(groupBytes, ((size-start+BlockSize-1)/BlockSize)*BlockSize)
	return readRange(ctx, f, start, n, size)
}

// blockStore closes the store's read gate after a confirmed mismatch: the
// volume stops serving instead of serving wrong data. Recovery is a restart,
// which rebuilds the store from the journal.
func (s *Store) blockStore(o PassOptions, reason string) error {
	if o.Blocking != nil {
		o.Blocking(reason)
	}
	s.pass.status.Lock()
	if s.pass.block == "" {
		s.pass.block = reason
	}
	s.pass.status.Unlock()
	s.mu.Lock()
	s.ready = false
	s.mu.Unlock()
	return fmt.Errorf("%w: %s", ErrBlocked, reason)
}
