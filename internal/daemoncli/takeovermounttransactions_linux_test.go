//go:build linux

package daemoncli

// The mount at C goes on over a takeover beside transactions (r15; docs/spec/Transactions/16-the-takeover-of-a-daemon.md).

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/transport"
)

// newTxnMountLab is newMountLab with transactions.
func newTxnMountLab(t *testing.T, nameless bool, mute, deaf *atomic.Bool, do labSteps) *txnLab {
	t.Helper()
	before := labTransactions
	labTransactions = true
	t.Cleanup(func() { labTransactions = before })
	l := newMountLabWith(t, nameless, mute, deaf, do)
	x := &txnCluster{catchUpCluster: l.catchUpCluster, session: txnSession}
	x.waitsLonger()
	x.register()
	return &txnLab{l, x}
}

// goesOver is a takeover from A, which stops here at the latest.
func (l *txnLab) goesOver() {
	l.t.Helper()
	l.stopOne(0)
	attempt := l.begins(2)
	l.approves(l.waitsForAPerson(), attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		l.t.Fatalf("%+v", c)
	}
	l.x.at = 1
}

// A falls silent while two clients at C change files and transactions move another one. No call gets an error, and each change is one that fails
// if it is done twice. Behind the takeover both go on, over more changes than a view has room for.
func TestAMountWithTransactionsGoesOnOverATakeover(t *testing.T) {
	for _, way := range []string{"mute", "deaf"} {
		t.Run(way, func(t *testing.T) {
			var mute, deaf atomic.Bool
			l := newTxnMountLab(t, way == "deaf", &mute, &deaf, labSteps{})
			one, two, kept := l.mountAt(2, "one"), l.mountAt(2, "two"), l.mountAt(2, "kept")
			file := kept.makes("moved0", "of before")
			stop := make(chan struct{})
			var clients sync.WaitGroup
			clients.Go(func() { one.changes(stop) })
			clients.Go(func() { two.changes(stop) })
			moved := 0
			moves := func(n int) {
				for range n {
					l.moves("moved"+itoa(moved), "moved"+itoa(moved+1))
					moved++
				}
			}
			moves(5)
			l.p.await("changes of both clients", func() bool { return one.count() > 2 && two.count() > 2 })
			moves(2)
			if way == "mute" {
				mute.Store(true)
			} else {
				deaf.Store(true)
			}
			l.p.await("C sees that A is gone", func() bool { return strings.Contains(l.logs[2].String(), "no session with a leading node") })
			mute.Store(true)
			deaf.Store(true)
			before := one.count() + two.count()
			l.goesOver()
			l.p.await("changes behind the takeover", func() bool { return one.count()+two.count() > before+6 })
			l.x.register()
			moves(5)
			// 5 changes a round. A round leaves two files without a name, and this volume has room for some 25 rounds.
			l.p.await("more changes than a view has room for", func() bool { return one.count()+two.count() > before+14 })
			close(stop)
			clients.Wait()
			moves(5)
			t.Logf("one: %d rounds, asked to wait %d times, held %d times; two: %d, %d, %d", one.done, one.waits, one.held, two.done, two.waits, two.held)
			kept.dialsAgain()
			for _, c := range []*mountClient{one, two} {
				kept.has(c.files)
			}
			kept.has(map[string]string{"moved" + itoa(moved): "of before"})
			if got := string(kept.rpc.read(t, file, 0, 4096)); got != "of before" {
				t.Errorf("the handle of before the takeover reads %q", got)
			}
			if one.waits+two.waits+one.held+two.held == 0 {
				t.Error("no call met the takeover")
			}
		})
	}
}

// C did a change, and A's word that it is published never came. A and B went on without C over several starts. C lacks those, so the history that the
// successor begins with has the call, and the client is told so (LabMount.earlier). It does not do it again.
func TestAnAnswerFromTheHistoryBehindATakeover(t *testing.T) {
	mark := filepath.Join(t.TempDir(), "cut")
	var over atomic.Bool
	l := newTxnMountLab(t, false, &atomic.Bool{}, &atomic.Bool{}, labSteps{first: func(m int, below transport.Network) transport.Network {
		if m == 2 {
			return lateNet{cutNet{below, mark}, mark, &over}
		}
		return below
	}})
	one := l.mountAt(2, "one")
	one.makes("a", "x")
	had := l.x.lastResult(2)
	told := make(chan []byte, 1)
	go func() { told <- one.ask("MKDIR", 9, append(dirop(one.root, "dir"), make([]byte, 6*4)...)) }()
	l.p.await("C's result", func() bool { return l.x.lastResult(2) > had })
	time.Sleep(20 * time.Millisecond) // A has it, and its word is on the way
	if err := os.WriteFile(mark, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	l.moves("dir", "moved")
	name := "a"
	for n := range changesOver(3) {
		to := "to" + itoa(n)
		l.moves(name, to)
		name = to
	}
	if len(told) > 0 {
		t.Fatal("the client had its answer before the cut")
	}
	over.Store(true)
	l.stopOne(0)
	if err := os.Remove(mark); err != nil {
		t.Fatal(err)
	}
	l.goesOver()
	select {
	case body := <-told:
		if body == nil {
			t.Fatal("no good answer")
		}
	case <-time.After(l.x.limit):
		t.Fatal("no answer behind the takeover")
	}
	body, err := one.rpc.call(100003, 3, 3, dirop(one.root, "dir"))
	if err != nil || len(body) < 4 || binary.BigEndian.Uint32(body) != 2 {
		t.Fatalf("LOOKUP of what a transaction moved: %v %x, so the change was done twice", err, body)
	}
	one.rpc.lookup(t, one.root, "moved")
	one.makes("behind", "y")
}
