//go:build linux

package daemoncli

// A takeover gives the copy of the node that it gives up to the fourth one (docs/design/Fourth-node.md, slice 6): the lab of
// takeoverwhole_linux_test.go.

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

func (l *rv5) n(m int) string { return l.configs[m].NodeID }

// copiesAre checks which nodes have a copy by the authority of now at node m.
func (l *rv5) copiesAre(m int, want ...int) {
	l.t.Helper()
	var ids []record.UUID
	for _, i := range want {
		ids = append(ids, l.node(i))
	}
	if a := l.p.factsOf(m, m).Authority; !slices.Equal(a.Volumes[0].Replicas, sortedIDs(ids...)) {
		l.t.Fatalf("the copies by the authority at daemon %d: %+v, want %v", m, a.Volumes[0].Replicas, want)
	}
}

// whole waits until node m has all frames of the nodes of.
func (l *rv5) whole(m int, of ...int) {
	l.t.Helper()
	for _, o := range of {
		l.p.await("the copy of daemon "+itoa(o)+" at "+itoa(m), func() bool { return l.p.behind(o, m) == 0 })
	}
}

// readsAt wants the last of n writes in each file at node m.
func (l *rv5) readsAt(m int, files map[string]int) {
	l.t.Helper()
	for name, n := range files {
		if got := l.p.reads(m, name); got != "write "+itoa(n-1) {
			l.t.Errorf("%s at daemon %d has %q, want write %d", name, m, got, n-1)
		}
	}
}

// losing is the plan of a takeover that loses node lost.
func (l *rv5) losing(lost int, hash record.Hash) []string {
	return []string{"--volume", l.configs[0].VolumeID, "--lost-node", l.n(lost), "--authority", hexHash(hash)}
}

// onEmptyDisk starts the guest of node m, which a takeover stopped, on a new disk with what node from gives.
func (l *rv5) onEmptyDisk(m, from int, hash record.Hash) {
	l.t.Helper()
	l.losesDisk(m)
	r, _, err := l.give(from, "takeover-base", "--volume", l.configs[from].VolumeID, "--new-disk")
	if err != nil {
		l.t.Fatal(err)
	}
	l.bringsNewDisk(from, m, len(r.Files))
	l.p.ontoCopy(m)
	l.startsUnder(m, hash)
}

// C and D are lost at once, and the last writes of D were on the disk of C alone and in the memory of A. A stays and gives C up: each of them is there.
// Both come back, D serves, and then A is lost.
func TestCGivenUpBesideD(t *testing.T) {
	ofFour(t)
	w, mark := fourthCutFrom(t, 1)
	l := rv5Of(w)
	p := l.p
	l.secondDisk()
	p.write(1, 2, 3)
	if err := os.WriteFile(mark, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	p.await("the end of the session of D and B", func() bool { return !l.serves[3].node.Replication().SessionReady(l.session(3, 1)) })
	for range 3 {
		p.moves(3)
	}
	l.writesAt(3, "at C alone", 5)
	l.stopOne(2)
	l.stopOne(3)
	l.takes(0, 2, l.hash, "--owner-stays")
	p.ends()
	l.nowStops(0, 0, 1, 1)
	second := l.authorityIs(0, 1)
	l.copiesAre(0, 0, 1, 2)
	l.firstWrite(0)
	l.writesAt(1, "two", 20)
	l.readsAt(1, map[string]int{"at C alone": 5})
	if err := os.Remove(mark); err != nil {
		t.Fatal(err)
	}
	l.comesBackFrom(0, 2, second)
	l.comesBackFrom(0, 3, second)
	l.writesAt(3, "of D", 90)
	l.whole(2, 0, 1)
	l.stopOne(0)
	l.takes(2, 0, second)
	l.firstWrite(1)
	l.writesAt(2, "three", 5)
	l.readsAt(2, map[string]int{"at C alone": 5, "two": 20, "of D": 90})
}

// All four live. The copy of C moves to D, and A and B stay. C comes back without a copy and serves its clients, and D has all files. Then A is lost, and
// then B: D is the partner first and the sequencer then, which the policy in etcd never heard of as a node with a copy.
func TestACopyMovesToD(t *testing.T) {
	ofFour(t)
	l := rv5Of(newWholeLabWith(t, nil))
	p := l.p
	l.secondDisk()
	p.write(1, 2, 3)
	l.writesAt(3, "of D", 70)
	l.stopOne(2)
	l.takes(0, 2, l.hash, "--owner-stays", "--copy-to", l.d())
	p.ends()
	l.stopOne(3) // its guest was stopped for that
	l.nowStops(0, 0, 1, 1)
	second := l.authorityIs(0, 1)
	l.copiesAre(0, 0, 1, 3)
	l.firstWrite(0)
	l.writesAt(1, "two", 20)
	l.comesBackFrom(0, 3, second)
	l.whole(3, 0, 1)
	if _, err := p.call(3, clientRoot, createCommand(p.root(1), "at D")); !errors.Is(err, fsapi.Unsupported) {
		t.Errorf("a client of D, which keeps copies now: %v", err)
	}
	l.comesBackFrom(1, 2, second)
	l.writesAt(2, "of C", 90)
	l.whole(3, 2)
	l.hasFloors(3, l.losing(0, second))
	l.stopOne(0)
	l.stopOne(2) // its last writes are on D or B
	l.takes(3, 0, second)
	third := l.authorityIs(1, 3)
	l.copiesAre(3, 0, 1, 3)
	l.firstWrite(1)
	l.writesAt(3, "three", 20)
	l.readsAt(3, map[string]int{"of D": 70, "two": 20, "of C": 90})
	l.comesBackFrom(1, 0, third)
	l.comesBackFrom(1, 2, third)
	l.writesAt(2, "C again", 5)
	l.whole(0, 1, 3, 2)
	l.stopOne(1)
	l.takes(0, 1, third)
	l.authorityIs(3, 0)
	l.firstWrite(3)
	l.writesAt(0, "four", 5)
	l.readsAt(0, map[string]int{"of D": 70, "two": 20, "of C": 90, "three": 20, "C again": 5})
}

// The machine of A is gone for good. One takeover takes D in and gives it the copy of A. Nobody hears of A again: D comes for the first time in its
// life, gets all files, and the next takeover, which loses B, needs nothing else.
func TestDComesInThePlaceOfA(t *testing.T) {
	l := newRv5(t)
	p := l.p
	l.writesAt(2, "one", 20)
	l.stopOne(0)
	l.takes(2, 0, l.hash, "--admit", l.d(), "--copy-to", l.d())
	p.ends()
	l.nowStops(1, 0, 0, 0)
	second := l.authorityIs(1, 2)
	l.copiesAre(1, 1, 2, 3)
	l.admittedAre(1, 0, 1, 2, 3)
	l.firstWrite(1)
	l.writesAt(2, "two", 100)
	l.comesIn(2)
	l.whole(3, 1, 2)
	l.hasFloors(3, l.losing(1, second))
	l.stopOne(1)
	l.takes(3, 1, second)
	third := l.authorityIs(2, 3)
	l.copiesAre(3, 1, 2, 3)
	l.firstWrite(2)
	l.writesAt(3, "three", 20)
	l.readsAt(3, map[string]int{"one": 20, "two": 100})
	l.onEmptyDisk(0, 3, third) // a new machine with the ID of A: it is the one without a copy now, and serves
	l.writesAt(0, "of A", 20)
	l.readsAt(0, map[string]int{"three": 20})
}

// The node that got the copy never comes, or its disk dies. The copy moves back to C, on an empty disk.
func TestTheCopyMovesBack(t *testing.T) {
	ofFour(t)
	l := rv5Of(newWholeLabWith(t, nil))
	p := l.p
	l.secondDisk()
	p.write(1, 2, 3)
	l.stopOne(2)
	l.takes(0, 2, l.hash, "--owner-stays", "--copy-to", l.d())
	p.ends()
	l.stopOne(3) // its guest was stopped for that
	second := l.authorityIs(0, 1)
	l.firstWrite(0)
	l.writesAt(1, "two", 20)
	l.comesBackFrom(0, 3, second) // it joins, or no broker could say that it is over
	l.stopOne(3)
	l.writesAt(1, "without D", 20)
	l.takes(0, 3, second, "--owner-stays", "--copy-to", l.n(2))
	third := l.authorityIs(0, 1)
	l.copiesAre(0, 0, 1, 2)
	l.firstWrite(0)
	l.onEmptyDisk(2, 1, third)
	l.whole(2, 0, 1)
	l.comesBackFrom(1, 3, third)
	l.writesAt(3, "of D", 20)
	l.hasFloors(2, l.losing(0, third))
	l.whole(2, 3)
	l.stopOne(0)
	l.takes(2, 0, third)
	l.authorityIs(1, 2)
	l.firstWrite(1)
	l.writesAt(2, "last", 5)
	l.readsAt(2, map[string]int{"two": 20, "without D": 20, "of D": 20})
}

// Each of these is refused before anything is written.
func TestWhoGetsNoCopy(t *testing.T) {
	ofThreeAndAPlace(t)
	l := rv5Of(prepared(t))
	l.stopOne(0)
	for what, more := range map[string][]string{
		"C has one":                     {"--copy-to", l.n(2)},
		"the lost node itself":          {"--copy-to", l.n(0)},
		"D is not in":                   {"--copy-to", l.d()},
		"another one than is taken in":  {"--admit", l.d(), "--copy-to", uuidN(99).String()},
		"one that no cluster knows":     {"--copy-to", uuidN(99).String()},
		"B has one, and D is taken in ": {"--admit", l.d(), "--copy-to", l.n(1)},
	} {
		if r, _, err := l.give(2, "takeover-start", append(l.losing(0, l.hash), more...)...); !errors.Is(err, errTakeoverRefused) || r.Attempt != "" || !slices.Equal(planNamesOf(r.Refused), []string{takeover.BlockCopyTo}) {
			t.Errorf("%s: %+v, %v", what, r, err)
		}
	}
	if got := l.reserved(2); got != "" {
		t.Errorf("an attempt is reserved: %s", got)
	}
	l.p.ends()
}

// noCopy says whether the authority at the node of the command has node without a copy: a takeover stops that one too.
func (l *wholeLab) noCopy(node string) bool {
	return slices.ContainsFunc(survey.NoCopy(l.p.factsOf(l.at, l.at).Authority), func(n record.UUID) bool { return n.String() == node })
}

// Clients have a mount at B, C and D when the copy of C moves to D. B goes on. C serves its clients again behind it, with their handles, as the node
// without a copy. D keeps copies, its export stays closed, and it says why.
func TestAMountWhenTheCopyMoves(t *testing.T) {
	m := newFourMounts(t, true)
	l := rv5Of(m.wholeLab)
	p := l.p
	atB, atC, atD := l.mountAt(1, "b"), l.mountAt(2, "c"), l.mountAt(3, "d")
	file := atC.makes("kept", "of before")
	m.writes("changes of all", more(3, atB, atC, atD), atB, atC, atD)
	l.stopOne(2)
	l.takes(0, 2, l.hash, "--owner-stays", "--copy-to", l.d())
	l.stopOne(3)
	second := l.authorityIs(0, 1)
	m.writes("changes at B behind the move", more(3, atB), atB)
	l.comesBackFrom(0, 3, second)
	m.awaitSays(3, labBehind)
	l.comesBackFrom(1, 2, second)
	atC.hard = l.configs[2].AllOriginNFSLabListen
	atC.connects()
	if got := string(atC.rpc.read(t, file, 0, 4096)); got != "of before" {
		t.Errorf("the handle of before the move reads %q", got)
	}
	m.writes("changes at B and C", more(3, atB, atC), atB, atC)
	if state, why := m.says(2); state != "SERVING" {
		t.Errorf("C says %s, %s", state, why)
	}
	m.awaitSays(3, labBehind)
	for _, c := range []*mountClient{atB, atC, atD} {
		atC.has(c.files)
	}
	for who, log := range map[string]string{"C": l.logs[2].String(), "D": l.logs[3].String()} { // the file of the first authority said it the other way round
		none, keeps := strings.LastIndex(log, "this node, D, which keeps no copy"), strings.LastIndex(log, "It keeps copies, and its export stays closed")
		if (none > keeps) != (who == "C") {
			t.Errorf("the last word of %s about its copy: at %d that it has none, at %d that it has one", who, none, keeps)
		}
	}
	l.whole(3, 0, 1, 2)
	p.ends()
}
