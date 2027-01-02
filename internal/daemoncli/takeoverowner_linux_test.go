//go:build linux

package daemoncli

// A new partner beside an owner that stays (task n15, docs/spec/Takeover/23-a-new-partner.md): the lab of takeoverwhole_linux_test.go,
// where B is the lost node and the one command goes to A.

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// losesB makes B the lost node, and A the place of the controller.
func (l *wholeLab) losesB() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.at, l.lost = 0, l.node(1)
}

func (l *wholeLab) withoutB(more ...string) []string {
	return append([]string{"--volume", l.configs[0].VolumeID, "--lost-node", l.configs[1].NodeID, "--authority", hexHash(l.hash)}, more...)
}

func (l *wholeLab) ownerStays() string {
	l.t.Helper()
	r, warned, err := l.give(0, "takeover-start", l.withoutB("--owner-stays")...)
	if err != nil || r.Attempt == "" || r.Node != l.configs[0].NodeID {
		l.t.Fatalf("%+v, %v", r, err)
	}
	if !strings.Contains(warned, "daemons of A and of the node that is not lost") || strings.Contains(warned, "of B and of C") || !strings.Contains(warned, "A and the other node that stays read all their journals") {
		l.t.Fatal(warned)
	}
	return r.Attempt
}

// servesWithout waits until the pair of A and C serves, and reads at C every write that a client was told of.
func (l *wholeLab) servesWithout(name string) {
	l.t.Helper()
	p := l.p
	p.await("the pair READY", func() bool {
		return l.serves[0].node.Replication().Ready() == nil && l.serves[2].node.Replication().Ready() == nil
	})
	for _, m := range []int{0, 2} {
		p.await("the gate of daemon "+itoa(m), func() bool { return l.serves[m].etcdGate.keeper.Status().State == etcdgate.Open })
	}
	p.await("the first write", func() bool { return l.serves[0].node.Replication().FirstWriteWait() == nil })
	p.firstRead(2)
	file := p.must(2, createCommand(p.root(2), name)).Attr.Object
	for i := range 20 {
		p.must(2, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("write " + itoa(i))})
	}
	if got := p.reads(2, name); got != "write 19" {
		l.t.Errorf("the new file has %q", got)
	}
	if _, err := p.call(0, clientRoot, createCommand(p.root(0), "at A")); !errors.Is(err, fsapi.Unsupported) || strings.Contains(err.Error(), "ready") {
		l.t.Errorf("a client of the sequencer: %v", err)
	}
	x := &activated{surveying: &surveying{lead: &lead{controller: &controller{t: l.t, s: l.serveCluster}, p: p}}}
	x.kept()
}

// authorityIs has the pair, and says which one the daemons of it have.
func (l *wholeLab) authorityIs(sequencer, partner int) (second record.Hash) {
	l.t.Helper()
	for i, m := range []int{sequencer, partner} {
		a := l.p.factsOf(m, m).Authority
		_, hash, ok := l.serves[m].node.Replication().InstalledAuthority()
		if !ok || a.Sequencer != launchOf(l.serves[sequencer]) || a.OwnerPartner != launchOf(l.serves[partner]) || hashOfAuthority(l.t, a) != hash || (i > 0 && hash != second) {
			l.t.Fatalf("daemon %d: %v, %+v", m, ok, a)
		}
		second = hash
	}
	return second
}

// B is lost under writes. The one command at A, and the approval that its status asks for, make C the partner: A is the sequencer in
// the launch that it always had, and the client of C goes on. Nothing that a client was told of is lost.
func TestAnOwnerThatStaysGetsANewPartner(t *testing.T) {
	l := newWholeLab(t)
	l.losesB()
	was := launchOf(l.serves[0])
	l.stopOne(1)
	l.p.moves(2) // A and C go on without B, until the attempt closes the volume
	for _, m := range []int{0, 2} {
		want := []string{}
		if m == 2 {
			want = []string{takeover.BlockLostNode, takeover.BlockPartner} // it is the plan of a takeover there, for which B would have to live
		}
		if got := planNamesOf(l.plan(m, l.withoutB()...).Blocks); !slices.Equal(got, want) {
			t.Errorf("the plan of daemon %d has %v, want %v", m, got, want)
		}
	}
	attempt := l.ownerStays()
	want := l.waitsForAPerson()
	if n := l.rig.Stops(l.node(1)); n != 0 {
		t.Fatalf("the guest of B was stopped %d times without an approval", n)
	}
	l.approves(want, attempt)
	c := l.isOver()
	if c.State != "FINISHED" || c.Attempt != attempt || c.Approval != nil || len(c.Stopped) != 0 {
		t.Fatalf("%+v", c)
	}
	l.nowStops(0, 1, 0)
	l.p.ends()
	l.servesWithout("new")
	l.authorityIs(0, 2)
	if now := launchOf(l.serves[0]); now != was {
		t.Errorf("A was started again: %v, %v", was, now)
	}
}

// comesBackTo starts the guest of node m again, with a copy of its disk, and brings it what takeover-base wrote at A. It is back once it has
// every frame of the pair.
func (l *wholeLab) comesBackTo(m int, hash record.Hash) {
	l.t.Helper()
	l.comesBackFrom(0, m, hash)
	for _, of := range []int{0, 3 - m} {
		l.p.await("the copy of daemon "+itoa(of)+" at "+itoa(m), func() bool { return l.p.behind(of, m) == 0 })
	}
}

// comesBackFrom is comesBackTo with the base of node from, up to the successor at node m.
func (l *wholeLab) comesBackFrom(from, m int, hash record.Hash) {
	l.t.Helper()
	r, _, err := l.give(from, "takeover-base", "--volume", l.configs[from].VolumeID)
	if err != nil || len(r.Files) != 2 {
		l.t.Fatalf("%+v, %v", r, err)
	}
	l.p.ontoCopy(m)
	for _, name := range r.Files {
		raw, err := os.ReadFile(name)
		to := filepath.Join(filepath.Dir(l.configs[m].AllOriginAuthority), filepath.Base(name))
		if err = errors.Join(err, os.WriteFile(to, raw, 0o600)); err != nil {
			l.t.Fatal(err)
		}
	}
	l.startsUnder(m, hash)
}

// startsUnder starts the guest of node m again, and its daemon, until it has every frame of the pair under the authority hash.
func (l *wholeLab) startsUnder(m int, hash record.Hash) {
	l.t.Helper()
	l.mu.Lock()
	l.rig.Boot(l.node(m), byte(60+m+3*len(l.p.lives[m])), true) // a number of its own for each start
	l.mu.Unlock()
	l.boots(m, l.configs[m].AllOriginTakeoverGuestLaunch)
	l.p.starts(m)
	l.p.await("node "+itoa(m)+" under the successor", func() bool {
		_, has, ok := l.serves[m].node.Replication().InstalledAuthority()
		return ok && has == hash
	})
}

// A stays the owner three times: when B is lost, when C is, which is its partner by then, and when C is lost once more as the third node. Then A is lost too, and an
// ordinary takeover goes on from there. Every file of every authority is there at the end.
func TestAnOwnerStaysThreeTimesAndIsLostThen(t *testing.T) {
	l := newWholeLab(t)
	p := l.p
	was := launchOf(l.serves[0])
	files := []string{"of1", "of2"}
	for i, lost := range []int{1, 2, 2} { // the last one is no partner any more
		stays := 3 - lost
		l.mu.Lock()
		l.at, l.lost = 0, l.node(lost)
		l.mu.Unlock()
		_, hash, _ := l.serves[0].node.Replication().InstalledAuthority()
		l.stopOne(lost)
		r, _, err := l.give(0, "takeover-start", "--volume", l.configs[0].VolumeID, "--lost-node", l.configs[lost].NodeID, "--authority", hexHash(hash), "--owner-stays")
		if err != nil || r.Attempt == "" {
			t.Fatalf("%+v, %v", r, err)
		}
		l.approves(l.waitsForAPerson(), r.Attempt)
		if c := l.isOver(); c.State != "FINISHED" {
			t.Fatalf("%+v", c)
		}
		p.ends()
		second := l.authorityIs(0, stays)
		p.await("the first write", func() bool { return l.serves[0].node.Replication().FirstWriteWait() == nil })
		files = append(files, "round "+itoa(i))
		p.await("a write at daemon "+itoa(stays), func() bool {
			_, err := p.call(stays, clientRoot, createCommand(p.root(stays), files[len(files)-1]))
			return err == nil || errors.Is(err, fsapi.Exists)
		})
		l.comesBackTo(lost, second)
		files = append(files, "back "+itoa(i))
		p.must(stays, createCommand(p.root(stays), files[len(files)-1]))
	}
	if now := launchOf(l.serves[0]); now != was {
		t.Fatalf("A was started again: %v, %v", was, now)
	}
	_, hash, _ := l.serves[0].node.Replication().InstalledAuthority()
	for _, of := range []int{0, 1} {
		p.await("the copy of daemon "+itoa(of)+" at C", func() bool { return p.behind(of, 2) == 0 })
	}
	l.mu.Lock()
	l.at, l.lost = 2, l.node(0)
	l.mu.Unlock()
	l.stopOne(0)
	r, _, err := l.give(2, "takeover-start", "--volume", l.configs[0].VolumeID, "--lost-node", l.configs[0].NodeID, "--authority", hexHash(hash))
	if err != nil || r.Attempt == "" {
		t.Fatalf("%+v, %v", r, err)
	}
	l.approves(l.waitsForAPerson(), r.Attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	l.authorityIs(1, 2)
	p.await("a write at C", func() bool {
		_, err := p.call(2, clientRoot, createCommand(p.root(2), "without A"))
		return err == nil || errors.Is(err, fsapi.Exists)
	})
	for _, name := range append(files, "without A") {
		if _, err := p.call(2, clientRoot, fsapi.Command{Operation: fsapi.Lookup, Parent: p.root(2), Name: name, Unreferenced: true}); err != nil {
			t.Errorf("%s at C: %v", name, err)
		}
	}
	l.nowStops(1, 1, 2)
}

// What --owner-stays does not allow is refused before anything is written.
func TestWhatAnOwnerThatStaysRefuses(t *testing.T) {
	l := newWholeLab(t)
	l.losesB()
	l.stopOne(1)
	owner := func(lost int, more ...string) []string {
		return append([]string{"--volume", l.configs[0].VolumeID, "--lost-node", l.configs[lost].NodeID, "--authority", hexHash(l.hash), "--owner-stays"}, more...)
	}
	for what, c := range map[string]struct {
		m    int
		args []string
		want string
	}{
		"C is not the place":        {2, owner(1), takeover.BlockNotOnA},
		"nobody knows that node":    {0, slices.Concat(owner(1)[:3], []string{uuidN(99).String()}, owner(1)[4:]), takeover.BlockLostNotB},
		"A cannot be lost and stay": {0, owner(0), takeover.BlockLostNotB},
		"without the flag":          {0, l.withoutB(), takeover.BlockLostNode},
	} {
		if r, _, err := l.give(c.m, "takeover-start", c.args...); !errors.Is(err, errTakeoverRefused) || r.Attempt != "" || !slices.Contains(planNamesOf(r.Refused), c.want) {
			t.Errorf("%s: %+v, %v", what, r, err)
		}
	}
	if r, _, err := l.give(0, "takeover-start", owner(1, "--cold")...); err == nil || r.Attempt != "" {
		t.Errorf("a cold start with an owner that stays: %+v, %v", r, err)
	}
	if got := l.reserved(0); got != "" {
		t.Errorf("an attempt is reserved: %s", got)
	}
}

// ownerStaysOnce gives the command at A until nothing stands in its way that passes by itself.
func (l *wholeLab) ownerStaysOnce(more ...string) (attempt string) {
	l.t.Helper()
	l.p.await("the start of the attempt", func() bool {
		r, _, err := l.give(0, "takeover-start", l.withoutB(append([]string{"--owner-stays"}, more...)...)...)
		for _, x := range r.Refused {
			if !strings.HasPrefix(x.Name, "WAITING(") {
				l.t.Fatalf("%+v", x)
			}
		}
		attempt = r.Attempt
		return err == nil
	})
	return attempt
}

// B still runs when the command is given, and has a client that writes. It ends only once the broker stops its guest.
func TestAnOwnerStaysWhileItsPartnerRuns(t *testing.T) {
	l := newWholeLab(t)
	l.losesB()
	attempt := l.ownerStaysOnce()
	want := l.waitsForAPerson()
	l.stopOne(1)
	l.approves(want, attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	l.nowStops(0, 1, 0)
	l.p.ends()
	l.servesWithout("new")
	l.authorityIs(0, 2)
}

// C is started again while the attempt waits for a person. The attempt cannot go on, and the next one takes the new launch of C.
func TestAnOwnerStaysWithACThatWasStartedAgain(t *testing.T) {
	l := &coldLab{wholeLab: newWholeLab(t)}
	l.losesB()
	l.goesDown(1)
	first := l.ownerStaysOnce("--stops-recorded")
	l.goesDown(2)
	l.p.ends()
	l.rises(2, 42)
	l.joined2(2)
	second := l.ownerStaysOnce("--stops-recorded", "--supersede", first)
	if c := l.goesThroughIt(second); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	l.servesWithout("new")
	l.authorityIs(0, 2)
}

// A is lost too while it replaces B. Nobody serves until B's node is back, and then a cold start at C goes on from there.
func TestAnOwnerThatStayedIsLostMeanwhile(t *testing.T) {
	l := &coldLab{wholeLab: newWholeLab(t)}
	l.root = l.p.root(2)
	l.losesB()
	l.goesDown(1)
	first := l.ownerStaysOnce("--stops-recorded")
	l.comesTo(0, "the closing of the volume", func(c *admin.TakeoverController) bool { return c.Step > "S0" || c.Step == "C3" || c.Step == "C4" })
	l.goesDown(0)
	l.p.ends()
	l.mu.Lock()
	l.at, l.lost = 2, l.node(0)
	l.mu.Unlock()
	l.rises(1, 41)
	l.staysOut(1)
	second := l.cold(2, "--supersede", first, "--node-gone", l.configs[0].NodeID)
	if c := l.goesThroughIt(second); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	l.servesAgain()
}

// staysOut waits until a daemon that came back was told that its launch gets no right under the old authority any more.
func (l *coldLab) staysOut(m int) {
	l.t.Helper()
	l.p.await("the refusal of the join record of daemon "+itoa(m), func() bool {
		return slices.ContainsFunc(l.p.factsOf(m, m).Blocks, func(b takeover.Line) bool { return b.Name == takeover.BlockJoinsClosed })
	})
}

// The guest of B comes back by itself behind the broker's stop, with the attempt between C4 and V1. It gets no right under the old authority,
// and the attempt goes on without another stop.
func TestALostPartnerComesBackTooEarly(t *testing.T) {
	l := &coldLab{wholeLab: newWholeLab(t)}
	l.losesB()
	l.goesDown(1)
	attempt := l.ownerStaysOnce("--stops-recorded")
	l.approves(l.waitsForAPerson(), attempt)
	back := false
	l.p.await("the end of the attempt", func() bool {
		c := l.controller(0)
		if !back && c.Step >= "S1" && c.Step[0] == 'S' {
			back = true
			l.rises(1, 41)
			l.staysOut(1)
		}
		return c.Over && !c.Runs
	})
	if c := l.controller(0); !back || c.State != "FINISHED" || c.Attempt != attempt {
		t.Fatalf("B came back %v: %+v", back, c)
	}
	l.p.ends()
	l.servesWithout("new")
	l.authorityIs(0, 2)
}

// The snapshot barrier does not stand in the way.
func TestAnOwnerStaysBesideTheBarrier(t *testing.T) {
	besideTheBarrier(t)
	l := newWholeLab(t)
	l.losesB()
	l.stopOne(1)
	attempt := l.ownerStays()
	l.approves(l.waitsForAPerson(), attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	l.p.ends()
	l.servesWithout("new")
}

// A mount at C goes on over the change: no call gets an error, and what its clients and one of A were told is there.
func TestAMountGoesOnWhileAnOwnerStays(t *testing.T) {
	l := newMountLab(t, true, &atomic.Bool{}, &atomic.Bool{})
	l.losesB()
	ofA, one, kept := l.mountAt(0, "a"), l.mountAt(2, "one"), l.mountAt(2, "kept")
	file := kept.makes("kept", "of before")
	stop, stopA := make(chan struct{}), make(chan struct{})
	var clients, clientA sync.WaitGroup
	clients.Go(func() { one.changes(stop) })
	clientA.Go(func() { ofA.changes(stopA) })
	l.p.await("changes of both clients", func() bool { return ofA.count() > 2 && one.count() > 2 })
	close(stopA) // the export of A only relays to C, and ends with the session of the old authority, as over every takeover
	clientA.Wait()
	l.stopOne(1)
	attempt := l.ownerStays()
	l.approves(l.waitsForAPerson(), attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	before := one.count()
	l.p.await("changes behind it", func() bool {
		if one.t.Failed() {
			t.FailNow()
		}
		return one.count() > before+3
	})
	close(stop)
	clients.Wait()
	kept.dialsAgain()
	for _, c := range []*mountClient{ofA, one} {
		kept.has(c.files)
	}
	if one.unknown+one.untrue != 0 {
		t.Errorf("%d calls of the client got an error, %d a wrong answer", one.unknown, one.untrue)
	}
	if got := string(kept.rpc.read(t, file, 0, 4096)); got != "of before" {
		t.Errorf("the handle of before reads %q", got)
	}
}
