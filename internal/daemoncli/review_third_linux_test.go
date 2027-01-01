//go:build linux

package daemoncli

// The independent review of hb5 (docs/spec/Takeover/25-a-third-node-given-up.md).

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/transport"
)

// reviewThirdSettles gives a command until nothing but waits refuses it, for at most two minutes, and returns what stood against it last.
func (l *wholeLab) reviewThirdSettles(m int, args ...string) (attempt string, last []string) {
	l.t.Helper()
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		r, _, err := l.give(m, "takeover-start", args...)
		if err == nil {
			return r.Attempt, nil
		}
		last = nil
		for _, x := range r.Refused {
			last = append(last, x.Name+": "+x.Reason+" // "+x.Needs)
		}
	}
	return "", last
}

func (l *wholeLab) reviewThirdNames(lost int, more ...string) []string {
	return append([]string{"--volume", l.configs[0].VolumeID, "--lost-node", l.configs[lost].NodeID, "--authority", hexHash(l.hash)}, more...)
}

func (l *wholeLab) reviewThirdLoses(at, lost int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.at, l.lost = at, l.node(lost)
}

// A gives C up, and waits for a person at C3. C comes back in the meantime, with its disk, and then A is lost. B never stopped: it is in the launch that the
// authority names. Part 25 says: "A is the lost node then, and a takeover without it needs B and C, with C's disk." All of that is there.
func TestReviewThirdAIsLostWhileCIsGivenUp(t *testing.T) {
	l := &coldLab{wholeLab: newWholeLab(t)}
	l.root = l.p.root(2)
	l.losesC()
	l.goesDown(2)
	first := l.ownerStaysThird("--stops-recorded")
	l.comesTo(0, "C3", func(c *admin.TakeoverController) bool { return c.Step == "C3" && c.Approval != nil })
	l.goesDown(0)
	l.p.ends()
	l.reviewThirdLoses(2, 0)
	l.rises(2, 42)
	l.staysOut(2)
	common := []string{"--stops-recorded", "--supersede", first, "--node-gone", l.configs[0].NodeID}
	attempt, why := l.reviewThirdSettles(2, l.reviewThirdNames(0, common...)...)
	if attempt == "" {
		t.Errorf("the ordinary takeover at C is refused:\n%s", strings.Join(why, "\n"))
		if attempt, why = l.reviewThirdSettles(2, l.reviewThirdNames(0, append(common, "--cold")...)...); attempt == "" {
			t.Errorf("and the cold one:\n%s", strings.Join(why, "\n"))
		}
	}
	if attempt == "" {
		if attempt, why = l.reviewThirdSettles(1, l.reviewThirdNames(0, append(common, "--on-b")...)...); attempt == "" {
			t.Fatalf("and the one at B:\n%s", strings.Join(why, "\n"))
		}
		l.reviewThirdLoses(1, 0)
	}
	if c := l.goesThroughIt(attempt); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	l.servesAgain()
}

func (l *wholeLab) ownerStaysThird(more ...string) string {
	l.t.Helper()
	attempt, why := l.reviewThirdSettles(0, l.withoutC(append([]string{"--owner-stays"}, more...)...)...)
	if attempt == "" {
		l.t.Fatal(why)
	}
	return attempt
}

// A gives one node up and waits at C3. That node comes back with its disk, and then the other one is lost for good. A lives, in its launch, and has the other
// whole disk beside it. The next command at A names the other node.
func TestReviewThirdTheOtherNodeIsLostMeanwhile(t *testing.T) {
	for _, first := range []int{2, 1} {
		t.Run("first "+itoa(first), func(t *testing.T) {
			other := 3 - first
			l := &coldLab{wholeLab: newWholeLab(t)}
			l.reviewThirdLoses(0, first)
			l.goesDown(first)
			one, why := l.reviewThirdSettles(0, l.reviewThirdNames(first, "--owner-stays", "--stops-recorded")...)
			if one == "" {
				t.Fatal(why)
			}
			l.comesTo(0, "C3", func(c *admin.TakeoverController) bool { return c.Step == "C3" && c.Approval != nil })
			l.goesDown(other)
			l.p.ends()
			l.rises(first, 42)
			l.staysOut(first)
			l.reviewThirdLoses(0, other)
			two, why := l.reviewThirdSettles(0, l.reviewThirdNames(other, "--owner-stays", "--stops-recorded", "--supersede", one)...)
			if two == "" {
				t.Fatalf("A cannot go on with node %d, whose disk is whole:\n%s", first, strings.Join(why, "\n"))
			}
			if c := l.goesThroughIt(two); c.State != "FINISHED" {
				t.Fatalf("%+v", c)
			}
			l.p.ends()
			l.authorityIs(0, first)
			l.reviewThirdHas(first)
		})
	}
}

// reviewThirdHas: daemon m takes a write, and has each one of before.
func (l *wholeLab) reviewThirdHas(m int) {
	l.t.Helper()
	l.p.await("a write", func() bool {
		_, err := l.p.call(m, clientRoot, createCommand(l.p.root(m), "behind it"))
		return err == nil || errors.Is(err, fsapi.Exists)
	})
	l.hasAll(m, []string{"of1", "of2", "behind it"})
}

// The same change of mind while the first node never ended: it was only thought to be lost, and is in its launch.
func TestReviewThirdAnotherNodeBehindAnAttempt(t *testing.T) {
	for _, first := range []int{2, 1} {
		t.Run("first "+itoa(first), func(t *testing.T) {
			other := 3 - first
			l := &coldLab{wholeLab: newWholeLab(t)}
			l.reviewThirdLoses(0, first)
			one, why := l.reviewThirdSettles(0, l.reviewThirdNames(first, "--owner-stays")...)
			if one == "" {
				t.Fatal(why)
			}
			l.comesTo(0, "C3", func(c *admin.TakeoverController) bool { return c.Step == "C3" && c.Approval != nil })
			l.goesDown(other)
			l.p.ends()
			l.reviewThirdLoses(0, other)
			two, why := l.reviewThirdSettles(0, l.reviewThirdNames(other, "--owner-stays", "--stops-recorded", "--supersede", one)...)
			if two == "" {
				t.Fatalf("A cannot go on with node %d:\n%s", first, strings.Join(why, "\n"))
			}
			// a new launch of the other one: it gets no right any more once both promised
			l.comesTo(0, "C3 again", func(c *admin.TakeoverController) bool { return c.Attempt == two && c.Step >= "C3" })
			if c := l.goesThroughIt(two); c.State != "FINISHED" {
				t.Fatalf("%+v", c)
			}
			l.p.ends()
			l.authorityIs(0, first)
			l.reviewThirdHas(first)
		})
	}
}

// reviewThirdCutsB is cutsWithAGrant for B.
func (l *wholeLab) reviewThirdCutsB(mark string) {
	l.t.Helper()
	waits := func() error { return l.serves[0].node.Replication().SlotWait() }
	for try := 0; waits() == nil; try++ {
		if try == 40 {
			l.t.Fatal("B never had a grant")
		}
		if err := os.Remove(mark); err != nil && !errors.Is(err, os.ErrNotExist) {
			l.t.Fatal(err)
		}
		l.p.moves(1)
		heard := time.Now()
		l.p.moves(1)
		time.Sleep(time.Since(heard) / proofWrites * time.Duration(1+try*3%7) / 8)
		if err := os.WriteFile(mark, nil, 0o600); err != nil {
			l.t.Fatal(err)
		}
		time.Sleep(3 * time.Second)
	}
	l.t.Log(waits())
}

// B was started again under the authority, at rest or within a write of its own that A had granted. Then C is lost. A goes on with the later B. C comes back, and A is
// lost: nothing that anybody was told of is missing at C, and each transaction has its answer.
func TestReviewThirdBesideALaterB(t *testing.T) {
	for _, x := range []struct {
		name      string
		txns, cut bool
	}{{"rest", false, false}, {"cut", false, true}, {"runs, rest", true, false}, {"runs, cut", true, true}} {
		t.Run(x.name, func(t *testing.T) {
			mark := filepath.Join(t.TempDir(), "cut")
			second := func(o *serveOptions) {
				next := 0
				o.network = func(_ Config, below transport.Network) transport.Network {
					if next++; next == 2 {
						return slowNet{cutNet{below, mark}}
					}
					return below
				}
			}
			var l *wholeLab
			var tx *txnLab
			var first fsapi.TransactionOutcome
			files := []string{"of1", "of2"}
			if x.txns {
				tx = newTxnLab(t, second)
				l = tx.wholeLab
				tx.x.file(1, "one", "of B")
				tx.x.file(2, "two", "of C")
				first = tx.moves("one", "three")
				files = append(files, "three", "two")
			} else {
				l = newWholeLabWith(t, func(int, *Config) {}, second)
			}
			c := &coldLab{wholeLab: l}
			l.p.write(1, 2)
			if x.cut {
				l.reviewThirdCutsB(mark)
			} else {
				l.p.moves(1)
			}
			c.goesDown(1)
			l.p.ends()
			if err := os.Remove(mark); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			c.rises(1, 41)
			c.joined2(1)
			time.Sleep(3 * time.Second)
			l.losesC()
			c.goesDown(2)
			a := launchOf(l.serves[0])
			attempt := l.ownerStaysThird("--stops-recorded")
			if o := c.goesThroughIt(attempt); o.State != "FINISHED" {
				t.Fatalf("%+v", o)
			}
			l.p.ends()
			if launchOf(l.serves[0]) != a {
				t.Error("A was started again")
			}
			now := l.authorityIs(0, 1)
			if x.txns {
				tx.firstRead(1)
				tx.x.register()
				tx.repeats(1, "one", "three", first)
			}
			files = append(files, l.writesAtB("without C", 20)...)
			l.hasAll(1, files)
			l.comesBackTo(2, now)
			files = append(files, l.writesAtB("with C back", 5)...)
			l.p.await("the copies at C", func() bool { return l.p.behind(0, 2) == 0 && l.p.behind(1, 2) == 0 })
			l.reviewThirdLosesA(now, files)
			if x.txns {
				tx.x.at = 1
				tx.x.register()
				tx.repeats(1, "one", "three", first)
			}
		})
	}
}

func (l *wholeLab) reviewThirdLosesA(now record.Hash, files []string) {
	l.t.Helper()
	l.reviewThirdLoses(2, 0)
	l.stopOne(0)
	r, _, err := l.give(2, "takeover-start", "--volume", l.configs[0].VolumeID, "--lost-node", l.configs[0].NodeID, "--authority", hexHash(now))
	if err != nil || r.Attempt == "" {
		l.t.Fatalf("%+v, %v", r, err)
	}
	l.approves(l.waitsForAPerson(), r.Attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		l.t.Fatalf("%+v", c)
	}
	l.authorityIs(1, 2)
	l.p.await("a write at C", func() bool {
		_, err := l.p.call(2, clientRoot, createCommand(l.p.root(2), "without A"))
		return err == nil || errors.Is(err, fsapi.Exists)
	})
	l.hasAll(2, append(slices.Clone(files), "without A"))
}

// "B's clients wait over it and go on." C is given up once, and B has the mount from there on. C comes back, and is given up again under the client of B.
func TestReviewThirdAMountAtBGoesOn(t *testing.T) {
	l := newMountLab(t, true, &atomic.Bool{}, &atomic.Bool{})
	l.losesC()
	l.stopOne(2)
	second := l.givesCUp()
	l.p.ends()
	l.p.await("the first write", func() bool { return l.serves[0].node.Replication().FirstWriteWait() == nil })
	one, kept := l.mountAt(1, "one"), l.mountAt(1, "kept")
	file := kept.makes("kept", "of before")
	l.comesBackTo(2, second)
	stop := make(chan struct{})
	var clients sync.WaitGroup
	clients.Go(func() { one.changes(stop) })
	l.p.await("changes", func() bool { return one.count() > 3 || t.Failed() })
	l.stopOne(2)
	attempt := l.ownerStaysThird()
	l.approves(l.waitsForAPerson(), attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	before := one.count()
	l.p.await("changes behind it", func() bool { return t.Failed() || one.count() > before+3 })
	close(stop)
	clients.Wait()
	kept.has(one.files)
	if got := string(kept.rpc.read(t, file, 0, 4096)); got != "of before" {
		t.Errorf("the handle of before reads %q", got)
	}
}

// C was given up and never came back. It cannot be given up again, which is said before anything is stopped, also if B was started again since: the end of B's
// launch before must not pass for one of C's.
func TestReviewThirdNeverJoinedBesideALaterB(t *testing.T) {
	l := &coldLab{wholeLab: newWholeLab(t)}
	l.losesC()
	l.stopOne(2)
	l.givesCUp()
	l.p.ends()
	l.writesAtB("x", 2)
	l.goesDown(1)
	l.rises(1, 41)
	l.joined2(1)
	attempt, why := l.reviewThirdSettles(0, l.withoutC("--owner-stays", "--stops-recorded")...)
	t.Log(strings.Join(why, "\n"))
	if attempt != "" || !slices.ContainsFunc(why, func(s string) bool { return strings.HasPrefix(s, takeover.BlockNeverJoined) }) {
		t.Fatalf("attempt %q, %v", attempt, why)
	}
}
