//go:build linux

package daemoncli

// What B kept in memory is gone, and the journals of the lost node bring it back (r15;
// docs/spec/Transactions/19-the-disk-of-the-lost-node.md): three real daemons, a real etcd, and the two commands.

import (
	"bytes"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
)

func (l *txnLab) cold() *coldLab { return &coldLab{wholeLab: l.wholeLab, root: l.x.root(2)} }

// bringsJournals gives takeover-journals at the stopped node from, the sequencer of authority, and copies its file to the node to, the B of
// it. The plan there asks for the file before, and misses nothing behind.
func (l *txnLab) bringsJournals(from, to int, authority record.Hash, named []string) {
	l.t.Helper()
	missing := func() bool { return slices.Contains(planNamesOf(l.plan(to, named...).Blocks), "TRANSACTION") }
	l.p.await("the plan to ask for the journals", missing)
	var out bytes.Buffer
	if err := Run(l.t.Context(), []string{"takeover-journals", "--config", configName(l.configs[from]), "--authority", hexHash(authority)}, &out, &out); err != nil {
		l.t.Fatalf("%v: %s", err, out.String())
	}
	file := normalnode.SequencerFile(l.configs[from].AllOriginAuthority, authority)
	raw, err := os.ReadFile(file)
	if err == nil && !strings.Contains(out.String(), file) {
		l.t.Fatal(out.String())
	}
	if err = errors.Join(err, os.WriteFile(normalnode.SequencerFile(l.configs[to].AllOriginAuthority, authority), raw, 0o600)); err != nil {
		l.t.Fatal(err)
	}
	l.p.await("the journals at B", func() bool { return !missing() })
}

// givesNoJournals: the command says no at node m, and leaves no file.
func (l *txnLab) givesNoJournals(m int, authority record.Hash) {
	l.t.Helper()
	err := Run(l.t.Context(), []string{"takeover-journals", "--config", configName(l.configs[m]), "--authority", hexHash(authority)}, io.Discard, io.Discard)
	if _, no := os.Stat(normalnode.SequencerFile(l.configs[m].AllOriginAuthority, authority)); err == nil || !errors.Is(no, os.ErrNotExist) {
		l.t.Fatal(err, no)
	}
	l.t.Log(err)
}

func (l *txnLab) first() record.Hash {
	l.t.Helper()
	hash, err := record.NormalAuthorityHash(l.p.auth)
	if err != nil {
		l.t.Fatal(err)
	}
	return hash
}

// goesOnFrom: the successor has each transaction that was answered, and decides new ones.
func (l *txnLab) goesOnFrom(first fsapi.TransactionOutcome) {
	l.t.Helper()
	x := l.x
	x.register()
	l.repeats(1, "one", "three", first)
	x.shows(2, "three", "of B")
	l.moves("three", "four")
	x.shows(2, "four", "of B")
	x.file(2, "new", "of C")
}

// All three guests end. A stays down, and its disk gives what B had in memory. Then one command brings the volume back.
func TestAColdStartWithTheJournalsOfA(t *testing.T) {
	l := newTxnLab(t)
	x := l.x
	x.file(1, "one", "of B")
	first := l.moves("one", "three")
	c := l.cold()
	for _, m := range []int{0, 1, 2} {
		c.goesDown(m)
	}
	c.rises(1, 41)
	c.rises(2, 42)
	c.settled(1, 2)
	l.bringsJournals(0, 1, l.first(), l.named())
	c.noneServes(1, 2)
	attempt := c.cold(2)
	c.theRun(attempt)
	l.takenOver(attempt)
	l.goesOnFrom(first)
}

// Only B is started again. The volume takes no write any more, and a takeover needs the journals of A, which is stopped for it.
func TestOnlyBIsStartedAgain(t *testing.T) {
	l := newTxnLab(t)
	x := l.x
	x.file(1, "one", "of B")
	first := l.moves("one", "three")
	c := l.cold()
	c.goesDown(1)
	c.rises(1, 41)
	l.givesNoJournals(0, l.first()) // it runs
	c.goesDown(0)
	l.givesNoJournals(0, record.Hash{9})
	l.givesNoJournals(0, record.Hash{})
	l.bringsJournals(0, 1, l.first(), l.named())
	for _, args := range [][]string{nil, {"--stops-recorded"}, {"--cold"}} {
		r, _, err := l.give(2, "takeover-start", append(l.named(), args...)...)
		t.Logf("%v: %v %v", args, planNamesOf(r.Refused), err)
		if err == nil {
			l.approvesEach(r.Attempt)
			l.takenOver(r.Attempt)
			l.goesOnFrom(first)
			return
		}
	}
	t.Fatal("no command is taken")
}

// B is started again within the takeover, while that waits for a person. The attempt cannot go on, and another one goes by the journals of A.
func TestBIsStartedAgainWithinATakeover(t *testing.T) {
	l := newTxnLab(t)
	l.x.file(1, "one", "of B")
	first := l.moves("one", "three")
	c := l.cold()
	c.goesDown(0)
	attempt := l.begins(2)
	l.waitsForAPerson()
	c.goesDown(1)
	c.rises(1, 41)
	c.joined(1)
	l.bringsJournals(0, 1, l.first(), l.named())
	var second string
	l.p.await("another attempt", func() bool {
		r, _, err := l.give(2, "takeover-start", append(l.named(), "--supersede", attempt, "--cold")...)
		if err != nil {
			t.Log(planNamesOf(r.Refused), err)
		}
		second = r.Attempt
		return err == nil
	})
	l.approvesEach(second)
	l.takenOver(second)
	l.goesOnFrom(first)
}

// The authority of a takeover goes the same way: its A was the B of the first one, and its B is C.
func TestTheJournalsOfASuccessor(t *testing.T) {
	l := newTxnLab(t)
	x, p := l.x, l.p
	x.file(1, "one", "of B")
	first := l.moves("one", "three")
	second, copied := l.comesBack()
	x.at = 1
	x.register()
	for _, name := range copied {
		l.brings(name)
	}
	p.startsOnCopy(0)
	p.await("A under the successor", func() bool { return l.follows(second) })
	name := l.changes("three", 90)
	last := l.moves(name, "last")
	number := x.number
	c := l.cold()
	l.mu.Lock()
	l.at, l.lost = 0, l.node(1)
	l.mu.Unlock()
	named := []string{"--volume", l.configs[0].VolumeID, "--lost-node", l.configs[1].NodeID, "--authority", hexHash(second)}
	for _, m := range []int{0, 1, 2} {
		c.goesDown(m)
	}
	c.rises(0, 51)
	c.rises(2, 52)
	l.bringsJournals(1, 2, second, named)
	var attempt string
	p.await("the attempt", func() bool {
		r, _, err := l.give(0, "takeover-start", append(slices.Clone(named), "--cold")...)
		if err != nil {
			t.Log(planNamesOf(r.Refused), err)
		}
		attempt = r.Attempt
		return err == nil
	})
	l.approvesEach(attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	p.await("the gate of the third authority", func() bool { return l.serves[0].etcdGate.keeper.Status().State == etcdgate.Open })
	l.firstRead(0)
	x.at = 2
	x.register()
	l.repeats(1, "one", "three", first)
	l.repeats(number, name, "last", last)
	x.shows(0, "last", "89 B")
}
