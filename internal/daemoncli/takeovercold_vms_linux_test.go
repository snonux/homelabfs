package daemoncli

// A cold start in VMs (task ad5, T15): all three VMs of takeover_vms_linux_test.go lose their power, B and C start again, and A stays away.
// Every launch that the authority names is over then, so nobody serves until one command at C makes a successor of the two that run.

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// underWrites says how many writes had begun and were not confirmed when the power went. The clients go on until then, so a journal may end
// in half a frame, and a write that nobody confirmed may be there or not.
func (x *takeoverVMs) underWrites() {
	for m := range x.configs {
		done := map[int]bool{}
		for _, w := range x.writes(m, "done") {
			done[w] = true
		}
		open := 0
		for _, w := range x.writes(m, "sent") {
			if !done[w] {
				open++
			}
		}
		x.t.Logf("%s: %d writes confirmed, %d sent and not confirmed, with the refused ones of a takeover", x.names[m], len(done), open)
	}
}

// startsCold starts the two nodes of the next pair again, x.next and x.at, holds that nobody serves by itself, and gives the command at x.at. No
// guest may be stopped for it: the lost node does not run, so the approval names the run alone.
func (x *takeoverVMs) startsCold() {
	x.t.Helper()
	pair := []int{x.next, x.at}
	for _, m := range pair { // one after the other, as they share the options of the daemons
		x.rises(m)
	}
	if x.t.Failed() {
		x.t.FailNow()
	}
	var sent [3]int
	for m := range sent {
		sent[m] = len(x.writes(m, "done"))
	}
	for _, m := range pair {
		x.until("the status of "+x.names[m], func() error { _, err := x.lag(m); return err })
	}
	x.until("the refusal of a start that is not said to be a cold one", func() error {
		out, err := x.try(x.at, nil, x.program()+"takeover-start"+x.named())
		if err == nil {
			x.t.Fatalf("a cold start without its option begins: %s", out)
		}
		if !strings.Contains(string(out), "OTHER_LAUNCH_OVER") && !strings.Contains(string(out), "OWN_LAUNCH_OVER") {
			return fmt.Errorf("%w: %s", err, out)
		}
		return nil
	})
	time.Sleep(10 * time.Second)
	for m, n := range sent {
		if len(x.writes(m, "done")) != n {
			x.t.Errorf("%s confirms a write before the command", x.names[m])
		}
	}
	attempt := x.begins(" --cold")
	if want := x.asks(attempt); want.Stop {
		x.t.Fatalf("a stop is to be approved: %+v", want)
	}
	x.ends(attempt, nil)
}

// All three lose their power one after the other, and the broker sees and records the end of each guest.
func TestLabTakeoverColdThreeVMs(t *testing.T) {
	x := newTakeoverVMs(t)
	x.ready()
	for m := range x.configs {
		t.Logf("%s loses its power", x.names[m])
		x.gone[m] = true
		x.host("cut", m)
	}
	x.underWrites()
	for m := range x.configs {
		x.brokerStops(m)
	}
	x.startsCold()
}

// The host of all three loses its power, and nobody saw how any of them ended. Its next boot is the only proof.
func TestLabTakeoverHostCutThreeVMs(t *testing.T) {
	x := newTakeoverVMs(t)
	x.ready()
	x.gone = [3]bool{true, true, true}
	if err := x.fences.PowerCut(); err != nil {
		t.Fatal(err)
	}
	x.underWrites()
	x.startsCold()
}

// The same behind a takeover: A was lost and has come back with its copies, C serves with B, and then the host loses its power. B's node was the
// sequencer, so it is the lost one now, and stays away. A has the command and takes the clients, and C the order. A comes up in its third launch
// and C in its second one, and none that the successor names lives.
func TestLabTakeoverSuccessorColdThreeVMs(t *testing.T) {
	x := newTakeoverVMs(t)
	x.ready()
	t.Log("A loses its power")
	x.gone[0] = true
	x.host("cut", 0)
	x.takesOver(nil)
	x.comesBack(0)
	x.goesOn(2, 2*vmFiles)
	x.at, x.lost, x.next = 0, 1, 2
	x.until("a plan of A without a block", x.unblocked)

	x.gone = [3]bool{true, true, true}
	if err := x.fences.PowerCut(); err != nil {
		t.Fatal(err)
	}
	x.underWrites()
	x.startsCold()
}
