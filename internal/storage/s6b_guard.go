package storage

import (
	"context"
	"encoding/binary"
	"fmt"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/index"
)

// The S6b guard (storage step S6b, task m65; docs/design/Storage-core-S6b-plan.md
// section 2, Q21). On a volume whose kept record names a floor, the guard
// is the optional bucket s6b-open (key "epoch") and the Meta key s6b-epoch,
// put and deleted together:
//
//   - put by the guard put, one synced index transaction at every start on
//     a floored record, after U1 and the guard checks and before the
//     writer appends any frame or the redo writes anything;
//   - put with every floored record commit (s6b-epoch with every record
//     commit);
//   - deleted only by the clean-stop commit whose record names the journal
//     end (CloseClean), which puts neither key.
//
// An S6a binary's layout does not know s6b-open and refuses the index
// (index.ErrVersion) while it exists (U3); an S6a suffix written after a
// clean S6b stop meets no guard, and U1 refuses it.

// guardKey is the one key of the s6b-open bucket.
var guardKey = []byte("epoch")

// guardState is what a start finds of the guard.
type guardState struct {
	open, epochKey        bool
	openEpoch, epochValue uint64
}

func readGuard(r index.Reader) (g guardState, err error) {
	v, ok, err := r.Get(index.S6bOpen, guardKey)
	if err != nil {
		return g, err
	}
	if ok {
		if len(v) != 8 {
			return g, fmt.Errorf("%w: s6b-open epoch of %d bytes", index.ErrCorrupt, len(v))
		}
		g.open, g.openEpoch = true, binary.BigEndian.Uint64(v)
	}
	v, ok, err = r.Get(index.Meta, index.S6bEpochKey)
	if err != nil {
		return g, err
	}
	if ok {
		if len(v) != 8 {
			return g, fmt.Errorf("%w: s6b-epoch of %d bytes", index.ErrCorrupt, len(v))
		}
		g.epochKey, g.epochValue = true, binary.BigEndian.Uint64(v)
	}
	return g, nil
}

func epochValue(epoch uint64) []byte { return binary.BigEndian.AppendUint64(nil, epoch) }

// putGuard puts both keys of the guard for epoch.
func putGuard(w index.Writer, epoch uint64) error {
	if err := w.Put(index.S6bOpen, guardKey, epochValue(epoch)); err != nil {
		return err
	}
	return w.Put(index.Meta, index.S6bEpochKey, epochValue(epoch))
}

// dropGuard deletes both keys of the guard (clean stop, empty suffix).
func dropGuard(w index.Writer) error {
	if err := w.DeleteBucket(index.S6bOpen); err != nil {
		return err
	}
	return w.Delete(index.Meta, index.S6bEpochKey)
}

// guardRecord writes the guard keys a record commit carries, in the
// Update that writes the record: a clean stop with an empty suffix
// deletes both; any other commit puts s6b-epoch, and both when the record
// names a floor.
func guardRecord(w index.Writer, rec index.Checkpoint, closeEnd uint64) error {
	if closeEnd != 0 && MarkSequence(rec.Through) == closeEnd {
		return dropGuard(w)
	}
	if MarkSequence(rec.Floor) != 0 {
		return putGuard(w, rec.Epoch)
	}
	return w.Put(index.Meta, index.S6bEpochKey, epochValue(rec.Epoch))
}

// s6a reports the harness's S6a switch (storage.guard-skip): the store
// then neither reads nor writes the guard, as an S6a binary.
func (s *Store) s6a(ctx context.Context) bool {
	return s.point(ctx, failpoint.StorageGuardSkip) != nil
}

// BeginRedo runs after R5 and before anything of the redo is written
// (S6b plan section 2): with a floor named by the kept record, U1 and the
// guard-state table, then the guard put. Any refusal wraps
// ErrReuseRefused and changes no file. Without a floor it only refuses a
// guard bucket (floors never go back to none).
func (s *Store) BeginRedo(ctx context.Context, plan RedoPlan) error {
	if s.s6a(ctx) {
		s.rd.sealed = true
		return nil
	}
	rec := s.committed.Load()
	if rec == nil {
		return refuse("redo without a kept record")
	}
	var g guardState
	var st redoState
	err := s.idx.View(func(r index.Reader) (e error) {
		if g, e = readGuard(r); e == nil {
			st, e = loadRedo(r)
		}
		return
	})
	if err != nil {
		return refuse("guard: %v", err)
	}
	floored := MarkSequence(rec.Floor) != 0
	if err = checkGuard(g, rec.Epoch, floored, plan.Frames); err != nil {
		return err
	}
	if !floored {
		if st.present {
			return refuse("redo bucket present while checkpoint %d names no floor", rec.Epoch)
		}
		return nil
	}
	// Every refusal of the redo bucket comes before the first write, so
	// a refused start changes nothing (plan section 2, fail closed).
	var first bool
	var digest [32]byte
	if plan.Frames == 0 {
		// No redo: a bucket left here names a suffix that is gone.
		if st.present {
			return refuse("redo suffix changed between attempts: a redo bucket with no suffix")
		}
	} else {
		if digest, err = recordDigest(*rec); err != nil {
			return refuse("record digest: %v", err)
		}
		if first, err = checkRedo(st, rec.Epoch, digest, true, plan); err != nil {
			return err
		}
	}
	if err = s.idx.Update(func(w index.Writer) error { return putGuard(w, rec.Epoch) }); err != nil {
		return refuse("guard put: %v", err)
	}
	_ = s.point(ctx, failpoint.StorageGuardPut)
	if plan.Frames == 0 {
		s.rd.sealed = true
		return nil
	}
	return s.beginL0(ctx, *rec, digest, plan, st, first)
}

// CloseClean is Close for a service that stopped cleanly with end the
// sequence of the journal's last frame, a selected one (S6b, U4): its final
// commit deletes the guard when its record names end (the suffix is
// empty), and keeps it otherwise. A caller that was blocked, or cannot
// prove where the file ends, passes 0, which keeps the guard (task 0c5).
func (s *Store) CloseClean(end uint64) error {
	s.mu.Lock()
	s.closeEnd = end
	s.mu.Unlock()
	return s.Close()
}
