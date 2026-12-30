package normalnode

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// What A's own disk has of a sync decides, and nothing else: with other bytes in the file of
// its frame, or another frame at its place, A keeps the sync, its frame and the claims.
func TestReviewSyncStaysOverABadCopy(t *testing.T) {
	for i, what := range []string{"damaged", "another frame"} {
		t.Run(what, func(t *testing.T) {
			w := newRetireMount(t, 90410+uint64(i), 1)
			f := w.labMountWorld.file("file")
			w.writesSynced(f, "one")
			w.net.settle()
			cl := w.closureOfA()
			held := cl.recipient.HeldBarriers()
			if len(held) != 1 {
				t.Fatal(held)
			}
			ref := held[0]
			if what == "damaged" {
				if err := w.copies.feed(roleC, nil); err != nil {
					t.Fatal(err)
				}
				if n := damage(t, w.copies.disk.Simulator, w.copies.copyFile(ref.Sequence), nil); n != 1 {
					t.Fatalf("%d files", n)
				}
			} else {
				frames := w.copies.journal(roleC)
				last, err := record.NormalReference(frames[ref.Sequence-2])
				if err == nil {
					err = w.copies.feed(roleC, &last)
				}
				if err != nil {
					t.Fatal(err)
				}
				r, err := record.DecodeNormal(frames[ref.Sequence-1])
				if err != nil {
					t.Fatal(err)
				}
				r.Operation = id(77)
				other, err := record.EncodeNormal(r)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := w.copies.rcv.Ingest(t.Context(), ref.Stream.Origin, other); err != nil {
					t.Fatal(err)
				}
				if reply, err := w.copies.rcv.Ingest(t.Context(), ref.Stream.Origin, frames[ref.Sequence-1]); err != nil || reply.Action != receiver.Conflict {
					t.Fatal(reply, err)
				}
			}
			for range 2 {
				if err := cl.releasePublished(); err == nil || errors.Is(err, receiver.ErrNotYet) {
					t.Fatalf("a bad copy: %v", err)
				}
				if err := w.p.pass(t.Context()); err == nil {
					t.Fatal("a checkpoint over a bad copy")
				}
			}
			if len(cl.recipient.HeldBarriers()) != 1 || w.syncFrames() != 1 || len(w.live()) == 0 {
				t.Fatalf("%d syncs, %d of their frames, claims %v", len(cl.recipient.HeldBarriers()), w.syncFrames(), w.live())
			}
		})
	}
}

// Writers, removals and syncs beside each other, while A copies, releases, publishes and
// retires all the time. No sync is refused, every file has the last bytes that its writer was
// told to be there, and what A and C keep of the syncs is small in the end.
func TestReviewMountUnderLoad(t *testing.T) {
	w := newRetireMount(t, 90420, 8)
	const writers, rounds = 6, 40
	files := make([]fsapi.ObjectID, writers)
	for i := range files {
		files[i] = w.labMountWorld.file(fmt.Sprint("file ", i))
	}
	want := make([]string, writers)
	faults := make(chan error, writers)
	call := func(q fsapi.Command) (r fsapi.Result) {
		q.Mount = w.root.Home
		for { // as a kernel: "later" is asked again
			if r = w.mount.call(t.Context(), fsapi.Cred{}, q); r.Code != fsapi.Unavailable || w.mount.Failed() {
				return r
			}
		}
	}
	var all sync.WaitGroup
	for i := range writers {
		all.Go(func() {
			rnd := rand.New(rand.NewPCG(90420, uint64(i)))
			for n := range rounds {
				data := fmt.Sprintf("writer %d round %03d", i, n)
				if r := call(fsapi.Command{Operation: fsapi.Write, Object: files[i], Data: []byte(data)}); r.Code != fsapi.OK {
					faults <- fmt.Errorf("write %d of %d: %w", n, i, r.Code)
					return
				}
				want[i] = data
				if rnd.IntN(3) > 0 {
					if r := call(fsapi.Command{Operation: fsapi.Sync, Object: files[i], Durability: fsapi.FileDurability}); r.Code != fsapi.OK {
						faults <- fmt.Errorf("sync %d of %d: %w", n, i, r.Code)
						return
					}
				}
				if rnd.IntN(4) == 0 {
					if r := call(fsapi.Command{Operation: fsapi.Read, Object: files[i], Size: 64}); r.Code != fsapi.OK || string(r.Data) != data {
						faults <- fmt.Errorf("read %d of %d: %w %q", n, i, r.Code, r.Data)
						return
					}
				}
			}
		})
	}
	ended := make(chan struct{})
	go func() { all.Wait(); close(ended) }()
	most := 0
	for running := true; running; {
		select {
		case <-ended:
			running = false
		default:
		}
		err := errors.Join(w.copies.feed(roleC, nil), w.closureOfA().releasePublished())
		if err != nil {
			t.Fatal(err)
		}
		_ = w.p.pass(t.Context()) // may meet a slot that is open or a copy that is behind
		most = max(most, len(w.closureOfA().recipient.HeldBarriers()))
	}
	close(faults)
	for err := range faults {
		t.Error(err)
	}
	if err := w.round(); err != nil {
		t.Fatal(err)
	}
	last := map[fsapi.ObjectID]string{}
	for i, f := range files {
		last[f] = want[i]
	}
	w.lastHolds(last)
	slot := w.published()
	if slot != 1+writers+writers*rounds || w.mount.Failed() || len(w.closureOfA().recipient.HeldBarriers()) != 0 || w.syncFrames() > 8 || len(w.live()) != 0 {
		t.Fatalf("slot %d, failed %t, %d syncs held, %d frames of syncs, claims %v", slot, w.mount.Failed(), len(w.closureOfA().recipient.HeldBarriers()), w.syncFrames(), w.live())
	}
	t.Logf("at most %d syncs held at a look", most)
	w.crashed(slot)
}

// After a pass that failed a full view says NOSPC at once and not "later", although the next
// pass makes room. It is what Core-client-release.md has, and more than Lab-mount.md says.
func TestReviewFullViewAfterAFailedPass(t *testing.T) {
	w := newRetireMount(t, 90430, 16)
	f := w.labMountWorld.file("file")
	for n := w.published(); n < 63; n++ {
		w.writesSynced(f, fmt.Sprint(n))
	}
	w.net.settle()
	if err := w.p.timed(t.Context()); err == nil { // A's copy is behind
		t.Fatal("a checkpoint without a copy")
	}
	r := w.do(fsapi.Command{Operation: fsapi.Write, Object: f, Data: []byte("x")})
	if r.Code != fsapi.NoSpace || w.mount.Failed() {
		t.Fatalf("%v, failed %t", r.Code, w.mount.Failed())
	}
	if err := errors.Join(w.copies.feed(roleC, nil), w.p.timed(t.Context())); err != nil {
		t.Fatal(err)
	}
	w.writesSynced(f, "after")
}
