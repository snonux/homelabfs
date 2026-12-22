package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"sort"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
)

// The merge rule of a floored redo (storage step S6b commit 7; plan
// section 1). When the redo reads block b of x to merge it and b fails its
// sums, the block is accepted only if every kept byte at offset o (a byte
// the merge takes from the file and the op does not write, below S_i) is
// discarded later (clause D: a later applied Truncate of x to at most o,
// or a later Reclaim of x) or meets T1 o < L0(x), T2 o < Lpass(x) and
// T3 o < cut_i(x). The gap of the block (offsets at or above S_i that the
// op does not write) is merged as zeros. Each acceptance is an acceptance
// record put in the Update of the block's new sum, with the running
// count; anything else refuses.

// keptRange is one range [from, to) of kept bytes.
type keptRange struct{ from, to int64 }

// keptBytes is the kept bytes of an op writing [off, end) in the block
// [start, stop), with si the object's size before the op: the block's
// offsets below si outside the written range.
func keptBytes(start, stop, off, end, si int64) []keptRange {
	top := min(stop, si)
	var out []keptRange
	if a, c := start, min(top, off); a < c {
		out = append(out, keptRange{a, c})
	}
	if a, c := max(start, end), top; a < c {
		out = append(out, keptRange{a, c})
	}
	return out
}

// mergeAccept is the rule for block b of id at the redo frame s.rd.at,
// with kept the block's kept bytes and mismatch the verify error. It
// returns the clause (T, or D when a kept byte needs clause D) or a
// refusal. Outside a floored S6b redo it returns mismatch.
func (s *Store) mergeAccept(id fsapi.ObjectID, b uint64, kept []keptRange, mismatch error) (byte, error) {
	if !s.redo || !s.rd.need || !s.rd.sealed || !s.rd.bucket {
		return 0, mismatch
	}
	o := s.rd.plan.Objects[id]
	if o == nil {
		return 0, fmt.Errorf("%w (block %d of %s, not in the redo plan)", mismatch, b, id.Allocation)
	}
	t := s.keptBound(id)
	later := discardFrom(o, int64(s.rd.at))
	clause := byte(ClauseT)
	for _, r := range kept {
		if r.to <= t {
			continue
		}
		if max(r.from, t) < later {
			return 0, fmt.Errorf("%w (block %d of %s: kept byte %d is not below L0, Lpass and this pass's cut (%d) and no later op discards it (from %d))",
				mismatch, b, id.Allocation, max(r.from, t), t, later)
		}
		clause = ClauseD
	}
	return clause, nil
}

// keptBound is min(L0, Lpass, cut_i) of id: T1-T3 hold below it. An
// absent payload bounds at 0.
func (s *Store) keptBound(id fsapi.ObjectID) int64 {
	length := func(e L0Entry, ok bool) int64 {
		if !ok || !e.Present || e.Length > math.MaxInt64 {
			return 0
		}
		return int64(e.Length)
	}
	l0, ok0 := s.rd.l0[id.Allocation]
	lp, okp := s.rd.lpass[id.Allocation]
	t := min(length(l0, ok0), length(lp, okp))
	if c, ok := s.rd.cut[id.Allocation]; ok {
		t = min(t, c)
	}
	return t
}

// discardFrom is the smallest offset that an applied op of the plan after
// frame at discards: a Reclaim discards every offset, a Truncate to size
// every offset at or above size. MaxInt64 when none does.
func discardFrom(o *PlanObject, at int64) int64 {
	if o.Reclaim >= 0 && int64(o.Reclaim) > at {
		return 0
	}
	from := int64(math.MaxInt64)
	for _, tr := range o.Truncates {
		if int64(tr.Op) > at && tr.Size <= math.MaxInt64 {
			from = min(from, int64(tr.Size))
		}
	}
	return from
}

// noteCut records that this pass cut id to size (cut_i): a Truncate (down
// to min(size, the size before it): a Truncate up cuts nothing below the
// old size, and counting it lower only accepts less), a Create or a
// Reclaim (0).
func (s *Store) noteCut(id fsapi.ObjectID, size int64) {
	if !s.redo || !s.rd.need {
		return
	}
	if s.rd.cut == nil {
		s.rd.cut = map[[16]byte]int64{}
	}
	if c, ok := s.rd.cut[id.Allocation]; !ok || size < c {
		s.rd.cut[id.Allocation] = size
	}
}

// putAccepts puts the pending acceptance records of id (block → clause)
// in w, raising the running count for each new key; it returns the new
// keys and the count, which commitAccepts takes after the Update.
func (s *Store) putAccepts(w index.Writer, id fsapi.ObjectID) ([]string, uint64, error) {
	if len(s.rd.pending) == 0 {
		return nil, s.rd.count, nil
	}
	count := s.rd.count
	var fresh []string
	for b, clause := range s.rd.pending {
		k := acceptKey(id, b)
		if err := w.Put(index.Redo, k, encodeAccept(acceptance{Clause: clause, Pass: s.rd.pass, Epoch: s.rd.epoch})); err != nil {
			return nil, 0, err
		}
		if !s.rd.accepted[string(k)] {
			fresh = append(fresh, string(k))
			count++
		}
	}
	if len(fresh) > 0 {
		if err := w.Put(index.Redo, redoCountKey, epochValue(count)); err != nil {
			return nil, 0, err
		}
	}
	return fresh, count, nil
}

// acceptReport names one acceptance record in the report.
func acceptReport(alloc []byte, b uint64, pass uint32, clause byte) string {
	var a fsapi.UUID
	copy(a[:], alloc)
	return fmt.Sprintf("object=%s block=%d pass=%d clause=%c", a, b, pass, clause)
}

// commitAccepts takes the keys and count putAccepts wrote, once their
// Update committed, and logs each acceptance.
func (s *Store) commitAccepts(id fsapi.ObjectID, fresh []string, count uint64) {
	if s.rd.accepted == nil {
		s.rd.accepted = map[string]bool{}
	}
	for _, k := range fresh {
		s.rd.accepted[k] = true
	}
	for b, clause := range s.rd.pending {
		s.rd.report = append(s.rd.report, acceptReport(id.Allocation[:], b, s.rd.pass, clause))
	}
	s.rd.count = count
	s.rd.pending = nil
}

// RedoUnverified is a floored redo's report: Total acceptance records of
// the epoch's passes, each of those records (its pass and clause), and the
// last redo
// as the kept Meta key names it (zero if none).
type RedoUnverified struct {
	Total   uint64
	Records []string
	Last    LastRedo
}

// LastRedo is the Meta key redo-unverified: the redo commit's epoch, the
// epoch it redid, its total and the SHA-256 of its acceptance records.
type LastRedo struct {
	Epoch, From, Total uint64
	Digest             [32]byte
}

func encodeLastRedo(l LastRedo) []byte {
	b := binary.BigEndian.AppendUint64(nil, l.Epoch)
	b = binary.BigEndian.AppendUint64(b, l.From)
	b = binary.BigEndian.AppendUint64(b, l.Total)
	return append(b, l.Digest[:]...)
}

func decodeLastRedo(b []byte) (LastRedo, bool) {
	if len(b) != 24+32 {
		return LastRedo{}, false
	}
	l := LastRedo{Epoch: binary.BigEndian.Uint64(b), From: binary.BigEndian.Uint64(b[8:]), Total: binary.BigEndian.Uint64(b[16:])}
	copy(l.Digest[:], b[24:])
	return l, true
}

// RedoUnverified reports the floored redo of this start (zero without one).
func (s *Store) RedoUnverified() RedoUnverified {
	s.mu.Lock()
	defer s.mu.Unlock()
	return RedoUnverified{Total: s.rd.count, Records: append([]string(nil), s.rd.report...), Last: s.rd.last}
}

// lastRedoValue is the Meta value the redo commit of epoch puts: the total
// and the digest of every acceptance record in the bucket. The prefix alone
// does not tell one: an L0 entry's key is a raw allocation, which can start
// with 1 too, so the length decides, as in loadRedo.
func (s *Store) lastRedoValue(epoch uint64) ([]byte, error) {
	var recs [][2][]byte
	err := s.idx.View(func(r index.Reader) error {
		return r.Scan(index.Redo, []byte{1}, nil, maxInt, func(k, v []byte) error {
			if len(k) != acceptKeyLen {
				return nil
			}
			recs = append(recs, [2][]byte{bytes.Clone(k), bytes.Clone(v)})
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(recs, func(i, j int) bool { return bytes.Compare(recs[i][0], recs[j][0]) < 0 })
	h := sha256.New()
	for _, kv := range recs {
		h.Write(kv[0])
		h.Write(kv[1])
	}
	l := LastRedo{Epoch: epoch, From: s.rd.epoch, Total: uint64(len(recs))}
	copy(l.Digest[:], h.Sum(nil))
	return encodeLastRedo(l), nil
}

// reportUnverified is the step before the redo commit: the total is
// logged (recover.unverified-reported) before the Update that carries it.
func (s *Store) reportUnverified(ctx context.Context) error {
	if !s.rd.bucket {
		return nil
	}
	if s.config.Logf != nil {
		s.config.Logf("storage: redo epoch %d: redo_unverified=%d passes=%d %v", s.rd.epoch, s.rd.count, s.rd.pass, s.rd.report)
	}
	return s.redoPoint(ctx, failpoint.RecoverUnverifiedReported)
}
