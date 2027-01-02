//go:build linux

package daemoncli

// A new partner beside an owner that stays, on a volume that decides transactions (n15; docs/spec/Takeover/23-a-new-partner.md, "With
// transactions"): three real daemons, a real etcd, and the one command at A.

import (
	"reflect"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// becomesPartner: the command at A ended, C is the partner of the A that ran on, and both serve.
func (l *txnLab) becomesPartner(attempt string) {
	l.t.Helper()
	if c := l.isOver(); c.State != "FINISHED" || c.Attempt != attempt {
		l.t.Fatalf("%+v", c)
	}
	l.p.ends()
	l.p.await("the first write", func() bool { return l.serves[0].node.Replication().FirstWriteWait() == nil })
	l.firstRead(2)
}

// B is lost for good while transactions are under way. The command at A makes C the partner. Each transaction has one final answer then, the one
// that somebody was told before, and A, which was never started again, decides new ones, more than a view has room for. B comes back empty of
// rights and keeps copies, and then A is lost too: B and C go on with all of it.
func TestAnOwnerWithTransactionsGetsANewPartner(t *testing.T) {
	l := newTxnLab(t)
	l.losesB()
	x, p, was := l.x, l.p, launchOf(l.serves[0])
	x.file(1, "one", "of B")
	x.file(2, "two", "of C")
	first := l.moves("one", "three")
	none := x.rename("nothing", "elsewhere")
	name := l.changes("two", 80) // the nodes agreed on a start before
	const files = 6
	for n := range files {
		x.file(1+n%2, "f"+strconv.Itoa(n), strconv.Itoa(n))
	}
	service, base := x.service(), x.number+1
	x.number += files
	asked := make([]*fsapi.Completion[fsapi.TransactionOutcome], files)
	for n := range files {
		asked[n] = service.Execute(x.request(base+uint64(n), "f"+strconv.Itoa(n), "g"+strconv.Itoa(n)))
		if n == 2 {
			waitFor(x, asked[0])
		}
	}
	l.stopOne(1)
	attempt := l.ownerStaysOnce()
	l.approves(l.waitsForAPerson(), attempt)
	l.becomesPartner(attempt)
	second := l.authorityIs(0, 2)
	if now := launchOf(l.serves[0]); now != was {
		t.Errorf("A was started again: %v, %v", was, now)
	}
	x.register()
	for n, c := range asked {
		from, to := "f"+strconv.Itoa(n), "g"+strconv.Itoa(n)
		told := waitFor(x, c)
		out := x.asks(base+uint64(n), from, to)
		t.Logf("%d: %v %v, told %v %v", n, out.State, out.Code, told.State, told.Code)
		if final(told) && !reflect.DeepEqual(out, told) || !final(out) {
			t.Errorf("%d was told %+v, and now %+v", n, told, out)
		}
		if out.State != fsapi.Committed {
			to = from
		}
		x.shows(2, to, strconv.Itoa(n))
	}
	l.repeats(1, "one", "three", first)
	l.repeats(2, "nothing", "elsewhere", none)
	x.shows(2, "three", "of B")
	x.shows(2, name, "79 C") // over "of C"
	name = l.changes(name, 100)

	l.comesBackTo(1, second)
	name = l.changes(name, 100)
	for _, of := range []int{0, 2} {
		p.await("the copy of daemon "+itoa(of)+" at B", func() bool { return p.behind(of, 1) == 0 })
	}
	last := l.moves(name, "of A that stayed")
	number := x.number
	l.mu.Lock()
	l.at, l.lost = 1, l.node(0)
	l.mu.Unlock()
	named := []string{"--volume", l.configs[0].VolumeID, "--lost-node", l.configs[0].NodeID, "--authority", hexHash(second)}
	for _, m := range []int{1, 2} {
		if got := planNamesOf(l.plan(m, named...).Blocks); len(got) != 0 {
			t.Errorf("the plan of daemon %d has %v", m, got)
		}
	}
	l.stopOne(0)
	r, _, err := l.give(1, "takeover-start", named...)
	if err != nil || r.Attempt == "" {
		t.Fatalf("%+v, %v", r, err)
	}
	l.approves(l.waitsForAPerson(), r.Attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	l.authorityIs(2, 1)
	l.firstRead(1)
	x.at = 2
	x.register()
	l.repeats(1, "one", "three", first)
	l.repeats(number, name, "of A that stayed", last)
	x.shows(1, "of A that stayed", "99 C")
	l.moves("of A that stayed", "at last")
	x.shows(1, "at last", "99 C")
}

// A mount at C goes on over it, with transactions between its changes. B is lost under them, and no call gets an error or a wrong answer.
func TestAMountWithTransactionsGoesOnWhileAnOwnerStays(t *testing.T) {
	l := newTxnMountLab(t, false, &atomic.Bool{}, &atomic.Bool{}, labSteps{})
	l.losesB()
	one, kept := l.mountAt(2, "one"), l.mountAt(2, "kept")
	file := kept.makes("moved0", "of before")
	stop := make(chan struct{})
	var client sync.WaitGroup
	client.Go(func() { one.changes(stop) })
	moved := 0
	moves := func(n int) {
		for range n {
			l.moves("moved"+itoa(moved), "moved"+itoa(moved+1))
			moved++
		}
	}
	moves(5)
	l.p.await("changes of the client", func() bool { return one.count() > 2 })
	moves(2)
	l.stopOne(1)
	attempt := l.ownerStaysOnce()
	l.approves(l.waitsForAPerson(), attempt)
	if c := l.isOver(); c.State != "FINISHED" || c.Attempt != attempt {
		t.Fatalf("%+v", c)
	}
	before := one.count()
	l.x.register()
	moves(5)
	l.p.await("changes behind it", func() bool { return t.Failed() || one.count() > before+6 })
	close(stop)
	client.Wait()
	moves(5)
	kept.dialsAgain()
	kept.has(one.files)
	kept.has(map[string]string{"moved" + itoa(moved): "of before"})
	if got := string(kept.rpc.read(t, file, 0, 4096)); got != "of before" {
		t.Errorf("the handle of before reads %q", got)
	}
	if one.unknown+one.untrue != 0 || one.waits+one.held == 0 {
		t.Errorf("%d calls got an error, %d a wrong answer, and %d had to wait", one.unknown, one.untrue, one.waits+one.held)
	}
}

// A person's command goes on with its question at the A that stays: one transaction was under way as B was lost, and it ends; the
// numbers of before keep their answers, and new ones are decided.
func TestTheTransactionCommandGoesOnWhileAnOwnerStays(t *testing.T) {
	l := newTxnMountLab(t, false, &atomic.Bool{}, &atomic.Bool{}, labSteps{})
	l.losesB()
	one, kept := l.mountAt(2, "one"), l.mountAt(2, "kept")
	kept.makes("moved0", "of before")
	stop := make(chan struct{})
	var client, person sync.WaitGroup
	client.Go(func() { one.changes(stop) })
	type told struct {
		from, to int
		answer   admin.Transaction
	}
	said, done := []told{}, atomic.Int64{}
	ask := func(n, from, to int) (got admin.Transaction) { // until the answer is final
		for t.Context().Err() == nil {
			var err error
			got, err = l.x.commands(0, uint64(n), "rename", "/moved"+itoa(from), "/moved"+itoa(to)) //nolint:gosec // a count
			if finalAnswer(got) {
				break
			}
			t.Logf("%d: %+v, %v", n, got, err)
			time.Sleep(200 * time.Millisecond) // each question is a line in the audit log, which has an end
		}
		return got
	}
	ends := make(chan struct{})
	person.Go(func() {
		for at, taken := 0, 0; ; {
			got := ask(len(said)+1, at, at+1)
			said = append(said, told{at, at + 1, got})
			if got.State == admin.TransactionCommitted {
				at++
				done.Add(1)
			} else if taken++; got.State != admin.TransactionAborted || taken > 1 { // the one that was under way as B was lost
				t.Errorf("%d: %+v", len(said), got)
				return
			}
			select {
			case <-ends:
				return
			default:
			}
		}
	})
	l.p.await("transactions before", func() bool { return t.Failed() || done.Load() > 4 })
	l.stopOne(1)
	attempt := l.ownerStaysOnce()
	l.approves(l.waitsForAPerson(), attempt)
	if c := l.isOver(); c.State != "FINISHED" || c.Attempt != attempt {
		t.Fatalf("%+v", c)
	}
	before := done.Load()
	l.p.await("transactions behind it", func() bool { return t.Failed() || done.Load() > before+3 })
	close(stop)
	client.Wait()
	close(ends)
	person.Wait()
	for n, was := range said {
		if got := ask(n+1, was.from, was.to); got != was.answer {
			t.Errorf("%d: %+v, and told %+v", n+1, got, was.answer)
		}
	}
}
