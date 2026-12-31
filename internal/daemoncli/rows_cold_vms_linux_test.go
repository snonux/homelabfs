package daemoncli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// comesUp starts the guest of VM m again, once the broker has recorded the end of its launch before, and the daemon in it. At B and C it
// has both clients.
func (x *takeoverVMs) comesUp(m int) {
	x.t.Helper()
	x.brokerStops(m)
	x.rises(m)
	if x.t.Failed() {
		x.t.FailNow()
	}
	if m != 0 {
		x.on(m, nil, "touch "+x.client(m)+"/rows")
	}
}

// restsWell is rests, and waits until the last frames of m are on A's disk too: they come with the next delivery. Without them no
// checkpoint takes in what comes after, and A's view is full 63 changes later, until the next takeover.
func (x *takeoverVMs) restsWell(m int) {
	x.t.Helper()
	x.rests(m)
	time.Sleep(2 * rowLives)
}

// notReady holds that the present launch of the daemon at m was never READY.
func (x *takeoverVMs) notReady(m int) {
	x.t.Helper()
	if strings.Contains(x.logs[m].String(), `"msg":"replication READY changed","ready":true`) {
		x.t.Errorf("%s is READY in a launch that the authority does not name", x.names[m])
	}
}

// R03: B loses its power, and so its memory, while A stays healthy and C goes on writing. The clients of B have no call open then, as
// one would stop the writes of all. B starts again. A's count of what B has stands still at what the launch before had on its disk, B gets
// no more of A's journal and is not READY, and no takeover begins as if B still knew what it knew. B comes back by a takeover that says
// that B was started again: the broker stops A, B gets all of A's journal, and the volume goes on at C. By design B has it before the
// first new call is confirmed; this test compares the two journals only at the end. C has every call that was confirmed, also those of
// B's clients before.
func TestLabRowPartnerRestartsThreeVMs(t *testing.T) {
	x := newRowVMs(t)
	x.on(1, nil, "touch "+x.client(1)+"/hold "+x.client(1)+"/rows-hold")
	x.restsWell(1)
	x.gone[1] = true
	x.host("cut", 1)
	t.Log("B has lost its power, and A has not")
	was := x.behind(0, 1)
	x.goesOn(2, 2*vmFiles)
	x.rowsGoOn(2, 5)
	x.comesUp(1)
	atB := x.oldBytes(1, "replica-v3")
	x.goesOn(2, 2*vmFiles)
	x.rowsGoOn(2, 5)
	x.quiet("B is back without its memory", 1)
	x.notReady(1)
	if is := x.behind(0, 1); is.Through != was.Through || is.FramesBehind <= was.FramesBehind {
		t.Errorf("A says of B %+v, and said %+v before it came back", is, was)
	} else {
		t.Logf("A counts %d frames of its journal as those that B has, as before, and B lacks %d", is.Through, is.FramesBehind)
	}
	x.blocked(normalnode.BlockOtherLaunch, normalnode.BlockPartner)
	if n := x.oldBytes(1, "replica-v3"); n > atB { // a copy whose end the cut tore may go away
		t.Errorf("B has %d bytes of A's journal, and had %d as it came back", n, atB)
	}

	attempt := x.begins(" --cold")
	x.gone[0] = true // the broker stops it
	x.ends(attempt, nil)
	x.rowsGoOn(2, 5)
	x.saysNothing(1)
	if is, atC := x.oldBytes(1, "replica-v3"), x.oldBytes(2, "replica-v3"); is != atC || is <= atB {
		t.Errorf("B has %d bytes of A's journal and C %d. As B came back it had %d", is, atC, atB)
	}
	x.rowsShow(2, "bc")
}

// saysNothing holds that no client of the daemon at m was ever told of a call, but for those of its first launch.
func (x *takeoverVMs) saysNothing(m int) {
	x.t.Helper()
	for _, client := range []int{'d' + m, 'g' + m} {
		r := rowsOf(x.earlier[m]+x.logs[m].String(), string(rune(client)))
		if n := len(x.writesOf(client, "done")) + len(r.logDone) + len(r.nameDone); n != 0 {
			x.t.Errorf("client %c of %s got %d confirmations", client, x.names[m], n)
		}
	}
}

// R09, with the starts in the order C, B, A, so the owner of before is the last one: all nodes lose their power. C goes first, with its
// clients at rest, so what the clients of B are told of after that is on no disk of C. Then A and B go in the middle of calls. All three
// start again. Nobody is READY and no client gets anything, also not with all three there. One command at C, which knows the least, makes
// it the owner: it has first to get from B what it lacks. The broker stops the guest of A, which then comes back as a copy.
func TestLabRowAllRestartThreeVMs(t *testing.T) {
	x := newRowVMs(t)
	x.on(2, nil, "touch "+x.client(2)+"/hold "+x.client(2)+"/rows-hold")
	x.restsWell(2)
	x.gone[2] = true
	x.host("cut", 2)
	lacking := x.behind(0, 2).Through
	x.goesOn(1, 3*vmFiles)
	x.rowsGoOn(1, 10)
	if e := x.behind(0, 2); e.Through != lacking || e.FramesBehind < rowBehind {
		t.Fatalf("C lacks only %d frames of A: %+v", e.FramesBehind, e)
	} else {
		t.Logf("C has lost its power, and lacks %d frames of A", e.FramesBehind)
	}
	open := x.rowsOpen(1)
	x.until("a new call at B", func() error {
		before := open
		for range 300 { // it has just begun, so A dies in the middle of it
			time.Sleep(5 * time.Millisecond)
			open = x.rowsOpen(1)
			if slices.ContainsFunc(open, func(call string) bool { return !slices.Contains(before, call) }) {
				return nil
			}
		}
		return errors.New("no new call")
	})
	for m := range 2 {
		x.gone[m] = true
		x.host("cut", m)
	}
	if open = x.rowsOpen(1); len(open) == 0 {
		t.Error("no call at B was open when A and B died")
	}
	t.Logf("A and B have lost their power too. The clients of B have no answer to %v", open)

	for _, m := range []int{2, 1, 0} {
		x.comesUp(m)
	}
	for m := range x.configs {
		x.until("the status of "+x.names[m], func() error { _, err := x.lag(m); return err })
	}
	if atA, atB, atC := x.oldBytes(0, "origin-v3"), x.oldBytes(1, "replica-v3"), x.oldBytes(2, "replica-v3"); atC >= min(atA, atB) {
		t.Errorf("A has %d bytes of its journal, B %d and C %d", atA, atB, atC)
	} else {
		t.Logf("A has %d bytes of its journal, B %d and C %d", atA, atB, atC)
	}
	x.blocked(normalnode.BlockOtherLaunch, normalnode.BlockPartner)
	x.quiet("all three are there again", 1, 2)
	for m := range x.configs {
		x.notReady(m)
		x.saysNothing(m)
	}

	attempt := x.begins(" --cold")
	x.gone[0] = true // the broker stops it
	x.ends(attempt, nil)
	x.rowsGoOn(2, 5)
	x.rowsShow(2, "bcf")
	x.comesBack(0)
	x.goesOn(2, 2*vmFiles)
	x.rowsGoOn(2, 5)
	x.saysNothing(1)
	x.saysNothing(0)
	x.holdsAll()
	x.rowsShow(2, "bcf")
}

// raced is how the command at one node ended: with an attempt, or refused for good because of the other one.
type raced struct{ attempt, refused string }

// races gives the command at B and at C at the same moment. A node looks at one plan at a time, also for the other node, so a command
// can be refused for the moment. Each side then repeats its own.
func (x *takeoverVMs) races() (got [3]raced) {
	x.t.Helper()
	ctx, cancel := context.WithTimeout(x.t.Context(), 10*time.Minute)
	defer cancel()
	var both sync.WaitGroup
	for m, more := range map[int]string{1: " --on-b", 2: ""} {
		both.Go(func() {
			for ctx.Err() == nil {
				var r admin.TakeoverReply
				out, err := x.try(m, nil, x.program()+"takeover-start"+x.named()+more)
				if json.Unmarshal(out, &r) == nil && r.Attempt != "" {
					got[m].attempt = r.Attempt
					return
				}
				for _, block := range planNamesOf(r.Refused) {
					if block == takeover.BlockAttempt || block == takeover.BlockOtherNode || block == takeover.BlockControllerUp {
						got[m].refused = block
						return
					}
				}
				x.t.Logf("%s: %v %v", x.names[m], planNamesOf(r.Refused), err)
				time.Sleep(200 * time.Millisecond)
			}
		})
	}
	both.Wait()
	for _, m := range []int{1, 2} {
		if got[m] == (raced{}) {
			x.t.Errorf("%s never answered the command", x.names[m])
		}
	}
	x.t.Logf("the command at two nodes at once: %+v", got[1:])
	return got
}

// F05, without the replacement of a node and without a fourth one: A loses its power, and two people give the command at the same moment,
// at B and at C. The clients of both nodes ask all the time. One attempt gets the volume and finishes. The other one ends, or its command
// is refused, and it stops nobody. Only C serves, and nothing that was confirmed is lost. That both are at the transaction of etcd
// together is not certain here: TestTakeoverTwoCommandsAtOnce has that.
func TestLabRowTakeoverRaceThreeVMs(t *testing.T) {
	x := newRowVMs(t)
	x.gone[0] = true
	x.host("cut", 0)
	t.Log("A has lost its power")
	time.Sleep(rowLives) // for what was on its way
	had := x.confirmed(1)
	got := x.races()

	etcd := (&proof{e: x.etcd, catchUpCluster: &catchUpCluster{serveCluster: x.serveCluster}}).attemptsAt("controller", x.etcd.endpoints[0])
	owner := ""
	x.until("a reservation", func() error {
		has, err := etcd.GetReservation(t.Context(), uuidN(7))
		owner = has.Reservation.Attempt.String()
		return err
	})
	controller := func(m int) (c admin.TakeoverController) {
		t.Helper()
		x.until("the controller at "+x.names[m], func() error {
			lag, err := x.lag(m)
			if err == nil && (lag.Takeover == nil || lag.Takeover.Controller == nil) {
				err = errors.New("none")
			}
			if err == nil {
				c = *lag.Takeover.Controller
			}
			return err
		})
		return c
	}
	wins := 0
	for _, m := range []int{1, 2} {
		if controller(m).Attempt == owner {
			wins = m
		}
	}
	if wins == 0 {
		t.Fatalf("etcd has the attempt %s, and neither B nor C has it", owner)
	}
	loses := 3 - wins
	lost := func() {
		t.Helper()
		var c admin.TakeoverController
		x.until("the end of the other attempt", func() error {
			if c = controller(loses); c.Runs || c.Attempt != "" && !c.Over {
				return fmt.Errorf("%+v", c)
			}
			return nil
		})
		if c.Attempt == owner || c.State == "FINISHED" || len(c.Stopped) != 0 {
			t.Errorf("%s did not get the volume, and says %+v", x.names[loses], c)
		}
		t.Logf("%s has the volume. %s says %s of its attempt %q, and its command %+v", x.names[wins], x.names[loses], c.State, c.Attempt, got[loses])
	}
	lost()
	x.at, x.next = wins, loses
	x.finishes(owner, func() {})
	x.at, x.next = 2, 1 // C serves, whoever led
	x.goesOn(2, 2*vmFiles)
	x.rowsGoOn(2, 5)
	if n := x.confirmed(1) - had; n != 0 {
		t.Errorf("the clients of B got %d confirmations", n)
	}
	lost()
	x.holdsAll()
	x.rowsHold(2)
}
