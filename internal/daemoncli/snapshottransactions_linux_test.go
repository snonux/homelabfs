//go:build linux

package daemoncli

// Snapshot sets of a volume that decides transactions, and a volume that goes back to one (task or3;
// docs/spec/Transactions/24-a-set-with-transactions.md): three real daemons and a real etcd.

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
	"git.buetow.org/homelabfs/internal/recovery/rollback/olddir"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// txnSets is a volume with snapshot sets and transactions. Its want holds the names behind the moves too.
type txnSets struct {
	*snapshotLab
	x *txnLab
}

func newTxnSets(t *testing.T) *txnSets {
	t.Helper()
	besideTheBarrier(t)
	x := newTxnLab(t)
	return &txnSets{x.sets(), x}
}

// moved has a client of B move the file from to the name to.
func (s *txnSets) moved(from, to string) fsapi.TransactionOutcome {
	s.t.Helper()
	out := s.x.moves(from, to)
	delete(s.want, from)
	s.want[to] = true
	return out
}

// startFiles are the files of starts below the control directory dir, without their parts.
func startFiles(t *testing.T, dir string) (names []string) {
	t.Helper()
	err := filepath.WalkDir(filepath.Join(dir, "transactions", "starts"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() && !strings.Contains(p, "parts") {
			names = append(names, p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return names
}

func TestASnapshotSetHasTheTransactions(t *testing.T) {
	s := newTxnSets(t)
	s.makes(6, 1, 2)
	first := s.moved("file 0", "moved 0")
	s.takes(0xd1) // its last change is a transaction
	s.makes(3, 1, 2)
	s.takes(0xd2) // and here a write
	s.discards(0xd1, "CAPTURED")

	// While a set is held, nobody gets a yes to a change, and what was refused goes through behind it.
	held := s.s.set(0xd3)
	s.moved("file 1", "moved 1")
	s.s.hold(held.id, s.s.auth)
	s.x.x.number++
	q := s.x.x.request(s.x.x.number, "file 2", "moved 2")
	if out := waitFor(s.x.x, s.x.x.service().Execute(q)); out.Claimed || out.Code != fsapi.AuthorityUnavailable {
		t.Fatalf("a transaction under a held set: %+v", out)
	}
	if _, err := s.s.c.call(1, clientRoot, createCommand(s.s.c.root(1), "under the set")); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("a write under a held set: %v", err)
	}
	for _, e := range s.s.allow.Entries {
		if err := held.ack(e); err != nil {
			t.Fatal(err)
		}
	}
	if st := s.s.awaitPhase(held.id, "RELEASED"); *st.Outcome != "CAPTURED" {
		t.Fatalf("%+v", st)
	}
	_, in := held.toCheck()
	if got := restoredRoot(held.view(in)); !maps.Equal(got, s.want) {
		t.Fatalf("the set has %v, and the volume had %v", slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(s.want)))
	}
	if out := s.x.x.asks(s.x.x.number, "file 2", "moved 2"); out.State != fsapi.Committed {
		t.Fatalf("behind the set: %+v", out)
	}
	s.x.repeats(1, "file 0", "moved 0", first)

	// The set as it was received: one node's copy of the start is enough, and without any the set does not count.
	limits := serveViewLimits
	limits.Ledger = ledgerLimit
	if _, _, err := rollback.Check(t.Context(), in, nil, limits); err == nil {
		t.Fatal("a set without the control directories")
	}
	targets := []string{}
	for _, c := range in.Components {
		for _, e := range s.s.allow.Entries {
			if e.Dataset == c.Dataset && e.Role == "control" {
				targets = append(targets, c.Target)
			}
		}
	}
	if len(targets) != 3 {
		t.Fatalf("%d control directories", len(targets))
	}
	for i, dir := range targets {
		for _, name := range startFiles(t, dir) {
			raw, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			raw[len(raw)/2] ^= 1
			if err := os.WriteFile(name, raw, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		_, _, err := rollback.Check(t.Context(), in, held.controls(in), limits)
		if last := i == len(targets)-1; (err != nil) != last {
			t.Fatalf("with %d damaged directories: %v", i+1, err)
		}
	}
}

// A is lost under a held set. The next sequencer ends the set before its first write, and has sets and transactions of its own.
func TestATakeoverWithTransactionsEndsAHeldSet(t *testing.T) {
	s := newTxnSets(t)
	s.makes(6, 1, 2)
	first := s.moved("file 0", "moved 0")
	s.takes(0xd4)
	s.makes(2, 1, 2)
	held := s.s.set(0xd5)
	s.s.hold(held.id, s.s.auth)
	s.takenOver()
	if st := s.ended(held.id); *st.Outcome != "INCOMPLETE" || st.AbortReason == nil || *st.AbortReason != "restart" || !st.Pinned {
		t.Fatalf("%+v", st)
	}
	s.x.firstRead(2)
	s.x.x.at = 1
	s.x.x.register()
	s.x.repeats(1, "file 0", "moved 0", first)
	s.discards(0xd5, "INCOMPLETE")
	s.moved("file 1", "moved 1")
	s.makes(3, 2)
	s.takes(0xd6)
	s.moved("file 2", "moved 2")
}

// goneBack is a volume with transactions whose three new daemons began with a set of it.
func goneBack(t *testing.T, generation byte) (*rolling, *txnSets) {
	t.Helper()
	s := newTxnSets(t)
	x := rollingOf(s.snapshotLab, func(l *snapshotLab) {
		s.x.moves("file 9", "of after the set")
		s.x.moves("file 0", "file 9")
	})
	x.ready(generation)
	s.snapshotLab = x.snapshotLab
	s.x.x.number = 0
	s.x.x.register()
	return x, s
}

// The files of the set and nothing of after it, transactions, a set, the loss of A, and both again behind that.
func TestAVolumeWithTransactionsGoesBackToASet(t *testing.T) {
	x, s := goneBack(t, 0x71)
	s.makes(1, 2)
	x.has(1, 2)
	s.moved("file 0", "moved 0")
	s.makes(3, 1, 2)
	first := s.moved("file 1", "moved 1")
	x.has(1, 2)
	s.takes(0xd7)
	s.moved("file 2", "moved 2")
	s.takenOver()
	s.x.firstRead(2)
	s.x.x.at = 1
	s.x.x.register()
	s.x.repeats(2, "file 1", "moved 1", first)
	x.has(2)
	s.moved("file 3", "moved 3")
	s.makes(4, 2)
	s.takes(0xd8)
}

// More changes than a view holds, so the nodes agree on starts under the authority of the rollback, and then A is lost.
func TestATakeoverFarBehindARollbackWithTransactions(t *testing.T) {
	x, s := goneBack(t, 0x73)
	s.makes(1, 2) // before a change nobody has a cut to read at
	last := s.x.changes("file 1", 200)
	delete(s.want, "file 1")
	s.want[last] = true
	s.takenOver()
	s.x.firstRead(2)
	s.x.x.at = 1
	s.x.x.register()
	x.has(2)
	s.moved(last, "behind the takeover "+strconv.Itoa(1))
	s.takes(0xd9)
}

// Behind a rollback C is given up under a held set, before the nodes agreed on a start with a change of now. A stays what it was, ends the set, and
// goes on from the files of the set that the volume went back to. It has each answer, and sets of its own.
func TestCIsGivenUpBehindARollbackWithTransactions(t *testing.T) {
	x, s := goneBack(t, 0x87)
	s.makes(2, 1, 2)
	first := s.moved("file 0", "moved 0")
	held := s.s.set(0xdb)
	s.s.hold(held.id, s.s.auth)
	s.losesC()
	s.stopOne(2)
	s.givesCUp()
	s.follows(0)
	s.x.p.await("the first write", func() bool { return s.serves[0].node.Replication().FirstWriteWait() == nil })
	if st := s.ended(held.id); *st.Outcome != "INCOMPLETE" {
		t.Fatalf("%+v", st)
	}
	s.x.firstRead(1)
	s.x.x.register()
	s.x.repeats(1, "file 0", "moved 0", first)
	s.discards(0xdb, "INCOMPLETE")
	s.makes(2, 1)
	s.moved("file 1", "moved 1")
	x.has(1)
	s.takes(0xdc)
	s.moved("file 2", "moved 2")
}

// Behind a rollback, and behind a takeover after it, the command does nothing under a number of which nobody said that it is of now: it may be done
// already, as its first rename is in the set. With the generation, which the answer names, the numbers begin again at 1.
func TestTheTransactionCommandBehindARollback(t *testing.T) {
	s := newTxnSets(t)
	s.makes(3, 1, 2)
	c := s.x.x
	c.did(0, admin.TransactionCommitted, "", 1, "rename", "/file 0", "/moved 0")
	c.file(1, "file 0", "a new one")
	s.want["moved 0"] = true
	x := rollingOf(s.snapshotLab, func(*snapshotLab) {})
	x.ready(0x85)
	s.snapshotLab = x.snapshotLab
	s.makes(1, 2)
	generation := s.auth.RecoveryGeneration.String()
	refuses := func(m int) {
		t.Helper()
		for _, of := range [][]string{nil, {"--generation", uuidN(0x99).String()}} {
			c.generation = of
			for _, words := range [][]string{{"rename", "/file 0", "/again"}, {"link", "/file 0", "/again"}, {"status"}, {"cancel"}, {"retire"}} {
				want := admin.Transaction{Number: 1, State: admin.TransactionUnknown, Reason: admin.TransactionRolledBack, Generation: generation}
				if got, err := c.commands(m, 1, words...); got != want || err == nil || !strings.Contains(err.Error(), "--generation "+generation) {
					t.Fatalf("%v %v: %+v, %v", of, words, got, err)
				}
			}
		}
		c.generation = []string{"--generation", generation}
	}
	refuses(0)
	c.did(0, admin.TransactionRefused, "never_asked", 1, "status")
	first := c.did(0, admin.TransactionCommitted, "", 1, "rename", "/file 1", "/moved 1")
	delete(s.want, "file 1")
	s.want["moved 1"] = true
	x.has(1, 2)
	c.shows(2, "file 0", "a new one")
	s.takenOver()
	refuses(1)
	if again := c.did(1, admin.TransactionCommitted, "", 1, "rename", "/file 1", "/moved 1"); again != first {
		t.Fatalf("%+v, and it was %+v", again, first)
	}
	x.has(2)
}

// A set behind the one change under the authority of a rollback has the names of the set before, and that one.
func TestASetRightBehindARollback(t *testing.T) {
	_, s := goneBack(t, 0x75)
	s.makes(1, 2)
	s.takes(0xda)
	on, _ := s.auth.Runs()
	if !on || !record.RestoredAuthority(s.auth) {
		t.Fatalf("%+v", s.auth)
	}
}

// alsoWithTransactions has the other tests of a lab run with transactions.
func alsoWithTransactions(t *testing.T) {
	t.Helper()
	before := labTransactions
	labTransactions = true
	t.Cleanup(func() { labTransactions = before })
}

func TestARollbackByItsCommandsWithTransactions(t *testing.T) {
	alsoWithTransactions(t)
	TestARollbackByItsCommands(t)
}

func TestARollbackOfAPackedSetWithTransactions(t *testing.T) {
	alsoWithTransactions(t)
	TestARollbackOfAPackedSet(t)
}

func TestTheFilesOfAClosedVolumeWithTransactions(t *testing.T) {
	alsoWithTransactions(t)
	TestTheFilesOfAClosedVolumeGoIntoANewOne(t)
}

// A closed volume with transactions goes back to its set on the word of a person too, and decides transactions again.
func TestAClosedVolumeWithTransactionsGoesBack(t *testing.T) {
	alsoWithTransactions(t)
	c := newClosedVolume(t)
	c.l.bringsNewDisk(1, 2, 4)
	c.l.rises(2, 61)
	c.l.settled2(2)
	c.noTakeover(0, 1, takeover.BlockDiscovery, "--cold")
	o := c.operator()
	o.checked("report")
	c.ordered = true
	c.fresh(0x61, nil)
	c.goesBack(o)
}

// The old directory of a node has starts too, and they name authorities and launches as journals do. A damaged one, or one that is gone, gives no statement.
func TestNoStatementOverADamagedStart(t *testing.T) {
	alsoWithTransactions(t)
	x := newRolling(t)
	x.unlocked(1)
	starts := filepath.Join(x.configs[1].ControlDir, "transactions", "starts")
	stated := func() error { _, err := x.at(1, "rollback-state"); return err }
	if err := stated(); err != nil {
		t.Fatal(err)
	}
	kinds := map[string]bool{}
	if err := filepath.WalkDir(starts, func(name string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		whole, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		kind := filepath.Base(filepath.Dir(name))
		if kind == "parts" && !strings.HasPrefix(string(whole), "HFSNOBJ") || kind == "agreed" || kinds[kind] {
			return nil // what a part with the files says is in no statement
		}
		kinds[kind] = true
		raw := slices.Clone(whole)
		raw[len(raw)/2] ^= 1
		if err := os.WriteFile(name, raw, 0o600); err != nil {
			return err
		}
		if err := stated(); !errors.Is(err, olddir.ErrUnread) {
			t.Errorf("%s with damage: %v", name, err)
		}
		if err := os.Remove(name); err != nil {
			return err
		}
		if err := stated(); kind == "parts" && !errors.Is(err, olddir.ErrUnread) {
			t.Errorf("%s is gone: %v", name, err)
		}
		return os.WriteFile(name, whole, 0o600)
	}); err != nil {
		t.Fatal(err)
	}
	if !kinds["parts"] || !kinds["digests"] {
		t.Fatalf("looked at %v", kinds)
	}
}
