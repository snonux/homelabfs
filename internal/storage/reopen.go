package storage

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
)

// Reuse of the store across a restart (storage step S5, plan 3 item 8,
// design 5.4 R1 and D11; docs/design/Durability.md "What a restart
// trusts"). Reopen opens the index a previous start committed, instead of
// removing it, and checks it before anything trusts it:
//
//   - R1: the roots' format markers; index.db exists, is private, is a
//     bbolt file of layout HFSIDX 2.0; the checkpoint record is present,
//     passes its CRC and version, and names a journal mark (Through);
//   - D11, the index part of the background pass, at every reuse (not
//     only after an unclean stop: the stronger choice): every catalog
//     record is recounted and its derived records checked, and the totals
//     and set digests must equal the record's.
//
// The journal side (R2-R5: the mark is a frame of this journal with the
// same chain digest) is the caller's (apply.Recover): the store does not
// read the journal. Any refusal is ErrReuseRefused; Reopen then changes
// no file (bbolt only reads an existing, valid file at open).

// ErrReuseRefused wraps every reason a kept store is not reused: the
// caller falls back to a rebuild from genesis in a new workspace while the
// floor is none (plan K3), and preserves the refused one.
var ErrReuseRefused = errors.New("storage: kept store not reused")

func refuse(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrReuseRefused, fmt.Sprintf(format, a...))
}

// Reopen reuses the store in data and journal (config.Reuse must be set).
// position is the history's position with any sequence: the store serves
// at the record's slot count. It returns the checked checkpoint record.
// The store serves nothing until the caller has checked the record's
// journal mark and redone the suffix; it is returned ready for that.
func Reopen(ctx context.Context, data, journal Filesystem, config Config, position fsapi.Position) (*Store, index.Checkpoint, error) {
	if !config.Reuse {
		return nil, index.Checkpoint{}, fmt.Errorf("%w: Reopen without Reuse", fsapi.Invalid)
	}
	s, err := newStore(data, journal, config)
	if err != nil {
		return nil, index.Checkpoint{}, err
	}
	if !validPosition(position, config.Volume) {
		return nil, index.Checkpoint{}, fmt.Errorf("%w: reopen position", fsapi.Invalid)
	}
	if err = s.validateRoots(ctx, false); err != nil {
		return nil, index.Checkpoint{}, refuse("roots: %v", err)
	}
	if err = s.checkMarkers(ctx); err != nil {
		return nil, index.Checkpoint{}, refuse("format markers: %v", err)
	}
	rec, err := s.openKept(ctx)
	if err != nil {
		return nil, index.Checkpoint{}, err
	}
	position.Sequence = rec.Through.Slots
	s.position = position
	// S6b: a floored redo writes nothing before its L0 is sealed.
	s.rd = redoL0{need: MarkSequence(rec.Floor) != 0 && !s.s6a(ctx)}
	// The last redo's report, from its Meta key (S6b commit 7).
	_ = s.idx.View(func(r index.Reader) error {
		if v, ok, e := r.Get(index.Meta, index.RedoUnverifiedKey); e == nil && ok {
			s.rd.last, _ = decodeLastRedo(v)
		}
		return nil
	})
	s.redo = true
	s.ready = true
	return s, rec, nil
}

// openKept is R1 and D11: it opens the kept index and loads the catalog
// state the record names. On a refusal the index is closed again.
func (s *Store) openKept(ctx context.Context) (rec index.Checkpoint, err error) {
	host, ok := s.data.(interface{ HostPath() string })
	if !ok || host.HostPath() == "" {
		return rec, refuse("no persistent index on this backend")
	}
	info, err := s.data.Stat(ctx, indexFile)
	if errors.Is(err, fs.ErrNotExist) {
		return rec, refuse("no index.db: no checkpoint to reuse")
	} else if err != nil {
		return rec, err
	}
	if err = s.checkPrivate(ctx, indexFile, false); err != nil {
		return rec, refuse("index.db: %v", err)
	}
	if info.Size == 0 { // bbolt would fill it, and a refusal changes no file
		return rec, refuse("open index: the file is empty")
	}
	ix, err := index.OpenBolt(filepath.Join(host.HostPath(), indexFile), index.BoltOptions{Layout: index.V2, Existing: true})
	if err != nil {
		return rec, refuse("open index: %v", err)
	}
	defer func() {
		if err != nil {
			_ = ix.Close()
			s.idx = nil
		}
	}()
	s.useIndex(ix)
	s.digests = map[fsapi.ObjectID][][32]byte{}
	s.guard = newGuard()
	rec, found, err := loadRecord(ix)
	switch {
	case err != nil:
		return rec, refuse("checkpoint record: %v", err)
	case !found:
		return rec, refuse("index has no checkpoint record")
	case rec.Through.Frame.StreamKind != 1 || rec.Applied != rec.Through.Frame:
		return rec, refuse("checkpoint record %d names no journal mark", rec.Epoch)
	}
	_ = s.point(ctx, failpoint.RecoverIndexOpened)
	// The trusted-checkpoint mutant (harness only) skips the comparison.
	trust := s.point(ctx, failpoint.RecoverTrustIndex) != nil
	r, err := recount(layeredSource{newLayered(ix, s.config.Volume, s.config.Root)}, s.config.Root)
	if err != nil {
		return rec, refuse("index pass: %v", err)
	}
	if !trust && (recordTotals(r.totals) != rec.Totals || payloadless(r.digests) != payloadless(rec.Digests)) {
		return rec, refuse("index pass: totals or set digests differ from checkpoint record %d", rec.Epoch)
	}
	_ = s.point(ctx, failpoint.RecoverIndexPass)
	if err = s.loadSums(); err != nil {
		return rec, refuse("sum records: %v", err)
	}
	l := s.cat
	l.totals, l.digests, l.epoch, l.mark = r.totals, r.digests, rec.Epoch, rec.Through
	// The last SEAL known at or below the mark: the record's next_floor
	// (or its floor). Older than the true one is safe: next_floor only
	// trails further (S6).
	l.seal = rec.NextFloor
	if MarkSequence(rec.Floor) > MarkSequence(l.seal) {
		l.seal = rec.Floor
	}
	l.cutSeal = l.seal
	// The receipt window (B5): receipts are kept in (slots - receipts,
	// slots]; R5's check bounds that by the record's floor slot.
	if rec.Totals.Receipts < rec.Through.Slots {
		s.receiptFloor = rec.Through.Slots - rec.Totals.Receipts
	}
	s.committed.Store(&rec)
	return rec, nil
}

// loadSums rebuilds the per-object group digest cache from the sum bucket
// (an index read, no payload read).
func (s *Store) loadSums() error {
	return s.idx.View(func(r index.Reader) error {
		return r.Scan(index.Sum, nil, nil, maxInt, func(k, v []byte) error {
			if len(k) != 16+8 {
				return fmt.Errorf("%w: sum key of %d bytes", index.ErrCorrupt, len(k))
			}
			var id fsapi.ObjectID
			id.Home = s.config.Volume
			copy(id.Allocation[:], k[:16])
			g := beUint64(k[16:])
			rec, err := decodeGroup(v)
			if err != nil {
				return err
			}
			d := s.digests[id]
			for uint64(len(d)) <= g {
				d = append(d, [32]byte{})
			}
			d[g] = rec.digest()
			s.digests[id] = d
			return nil
		})
	})
}

func beUint64(b []byte) uint64 {
	var n uint64
	for _, c := range b[:8] {
		n = n<<8 | uint64(c)
	}
	return n
}

// dropAllSums removes every sum record of one allocation: a creation that
// redo repeats (R7) truncates a payload a lost interval had written, and
// its records must go with it. Callers hold s.mu.
func (s *Store) dropAllSums(id fsapi.ObjectID) error {
	var keys [][]byte
	err := s.idx.View(func(r index.Reader) error {
		return r.Scan(index.Sum, id.Allocation[:], nil, maxInt, func(k, _ []byte) error {
			keys = append(keys, append([]byte(nil), k...))
			return nil
		})
	})
	if err == nil && len(keys) > 0 {
		err = s.idx.Update(func(w index.Writer) error {
			for _, k := range keys {
				if e := w.Delete(index.Sum, k); e != nil {
					return e
				}
			}
			return nil
		})
	}
	delete(s.digests, id)
	return indexErr(err)
}

// AnchorFloor makes anchor the floor of the redo's commit (review of rc5, N7). The
// caller has read and proven the journal from anchor on, and the kept record has no
// floor although the first trim ran: its commit was lost. Without a floor every
// later start would redo unguarded, with no genesis to rebuild from, so one torn
// block (S6b) would end the volume. The floor is true: anchor is the record's
// next_floor and below its mark. It allows no trim before the commit after this one
// (I7), and it is the one floor that a store takes with Trim off.
func (s *Store) AnchorFloor(anchor index.Mark) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.anchorFloor = anchor
}

// RecoverDone ends a reuse: the redo of the suffix is applied, and the
// one commit at the journal's end (R8) makes it durable with the record
// naming the journal end. C8 and C9 do not exist at S5 part 1, so there is
// nothing to skip.
func (s *Store) RecoverDone(ctx context.Context) error {
	if err := s.reportUnverified(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	s.redo, s.redoCommit = false, true
	s.mu.Unlock()
	if err := s.flushLayer(ctx, false); err != nil {
		return err
	}
	_ = s.point(ctx, failpoint.RecoverRedoCommitted)
	return nil
}

// Point hits a named storage crash point from a caller that drives the
// store (apply's recovery steps); nil-safe, a no-op in production.
func (s *Store) Point(ctx context.Context, name failpoint.Name) error {
	return s.point(ctx, name)
}

// Abandon closes a store without committing what its layer holds: a reuse
// refused during its checks or its redo leaves the index exactly at the
// record it opened at (I7: recovery commits once, at the end, or not at
// all).
func (s *Store) Abandon() error {
	s.mu.Lock()
	s.ready = false
	s.mu.Unlock()
	s.waitCommitted()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.idx == nil {
		return nil
	}
	err := s.idx.Close()
	s.idx = nil
	return err
}

// KeptFloor reads the journal floor and next floor of the checkpoint
// record kept in a data root (storage step S6), without reusing anything:
// a start needs them before it reads the journal, which a trim made start
// after the floor. found is false when the root keeps no readable record;
// the caller then reads from genesis, and Reopen decides the reuse.
func KeptFloor(ctx context.Context, data Filesystem) (floor, next index.Mark, found bool, err error) {
	rec, found, err := KeptRecord(ctx, data)
	return rec.Floor, rec.NextFloor, found, err
}

// KeptRecord reads the checkpoint record kept in a data root, without
// reusing anything (KeptFloor; S6b's J0 needs its mark). found is false
// when the root keeps no readable record.
func KeptRecord(ctx context.Context, data Filesystem) (rec index.Checkpoint, found bool, err error) {
	host, ok := data.(interface{ HostPath() string })
	if !ok || host.HostPath() == "" {
		return rec, false, nil
	}
	info, err := data.Stat(ctx, indexFile)
	if errors.Is(err, fs.ErrNotExist) || err == nil && info.Size == 0 { // empty: as in openKept
		return rec, false, nil
	} else if err != nil {
		return rec, false, err
	}
	ix, err := index.OpenBolt(filepath.Join(host.HostPath(), indexFile), index.BoltOptions{Layout: index.V2, Existing: true})
	if err != nil {
		return rec, false, nil
	}
	defer func() { err = errors.Join(err, ix.Close()) }()
	rec, found, rerr := loadRecord(ix)
	if rerr != nil || !found {
		return index.Checkpoint{}, false, nil
	}
	return rec, true, nil
}
