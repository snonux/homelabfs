//go:build linux

package daemoncli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/recovery/diskfill"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// A node whose disk is gone comes back with its ID on a new, empty one (docs/spec/Takeover/24-a-new-disk.md).

// losesDisk gives node m, whose daemon is down, a new and empty control directory with its ID. The old one is never looked at again.
func (l *wholeLab) losesDisk(m int) {
	l.t.Helper()
	c, dir := &l.configs[m], filepath.Join(l.t.TempDir(), "new")
	var out, warned bytes.Buffer
	if err := Run(l.t.Context(), []string{"node-init", "--control", dir, "--node-id", c.NodeID}, &out, &warned); err != nil {
		l.t.Fatal(err, warned.String())
	}
	if err := os.RemoveAll(filepath.Join(c.ControlDir, "normal-journal")); err != nil {
		l.t.Fatal(err)
	}
	c.ControlDir, c.AllOriginAuthority = dir, filepath.Join(dir, filepath.Base(c.AllOriginAuthority))
}

// bringsNewDisk copies what takeover-base --new-disk names at daemon from to the new disk of daemon to.
func (l *wholeLab) bringsNewDisk(from, to, want int) {
	l.t.Helper()
	r, _, err := l.give(from, "takeover-base", "--volume", l.configs[from].VolumeID, "--new-disk")
	if err != nil || len(r.Files) != want {
		l.t.Fatalf("%+v, %v", r, err)
	}
	for _, name := range r.Files {
		raw, err := os.ReadFile(name)
		if err = errors.Join(err, os.WriteFile(filepath.Join(l.configs[to].ControlDir, filepath.Base(name)), raw, 0o600)); err != nil {
			l.t.Fatal(err)
		}
	}
}

// hasFloors gives takeover-floors at daemon m, whose new disk has none. Before it the plan there says so.
func (l *wholeLab) hasFloors(m int, named []string) {
	l.t.Helper()
	if got := planNamesOf(l.plan(m, named...).Blocks); !slices.Contains(got, blockNoFloor) {
		l.t.Fatalf("the plan of a node without floors: %v", got)
	}
	if r, _, err := l.give(m, "takeover-floors", "--volume", l.configs[m].VolumeID); err != nil {
		l.t.Fatalf("%+v, %v", r, err)
	}
}

func (l *coldAgain) tells(m int, name string) {
	l.t.Helper()
	l.p.await(name+", as a full view retires only what every node has", func() bool {
		_, err := l.p.call(m, clientRoot, createCommand(l.root, name))
		if err != nil && !errors.Is(err, fsapi.Unavailable) {
			l.t.Fatal(name, err)
		}
		return err == nil
	})
	l.names = append(l.names, name)
}

// Each node in turn loses its disk while it is the sequencer. The other two take the volume over, it comes back on a new disk, and is the one that
// leads the next takeover. So at the end no node has the disk that it began with, and a client finds every file that it was told of.
func TestEachNodeComesBackOnANewDisk(t *testing.T) {
	l := &coldAgain{from: 1, to: 2, coldLab: newColdLab(t), names: []string{"of1", "of2", "of the second authority"}}
	l.second, _ = l.comesBack()
	for turn, lost := range []int{0, 1, 2} {
		sequencer, partner := (lost+1)%3, (lost+2)%3
		l.from, l.to, l.lost = sequencer, partner, l.node(sequencer)
		l.losesDisk(lost)
		l.bringsNewDisk(partner, lost, []int{4, 5, 5}[turn])
		if turn == 0 {
			l.p.startsOnCopy(0)
		} else {
			l.rises(lost, byte(60+lost))
		}
		l.p.await("the node with the new disk under the authority of now", func() bool {
			_, has, ok := l.serves[lost].node.Replication().InstalledAuthority()
			return ok && has == l.second
		})
		l.tells(partner, fmt.Sprintf("with node %d back", lost))
		l.copied()
		l.hasFloors(lost, l.named2())
		if got := planNamesOf(l.plan(lost, l.named2()...).Blocks); len(got) != 0 {
			t.Fatalf("the plan at the node with the new disk has %v", got)
		}
		l.endsHere(sequencer)
		l.goesOver(lost, "--stops-recorded")
		_, l.second, _ = l.serves[lost].node.Replication().InstalledAuthority()
		l.p.await("the gate of daemon "+itoa(lost), func() bool { return l.serves[lost].node.Replication().Ready() == nil })
		l.tells(lost, fmt.Sprintf("behind takeover %d", turn+2))
		for _, name := range l.names {
			if _, err := l.p.call(lost, clientRoot, fsapi.Command{Operation: fsapi.Lookup, Parent: l.root, Name: name, Unreferenced: true}); err != nil {
				t.Errorf("turn %d: %s: %v", turn, name, err)
			}
		}
	}
}

// The third node C loses its disk under the first authority, with writes of its own on it. It gets a new one from the disks of A and B. Then it
// comes back by a takeover as behind any start of it, and has every file.
func TestTheThirdNodeGetsANewDisk(t *testing.T) {
	besideTheBarrier(t)
	c := newColdLab(t)
	l := c.sets()
	l.want["of1"], l.want["of2"] = true, true
	l.makes(6, 1, 2)
	l.p.await("the copies", func() bool { return l.p.behind(2, 0) == 0 && l.p.behind(2, 1) == 0 })
	c.goesDown(2)
	l.losesDisk(2)
	if err := os.Mkdir(filepath.Join(l.configs[2].ControlDir, "normal-journal"), 0o700); err != nil {
		t.Fatal(err)
	}
	b := l.diskOf(1) // before A: see the design
	a := l.diskOf(0)
	if out, err := l.fills(a, b, "--confirm"); !errors.Is(err, diskfill.ErrRefused) || !strings.Contains(err.Error(), "--new-disk") {
		t.Fatalf("%v\n%s", err, out)
	}
	out, err := l.fills(a, b, "--new-disk", "--confirm")
	t.Log(out)
	if err != nil {
		t.Fatal(err)
	}
	c.rises(2, 42)
	l.hasFloors(2, c.named())
	l.comesBack(c)
}

// The same for the third node behind a takeover. It ran under the authority of now, so the files alone are not enough: a later takeover asks for what
// it confirmed there.
func TestTheThirdNodeBehindATakeoverGetsANewDisk(t *testing.T) {
	l, s, files := firstReturn(t)
	for _, name := range files {
		l.brings(name)
	}
	l.p.startsOnCopy(0)
	l.p.await("A under the successor", func() bool { return l.follows(l.second) })
	l.told("late 1", "late 2")
	l.copied()
	l.endsHere(0)
	l.losesDisk(0)
	if err := os.Mkdir(filepath.Join(l.configs[0].ControlDir, "normal-journal"), 0o700); err != nil {
		t.Fatal(err)
	}
	c := s.diskOf(2)
	out, err := s.nodeFills(0, s.diskOf(1), c, "--new-disk", "--confirm")
	t.Log(out)
	if err != nil {
		t.Fatal(err)
	}
	l.rises(0, 51)
	l.settled2(0)
	l.told("late 3")
	l.copied()
	l.hasFloors(0, l.named2())
	l.endsHere(1)
	l.goesOver(0, "--stops-recorded")
	l.has(0)
}

// With transactions, and twice: the node that was lost first leads the second takeover from its new disk, and the one that was lost then the third
// one from its own. Each answer is the one of before, and each node agrees on starts again, so the volume takes more changes than a view holds.
func TestNewDisksWithTransactions(t *testing.T) {
	l := newTxnLab(t)
	x, p := l.x, l.p
	x.file(1, "moved", "0")
	first := l.moves("moved", "once")
	p.write(1, 2)
	second, _ := l.comesBack()
	x.at = 1
	x.register()
	name := l.changes("once", 100)
	for turn, lost := range []int{0, 1} {
		sequencer, partner := (lost+1)%3, (lost+2)%3
		l.losesDisk(lost)
		l.bringsNewDisk(partner, lost, []int{4, 5}[turn])
		if turn == 0 {
			p.startsOnCopy(lost)
		} else {
			l.mu.Lock()
			l.rig.Boot(l.node(lost), byte(60+lost), true)
			l.mu.Unlock()
			l.boots(lost, l.configs[lost].AllOriginTakeoverGuestLaunch)
			p.ontoCopy(lost)
			p.starts(lost)
		}
		p.await("the node with the new disk under the authority of now", func() bool {
			_, has, ok := l.serves[lost].node.Replication().InstalledAuthority()
			return ok && has == second
		})
		name = l.changesAt(partner, name, 100)
		x.shows(partner, name, "99")
		for _, m := range []int{sequencer, partner} {
			p.await("the copy of daemon "+itoa(m)+" at the new disk", func() bool { return p.behind(m, lost) == 0 })
		}
		l.mu.Lock()
		l.at, l.lost = lost, l.node(sequencer)
		l.mu.Unlock()
		named := []string{"--volume", l.configs[0].VolumeID, "--lost-node", l.configs[sequencer].NodeID, "--authority", hexHash(second)}
		l.hasFloors(lost, named)
		if got := planNamesOf(l.plan(lost, named...).Blocks); len(got) != 0 {
			t.Fatalf("the plan at the node with the new disk has %v", got)
		}
		l.stopOne(sequencer)
		r, _, err := l.give(lost, "takeover-start", named...)
		if err != nil || r.Attempt == "" {
			t.Fatalf("%+v, %v", r, err)
		}
		l.approves(l.waitsForAPerson(), r.Attempt)
		if c := l.isOver(); c.State != "FINISHED" {
			t.Fatalf("%+v", c)
		}
		p.await("the gate of the next authority", func() bool { return l.serves[lost].etcdGate.keeper.Status().State == etcdgate.Open })
		second = l.authorityIs(partner, lost)
		x.at = partner
		x.register()
		l.repeats(1, "moved", "once", first)
		l.firstRead(lost)
		x.shows(lost, name, "99")
		l.moves(name, name+"+")
		name += "+"
	}
}

// Somebody gives the third node a new disk and only the files. It ran under the authority of now, so what it confirmed is missing there. No takeover
// is made with such a disk, and nothing is stopped for one.
func TestTheFilesAloneAreNoDiskOfTheThirdNode(t *testing.T) {
	t.Run("first authority", func(t *testing.T) {
		besideTheBarrier(t)
		c := newColdLab(t)
		l := c.sets()
		l.makes(6, 1, 2)
		l.p.await("the copies", func() bool { return l.p.behind(2, 0) == 0 && l.p.behind(2, 1) == 0 })
		c.goesDown(2)
		file := l.configs[0].AllOriginAuthority
		l.losesDisk(2)
		raw, err := os.ReadFile(file)
		if err = errors.Join(err, os.WriteFile(l.configs[2].AllOriginAuthority, raw, 0o600)); err != nil {
			t.Fatal(err)
		}
		c.rises(2, 42)
		l.hasFloors(2, c.named())
		l.refusedFor(c, takeover.BlockNoSelected, "--new-disk")
	})
	t.Run("behind a takeover", func(t *testing.T) {
		l, _, files := firstReturn(t)
		for _, name := range files {
			l.brings(name)
		}
		l.p.startsOnCopy(0)
		l.p.await("A under the successor", func() bool { return l.follows(l.second) })
		l.told("late 1", "late 2")
		l.copied()
		l.endsHere(0)
		l.losesDisk(0)
		l.bringsNewDisk(2, 0, 4)
		l.rises(0, 51)
		l.settled2(0)
		l.hasFloors(0, l.named2())
		said := ""
		l.p.await("the refusal", func() bool {
			r, _, err := l.give(0, "takeover-start", append(l.named2(), "--stops-recorded")...)
			if said = fmt.Sprintf("%v %+v", err, r); err == nil {
				t.Fatal("it began: ", said)
			}
			return strings.Contains(said, takeover.BlockSetBack)
		})
		t.Log(said)
	})
}

// C loses its disk in the middle of an attempt of its own, behind each kind of step that A or B keep something of: nothing (D2), an answer, the promise,
// C's report, its recovery. The new disk names the attempt by --supersede and goes on, also when that one is lost as well. Once B has the
// manifest of I2, etcd may have the authority of the attempt already: no new disk of C is filled then, and nothing is written. I2 asks the node with the
// lower ID first, and the IDs are random here. If that is C and B was not asked yet, nothing can have been committed, and the fill goes on.
func TestTheDiskIsLostInAnAttempt(t *testing.T) {
	for _, steps := range [][]string{{"D2"}, {"D4"}, {"C1"}, {"C3", "S2"}, {"S5", "M3"}, {"M4"}, {"I1", "C2"}, {"I2 at B"}, {"I2 at C"}, {"I3"}} {
		t.Run(strings.Join(steps, " and "), func(t *testing.T) {
			besideTheBarrier(t)
			c := newColdLab(t)
			l := c.sets()
			l.want["of1"], l.want["of2"] = true, true
			l.makes(4, 1, 2)
			l.p.await("the copies", func() bool { return l.p.behind(2, 0) == 0 && l.p.behind(2, 1) == 0 })
			c.goesDown(2)
			attempt, start := "", byte(42)
			for _, step := range steps {
				id, at, _ := strings.Cut(step, " at ")
				dead := c.risesUntilAt(2, start, id, map[string]fsapi.UUID{"B": l.node(1), "C": l.node(2)}[at])
				start++
				c.leads(2)
				next, stopped := l.lostIn(c, attempt, dead)
				c.goesDown(2)
				if stopped {
					c.stopOne(0)
				}
				l.losesDisk(2)
				if err := os.Mkdir(filepath.Join(l.configs[2].ControlDir, "normal-journal"), 0o700); err != nil {
					t.Fatal(err)
				}
				b := l.diskOf(1)
				out, err := l.fills(l.diskOf(0), b, "--new-disk", "--confirm")
				if err != nil {
					t.Fatalf("%v\n%s", err, out)
				}
				if step != "D2" && !strings.Contains(out, "The takeover "+next+" was under way") {
					t.Errorf("the fill does not name the attempt %s:\n%s", next, out)
				}
				if attempt = next; stopped {
					c.rises(0, start+100) // takeover-floors asks all three
				}
				if step != steps[len(steps)-1] {
					continue
				}
				c.rises(2, start)
				c.leads(2)
			}
			l.hasFloors(2, c.named())
			l.p.await("the refusal that names the attempt", func() bool {
				r, _, err := l.give(2, "takeover-start", append(c.named(), "--stops-recorded")...)
				said := fmt.Sprintf("%v %+v", err, r.Refused)
				return err != nil && strings.Contains(said, takeover.BlockAttempt) && strings.Contains(said, attempt)
			})
			var r admin.TakeoverReply
			l.p.await("the next attempt", func() bool {
				var err error
				r, _, err = l.give(2, "takeover-start", append(c.named(), "--stops-recorded", "--supersede", attempt)...)
				return err == nil
			})
			if got := c.goesThroughIt(r.Attempt); got.State != "FINISHED" {
				t.Fatalf("%+v", got)
			}
			l.follows(1)
			c.pairServes()
			l.makes(2, 2)
			l.takes(0xb7)
		})
	}
}

// lostIn begins an attempt at C, behind the one that is lost already if there is one, and waits until dead says that its controller is. It approves
// what that asks for, and says whether A was stopped.
func (l *wholeLab) lostIn(c *coldLab, lost string, dead *atomic.Bool) (attempt string, stopped bool) {
	l.t.Helper()
	named := append(c.named(), "--stops-recorded")
	if lost != "" {
		named = append(named, "--supersede", lost)
		l.p.await("the floors", func() bool {
			_, _, err := l.give(2, "takeover-floors", "--volume", l.configs[2].VolumeID)
			return err == nil
		})
	}
	l.p.await("the start", func() bool {
		r, _, err := l.give(2, "takeover-start", named...)
		attempt = r.Attempt
		return err == nil
	})
	done := map[int]bool{}
	l.p.await("the end of the controller's log", func() bool {
		if x := c.controller(2); x.Approval != nil && !done[int(x.Approval.Number)] {
			done[int(x.Approval.Number)] = true
			stopped = stopped || x.Approval.Stop
			c.approves(x.Approval, attempt)
		}
		return dead.Load()
	})
	return attempt, stopped
}

// C's disk is lost behind the commit of a takeover that it led, before the successor served anybody. Its node gets a new one from B, which is the sequencer
// now, and from A, which comes back first. The next takeover is a cold start with B as the lost one.
func TestTheDiskIsLostBehindTheCommit(t *testing.T) {
	for _, x := range []struct {
		step string
		at   int
	}{{"I4", 2}, {"I5", 0}} {
		t.Run(x.step, func(t *testing.T) {
			besideTheBarrier(t)
			l := newCommitted(t, x.step)
			l.endsHere(2)
			l.losesDisk(2)
			if err := os.Mkdir(filepath.Join(l.configs[2].ControlDir, "normal-journal"), 0o700); err != nil {
				t.Fatal(err)
			}
			l.endsHere(1)
			l.rises(0, 59) // it keeps the join record of B's new launch, without which that one installs nothing
			l.rises(1, 51)
			l.settled2(1)
			l.endsHere(0)
			l.joins(0, 1, 60)
			s := l.sets()
			third := s.diskOf(0)
			out, err := s.fills(s.diskOf(1), third, "--new-disk", "--confirm")
			if err != nil || !strings.Contains(out, "Nobody was ever served under this authority") {
				t.Fatalf("%v\n%s", err, out)
			}
			t.Log(out)
			l.rises(2, 52)
			l.settled2(2)
			l.hasFloors(2, l.named2())
			l.goesOver(x.at, "--cold")
			l.has(0)
		})
	}
}
