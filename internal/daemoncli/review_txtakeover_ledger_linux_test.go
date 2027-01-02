//go:build linux

package daemoncli

// Attacks of the second look at all_origin_takeover beside all_origin_transactions (r15; part 15, item 8: images without receipts).

import (
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/vfs"
)

// A transaction that A refused takes no place in the ledger of A's view, but the table of a start names it, and so does the recovery. With
// a small ledger instead of the 32768 of a daemon: more refused renames than it holds, and A takes writes still. FINDING (G1 of the second
// look): the plan has nothing against a takeover, and L1 ends it: NEEDS_OPERATOR(no-view), the recovered files have no room in the view.
func TestReviewTxLedger(t *testing.T) {
	const ledger = 40
	l := newWholeLabWith(t, withTransactionsInstead, func(o *serveOptions) {
		o.assemble = func(_ Config, _ *vfs.OS, r *normalnode.ReplicationConfig) { r.Roles.Limits.Ledger = ledger }
	})
	x := &txnCluster{catchUpCluster: l.catchUpCluster, session: txnSession}
	x.register()
	x.file(1, "one", "1")
	refused := 0
	for range ledger + 30 {
		if out := x.rename("nothing", "elsewhere"); out.State == fsapi.Rejected {
			refused++
		} else {
			t.Logf("%+v", out)
		}
	}
	if out := x.rename("one", "two"); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	file := x.must(2, fsapi.Command{Operation: fsapi.Lookup, Unreferenced: true, Parent: x.root(2), Name: "two"}).Attr.Object
	written := 0
	for n := range 15 { // behind them the nodes agreed on a start too
		if _, err := x.call(2, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte(itoa(n))}); err == nil {
			written++
		} else {
			t.Log(n, err)
		}
	}
	t.Logf("%d refused transactions, then %d of 15 writes; the ledger has %d places", refused, written, ledger)
	for _, m := range []int{1, 2} {
		t.Logf("the plan of daemon %d: %v", m, planNamesOf(l.plan(m, l.named()...).Blocks))
	}
	l.stopOne(0)
	attempt := l.begins(2)
	l.approves(l.waitsForAPerson(), attempt)
	most := 5 * time.Minute
	if proofRace { // it was at V1, the last step, after 5 minutes on a loaded machine (2027-01-02)
		most = 20 * time.Minute
	}
	var c *admin.TakeoverController
	for end := time.Now().Add(most); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if c = l.controller(2); c.Over {
			break
		}
	}
	if c.State != "FINISHED" {
		t.Fatalf("%s %s %s %s", c.Step, c.State, c.Detail, c.LastError)
	}
	l.p.await("the first write", func() bool { return l.serves[1].node.Replication().FirstWriteWait() == nil })
	time.Sleep(2 * time.Second)
	if _, err := x.call(2, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("behind")}); err != nil {
		t.Errorf("a write behind the takeover: %v", err)
	}
}

// Files fill the volume until no create goes any more. Then small writes and renames go on. What does a client see in between, and does
// a takeover of exactly this volume end?
func TestReviewTxBrim(t *testing.T) {
	l := newTxnLab(t)
	x := l.x
	files := 0
	var file fsapi.ObjectID
	create := func(name string) error {
		r, err := x.call(1, clientRoot, createCommand(x.root(1), name))
		if err == nil {
			file = r.Attr.Object
		}
		return err
	}
	for _, pad := range []int{180, 60, 1} { // names of less and less bytes, to come near to the limit
		for end := time.Now().Add(6 * time.Second); time.Now().Before(end); {
			name := "f" + itoa(files)
			for len(name) < pad {
				name += "x"
			}
			if err := create(name); err != nil {
				time.Sleep(50 * time.Millisecond)
				continue
			}
			files++
			end = time.Now().Add(6 * time.Second)
		}
	}
	said := map[string]int{}
	written, began, longest, most := 0, time.Now(), time.Duration(0), 15*time.Second
	if proofRace {
		most = 3 * time.Minute // a write near the limit waits for the next start, which takes long then
	}
	for ; written < 25 && time.Since(began) < 40*time.Second; written++ {
		at := time.Now()
		for {
			_, err := x.call(1+written%2, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte(itoa(written % 10))})
			if err == nil {
				break
			}
			said[err.Error()]++
			if time.Since(at) > most {
				t.Fatalf("write %d never goes: %v, %v", written, err, said)
			}
			time.Sleep(20 * time.Millisecond)
		}
		longest = max(longest, time.Since(at))
	}
	t.Logf("%d files; %d writes in %v, the longest %v; refusals in between: %v", files, written, time.Since(began), longest, said)
	if said[fsapi.NoSpace.Error()] > 0 {
		t.Errorf("a client was told that there is no room for a write that went a moment later: %v", said)
	}
	l.stopOne(0)
	attempt := l.begins(2)
	l.approves(l.waitsForAPerson(), attempt)
	l.takenOver(attempt)
	behind := 0
	for n := range 70 {
		if _, err := x.call(2, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte(itoa(n % 10))}); err != nil {
			if !errors.Is(err, fsapi.NoSpace) && !errors.Is(err, fsapi.Unavailable) {
				t.Error(err)
			}
			t.Log(err)
			break
		}
		behind++
	}
	t.Logf("%d writes behind the takeover, with a node away", behind)
}

// A volume near its limit, and a transaction in the moment in which the receipts take the last bytes. Its number has that answer for good.
func TestReviewTxBrimRename(t *testing.T) {
	s := newTxnCluster(t)
	s.run(txnServeOptions())
	s.register()
	files := 0
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); {
		if _, err := s.call(1, clientRoot, createCommand(s.root(1), "f"+itoa(files))); err != nil {
			time.Sleep(20 * time.Millisecond)
			continue
		}
		files++
		end = time.Now().Add(5 * time.Second)
	}
	file := s.must(2, fsapi.Command{Operation: fsapi.Lookup, Unreferenced: true, Parent: s.root(2), Name: "f0"}).Attr.Object
	at, codes := "f1", map[string]int{}
	for n := range 60 {
		_, _ = s.call(2, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte(itoa(n % 10))})
		to := "g" + itoa(n%10)
		out := s.rename(at, to)
		codes[itoa(int(out.State))+"/"+itoa(int(out.Code))]++
		if out.State == fsapi.Committed {
			at = to
		} else if out.Claimed && out.Code == fsapi.ResourceLimit {
			time.Sleep(1500 * time.Millisecond) // a start later
			again := s.asks(s.number, at, to)
			fresh := s.rename(at, to)
			t.Logf("%d files: transaction %d was refused for want of room, and again: %v %v; the same rename under a new number: %v %v", files, s.number-1, again.State, again.Code, fresh.State, fresh.Code)
			if fresh.State == fsapi.Committed {
				t.Error("the transaction was refused for good, although a start behind it gave it room")
			}
			break
		}
	}
	t.Logf("%d files, the answers (state/code): %v", files, codes)
	s.stop()
}
