//go:build linux

package daemoncli

// Attacks of the review of slice 6 (docs/design/Fourth-node.md): a takeover moves the copy of one node to the fourth one.

import (
	"context"
	"encoding/hex"
	"errors"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// moved is a lab with links to cut, in which the copy of C went to D beside an A that stays. Neither C nor D is back.
func rv6Moved(t *testing.T) (*reviewCuts, *rv5, record.Hash) {
	ofFour(t)
	c := newReviewCuts(t)
	c.p.limit = 60 * time.Second
	l := rv5Of(c.wholeLab)
	l.secondDisk()
	l.p.write(1, 2, 3)
	l.stopOne(2)
	l.takes(0, 2, l.hash, "--owner-stays", "--copy-to", l.d())
	l.p.ends()
	l.stopOne(3)
	second := l.authorityIs(0, 1)
	l.copiesAre(0, 0, 1, 3)
	l.firstWrite(0)
	return c, l, second
}

func (c *reviewCuts) heals() {
	for a := range 4 {
		for b := range a {
			c.cut(a, b, false)
		}
	}
}

// C is back first and writes, and D joins under these writes. The last writes of C are on D's disk alone. Then C and D are lost at once, and the copy
// moves back to C on the disk that it always had. D serves, its last writes are at C alone, and A and D are lost at once.
func TestRv6Back(t *testing.T) {
	c, l, second := rv6Moved(t)
	l.comesBackFrom(0, 2, second)
	l.writesAt(2, "of C", 3)
	w := c.makes("x", 1, 2)
	w.moves(2)
	l.comesBackFrom(0, 3, second)
	w.moves(2)
	c.cut(2, 1, true)
	w.moves(2)
	w.moves(2)
	c.isolates(2)
	c.isolates(3)
	l.stopOne(3)
	l.stopOne(2)
	w.ends()
	l.takes(0, 3, second, "--owner-stays", "--copy-to", l.n(2))
	third := l.authorityIs(0, 1)
	l.copiesAre(0, 0, 1, 2)
	l.firstWrite(0)
	w.kept(1)
	c.heals()
	l.comesBackFrom(0, 2, third)
	l.whole(2, 0, 1)
	l.comesBackFrom(1, 3, third)
	l.writesAt(3, "of D", 3)
	x := c.makes("y", 1, 3)
	x.moves(3)
	c.cut(3, 1, true)
	x.moves(3)
	x.moves(3)
	c.isolates(0)
	c.isolates(3)
	l.stopOne(3)
	l.stopOne(0)
	x.ends()
	l.takes(2, 0, third)
	l.firstWrite(1)
	c.takesAt(2, "fourth")
	w.kept(2)
	x.kept(2)
}

// The last writes of C, which keeps no copy any more, are on the disk of D alone. Then A and C are lost at once, and D leads.
func TestRv6Alone(t *testing.T) {
	c, l, second := rv6Moved(t)
	l.comesBackFrom(0, 3, second)
	l.comesBackFrom(0, 2, second)
	l.hasFloors(3, l.losing(0, second))
	w := c.makes("x", 1, 2)
	w.moves(2)
	c.cut(2, 1, true)
	w.moves(2)
	w.moves(2)
	c.isolates(0)
	c.isolates(2)
	l.stopOne(0)
	l.stopOne(2)
	w.ends()
	l.takes(3, 0, second)
	l.authorityIs(1, 3)
	l.firstWrite(1)
	c.takesAt(3, "third")
	w.kept(3)
}

// recorded6 has the broker record the stop of the guest of node m under the authority of now, and starts it again as number n.
func (l *rv5) again6(m int, n byte, copies ...int) {
	l.t.Helper()
	got, err := l.p.ctl.GetGrant(l.t.Context(), uuidN(7))
	if err != nil {
		l.t.Fatal(err)
	}
	h := got.Grant.History
	var members []record.UUID
	for _, i := range copies {
		members = append(members, l.node(i))
	}
	l.mu.Lock()
	l.rig.Fence(l.node(m), record.Authority{Volume: uuidN(7), Generation: h.Generation, Configuration: h.Configuration, Epoch: h.Epoch, Owner: l.node(0), Partner: l.node(1),
		Members: sortedIDs(members...), CoordinatorTerm: h.CoordinatorTerm, OwnerIncarnation: uuidN(91), PartnerIncarnation: uuidN(92)})
	l.mu.Unlock()
	l.rises(m, n)
}

func (l *rv5) under6(hash record.Hash, nodes ...int) {
	l.t.Helper()
	for _, m := range nodes {
		l.p.await("daemon "+itoa(m)+" under the authority of now", func() bool {
			_, has, ok := l.serves[m].node.Replication().InstalledAuthority()
			return ok && has == hash
		})
	}
}

// All power goes behind the move, before D was ever there under the new authority. A and B start again. D comes with the files of A's later launch,
// gets all frames from nodes that serve nobody, and a cold start without A goes on with B and D.
func TestRv6Cold(t *testing.T) {
	_, l, second := rv6Moved(t)
	l.writesAt(1, "two", 30)
	l.stopOne(0)
	l.stopOne(1)
	l.again6(0, 50, 0, 1, 3)
	l.again6(1, 51, 0, 1, 3)
	l.under6(second, 0, 1)
	l.comesBackFrom(0, 3, second)
	time.Sleep(6 * time.Second)
	for _, m := range []int{0, 1, 3} {
		r, err := l.p.lagOf(m)
		if err != nil || r.ReplicationLag == nil {
			t.Logf("lag at %d: %v", m, err)
			continue
		}
		t.Logf("lag at %d: converged %v, away %v, copies %+v", m, r.ReplicationLag.Converged, r.ReplicationLag.Disconnected, r.ReplicationLag.Copies)
		for _, e := range r.ReplicationLag.Entries {
			t.Logf("   at %d: %+v", m, e)
		}
	}
	l.hasFloors(3, l.losing(0, second))
	l.stopOne(0)
	l.takes(3, 0, second, "--cold")
	l.authorityIs(1, 3)
	l.firstWrite(1)
	l.writesAt(3, "three", 5)
	l.readsAt(3, map[string]int{"two": 30})
}

// soloDead is deadDisk for the one node whose controller comes to the step first. The other nodes and later launches have a good disk.
type soloDead struct {
	participant.Root
	d    *deadDisk
	used *atomic.Pointer[deadDisk]
}

func (s *soloDead) Rename(ctx context.Context, from, to string) error {
	if u := s.used.Load(); u != nil && u != s.d {
		return s.Root.Rename(ctx, from, to)
	}
	end := make(chan struct{})
	defer close(end)
	go func() { // the disk of it does not come back from the step
		for {
			if s.d.dead.Load() {
				s.used.CompareAndSwap(nil, s.d)
				return
			}
			select {
			case <-end:
				return
			case <-time.After(time.Millisecond):
			}
		}
	}()
	return s.d.Rename(ctx, from, to)
}

func rv6Ends(step string) (func(*serveOptions), func() bool) {
	used := new(atomic.Pointer[deadDisk])
	return func(o *serveOptions) {
		o.takeoverSeams.disk = func(r participant.Root) participant.Root {
			return &soloDead{Root: r, used: used, d: &deadDisk{Root: r, step: step, kind: transition.TypeComplete, behind: true, dead: new(atomic.Bool)}}
		}
	}, func() bool { return used.Load() != nil }
}

// until approves what the controller at node m asks for until its daemon is dead.
func (l *rv5) until(m int, attempt string, dead func() bool) {
	l.t.Helper()
	done := map[int]bool{}
	for end := time.Now().Add(80 * time.Second); !dead(); time.Sleep(10 * time.Millisecond) {
		c := l.controller(m)
		if time.Now().After(end) {
			l.t.Fatalf("it does not come there: %+v", c)
		}
		if a := c.Approval; a != nil && !done[int(a.Number)] {
			done[int(a.Number)] = true
			was := l.lost
			for i := range l.configs {
				if l.configs[i].NodeID == a.Node {
					l.lost = l.node(i)
				}
			}
			l.approves(a, attempt)
			l.lost = was
		}
	}
}

func (l *rv5) begins6(at, lost int, hash record.Hash, more ...string) string {
	l.t.Helper()
	l.reviewThirdLoses(at, lost)
	attempt, why := l.reviewThirdSettles(at, append(l.losing(lost, hash), more...)...)
	if attempt == "" {
		l.t.Fatalf("refused:\n%s", strings.Join(why, "\n"))
	}
	return attempt
}

// A moves the copy of C to D and ends behind a step. Before the commit C leads the next takeover without A, and its copy does not go, or that of A goes to D.
// Behind the commit D, which was never there under the successor, is one of the next pair, with the files that B has.
func TestRv6Ends(t *testing.T) {
	for _, x := range []struct {
		step string
		more []string
	}{{"M3", nil}, {"I3", []string{"D"}}, {"I4", nil}, {"I4", []string{"C"}}} {
		t.Run(x.step+strings.Join(x.more, ""), func(t *testing.T) {
			ofFour(t)
			set, dead := rv6Ends(x.step)
			l := rv5Of(newWholeLabWith(t, nil, set))
			l.secondDisk()
			l.p.write(1, 2, 3)
			l.stopOne(2)
			first := l.begins6(0, 2, l.hash, "--owner-stays", "--copy-to", l.d())
			l.until(0, first, dead)
			l.stopOne(0)
			l.stopOne(3)
			l.p.ends()
			more := []string(nil)
			if len(x.more) > 0 {
				more = []string{"--copy-to", map[string]string{"C": l.n(2), "D": l.d()}[x.more[0]]}
			}
			if x.step != "I4" {
				l.rises(2, 42)
				l.staysOut(2)
				next := l.begins6(2, 0, l.hash, append(more, "--stops-recorded", "--supersede", first, "--node-gone", l.n(0))...)
				if c := l.goesThroughIt6(next); c != "FINISHED" {
					t.Fatal(c)
				}
				l.firstWrite(1)
				if l.copiesAre(2, slices.Sorted(slices.Values(map[bool][]int{true: {1, 2, 3}, false: {0, 1, 2}}[len(x.more) > 0]))...); t.Failed() {
					return
				}
				l.servesAgain()
				return
			}
			_, second, _ := l.serves[1].node.Replication().InstalledAuthority()
			if second == l.hash {
				got, err := l.p.ctl.GetActivation(t.Context(), uuidN(7))
				if err != nil {
					t.Fatal(err)
				}
				if n, err := hex.Decode(second[:], []byte(got.Activation.Authority)); err != nil || n != len(second) {
					t.Fatal(err)
				}
				l.meets6(second, true)
			}
			l.comesBackFrom(1, 3, second)
			l.under6(second, 1)
			l.p.await("the floors of D", func() bool {
				r, _, err := l.give(3, "takeover-floors", "--volume", l.configs[3].VolumeID, "--node-gone", l.n(0))
				if err != nil {
					t.Logf("%+v, %v", r, err)
					time.Sleep(time.Second)
				}
				return err == nil
			})
			next := l.begins6(3, 0, second, append(more, "--cold", "--stops-recorded", "--node-gone", l.n(0))...)
			if c := l.goesThroughIt6(next); c != "FINISHED" {
				t.Fatal(c)
			}
			l.authorityIs(1, 3)
			l.firstWrite(1)
			l.writesAt(3, "three", 5)
			for _, name := range []string{"of1", "of2", "of3"} {
				if l.p.reads(3, name) == "" {
					t.Errorf("%s is empty", name)
				}
			}
		})
	}
}

// meets6: etcd has the successor, A is gone, and B never heard of it. B's guest starts again. It is under the successor once D's daemon runs, with what it
// has by itself: the record of B's join needs another node with a copy.
func (l *rv5) meets6(second record.Hash, ran bool) {
	l.t.Helper()
	_, _, err := l.give(1, "takeover-base", "--volume", l.configs[1].VolumeID)
	l.t.Logf("takeover-base at a B that runs on: %v", err)
	l.stopOne(1)
	l.again6(1, 51, 0, 1, 3)
	time.Sleep(3 * time.Second)
	_, _, err = l.give(1, "takeover-base", "--volume", l.configs[1].VolumeID)
	l.t.Logf("at one that started again, alone: %v", err)
	l.rises(2, 47) // C's node, which has the disk of before and no copy by the successor
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end) && !l.has6(second); time.Sleep(50 * time.Millisecond) {
	}
	l.t.Logf("beside C: %v", l.has6(second))
	if l.has6(second) {
		return
	}
	if ran {
		l.rises(3, 48)
	} else {
		l.startsHere(3) // its guest was never stopped
	}
	for end := time.Now().Add(25 * time.Second); time.Now().Before(end) && !l.has6(second); time.Sleep(50 * time.Millisecond) {
	}
	l.t.Logf("beside C and D: %v", l.has6(second))
	if !l.has6(second) {
		l.t.Fatalf("B is never under the successor: %+v", l.serves[1].node.AdminNotInstalled())
	}
	l.stopOne(2)
	l.stopOne(3)
}

func (l *rv5) has6(second record.Hash) bool {
	_, has, ok := l.serves[1].node.Replication().InstalledAuthority()
	return ok && has == second
}

// The command takes D in too, so D has no authority before it gets the files. A's machine is lost for good behind the commit, or behind FINISHED, before
// anybody brought D its files, and B's guest starts again. The disks of B and C are well and have every write. Without --copy-to B gets its base out
// beside C. With it B has to have a way too.
func TestRv6Place(t *testing.T) {
	for _, x := range []struct {
		name          string
		moves, finish bool
	}{{"stays", false, false}, {"moves", true, false}, {"stays, finished", false, true}, {"moves, finished", true, true}} {
		t.Run(x.name, func(t *testing.T) {
			ofThreeAndAPlace(t)
			step := "I4"
			if x.finish {
				step = "none"
			}
			set, dead := rv6Ends(step)
			l := newRv5(t, set)
			l.stopOne(2)
			more := []string{"--owner-stays", "--admit", l.d()}
			if x.moves {
				more = append(more, "--copy-to", l.d())
			}
			first := l.begins6(0, 2, l.hash, more...)
			if x.finish {
				if c := l.goesThroughIt6(first); c != "FINISHED" {
					t.Fatal(c)
				}
				l.firstWrite(0)
				l.writesAt(1, "two", 5)
			} else {
				l.until(0, first, dead)
			}
			l.stopOne(0)
			l.p.ends()
			got, err := l.p.ctl.GetActivation(t.Context(), uuidN(7))
			if err != nil {
				t.Fatal(err)
			}
			var second record.Hash
			if n, err := hex.Decode(second[:], []byte(got.Activation.Authority)); err != nil || n != len(second) {
				t.Fatal(err)
			}
			l.meets6(second, false)
		})
	}
}

func (l *rv5) goesThroughIt6(attempt string) string {
	l.t.Helper()
	l.approvesEach(attempt)
	c := l.isOver()
	return c.State
}

// What the page says of a NODE that never comes, and of files for a C that missed two takeovers.
func TestRv6Never(t *testing.T) {
	_, l, second := rv6Moved(t)
	l.writesAt(1, "two", 70)
	r, _, err := l.give(0, "takeover-start", append(l.losing(3, second), "--owner-stays", "--copy-to", l.n(2))...)
	t.Logf("%+v, %v", r.Refused, err)
	if !errors.Is(err, errTakeoverRefused) {
		t.Error("a node that never joined is given up")
	}
	l.losesDisk(3) // D's disk is gone before it came
	l.onEmpty6(3, 0, second)
	l.stopOne(3)
	l.takes(0, 3, second, "--owner-stays", "--copy-to", l.n(2))
	third := l.authorityIs(0, 1)
	// C missed both, with its old disk and the files of now
	files, _, err := l.give(0, "takeover-base", "--volume", l.configs[0].VolumeID)
	if err != nil {
		t.Fatal(err)
	}
	l.p.ontoCopy(2)
	for _, name := range files.Files {
		raw, err := os.ReadFile(name)
		if err = errors.Join(err, os.WriteFile(l.configs[2].ControlDir+"/"+name[strings.LastIndex(name, "/")+1:], raw, 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	l.rises(2, 77)
	time.Sleep(5 * time.Second)
	_, has, ok := l.serves[2].node.Replication().InstalledAuthority()
	t.Logf("C with its old disk: %v %v %+v", ok, has == third, l.serves[2].node.AdminNotInstalled())
	l.stopOne(2)
	l.onEmptyDisk(2, 1, third)
	l.whole(2, 0, 1)
	l.hasFloors(2, l.losing(0, third))
	l.stopOne(0)
	l.takes(2, 0, third)
	l.firstWrite(1)
	l.writesAt(2, "last", 5)
	l.readsAt(2, map[string]int{"two": 70})
}

func (l *rv5) onEmpty6(m, from int, hash record.Hash) {
	l.t.Helper()
	r, _, err := l.give(from, "takeover-base", "--volume", l.configs[from].VolumeID, "--new-disk")
	if err != nil {
		l.t.Fatal(err)
	}
	l.bringsNewDisk(from, m, len(r.Files))
	l.p.ontoCopy(m)
	l.startsUnder(m, hash)
}

// C's daemon ends behind a step of the attempt that takes D in and gives it the copy of A, or does one of the two. The next command says otherwise.
func TestRv6Other(t *testing.T) {
	both := func(l *rv5) []string { return []string{"--admit", l.d(), "--copy-to", l.d()} }
	in := func(l *rv5) []string { return []string{"--admit", l.d()} }
	none := func(*rv5) []string { return nil }
	for name, x := range map[string]struct {
		step        string
		first, next func(*rv5) []string
		admitted    int
		copies      []int
	}{
		"both,in":   {"I3", both, in, 4, []int{0, 1, 2}},
		"in,both":   {"I3", in, both, 4, []int{1, 2, 3}},
		"both,none": {"M3", both, none, 3, []int{0, 1, 2}},
	} {
		t.Run(name, func(t *testing.T) {
			ofThreeAndAPlace(t)
			set, dead := rv6Ends(x.step)
			l := newRv5(t, set)
			l.stopOne(0)
			first := l.begins6(2, 0, l.hash, x.first(l)...)
			l.until(2, first, dead)
			l.goesDown(2)
			l.p.ends()
			l.rises(2, 43)
			l.joined2(2)
			next := l.begins6(2, 0, l.hash, append(x.next(l), "--stops-recorded", "--supersede", first)...)
			if c := l.goesThroughIt6(next); c != "FINISHED" {
				t.Fatal(c)
			}
			l.firstWrite(1)
			l.admittedAre(2, []int{0, 1, 2, 3}[:x.admitted]...)
			l.copiesAre(2, x.copies...)
			l.servesAgain()
			if x.admitted == 4 {
				l.comesIn(2)
				if len(x.copies) == 3 && x.copies[2] == 3 {
					l.whole(3, 1, 2)
				} else {
					l.writesAt(3, "of D", 5)
				}
			}
		})
	}
}

// Behind the move the last writes of C are on B's disk alone. B and C are lost at once, A stays, and D is the partner. Its links to A flapped while it came.
func TestRv6Partner(t *testing.T) {
	c, l, second := rv6Moved(t)
	l.comesBackFrom(0, 2, second)
	l.writesAt(2, "of C", 3)
	w := c.makes("x", 1, 2)
	w.moves(2)
	l.comesBackFrom(0, 3, second)
	for range 4 {
		c.cut(3, 0, true)
		time.Sleep(150 * time.Millisecond)
		c.cut(3, 0, false)
		time.Sleep(150 * time.Millisecond)
	}
	c.cut(2, 3, true)
	w.moves(2)
	w.moves(1)
	l.hasFloors(3, l.losing(0, second))
	c.isolates(1)
	c.isolates(2)
	l.stopOne(1)
	l.stopOne(2)
	w.ends()
	l.takes(0, 1, second, "--owner-stays")
	l.authorityIs(0, 3)
	l.firstWrite(0)
	c.takesAt(3, "third")
	w.kept(3)
}

// D has a prepared place, and its daemon runs while a takeover takes it in and gives it the copy of A. A person copies the files to it while it runs, in two
// orders. It keeps copies then, also behind one more start, and is the leader of the next takeover.
func TestRv6Live(t *testing.T) {
	for _, back := range []bool{false, true} {
		t.Run(map[bool]string{false: "forward", true: "back"}[back], func(t *testing.T) {
			l := newRv5(t)
			p := l.p
			p.starts(3)
			l.stopOne(0)
			l.takes(2, 0, l.hash, "--admit", l.d(), "--copy-to", l.d())
			p.ends()
			l.firstWrite(1)
			second := l.authorityIs(1, 2)
			l.writesAt(2, "two", 70)
			r, _, err := l.give(2, "takeover-base", "--volume", l.configs[2].VolumeID, "--new-disk")
			if err != nil {
				t.Fatal(err)
			}
			if back {
				slices.Reverse(r.Files)
			}
			for _, name := range r.Files {
				raw, err := os.ReadFile(name)
				if err = errors.Join(err, os.WriteFile(l.configs[3].ControlDir+"/"+name[strings.LastIndex(name, "/")+1:], raw, 0o600)); err != nil {
					t.Fatal(err)
				}
				time.Sleep(1500 * time.Millisecond)
			}
			time.Sleep(3 * time.Second)
			_, has, ok := l.serves[3].node.Replication().InstalledAuthority()
			t.Logf("D that ran on: an authority %v, of now %v, %+v", ok, has == second, l.serves[3].node.AdminNotInstalled())
			if !ok {
				l.stopOne(3)
				l.startsHere(3)
			}
			l.p.await("D under the successor", func() bool {
				_, has, ok := l.serves[3].node.Replication().InstalledAuthority()
				return ok && has == second
			})
			l.whole(3, 1, 2)
			l.hasFloors(3, l.losing(1, second))
			l.stopOne(1)
			l.takes(3, 1, second)
			l.firstWrite(2)
			l.writesAt(3, "three", 5)
			l.readsAt(3, map[string]int{"two": 70})
		})
	}
}

// With mounts: the daemons of C and D start with their guests, before anybody brought the files, as a service does. Then the files come while they run.
func TestRv6Says(t *testing.T) {
	m := newFourMounts(t, true)
	l := rv5Of(m.wholeLab)
	atB, atC, atD := l.mountAt(1, "b"), l.mountAt(2, "c"), l.mountAt(3, "d")
	m.writes("changes of all", more(3, atB, atC, atD), atB, atC, atD)
	l.stopOne(2)
	l.takes(0, 2, l.hash, "--owner-stays", "--copy-to", l.d())
	l.stopOne(3)
	second := l.authorityIs(0, 1)
	m.writes("changes at B behind the move", more(3, atB), atB)
	for _, n := range []int{2, 3} {
		l.rises(n, byte(40+n))
	}
	time.Sleep(2 * time.Second)
	r, _, err := l.give(0, "takeover-base", "--volume", l.configs[0].VolumeID)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{3, 2} {
		for _, name := range r.Files {
			raw, err := os.ReadFile(name)
			if err = errors.Join(err, os.WriteFile(l.configs[n].ControlDir+"/"+name[strings.LastIndex(name, "/")+1:], raw, 0o600)); err != nil {
				t.Fatal(err)
			}
		}
		l.p.await("the successor at "+nameOf(n), func() bool {
			_, has, ok := l.serves[n].node.Replication().InstalledAuthority()
			return ok && has == second
		})
	}
	l.whole(3, 0, 1)
	atC.hard = l.configs[2].AllOriginNFSLabListen
	atC.connects()
	m.writes("changes at C", more(2, atC), atC)
	time.Sleep(2 * time.Second)
	if state, why := m.says(2); state != "SERVING" {
		t.Errorf("C says %s, %s", state, why)
	}
	if state, why := m.says(3); why != labWaits[labBehind] {
		t.Errorf("D keeps copies, and says %s, %s", state, why)
	}
}

// A gives C up and waits at C3, and the last writes of D are on B's disk alone. C comes back with its disk, and B is lost. A goes on with C, and the copy of B
// goes to D. Nothing of D's is lost, and behind A's loss D leads.
func TestRv6Turns(t *testing.T) {
	ofFour(t)
	c := newReviewCuts(t)
	l := rv5Of(c.wholeLab)
	l.secondDisk()
	l.p.write(1, 2, 3)
	l.stopOne(2)
	l.p.moves(3)
	one := l.begins6(0, 2, l.hash, "--owner-stays", "--copy-to", l.d())
	l.comesTo(0, "C3", func(c *admin.TakeoverController) bool { return c.Step == "C3" && c.Approval != nil })
	l.stopOne(1)
	l.stopOne(3)
	l.p.ends()
	l.startsHere(2)
	l.staysOut(2)
	two := l.begins6(0, 1, l.hash, "--owner-stays", "--copy-to", l.d(), "--supersede", one)
	if s := l.goesThroughIt6(two); s != "FINISHED" {
		t.Fatal(s)
	}
	second := l.authorityIs(0, 2)
	l.copiesAre(0, 0, 2, 3)
	l.firstWrite(0)
	l.servesWithout("new")
	l.comesBackFrom(0, 3, second)
	l.whole(3, 0, 2)
	l.hasFloors(3, l.losing(0, second))
	l.stopOne(0)
	l.takes(3, 0, second)
	l.authorityIs(2, 3)
	l.firstWrite(2)
	l.writesAt(3, "three", 5)
	for m := 1; m < 4; m++ {
		if got := l.p.reads(3, "of"+itoa(m)); !strings.HasPrefix(got, "write") {
			t.Errorf("of%d at D: %q", m, got)
		}
	}
}

// Each node says only how far its own journal got. D has no link to B here, and has nothing of what B's clients wrote: A says that nothing lags, and B
// says that D does. So step 3 of the page looks at each node that serves (docs/design/Fourth-node.md, slice 6).
func TestRv6Lag(t *testing.T) {
	c, l, second := rv6Moved(t)
	c.cut(3, 1, true)
	l.comesBackFrom(0, 3, second)
	l.writesAt(1, "two", 20)
	time.Sleep(5 * time.Second)
	a, err := l.p.lagOf(0)
	if err != nil || a.ReplicationLag == nil {
		t.Fatal(err)
	}
	behind := l.p.behind(1, 3)
	t.Logf("A: converged %v, away %v, %d entries; B: D is %d frames behind", a.ReplicationLag.Converged, a.ReplicationLag.Disconnected, len(a.ReplicationLag.Entries), behind)
	for _, e := range a.ReplicationLag.Entries {
		t.Logf("   at A: %+v", e)
	}
	b, err := l.p.lagOf(1)
	if err != nil || b.ReplicationLag == nil {
		t.Fatal(err)
	}
	if behind > 0 && b.ReplicationLag.Converged {
		t.Error("nothing lags at B, and D has no copy of B's journal")
	}
	if behind == 0 {
		t.Error("D has all of B's journal without a link to it")
	}
}
