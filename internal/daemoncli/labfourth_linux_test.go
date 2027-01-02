//go:build linux

package daemoncli

// The lab mount at a fourth node, which keeps no copy (docs/design/Fourth-node.md, slice 4).

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
)

// newFourMounts is four daemons with an export. partner: B has one too.
func newFourMounts(t *testing.T, partner bool) *partnerLab {
	t.Helper()
	ofFour(t)
	l := &partnerLab{}
	do := l.steps()
	do.set = func(_ int, c *Config) { c.AllOriginNFSLabPartner = partner }
	l.wholeLab = newMountLabWith(t, true, &atomic.Bool{}, &atomic.Bool{}, do)
	return l
}

func (l *partnerLab) awaitSays(m int, state labState) {
	l.t.Helper()
	l.p.await(nameOf(m)+" says: "+labWaits[state], func() bool {
		r, err := admin.Call(l.t.Context(), statusSocket(l.configs[m]), admin.Request{Version: 1, Operation: "status"})
		return err == nil && r.Status != nil && len(r.Status.Volumes) == 1 && r.Status.Volumes[0].State == "BLOCKED" && r.Status.Volumes[0].WaitReason == labWaits[state]
	})
}

// Clients at all four nodes write beside each other, and each sees what the others did. No call of A's clients goes to D. Without C, and then without
// D, the others go on.
func TestFourMounts(t *testing.T) {
	l := newFourMounts(t, true)
	all := []*mountClient{l.mountAt(0, "a"), l.mountAt(1, "b"), l.mountAt(2, "c"), l.mountAt(3, "d")}
	l.writes("changes of all clients", more(3, all...), all...)
	for _, c := range all {
		for _, at := range all {
			at.has(c.files)
		}
	}
	l.bindsTo(2)
	l.stopOne(2)
	left := []*mountClient{all[0], all[1], all[3]}
	l.writes("changes without C", more(3, left...), left...)
	if l.goesTo() != 1 {
		t.Errorf("the calls of A's clients go to daemon %d", l.goesTo())
	}
	for _, c := range left {
		left[2].has(c.files)
	}
	for _, m := range []int{0, 1, 3} {
		if state, why := l.says(m); state != "SERVING" {
			t.Errorf("daemon %d says %s, %s", m, state, why)
		}
	}
	l.stopOne(3)
	l.writes("changes without C and D", more(2, left[:2]...), left[:2]...)
	left[0].has(all[3].files)
	l.stopOne(1) // D serves, if it is there, and A's clients are not told so
	l.awaitSays(0, labNobody)
}

// Clients write at C and at D, A is lost, and the takeover stops the guest of D too. The client of D has a hard mount, and its handles go on: it waits
// until D is back behind the takeover. Another start of D serves nobody and says so, and the client at C goes on. Behind the next takeover D serves again.
func TestAMountAtTheFourthNodeOverTakeovers(t *testing.T) {
	l := newFourMounts(t, true)
	p := l.p
	atC, atD, kept := l.mountAt(2, "c"), l.mountAt(3, "d"), l.mountAt(3, "kept")
	file := kept.makes("kept", "of before")
	stop := make(chan struct{})
	var all sync.WaitGroup
	goOn(&all, stop, atC, atD)
	p.await("changes of both", more(3, atC, atD))
	l.stopOne(0)
	l.approvesEach(l.begins(2))
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	l.nowStops(1, 0, 0, 1)
	p.await("changes at C behind the takeover", more(3, atC))
	l.stopOne(3)
	second := l.authorityIs(1, 2)
	l.comesBackFrom(2, 3, second)
	p.await("changes of both behind the takeover", more(3, atC, atD))
	kept.hard = l.configs[3].AllOriginNFSLabListen
	kept.connects()
	if got := string(kept.rpc.read(t, file, 0, 4096)); got != "of before" {
		t.Errorf("the handle of before the takeover reads %q", got)
	}
	if state, why := l.says(3); state != "SERVING" {
		t.Errorf("D says %s, %s", state, why)
	}

	l.stopOne(3)
	p.await("changes at C while D is away", more(2, atC))
	l.startsUnder(3, second)
	l.awaitSays(3, labDLater)
	n := atD.count()
	p.await("changes at C beside the later start of D", more(3, atC))
	if got := atD.count(); got != n {
		t.Errorf("D served %d rounds in a later start", got-n)
	}
	l.comesBackFrom(2, 0, second)

	l.mu.Lock()
	l.at, l.lost = 0, l.node(1)
	l.mu.Unlock()
	l.stopOne(1)
	named := []string{"--volume", l.configs[0].VolumeID, "--lost-node", l.configs[1].NodeID, "--authority", hexHash(second), "--stops-recorded"} // the guest of D was started twice
	var attempt, said string
	p.await("a command that is taken", func() bool {
		r, _, err := l.give(0, "takeover-start", named...)
		if now := fmt.Sprintf("%v %+v", err, r.Refused); err != nil && now != said {
			said = now
			t.Log(said)
		}
		attempt = r.Attempt
		return err == nil && attempt != ""
	})
	l.approvesEach(attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	l.stopOne(3)
	l.comesBackFrom(2, 3, l.authorityIs(2, 0))
	p.await("changes at C and D behind the second takeover", more(3, atC, atD)) // C leads, and passes its clients' calls on to A
	close(stop)
	all.Wait()
	l.inDoubt(3, atC, atD)
	at := l.mountAt(0, "a")
	for _, c := range []*mountClient{atC, atD} {
		at.has(c.files)
	}
	if log := l.logs[3].String(); strings.Contains(log, "this node is B") {
		t.Error("D takes itself for B")
	}
}

// D goes down and starts again under the first authority. Its export stays closed and says why, and the others go on.
func TestTheMountOfAFourthNodeThatStartsAgain(t *testing.T) {
	l := newFourMounts(t, false)
	atC, atD := l.mountAt(2, "c"), l.mountAt(3, "d")
	l.writes("changes of both", more(2, atC, atD), atC, atD)
	l.stopOne(3)
	l.p.starts(3)
	l.awaitSays(3, labDAgain)
	l.writes("changes at C", more(3, atC), atC)
	atC.has(atD.files)
}

// A and D lose their network at once, within the writes of clients at C and D, and are lost. Behind the takeover each change is there that the client at D
// was told of. What was under way there is done or not.
func TestTheChangesAtAFourthMountOutliveTwoNodes(t *testing.T) {
	l := newFourMounts(t, true)
	atC, atD := l.mountAt(2, "c"), l.mountAt(3, "d")
	stop, stopD := make(chan struct{}), make(chan struct{})
	var all, ofD sync.WaitGroup
	t.Cleanup(ofD.Wait) // its calls wait for D until the test is over
	goOn(&all, stop, atC)
	goOn(&ofD, stopD, atD)
	l.p.await("changes of both", more(4, atC, atD))
	for _, m := range []int{0, 3} {
		l.nets[m].off.Store(true)
		l.nets[m].now()
	}
	close(stopD)
	l.stopOne(0)
	l.stopOne(3)
	told := atD.count() - 1
	l.approvesEach(l.begins(2))
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	l.p.await("changes at C behind the takeover", more(3, atC))
	close(stop)
	all.Wait()
	l.inDoubt(1, atC)
	got := string(atC.rpc.read(t, atC.rpc.lookup(t, atC.root, "f-d"), 0, 4096))
	var n int
	if _, err := fmt.Sscanf(got, "round %d of d", &n); err != nil || n < told || n > told+1 {
		t.Errorf("the file of D has %q, and its client was told of round %d", got, told)
	}
}
