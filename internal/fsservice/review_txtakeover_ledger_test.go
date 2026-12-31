package fsservice

import (
	"errors"
	"math/rand/v2"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/txconformance"
)

// Attacks of the third look at images without receipts (part 15, item 8): a successor's ledger is never fuller than that of the sequencer
// before it, whatever became of the transactions.

// takeOver ends the service, recovers without receipts, from the last start that this authority could have made if atStart, and serves again.
func (f *txFixture) takeOver(t *testing.T, a, b fsapi.UUID, atStart bool, at func(int) bool) (live, used, table int) {
	t.Helper()
	live = f.view.Ledger().IDs
	f.down()
	next, in := f.recovery(a, b)
	in.WithoutReceipts = true
	v := checkpointEvidence(t, f, &in)
	ran := whileItRan(t, in, v)
	ran.WithoutReceipts = true
	table = -1
	from := in
	for k := v.Cut.Slot.Serial; k > 0 && table < 0; k-- {
		p, ok := placeOf(t, v, k)
		if !ok {
			continue
		}
		x, err := RecoverTransactionPrefix(t.Context(), ran, p)
		if err != nil {
			continue
		}
		facts, err := x.StartFacts()
		if err != nil {
			continue // a transaction is open there
		}
		s, images, err := startInside(t, ran, v, p)
		if errors.Is(err, fsapi.Unsupported) {
			continue
		} else if err != nil {
			t.Fatal(err)
		}
		table = len(facts.Identities)
		from = behindStart(t, in, len(in.Evidence.Predecessors)-1, s, images)
	}
	whole, err := RecoverTransactions(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	h := whole
	if atStart && table >= 0 {
		if h, err = RecoverTransactions(t.Context(), from); err != nil {
			t.Fatal(err)
		}
		if len(h.Used()) != len(whole.Used()) {
			t.Errorf("%d operations from a start, and %d from the beginning", len(h.Used()), len(whole.Used()))
		}
	}
	used = len(h.Used())
	if used > live || table > live {
		t.Errorf("the ledger of the sequencer had %d IDs, that of its successor begins with %d, and the start names %d", live, used, table)
	}
	f.base.Used, f.next = h.Used(), at
	if err := f.start(next, h); err != nil {
		t.Fatalf("the successor: %v", err)
	}
	f.next = nil
	return live, used, table
}

func withLedger(n int) func(*logicalview.Config) {
	return func(c *logicalview.Config) { c.Limits.Ledger = n }
}

// Five authorities one after the other. Each has renames and links that commit, that are refused, that change nothing, and that are cancelled,
// and is lost at any message.
func TestReviewTxLedgerNeverFuller(t *testing.T) {
	refused, starts := 0, 0
	for seed := range uint64(4) {
		rng := rand.New(rand.NewPCG(seed, 77))
		f := openTx(t, withLedger(256), nil)
		nodes := []fsapi.UUID{uid(6), uid(8), uid(9)}
		number := uint64(0)
		for life := range 5 {
			for range 6 {
				number++
				r := f.script(rng, number)
				if number%5 == 0 {
					r = f.request(number, fsapi.Rename, one("d/f"), one("d/f"), txconformance.User, replace) // nothing or itself
				}
				if out := wait(t, f.Execute(r)); out.State == fsapi.Rejected {
					refused++
				}
			}
			f.idle()
			var left atomic.Int64
			left.Store(rng.Int64N(60))
			f.mu.Lock()
			f.at = func(int) bool { return left.Add(-1) < 0 }
			f.mu.Unlock()
			number++
			f.Execute(f.script(rng, number))
			f.idle()
			i := rng.IntN(3)
			live, used, table := f.takeOver(t, nodes[i], nodes[(i+1)%3], life%2 == 0, nil)
			f.resumed()
			f.idle()
			if table >= 0 {
				starts++
			}
			t.Logf("seed %d, life %d: %d IDs, then %d, the start names %d", seed, life, live, used, table)
		}
		f.down()
	}
	if refused == 0 || starts == 0 {
		t.Fatalf("%d refused, %d starts", refused, starts)
	}
}

// The ledger has one place left, and the transaction that takes it, or one behind it, is cut off at each message. The successor has to come up,
// and give the transaction one answer.
func TestReviewTxLastPlace(t *testing.T) {
	const ledger = 24
	for _, behind := range []int{0, 1} {
		ends := map[fsapi.OutcomeState]int{}
		for cut := int64(0); cut < 40; cut += int64(6 + 4*behind) { // each of them is about two seconds
			f := openTx(t, withLedger(ledger), nil)
			names := []txconformance.VolumePath{one("d/f"), one("d/x")}
			number := uint64(0)
			move := func() fsapi.ExecuteRequest {
				number++
				return f.request(number, fsapi.Rename, names[(number+1)%2], names[number%2], txconformance.User, nil)
			}
			for f.view.Ledger().IDs < ledger-1+behind {
				if out := wait(t, f.Execute(move())); out.State != fsapi.Committed {
					t.Fatalf("%d: %+v, %+v", number, out, f.view.Ledger())
				}
				f.idle()
			}
			var left atomic.Int64
			left.Store(cut)
			f.mu.Lock()
			f.at = func(int) bool { return left.Add(-1) < 0 }
			f.mu.Unlock()
			last := move()
			f.Execute(last)
			f.idle()
			live, used, _ := f.takeOver(t, uid(8), uid(9), cut%2 == 0, nil)
			f.resumed()
			f.idle()
			out := wait(t, f.Execute(last))
			ends[out.State]++
			if out.State != fsapi.Committed && out.State != fsapi.Aborted && out.State != fsapi.Rejected {
				t.Errorf("cut %d: %d, %d: %+v", cut, live, used, out)
			}
			if again := wait(t, f.Execute(last)); again.State != out.State {
				t.Errorf("cut %d: %+v, then %+v", cut, out, again)
			}
			// The end is below a start now, which names the transaction only if it committed.
			f.idle()
			if _, _, table := f.takeOver(t, uid(9), uid(8), true, nil); table < 0 {
				t.Errorf("cut %d: no start", cut)
			}
			f.resumed()
			f.idle()
			if again := wait(t, f.Execute(last)); again.State != out.State {
				t.Errorf("cut %d: %+v, behind the start %+v", cut, out, again)
			}
			f.down()
		}
		t.Logf("%d behind the last place: %v", behind, ends)
	}
}

// A transaction that was refused below the start, with a floor over its number or without: it cannot be had again
// under its number behind a takeover that begins at the start, although the table does not name it.
func TestReviewTxRefusedBelowAStart(t *testing.T) {
	f := openTx(t, withLedger(256), nil)
	missing := f.request(1, fsapi.Rename, one("d/none"), one("d/later"), txconformance.User, nil)
	covered := f.request(2, fsapi.Rename, one("d/none"), one("d/later"), txconformance.User, nil)
	third := f.request(3, fsapi.Rename, one("d/none"), one("d/later"), txconformance.User, nil)
	first := wait(t, f.Execute(missing))
	wait(t, f.Execute(covered))
	was := wait(t, f.Execute(third))
	if first.State != fsapi.Rejected || !first.Claimed || was.State != fsapi.Rejected {
		t.Fatalf("%+v, %+v", first, was)
	}
	f.idle()
	wait(t, f.retire(2, false))
	f.idle()
	for n := uint64(4); n < 6; n++ {
		if out := wait(t, f.Execute(f.request(n, fsapi.Link, one("d/f"), two("n"+string(rune('0'+n))), txconformance.User, nil))); out.State != fsapi.Committed {
			t.Fatalf("%+v", out)
		}
	}
	f.idle()
	if _, _, table := f.takeOver(t, uid(8), uid(9), true, nil); table != 2 {
		t.Fatalf("the start names %d", table)
	}
	f.resumed()
	// Now the file is there, so each of them would go.
	if out := wait(t, f.Execute(f.request(6, fsapi.Rename, one("d/f"), one("d/none"), txconformance.User, nil))); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	for i, r := range []fsapi.ExecuteRequest{missing, covered} {
		if out := wait(t, f.Execute(r)); out.State != fsapi.RetiredID {
			t.Errorf("%d: %+v", i+1, out)
		}
	}
	if out := wait(t, f.Execute(third)); out.State != fsapi.Rejected || out.Code != was.Code {
		t.Errorf("%+v, was %+v", out, was)
	}
	f.idle()
	f.down()
}
