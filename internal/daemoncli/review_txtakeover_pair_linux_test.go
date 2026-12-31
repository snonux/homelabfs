//go:build linux

package daemoncli

// Attacks of the review of all_origin_takeover beside all_origin_transactions (r15): a member of the pair that starts again in a takeover,
// and a lost node that comes back late, with another setting or in parts.

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// B starts again while the attempt waits for a person: what it had in memory was not written yet, as that comes with the report (S1). The
// plan let the command through. FINDING (F2 of the review): no command is taken any more, --cold too, and the warning of the command names --cold.
func TestReviewTxBAgain(t *testing.T) {
	l := newTxnLab(t)
	x := l.x
	x.file(1, "one", "of B")
	l.moves("one", "three")
	c := &coldLab{wholeLab: l.wholeLab, root: x.root(2)}
	c.goesDown(0)
	first := l.begins(2)
	l.waitsForAPerson()
	c.goesDown(1)
	c.rises(1, 41)
	c.joined(1)
	seen := map[string]bool{}
	taken := false
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end) && !taken; time.Sleep(200 * time.Millisecond) {
		for _, args := range [][]string{{"--supersede", first}, {"--supersede", first, "--stops-recorded"}, {"--supersede", first, "--cold"}} {
			r, _, err := l.give(2, "takeover-start", append(l.named(), args...)...)
			line := strings.Join(args[2:], " ") + ": "
			for _, b := range r.Refused {
				line += b.Name + " (" + b.Reason + "; needs: " + b.Needs + ") "
			}
			if !seen[line] {
				seen[line] = true
				t.Log(line, err)
			}
			if err == nil {
				taken, first = true, r.Attempt
				t.Logf("taken with %v", args)
				break
			}
		}
	}
	if !taken {
		t.Log("FINDING: no command is taken any more, and the volume is closed")
		c.noneServes(1, 2)
		return
	}
	l.approvesEach(first)
	var last *admin.TakeoverController
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if last = l.controller(2); last.Over {
			break
		}
	}
	t.Logf("%s %s %s %s", last.Step, last.State, last.Detail, last.Needs)
}

// Only B starts again, and A and C run on. FINDING (F2 of the review): no takeover is ever possible from there.
func TestReviewTxOnlyB(t *testing.T) {
	l := newTxnLab(t)
	x := l.x
	x.file(1, "one", "of B")
	l.moves("one", "three")
	c := &coldLab{wholeLab: l.wholeLab, root: x.root(2)}
	c.goesDown(1)
	c.rises(1, 41)
	time.Sleep(3 * time.Second)
	_, err := x.call(2, clientRoot, createCommand(x.root(2), "behind"))
	t.Logf("a write at C: %v", err)
	for _, args := range [][]string{nil, {"--stops-recorded"}, {"--cold"}} {
		r, _, err := l.give(2, "takeover-start", append(l.named(), args...)...)
		t.Logf("%v: %v %v", args, planNamesOf(r.Refused), err)
		if err == nil {
			t.Fatal("taken")
		}
		if !slices.Contains(planNamesOf(r.Refused), "TRANSACTION") {
			t.Errorf("not refused by the memory of B: %+v", r.Refused)
		}
	}
}

// Behind a takeover the volume takes far more changes than a view holds while the lost node is away. Then the lost node comes back: first set with retirement in place of transactions, then
// with the key and the authority alone, then with the base. In the end the writing goes on.
func TestReviewTxFull(t *testing.T) {
	l := newTxnLab(t)
	x, p := l.x, l.p
	x.file(1, "moved", "0")
	first := l.moves("moved", "once")
	p.write(1, 2)
	second, copied := l.comesBack()
	x.at = 1
	x.register()
	l.repeats(1, "moved", "once", first)
	file := x.must(2, fsapi.Command{Operation: fsapi.Lookup, Unreferenced: true, Parent: x.root(2), Name: "once"}).Attr.Object
	write := func(data string) error {
		_, err := x.call(2, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte(data)})
		return err
	}
	last := "0"
	for n := range 200 {
		p.await("write "+itoa(n)+" with a node away", func() bool { return write("w"+itoa(n)) == nil })
		last = "w" + itoa(n)
	}
	if out := x.asks(77, "once", "never"); out.State != fsapi.Committed {
		t.Fatalf("a transaction with a node away: %+v", out)
	}

	l.set(0, func(c *Config) {
		c.AllOriginTransactions, c.AllOriginCheckpoints, c.AllOriginRetirement = false, true, true
	})
	for _, name := range copied {
		l.brings(name)
	}
	config := l.configs[0]
	p.startsOnCopy(0)
	time.Sleep(4 * time.Second)
	if l.follows(second) {
		t.Error("a node with retirement follows a successor with transactions")
	}
	held, ok := l.serves[0].node.Held()
	t.Logf("with retirement: %v %v", ok, held.Err)
	l.stopOne(0)
	l.configs[0] = config
	l.set(0, func(c *Config) { withTransactionsInstead(0, c) })
	p.startsOnCopy(0)
	p.await("A under the successor", func() bool { return l.follows(second) })
	p.await("a write behind the return of A", func() bool {
		err := write("again")
		if err != nil && !errors.Is(err, fsapi.Unavailable) && !errors.Is(err, fsapi.NoSpace) {
			t.Fatal(err)
		}
		return err == nil
	})
	last = "again" + last[min(5, len(last)):]
	x.shows(2, "never", last)
	name := l.changes("never", 80)
	x.shows(2, name, "79"+last[2:])
	l.repeats(1, "moved", "once", first)
}

// The lost node comes back with the authority alone. FINDING (F3 of the review): no start is agreed until takeover-base came too, so the volume
// took no more than 62 changes. Since the two others make starts alone it goes on (part 18), and behind the base all agree again.
func TestReviewTxNoBase(t *testing.T) {
	l := newTxnLab(t)
	x, p := l.x, l.p
	x.file(1, "moved", "0")
	name := l.changes("moved", 80)
	second, copied := l.comesBack()
	x.at = 1
	x.register()
	l.brings(copied[0])
	p.startsOnCopy(0)
	p.await("A under the successor", func() bool { return l.follows(second) })
	file := x.must(2, fsapi.Command{Operation: fsapi.Lookup, Unreferenced: true, Parent: x.root(2), Name: name}).Attr.Object
	n := 0
	for began := time.Now(); n < 150 && time.Since(began) < 5*time.Minute; { // 98 in 40 s with the race detector
		if _, err := x.call(2, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte(itoa(n))}); err != nil {
			time.Sleep(50 * time.Millisecond)
			continue
		}
		n++
	}
	if n < 150 {
		t.Errorf("%d changes with A back without its base", n)
	}
	l.brings(copied[1])
	began := time.Now()
	p.await("writes behind the base", func() bool {
		_, err := x.call(2, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("end")})
		return err == nil
	})
	t.Logf("the first write behind the base after %v", time.Since(began))
	x.shows(2, l.changes(name, 80), "79d")
}
