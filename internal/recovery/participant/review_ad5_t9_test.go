package participant

// Attacks of the independent review of T9a and T9b (docs/reviews/REVIEW-ad5-t3.md, "T9a and T9b").
// A test with Shows in its name passes while the finding is there; the cure turns it round.

import (
	"context"
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Finding 16, cured. The time of the Asker's one write was over before the log could take it, as behind an append that hangs. The
// reply waits for the disk, not for that time, so the next Asker reserves nothing below what the node keeps, before and after a
// reconciliation.
func TestReviewT9AKeptRevisionOutlivesItsTime(t *testing.T) {
	w, _, s := askingOnDisk(t)
	w.config.Timeout = 200 * time.Millisecond
	a := reviewKept(t, w, func() {
		s.mu.Lock() // what an End of a command holds, while the disk hangs
		time.AfterFunc(400*time.Millisecond, s.mu.Unlock)
	})
	key, members := w.log.intent.Request.Key, w.log.intent.Members
	if n, err := a.Ask(t.Context(), key); err != nil || n.Action != AskSuperseded || n.Floor.Revision != 37 {
		t.Fatalf("%+v %v", n, err)
	}
	for _, reconciled := range []bool{false, true} {
		if reconciled {
			if err := s.Reconcile(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		for _, a := range []*Asker{a, newAsker(t, w)} {
			if err := a.Reserve(t.Context(), members, func(context.Context) error { return nil }); !errors.Is(err, ErrRegistryBehind) {
				t.Fatalf("reconciled %v: %v", reconciled, err)
			}
		}
	}
}

// Two failures, each at every operation: the append with the kept revision, and then the reconciliation. The third try has it, and so
// has the disk after a power cut.
func TestReviewT9KeptThroughTwoFailures(t *testing.T) {
	calls, volumes := askLife(t), []record.UUID{id(0x30)}
	last, pairs := len(calls)-1, 0
	for first := 1; ; first++ {
		for second := 1; ; second++ {
			disk := newDisk(t, uint64(first*100+second), vfs.Tear)
			s := openAsks(t, disk, controller)
			for _, call := range calls[:last] {
				if err := call(t.Context(), s); err != nil {
					t.Fatal(err)
				}
			}
			n := 0
			failAt := func(at int) {
				n = 0
				disk.set(func(int, string, string) error {
					if n++; n == at {
						return errCut
					}
					return nil
				})
			}
			failAt(first)
			if err := calls[last](t.Context(), s); err == nil {
				if pairs < 40 {
					t.Fatalf("only %d pairs", pairs)
				}
				return
			}
			failAt(second)
			err := s.Reconcile(t.Context())
			hit := n >= second
			if hit != (err != nil) {
				t.Fatalf("%d, %d: %v", first, second, err)
			}
			if _, high := s.Highest(t.Context(), volumes); hit != errors.Is(high, ErrAskLogFailed) {
				t.Fatalf("%d, %d: %v", first, second, high)
			}
			disk.set(nil)
			if err := s.Reconcile(t.Context()); err != nil {
				t.Fatalf("%d, %d: %v", first, second, err)
			}
			_ = s.Close()
			disk.Crash()
			if f, err := openAsks(t, disk, controller).Highest(t.Context(), volumes); err != nil || f.Revision != 37 {
				t.Fatalf("%d, %d: %+v %v", first, second, f, err)
			}
			if pairs++; !hit {
				break
			}
		}
	}
}

// No byte of a record can change without the log being refused.
func TestReviewT9EveryByteOfARecordCounts(t *testing.T) {
	raw, err := encodeAsk(askRecord{Cluster: cluster, Attempt: id(9), Ordinal: 1, Kind: askFound, Found: foundHere(t)})
	if err != nil {
		t.Fatal(err)
	}
	for i := range raw {
		for _, bit := range []byte{1, 0x80} {
			bad := append([]byte(nil), raw...)
			bad[i] ^= bit
			if _, err := decodeAsk(bad); err == nil {
				t.Fatalf("byte %d", i)
			}
		}
		if _, err := decodeAsk(raw[:i]); err == nil {
			t.Fatalf("cut at %d", i)
		}
	}
}

// Second part of the review. Somebody else's end of the attempt fails, at every operation, and the reply with the kept revision comes to
// the failed log. The reconciliation fails too, at every operation. No Asker reserves before one succeeded, and then none below the revision.
func TestReviewT9AReplyToAFailedLogThroughAFailedReconcile(t *testing.T) {
	pairs := 0
	for first := 1; ; first++ {
		for second := 1; ; second++ {
			w, disk, s := askingOnDisk(t)
			n, at := 0, 0
			fail := func(next int) {
				n, at = 0, next
				disk.set(func(int, string, string) error {
					if n++; n == at {
						return errCut
					}
					return nil
				})
			}
			failed := false
			a := reviewKept(t, w, func() { // before the reply is written
				fail(first)
				failed = s.End(t.Context(), id(9), AskNeedsOperator, "a command") != nil
				disk.set(nil)
			})
			members, reserved := w.log.intent.Members, false
			reserve := func(context.Context) error { reserved = true; return nil }
			_, err := a.Ask(t.Context(), w.log.intent.Request.Key)
			if !failed {
				if err != nil || pairs < 40 {
					t.Fatal(pairs, err)
				}
				return
			}
			if !errors.Is(err, ErrAskerStopped) {
				t.Fatal(first, second, err)
			}
			fail(second)
			err = s.Reconcile(t.Context())
			hit := n >= second
			if hit != (err != nil) {
				t.Fatal(first, second, err)
			}
			if err := newAsker(t, w).Reserve(t.Context(), members, reserve); err == nil || reserved {
				t.Fatal("reserved", first, second)
			}
			disk.set(nil)
			if err := s.Reconcile(t.Context()); err != nil {
				t.Fatal(first, second, err)
			}
			for _, x := range []*Asker{a, newAsker(t, w)} {
				if err := x.Reserve(t.Context(), members, reserve); err == nil || reserved {
					t.Fatal("reserved", first, second)
				}
			}
			_ = s.Close()
			disk.Crash()
			if f, err := openAsks(t, disk, controller).Highest(t.Context(), members); err != nil || f.Revision != 37 {
				t.Fatalf("%d, %d: %+v %v", first, second, f, err)
			}
			if pairs++; !hit {
				break
			}
		}
	}
}
