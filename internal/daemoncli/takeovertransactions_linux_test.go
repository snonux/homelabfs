//go:build linux

package daemoncli

// A takeover of a volume that decides transactions (r15; docs/spec/Transactions/16-the-takeover-of-a-daemon.md): three real daemons,
// a real etcd, and the one command.

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
)

// txnLab is a wholeLab whose daemons have all_origin_transactions in place of checkpoints and retirement. x asks for transactions.
type txnLab struct {
	*wholeLab
	x *txnCluster
}

func withTransactionsInstead(_ int, c *Config) {
	c.AllOriginCheckpoints, c.AllOriginRetirement, c.AllOriginTransactions = false, false, true
}

func newTxnLab(t *testing.T) *txnLab {
	t.Helper()
	l := newWholeLabWith(t, withTransactionsInstead)
	x := &txnCluster{catchUpCluster: l.catchUpCluster, session: txnSession}
	x.register()
	return &txnLab{l, x}
}

func (l *txnLab) moves(from, to string) fsapi.TransactionOutcome {
	l.t.Helper()
	out := l.x.rename(from, to)
	if out.State != fsapi.Committed {
		l.t.Fatalf("%s to %s: %+v", from, to, out)
	}
	return out
}

// repeats asks for a decided one again.
func (l *txnLab) repeats(number uint64, from, to string, was fsapi.TransactionOutcome) {
	l.t.Helper()
	if out := l.x.asks(number, from, to); !reflect.DeepEqual(out, was) {
		l.t.Fatalf("transaction %d again: %+v, and it was %+v", number, out, was)
	}
}

// changes makes n changes at C to the file of this name: writes, and each eighth a transaction that moves it. It gives the last name.
func (l *txnLab) changes(name string, n int) string {
	l.t.Helper()
	x := l.x
	file := x.must(2, fsapi.Command{Operation: fsapi.Lookup, Unreferenced: true, Parent: x.root(2), Name: name}).Attr.Object
	for n := range n {
		if n%8 == 0 {
			to := "n" + strconv.Itoa(n)
			l.moves(name, to)
			name = to
			continue
		}
		l.p.await("write "+itoa(n), func() bool { // a view that is full says no until the nodes agree on the next start
			_, err := x.call(2, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte(strconv.Itoa(n))})
			if err != nil && !errors.Is(err, fsapi.Unavailable) {
				l.t.Fatal(n, err)
			}
			return err == nil
		})
	}
	return name
}

// takenOver: the command at C ended, and B's node decides transactions.
func (l *txnLab) takenOver(attempt string) {
	l.t.Helper()
	if c := l.isOver(); c.State != "FINISHED" || c.Attempt != attempt {
		l.t.Fatalf("%+v", c)
	}
	l.p.ends()
	l.p.await("the first write", func() bool { return l.serves[1].node.Replication().FirstWriteWait() == nil })
	l.p.await("the gate of C to open", func() bool { return l.serves[2].etcdGate.keeper.Status().State == etcdgate.Open })
	l.x.at = 1
}

// A is lost behind transactions and writes. One command at C brings the volume back with B. The successor has each transaction, answers
// it as before, and decides new ones between the writes of C.
func TestATakeoverWithTransactions(t *testing.T) {
	l := newTxnLab(t)
	x := l.x
	x.file(1, "one", "of B")
	x.file(2, "two", "of C")
	first := l.moves("one", "three")
	l.p.write(1, 2)
	none := x.rename("nothing", "elsewhere")
	x.shows(2, "three", "of B")
	l.stopOne(0)
	attempt := l.begins(2)
	l.approves(l.waitsForAPerson(), attempt)
	l.takenOver(attempt)
	x.register()
	l.repeats(1, "one", "three", first)
	l.repeats(2, "nothing", "elsewhere", none)
	x.shows(2, "three", "of B")
	for n := range 3 { // with a node away a volume takes about 60 changes (part 17, item 6)
		l.moves("two", "two"+strconv.Itoa(n))
		x.file(2, "new"+strconv.Itoa(n), "x")
		l.moves("two"+strconv.Itoa(n), "two")
	}
	x.shows(2, "two", "of C")
}

// A is lost while transactions are under way, one after the other, and others wait. Behind the takeover each has one final answer, the
// one that somebody was told before, if there was one, and the files are where the answers say.
func TestALosesItsNodeInTransactions(t *testing.T) {
	l := newTxnLab(t)
	x := l.x
	const files = 6
	for n := range files {
		x.file(1+n%2, "f"+strconv.Itoa(n), strconv.Itoa(n))
	}
	service := x.service()
	asked := make([]*fsapi.Completion[fsapi.TransactionOutcome], files)
	for n := range files {
		q := x.request(uint64(n+1), "f"+strconv.Itoa(n), "g"+strconv.Itoa(n))
		asked[n] = service.Execute(q)
		if n == 2 {
			waitFor(x, asked[0])
		}
	}
	l.stopOne(0)
	told := make([]fsapi.TransactionOutcome, files)
	for n, c := range asked {
		told[n] = waitFor(x, c)
	}
	attempt := l.begins(2)
	l.approves(l.waitsForAPerson(), attempt)
	l.takenOver(attempt)
	x.register()
	for n := range files {
		from, to := "f"+strconv.Itoa(n), "g"+strconv.Itoa(n)
		out := x.asks(uint64(n+1), from, to)
		t.Logf("%d: %v %v, told %v %v", n, out.State, out.Code, told[n].State, told[n].Code)
		if final(told[n]) && !reflect.DeepEqual(out, told[n]) {
			t.Errorf("%d was told %+v, and now %+v", n, told[n], out)
		}
		at, gone := to, from
		if out.State != fsapi.Committed {
			at, gone = from, to
		}
		if out.State != fsapi.Committed && out.State != fsapi.Aborted {
			t.Errorf("%d has no final answer: %+v", n, out)
		}
		x.shows(2, at, strconv.Itoa(n))
		if _, err := x.call(2, clientRoot, fsapi.Command{Operation: fsapi.Lookup, Unreferenced: true, Parent: x.root(2), Name: gone}); !errors.Is(err, fsapi.NotFound) {
			t.Errorf("%s is there too: %v", gone, err)
		}
	}
}

// Behind a takeover the volume takes more changes than a view holds while the lost node is away. That node comes back with what takeover-base wrote, and follows. All nodes agree on starts again, so the volume takes more changes
// than a view holds. Then B's node, which was the sequencer, is lost, and a command at the node that came back ends the second takeover.
func TestASecondTakeoverWithTransactions(t *testing.T) {
	l := newTxnLab(t)
	x, p := l.x, l.p
	x.file(1, "moved", "0")
	first := l.moves("moved", "once")
	l.p.write(1, 2)
	second, copied := l.comesBack()
	x.at = 1
	x.register()
	l.repeats(1, "moved", "once", first)
	name := l.changes("once", 100)
	x.shows(2, name, "99")
	for _, name := range copied {
		l.brings(name)
	}
	p.startsOnCopy(0)
	p.await("A under the successor", func() bool { return l.follows(second) })
	name = l.changes(name, 100)
	x.shows(2, name, "99")

	for _, m := range []int{1, 2} {
		p.await("the copy of daemon "+itoa(m)+" at the node that came back", func() bool { return p.behind(m, 0) == 0 })
	}
	l.mu.Lock()
	l.at, l.lost = 0, l.node(1)
	l.mu.Unlock()
	named := []string{"--volume", l.configs[0].VolumeID, "--lost-node", l.configs[1].NodeID, "--authority", hexHash(second)}
	for _, m := range []int{0, 2} {
		if got := planNamesOf(l.plan(m, named...).Blocks); len(got) != 0 {
			t.Errorf("the plan of daemon %d has %v", m, got)
		}
	}
	l.stopOne(1)
	r, _, err := l.give(0, "takeover-start", named...)
	if err != nil || r.Attempt == "" {
		t.Fatalf("%+v, %v", r, err)
	}
	l.approves(l.waitsForAPerson(), r.Attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	p.await("the gate of the third authority", func() bool { return l.serves[0].etcdGate.keeper.Status().State == etcdgate.Open })
	x.at = 2
	x.register()
	l.repeats(1, "moved", "once", first)
	l.moves(name, "at last")
	x.shows(0, "at last", "99")
}

// All three guests end, and B and C start again. What B kept in memory of A's transactions is gone, so nobody can tell that none was
// answered that no disk of the two has. The command is refused by name before anything is closed.
func TestAColdStartWithTransactionsIsRefused(t *testing.T) {
	l := newTxnLab(t)
	x := l.x
	x.file(1, "one", "of B")
	l.moves("one", "three")
	c := &coldLab{wholeLab: l.wholeLab, root: x.root(2)}
	for _, m := range []int{0, 1, 2} {
		c.goesDown(m)
	}
	c.rises(1, 41)
	c.rises(2, 42)
	c.settled(1, 2)
	var last []string
	l.p.await("the refusal", func() bool {
		r, _, err := l.give(2, "takeover-start", append(l.named(), "--cold")...)
		last = planNamesOf(r.Refused)
		t.Log(last, err)
		return len(last) == 1 && last[0] == "TRANSACTION"
	})
	c.noneServes(1, 2)
}

// The lost node comes back without its journals, with what it kept of the starts or without that too. It follows, and all nodes agree on
// starts again.
func TestTheLostNodeHasNewJournals(t *testing.T) {
	for what, gone := range map[string][]string{"journals": {"normal-journal"}, "and starts": {"normal-journal", "transactions"}} {
		t.Run(what, func(t *testing.T) {
			l := newTxnLab(t)
			x, p := l.x, l.p
			x.file(1, "moved", "0")
			name := l.changes("moved", 80) // the nodes agreed on a start before
			second, copied := l.comesBack()
			x.at = 1
			x.register()
			p.ontoCopy(0)
			for _, dir := range gone {
				if err := os.RemoveAll(filepath.Join(l.configs[0].ControlDir, dir)); err != nil {
					t.Fatal(err)
				}
			}
			for _, name := range copied {
				l.brings(name)
			}
			p.starts(0)
			p.await("A under the successor", func() bool { return l.follows(second) })
			x.shows(2, l.changes(name, 80), "79")
		})
	}
}
