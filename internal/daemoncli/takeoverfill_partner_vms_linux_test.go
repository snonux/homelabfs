package daemoncli

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// The disk of the partner B is set back by ZFS while B is down, and B starts on it (cb5, S01 step 4). B lost its power under the writes of
// its client. A takeover at C is refused with nothing stopped. A stays the owner and takes C as its new partner while B's daemon still
// runs there, and the broker ends B's guest. Then B comes back on that disk with the two files of takeover-base and nothing else. At last A loses its
// power, and B leads the takeover from that disk, with every write that a client was told of.
func TestLabOlderPartnerDiskThreeVMs(t *testing.T) {
	s := &vmSnapshots{}
	x := newTakeoverVMsWith(t, withVMTakeover, true, func(x *takeoverVMs) {
		s.labVMs = x.labVMs
		x.prepared = s.datasets
	})
	x.ready()
	older := s.dataset(1, "control") + "@older " + s.dataset(1, "journal") + "@older"
	x.on(1, nil, "zfs snapshot "+older)
	x.goesOn(1, 3*vmFiles)
	t.Log("B loses its power under writes")
	x.gone[1] = true
	x.host("cut", 1)
	x.brokerStops(1)
	x.underWrites()

	t.Log("its disk is set back, and it starts there")
	if _, err := x.fences.Start(t.Context(), x.names[1]); err != nil {
		t.Fatal(err)
	}
	x.saysLaunch(1)
	x.on(1, nil, "for n in "+older+"; do zfs rollback -r $n; done")
	x.relaunches(1)
	x.until("the refusal of the older disk", func() error {
		out, err := x.try(2, nil, x.program()+"takeover-start"+x.named()+" --stops-recorded")
		if err == nil {
			t.Fatalf("a takeover begins with an older disk: %s", out)
		}
		if !strings.Contains(string(out), takeover.BlockSetBack) {
			return fmt.Errorf("%w: %s", err, out)
		}
		return nil
	})
	if x.logs[1] == nil || slices.Contains(x.gone[:], true) {
		t.Fatal("a node is gone")
	}
	if strings.Contains(x.logs[0].String(), "WAITING(slot-holder)") {
		t.Log("the takeover at C is refused. B was cut within a write, so no other one is granted before the takeover without it")
	} else {
		x.goesOn(2, vmFiles)
		t.Log("the takeover at C is refused, and the client of C writes on")
	}

	x.gone[1] = true // the takeover stops it
	x.at, x.lost, x.next = 0, 1, 2
	attempt := x.begins(" --owner-stays --stops-recorded")
	x.finishes(attempt, func() {
		before := len(x.writes(2, "done"))
		time.Sleep(10 * time.Second)
		if n := len(x.writes(2, "done")); n != before {
			t.Errorf("C confirmed %d writes behind its stop", n-before)
		}
	})
	x.at, x.next = 2, 0
	x.goesOn(2, 2*vmFiles)
	x.holdsAll()

	x.comesBack(1)
	x.on(1, nil, "! test -e "+x.dir+"/control/normal-journal/replica-lost-v3")
	x.goesOn(2, 2*vmFiles)
	x.at, x.lost, x.next = 1, 0, 2
	x.until("a plan of B without a block", x.unblocked)
	x.gone[0] = true
	x.host("cut", 0)
	t.Log("A has lost its power")
	x.takesOver(nil)
}
