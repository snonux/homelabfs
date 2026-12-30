package daemoncli

// A cold start in VMs (task ad5, T15): all three VMs of takeover_vms_linux_test.go lose their power, B and C start again, and A stays away.
// Every launch that the authority names is over then, so nobody serves until one command at C makes a successor of the two that run.

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// startsCold starts B and C again, holds that nobody serves by itself, and gives the command at C. No guest may be stopped for it: A does not
// run, so the approval names the run alone.
func (x *takeoverVMs) startsCold() {
	x.t.Helper()
	for _, m := range []int{1, 2} { // one after the other, as they share the options of the daemons
		x.rises(m)
	}
	if x.t.Failed() {
		x.t.FailNow()
	}
	sent := [3]int{1: len(x.writes(1, "done")), 2: len(x.writes(2, "done"))}
	for _, m := range []int{1, 2} {
		x.until("the status of "+x.names[m], func() error { _, err := x.lag(m); return err })
	}
	x.until("the refusal of a start that is not said to be a cold one", func() error {
		out, err := x.try(2, nil, x.program()+"takeover-start"+x.named())
		if err == nil {
			x.t.Fatalf("a cold start without its option begins: %s", out)
		}
		if !strings.Contains(string(out), "OTHER_LAUNCH_OVER") {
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
	x.startsCold()
}
