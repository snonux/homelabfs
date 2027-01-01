//go:build linux

package daemoncli

// The third node is given up beside an owner and a partner that stay, and comes back later (task hb5, docs/spec/Takeover/25-a-third-node-given-up.md):
// the lab of takeoverwhole_linux_test.go, where C is the lost node and the one command goes to A.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/transport"
)

// slowThird makes the network of the first launch of C slow, and cuts it off while the file mark is there.
func slowThird(mark string) func(*serveOptions) {
	return func(o *serveOptions) {
		next := 0 // they start in order
		o.network = func(_ Config, below transport.Network) transport.Network {
			if next++; next == 3 {
				return slowNet{cutNet{below, mark}}
			}
			return below
		}
	}
}

// losesC makes C the lost node, and A the place of the controller.
func (l *wholeLab) losesC() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.at, l.lost = 0, l.node(2)
}

// withoutC are the names of a command that gives C up under the authority of now.
func (l *wholeLab) withoutC(more ...string) []string {
	l.t.Helper()
	_, hash, ok := l.serves[0].node.Replication().InstalledAuthority()
	if !ok {
		l.t.Fatal("A runs under no authority")
	}
	return append([]string{"--volume", l.configs[0].VolumeID, "--lost-node", l.configs[2].NodeID, "--authority", hexHash(hash)}, more...)
}

// givesCUp is the one command at A, with what its status asks a person for.
func (l *wholeLab) givesCUp(more ...string) record.Hash {
	l.t.Helper()
	var attempt, said string
	l.p.await("the start of the attempt", func() bool {
		r, _, err := l.give(0, "takeover-start", l.withoutC(append(more, "--owner-stays")...)...)
		if now := fmt.Sprintf("%v %+v", err, r.Refused); err != nil && now != said {
			said = now
			l.t.Log(said)
		}
		for _, x := range r.Refused {
			if !strings.HasPrefix(x.Name, "WAITING(") {
				l.t.Fatalf("%+v", x)
			}
		}
		attempt = r.Attempt
		return err == nil
	})
	c := (*admin.TakeoverController)(nil)
	if len(more) == 0 {
		l.approves(l.waitsForAPerson(), attempt)
		c = l.isOver()
	} else { // C had several launches, and each wants an approval
		c = (&coldLab{wholeLab: l}).goesThroughIt(attempt)
	}
	if c.State != "FINISHED" || c.Attempt != attempt {
		l.t.Fatalf("%+v", c)
	}
	return l.authorityIs(0, 1)
}

// writesAtB waits until B takes writes, and makes n files there.
func (l *wholeLab) writesAtB(name string, n int) (names []string) {
	l.t.Helper()
	p := l.p
	p.await("the gate of B", func() bool { return l.serves[1].etcdGate.keeper.Status().State == etcdgate.Open })
	p.await("the first write", func() bool { return l.serves[0].node.Replication().FirstWriteWait() == nil })
	for i := range n {
		names = append(names, name+" "+itoa(i))
		p.await(names[i]+" at B", func() bool {
			_, err := p.call(1, clientRoot, createCommand(p.root(1), names[i]))
			if err != nil && !errors.Is(err, fsapi.Unavailable) && !errors.Is(err, fsapi.Exists) {
				l.t.Fatal(names[i], err)
			}
			return err == nil || errors.Is(err, fsapi.Exists)
		})
	}
	return names
}

func (l *wholeLab) hasAll(m int, names []string) {
	l.t.Helper()
	for _, name := range names {
		if _, err := l.p.call(m, clientRoot, fsapi.Command{Operation: fsapi.Lookup, Parent: l.p.root(m), Name: name, Unreferenced: true}); err != nil {
			l.t.Errorf("%s at daemon %d: %v", name, m, err)
		}
	}
}

// C is cut within a write of its own, or between two. The one command at A lets the volume go on with A and B, each in the launch that it had. Then C
// comes back and has everything, and A is lost: a takeover at C goes on with every file of each authority.
func TestAnOwnerGivesTheThirdNodeUp(t *testing.T) {
	for _, x := range []struct {
		name         string
		within, txns bool
	}{{"rest", false, false}, {"cut", true, false}, {"runs, rest", false, true}, {"runs, cut", true, true}} {
		t.Run(x.name, func(t *testing.T) {
			mark := filepath.Join(t.TempDir(), "cut")
			l := newWholeLabWith(t, func(m int, c *Config) {
				if x.txns {
					withTransactionsInstead(m, c)
				}
			}, slowThird(mark))
			l.p.write(1, 2)
			l.losesC()
			was := [2]record.Launch{launchOf(l.serves[0]), launchOf(l.serves[1])}
			files := []string{"of1", "of2"}
			if x.within {
				l.cutsWithAGrant(2, mark)
				l.stopOne(2)
				if _, err := l.p.call(1, clientRoot, createCommand(l.p.root(1), "refused")); err == nil {
					t.Fatal("B writes beside the slot of C")
				}
				if err := os.Remove(mark); err != nil {
					t.Fatal(err)
				}
			} else {
				l.stopOne(2)
				l.p.moves(1) // A and B go on without C
			}
			if got := planNamesOf(l.plan(0, l.withoutC()...).Blocks); len(got) != 0 {
				t.Errorf("the plan at A has %v", got)
			}
			if got := planNamesOf(l.plan(1, l.withoutC()...).Blocks); !slices.Contains(got, takeover.BlockLostNode) {
				t.Errorf("the plan at B has %v", got)
			}
			second := l.givesCUp()
			l.nowStops(0, 0, 1)
			l.p.ends()
			files = append(files, l.writesAtB("without C", 20)...)
			if now := [2]record.Launch{launchOf(l.serves[0]), launchOf(l.serves[1])}; now != was {
				t.Errorf("started again: %v, %v", was, now)
			}
			l.comesBackTo(2, second)
			files = append(files, l.writesAtB("with C back", 5)...)
			l.p.await("the copy of A at C", func() bool { return l.p.behind(0, 2) == 0 && l.p.behind(1, 2) == 0 })
			l.losesAThen(second, files)
		})
	}
}

// losesAThen has C take over from A, and reads every file there.
func (l *wholeLab) losesAThen(second record.Hash, files []string) {
	l.t.Helper()
	l.mu.Lock()
	l.at, l.lost = 2, l.node(0)
	stops := l.rig.Stops(l.node(2))
	l.mu.Unlock()
	l.stopOne(0)
	r, _, err := l.give(2, "takeover-start", "--volume", l.configs[0].VolumeID, "--lost-node", l.configs[0].NodeID, "--authority", hexHash(second))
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
	l.hasAll(2, append(files, "without A"))
	l.nowStops(1, 0, stops)
}
