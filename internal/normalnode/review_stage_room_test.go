package normalnode

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

type roomCheckFixture struct {
	b             *Replication
	own           *gcDisk
	stream        record.OriginStream
	through       uint64
	r             *receiver.Receiver
	rs            receiver.Resync
	root, pointer string
}

func reviewRoomSetup(t *testing.T, seed uint64) roomCheckFixture {
	t.Helper()
	w, b, own, stream, through := review4m5PinWorld(t, seed)
	if err := writePoliciesOnA(t, w); err != nil {
		t.Fatal(err)
	}
	c := readyB(t, w, b, own)
	r := c.round.receiver
	copyJournalsTo(t, w, r)
	h, m, err := storeHolder(t.Context(), w.disk, w.authority)
	if err != nil || h == nil || len(m.Archive) != 0 {
		t.Fatal("need a checkpoint with one baseline", err)
	}
	capacity := replicaCapacity{authority: m.Authority, digest: record.Hash{1}}
	raw, d, err := policyForSelf(t.Context(), r, w.authority, b.local.Node, capacity)
	if err != nil || d != h.Checkpoint() {
		t.Fatal("wrong policy", err)
	}
	v := w.authority.Volumes[0]
	dir := receiver.GatedDirectory(w.authority.Cluster, v.Volume, v.Generation)
	rs := receiver.Resync{Policy: raw, Holders: []receiver.StageSource{h}}
	return roomCheckFixture{b, own, stream, through, r, rs, fmt.Sprintf("%s/root-%x/%s", dir, d, m.Baseline.Name), dir + "/ROOT"}
}

// Exhaust the budget only after the root's last file has been published.
// A retry can finish with just enough room for ROOT, without a holder.
func TestReviewRoomOnlyPointerOutstanding(t *testing.T) {
	f := reviewRoomSetup(t, 5912)
	var size uint64
	f.rs.Room = func(_ context.Context, n uint64) error {
		if exists(f.own, f.root) {
			size = n
			return ErrArchiveFull
		}
		return nil
	}
	if _, err := f.r.AdvanceResync(t.Context(), f.rs); !errors.Is(err, ErrArchiveFull) || size == 0 || exists(f.own, f.pointer) {
		t.Fatalf("refusal before ROOT: size %d, err %v", size, err)
	}
	if why, held := pinWhy(t, f.b, f.stream, f.through); !held {
		t.Fatal("no pointer, pin lifted", why)
	}
	f.rs.Holders = nil
	var calls int
	f.rs.Room = func(_ context.Context, n uint64) error {
		calls++
		if calls != 1 || n != size {
			return ErrArchiveFull
		}
		return nil
	}
	if _, err := f.r.AdvanceResync(t.Context(), f.rs); err != nil || calls != 1 {
		t.Fatalf("resume: %d calls, err %v", calls, err)
	}
	info, err := f.own.Stat(t.Context(), f.pointer)
	if err != nil || info.Size != int64(size) {
		t.Fatalf("ROOT stat %+v, charged %d, err %v", info, size, err)
	}
	if why, held := pinWhy(t, f.b, f.stream, f.through); held {
		t.Fatal("complete stage still pinned", why)
	}
}

func TestReviewRoomPreflightExactlyCoversStage(t *testing.T) {
	f := reviewRoomSetup(t, 5913)
	var total, spent uint64
	f.rs.Room = func(_ context.Context, n uint64) error {
		if total == 0 {
			total = n
			return nil
		}
		spent += n
		if spent > total {
			return ErrArchiveFull
		}
		return nil
	}
	if _, err := f.r.AdvanceResync(t.Context(), f.rs); err != nil || total == 0 || total != spent {
		t.Fatalf("preflight %d, file charges %d, err %v", total, spent, err)
	}
	// Repeated admission of a published root must not start another transfer.
	f.rs.Room = func(context.Context, uint64) error { return ErrArchiveFull }
	f.rs.Holders = nil
	if _, err := f.r.AdvanceResync(t.Context(), f.rs); err != nil {
		t.Fatalf("published root charged again: %v", err)
	}
}
