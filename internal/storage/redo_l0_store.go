package storage

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"sort"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
)

// The durable L0 of a floored redo (storage step S6b commit 5; plan
// section 2, write order). BeginRedo, after the guard put:
//
//  3. stats every object of the plan's X (Lpass; recover.l0-scanned);
//  4. on the first pass of epoch P, one synced Update puts the header,
//     every L0 entry (L0 = Lpass), the pass counter 1 and the count 0
//     (recover.l0-pages inside it, recover.l0-committed after it); on a
//     later pass, it checks the bucket (checkRedo) and one synced Update
//     raises the pass counter (recover.l0-reused);
//  5. rereads the bucket and compares it byte for byte (recover.l0-reread);
//  6. seals the redo: only now may a redo op change a payload or the
//     index. A redo write before the seal fails closed (M-g).
//
// The redo commit P+1 deletes the bucket in the Update that writes its
// record (Lemma 5); nothing else deletes it.

// redoL0 is the store's state of a floored redo.
type redoL0 struct {
	// need: the kept record names a floor, so the redo needs the seal.
	need, sealed bool
	// bucket: the bucket exists for this epoch (written or loaded).
	bucket bool
	plan   RedoPlan
	epoch  uint64
	pass   uint32
	l0     map[[16]byte]L0Entry
	lpass  map[[16]byte]L0Entry
	// at is the sequence of the frame the redo applies now (the plan's
	// op index).
	at uint64
	// The merge rule (commit 7): cut is cut_i per object of this pass;
	// pending the acceptances of the write in progress (block → clause);
	// count the running count of acceptance records, accepted their keys;
	// report this pass's acceptances; last the Meta key read at Reopen.
	cut      map[[16]byte]int64
	pending  map[uint64]byte
	count    uint64
	accepted map[string]bool
	report   []string
	last     LastRedo
}

// errUnsealed refuses a redo write before the L0 seal.
var errUnsealed = errors.New("redo write before the L0 seal")

// checkSealed is the seal guard of every redo write. Callers hold s.mu or
// run on the worker.
func (s *Store) checkSealed() error {
	if s.redo && s.rd.need && !s.rd.sealed {
		return fmt.Errorf("%w: %w", ErrIntegrity, errUnsealed)
	}
	return nil
}

// payloadLength stats one payload: its length, or absent.
func (s *Store) payloadLength(ctx context.Context, id fsapi.ObjectID) (L0Entry, error) {
	info, err := s.data.Stat(ctx, objectPath(id)+"/payload")
	if errors.Is(err, fs.ErrNotExist) {
		return L0Entry{}, nil
	}
	if err != nil {
		return L0Entry{}, err
	}
	return L0Entry{Present: true, Length: uint64(info.Size)}, nil
}

// redoPoint hits a recover point of S6b; an error returned there fails
// the start closed (in-process tests; the harness blocks and kills).
func (s *Store) redoPoint(ctx context.Context, name failpoint.Name) error {
	if err := s.point(ctx, name); err != nil {
		return refuse("%s: %v", name, err)
	}
	return nil
}

// beginL0 is steps 3 to 6 for a floored redo with a suffix.
// st and first are BeginRedo's checked bucket state (checkRedo).
func (s *Store) beginL0(ctx context.Context, rec index.Checkpoint, digest [32]byte, plan RedoPlan, st redoState, first bool) error {
	var err error
	lpass := make(map[[16]byte]L0Entry, len(plan.Objects))
	for id := range plan.Objects {
		e, err := s.payloadLength(ctx, id)
		if err != nil {
			return refuse("stat payload %x: %v", id.Allocation, err)
		}
		lpass[id.Allocation] = e
	}
	if err = s.redoPoint(ctx, failpoint.RecoverL0Scanned); err != nil {
		return err
	}
	rd := &s.rd
	rd.plan, rd.epoch, rd.lpass, rd.bucket = plan, rec.Epoch, lpass, true
	if first {
		rd.l0, rd.pass = lpass, 1
		h := redoHeader{Epoch: rec.Epoch, Record: digest, End: plan.End, Count: uint64(len(lpass)), Entries: entriesDigest(lpass)}
		want := map[string][]byte{string(redoHeaderKey): encodeHeader(h), string(redoPassKey): beUint32(1), string(redoCountKey): epochValue(0)}
		for k, e := range lpass {
			want[string(k[:])] = encodeL0(e)
		}
		err = s.idx.Update(func(w index.Writer) error {
			for k, v := range want {
				if e := w.Put(index.Redo, []byte(k), v); e != nil {
					return e
				}
			}
			return s.redoPoint(ctx, failpoint.RecoverL0Pages)
		})
		if err != nil {
			return refuse("redo L0 write: %v", err)
		}
		if err = s.redoPoint(ctx, failpoint.RecoverL0Committed); err != nil {
			return err
		}
		if err = s.rereadL0(want); err != nil {
			return err
		}
		if err = s.redoPoint(ctx, failpoint.RecoverL0Reread); err != nil {
			return err
		}
	} else {
		rd.l0, rd.pass, rd.count = st.entries, st.pass+1, st.count
		rd.accepted = map[string]bool{}
		keys := make([][24]byte, 0, len(st.accepts))
		for k := range st.accepts {
			rd.accepted[string(append([]byte{1}, k[:]...))] = true
			keys = append(keys, k)
		}
		// The report names the earlier passes' records too (rule 4).
		sort.Slice(keys, func(i, j int) bool { return bytes.Compare(keys[i][:], keys[j][:]) < 0 })
		rd.report = nil
		for _, k := range keys {
			a := st.accepts[k]
			rd.report = append(rd.report, acceptReport(k[:16], binary.BigEndian.Uint64(k[16:]), a.Pass, a.Clause))
		}
		if err = s.idx.Update(func(w index.Writer) error { return w.Put(index.Redo, redoPassKey, beUint32(rd.pass)) }); err != nil {
			return refuse("redo pass counter: %v", err)
		}
		if err = s.redoPoint(ctx, failpoint.RecoverL0Reused); err != nil {
			return err
		}
	}
	rd.sealed = true
	return nil
}

// rereadL0 is step 5: the bucket read back in a new read transaction
// equals what was written, byte for byte.
func (s *Store) rereadL0(want map[string][]byte) error {
	got := map[string][]byte{}
	err := s.idx.View(func(r index.Reader) error {
		return r.Scan(index.Redo, nil, nil, maxInt, func(k, v []byte) error { got[string(k)] = v; return nil })
	})
	if err != nil {
		return refuse("redo L0 reread: %v", err)
	}
	if len(got) != len(want) {
		return refuse("redo L0 reread: %d records, wrote %d", len(got), len(want))
	}
	for k, v := range want {
		if !bytes.Equal(got[k], v) {
			return refuse("redo L0 reread: record %x differs", k)
		}
	}
	return nil
}

func beUint32(v uint32) []byte { return []byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)} }

// mayRecreate is tightened rule 1a (plan section 1, commit 6): with a
// floor set, a payload missing at the redo Write or Truncate of frame
// s.rd.at is recreated empty only when no Create of this pass precedes
// the op and the plan applies a Reclaim of the object after it (Lemma 4;
// the caller has refused an object with sums). With no floor, S5's rule
// 1a is unchanged (Q9). Anything else is a lost payload (C3, D2).
func (s *Store) mayRecreate(id fsapi.ObjectID) error {
	if !s.rd.need {
		return nil
	}
	o, at := s.rd.plan.Objects[id], int64(s.rd.at)
	switch {
	case o == nil:
		return fmt.Errorf("%w: payload of %s missing, and the redo plan does not name it", ErrIntegrity, id.Allocation)
	case o.Create >= 0 && int64(o.Create) < at:
		return fmt.Errorf("%w: payload of %s missing after this pass created it", ErrIntegrity, id.Allocation)
	case o.Reclaim < 0 || int64(o.Reclaim) <= at:
		return fmt.Errorf("%w: payload of %s missing, and no later Reclaim in the suffix removes it", ErrIntegrity, id.Allocation)
	}
	return nil
}
