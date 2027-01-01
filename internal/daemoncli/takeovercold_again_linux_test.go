//go:build linux

package daemoncli

// A cold start behind a takeover (task ad5, T15): the launches that the successor names are over.

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// coldAgain is a volume that C took over with B. A is back, and keeps copies.
type coldAgain struct {
	*coldLab
	second record.Hash
	from   int      // the node of its sequencer, which is the next one to be lost
	to     int      // and of its partner
	names  []string // each file that a client was told of
}

func newColdAgain(t *testing.T) *coldAgain {
	t.Helper()
	l := &coldAgain{from: 1, to: 2, coldLab: newColdLab(t)}
	second, copied := l.comesBack()
	for _, name := range copied {
		l.brings(name)
	}
	l.second, l.names = second, []string{"of1", "of2", "of the second authority", "with A back"}
	l.p.startsOnCopy(0)
	l.p.await("A under the successor", func() bool { return l.follows(second) })
	l.p.must(2, createCommand(l.root, "with A back"))
	l.lost = l.node(1)
	l.copied()
	return l
}

// copied waits until each node has the journals of the others.
func (l *coldAgain) copied() {
	l.t.Helper()
	for m := range 3 {
		for to := range 3 {
			if m != to {
				l.p.await("a copy at "+itoa(to)+" of the journal of "+itoa(m), func() bool { return l.p.behind(m, to) == 0 })
			}
		}
	}
}

func (l *coldAgain) named2() []string {
	return []string{"--volume", l.configs[0].VolumeID, "--lost-node", l.configs[l.from].NodeID, "--authority", hexHash(l.second)}
}

// ends stops the daemon of node m, and the broker records the stop of its guest under the successor.
func (l *coldAgain) endsHere(m int) {
	l.t.Helper()
	l.stopOne(m)
	got, err := l.p.ctl.GetGrant(l.t.Context(), uuidN(7))
	if err != nil {
		l.t.Fatal(err)
	}
	h := got.Grant.History
	members := []record.UUID{l.node(0), l.node(1), l.node(2)}
	slices.SortFunc(members, func(a, b record.UUID) int { return slices.Compare(a[:], b[:]) })
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rig.Fence(l.node(m), record.Authority{Volume: uuidN(7), Generation: h.Generation, Configuration: h.Configuration, Epoch: h.Epoch, Owner: l.node(l.from), Partner: l.node(l.to),
		Members: members, CoordinatorTerm: h.CoordinatorTerm, OwnerIncarnation: uuidN(91), PartnerIncarnation: uuidN(92)})
}

// settled2: every one of these nodes is under the successor again, and serves nothing.
func (l *coldAgain) settled2(nodes ...int) {
	l.t.Helper()
	for _, m := range nodes {
		l.p.await("daemon "+itoa(m)+" under the successor", func() bool {
			_, has, ok := l.serves[m].node.Replication().InstalledAuthority()
			return ok && has == l.second
		})
	}
	l.noneServes(nodes...)
}

// goesOver gives the command at node m and approves what the attempt asks for, up to its end.
func (l *coldAgain) goesOver(m int, more ...string) {
	l.t.Helper()
	l.leads(m)
	attempt, told := "", ""
	l.p.await("the start of the attempt", func() bool {
		r, _, err := l.give(m, "takeover-start", append(l.named2(), more...)...)
		if now := fmt.Sprintf("%+v, %v", r.Refused, err); err != nil && now != told {
			l.t.Log(now)
			told = now
		}
		if err != nil {
			time.Sleep(50 * time.Millisecond) // each try is in the audit, which is not endless
		}
		attempt = r.Attempt
		return err == nil
	})
	if c := l.goesThroughIt(attempt); c.State != "FINISHED" {
		l.t.Fatalf("%+v", c)
	}
}

// has: node m takes the calls of clients, and has every file.
func (l *coldAgain) has(m int) {
	l.t.Helper()
	l.p.await("the gate of daemon "+itoa(m), func() bool { return l.serves[m].etcdGate.keeper.Status().State == etcdgate.Open })
	l.p.await("a write at daemon "+itoa(m), func() bool {
		_, err := l.p.call(m, clientRoot, createCommand(l.root, "behind the cold start"))
		return err == nil
	})
	for _, name := range append(l.names, "behind the cold start") {
		if _, err := l.p.call(m, clientRoot, fsapi.Command{Operation: fsapi.Lookup, Parent: l.root, Name: name, Unreferenced: true}); err != nil {
			l.t.Errorf("%s: %v", name, err)
		}
	}
}

// Nodes go down behind a takeover, and start again. B's node was the sequencer, so C's node and A's are the next pair: with the C that the
// successor names it is the next takeover as ever, and with a later one it is a cold start. Either of the two can lead it.
func TestAColdStartOfASuccessor(t *testing.T) {
	for _, x := range []struct {
		name string
		down []int
		at   int
		args []string
	}{
		{"all-at-C", []int{0, 1, 2}, 2, []string{"--cold"}},
		{"all-at-A", []int{2, 1, 0}, 0, []string{"--cold"}},
		{"C-at-C", []int{2}, 2, []string{"--cold"}},
		{"BC-at-A", []int{1, 2}, 0, []string{"--cold"}},
		{"B-at-A", []int{1}, 0, []string{"--stops-recorded"}},
	} {
		t.Run(x.name, func(t *testing.T) {
			l := newColdAgain(t)
			for _, m := range x.down {
				l.endsHere(m)
			}
			for i, m := range x.down {
				l.rises(m, byte(50+i))
			}
			l.settled2(x.down...)
			l.p.refusesAll(1, "replication not READY", x.down...) // no node vouches for a disk that nothing serves
			if x.args[0] == "--cold" {
				told := ""
				l.p.await("the refusal of a start that is not said to be a cold one", func() bool {
					r, _, _ := l.give(x.at, "takeover-start", l.named2()...)
					if now := fmt.Sprintf("%+v", r.Refused); now != told {
						l.t.Log(now)
						told = now
					}
					return slices.ContainsFunc(r.Refused, func(b admin.PlanLine) bool {
						return b.Name == takeover.BlockOtherLaunch || b.Name == takeover.BlockOwnLaunch
					})
				})
			}
			l.goesOver(x.at, x.args...)
			l.has(0)
			l.p.showsAll(2, 0, "shown by both", 0)
		})
	}
}

// A was away since the first takeover, and B and C go down. C has the base on its disk, and gives it to the A that comes back now. No copy of
// any journal of this epoch is at A, and none of A's is at C.
func TestAColdStartWithAnAThatWasAway(t *testing.T) {
	l := &coldAgain{from: 1, to: 2, coldLab: newColdLab(t), names: []string{"of1", "of2", "of the second authority"}}
	l.second, _ = l.comesBack()
	l.lost = l.node(1)
	l.endsHere(1)
	l.endsHere(2)
	l.rises(1, 51)
	l.rises(2, 52)
	l.settled2(1, 2)
	l.p.refusesAll(1, "replication not READY", 1, 2)
	r, _, err := l.give(2, "takeover-base", "--volume", l.configs[2].VolumeID)
	if err != nil || len(r.Files) != 2 {
		t.Fatalf("%+v, %v", r, err)
	}
	for _, name := range r.Files {
		l.brings(name)
	}
	l.startsHere(0)
	l.settled2(0)
	l.goesOver(2, "--cold")
	l.has(0)
}

// A comes back behind a cold start like any lost A, and then B is lost. The next takeover ends, though C was started twice before it got
// this authority: of the first of the two launches only the authority before knows the end.
func TestATakeoverBehindAColdStart(t *testing.T) {
	l := &coldAgain{from: 1, to: 2, coldLab: newColdLab(t), names: []string{"of1", "of2"}}
	for m := range 3 {
		l.goesDown(m)
	}
	l.p.ends()
	l.rises(1, 41)
	l.rises(2, 42)
	l.settled(1, 2)
	l.leads(2)
	if c := l.goesThroughIt(l.cold(2)); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	l.servesAgain()
	_, l.second, _ = l.serves[2].node.Replication().InstalledAuthority()
	r, _, err := l.give(2, "takeover-base", "--volume", l.configs[2].VolumeID)
	if err != nil || len(r.Files) != 2 {
		t.Fatalf("%+v, %v", r, err)
	}
	for _, name := range r.Files {
		l.brings(name)
	}
	l.rises(0, 50)
	l.settled2(0)
	l.copied()
	l.lost = l.node(1)
	l.endsHere(1)
	l.goesOver(0)
	l.has(0)
}
