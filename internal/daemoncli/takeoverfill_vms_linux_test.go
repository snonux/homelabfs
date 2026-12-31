package daemoncli

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// The disk of C is set back by ZFS while C is down, and C starts on it once by mistake (cb5, S01 step 4). C lost its power under the writes of its
// client, right behind the last answer. A takeover is refused with nothing stopped. Then disk-fill brings the disk to where C was,
// from snapshots of the disks of B and A that run on, and C comes back with every write that a client was told of.
func TestLabOlderDiskThreeVMs(t *testing.T) {
	s := &vmSnapshots{}
	x := newTakeoverVMsWith(t, withVMTakeover, true, func(x *takeoverVMs) {
		s.labVMs = x.labVMs
		x.prepared = s.datasets
	})
	x.ready()
	both := func(m int, tag string) string {
		return s.dataset(m, "control") + "@" + tag + " " + s.dataset(m, "journal") + "@" + tag
	}

	x.on(2, nil, "zfs snapshot "+both(2, "older"))
	x.goesOn(2, 3*vmFiles)
	t.Log("C loses its power under writes")
	x.gone[2] = true
	x.host("cut", 2)
	x.brokerStops(2)
	x.underWrites()

	t.Log("its disk is set back, and it starts there")
	if _, err := x.fences.Start(t.Context(), x.names[2]); err != nil {
		t.Fatal(err)
	}
	x.saysLaunch(2)
	x.on(2, nil, "for n in "+both(2, "older")+"; do zfs rollback -r $n; done")
	x.relaunches(2)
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
	if held := strings.Contains(x.logs[0].String(), "WAITING(slot-holder)"); held {
		t.Log("the takeover is refused. C was cut within a write, so no other one is granted before it is back")
	} else {
		x.goesOn(1, vmFiles)
		t.Log("the takeover is refused, and the client of B writes on")
	}
	x.gone[2] = true
	x.term(2)

	fill := x.program() + "disk-fill --config " + x.dir + "/config.json --a " + x.dir + "/disk-a --b " + x.dir + "/disk-b"
	tries := 0
	x.until("the look of disk-fill", func() error { // A brings its copy of C's journal to its end within some seconds
		tries++
		s.pictures(2, fmt.Sprintf("picture%d", tries), map[string]int{"disk-b": 1}, map[string]int{"disk-a": 0})
		out, err := x.try(2, nil, fill)
		if err != nil {
			t.Logf("picture %d: %v %s", tries, err, out)
		}
		return err
	})
	t.Logf("picture %d is taken", tries)
	begin := time.Now()
	out, err := x.tryFor(20*time.Minute, 2, nil, fill+" --confirm") // it syncs each of some 3,000 frames, and reads all disks twice
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("filled in %v\n%s", time.Since(begin).Round(time.Second/10), out)
	if out := string(x.on(2, nil, fill+" --confirm")); !strings.Contains(out, "lacks nothing") {
		t.Fatal(out)
	}

	// The daemon of the start by mistake ended, but its guest lives, so that is stopped too.
	x.host("cut", 2)
	x.brokerStops(2)
	x.rises(2)
	x.gone[0] = true // the takeover stops it
	x.ends(x.begins(" --stops-recorded"), nil)
}

// pictures brings node to a snapshot of the control directory of each of these nodes, in this order, with the journals. They are received as datasets
// that nobody can write to, in the place of those of the last call.
func (s *vmSnapshots) pictures(to int, tag string, order ...map[string]int) {
	s.t.Helper()
	for _, one := range order {
		for name, of := range one {
			at := s.dir + "/" + name
			base := "hfsdata0/" + strings.ReplaceAll(strings.TrimPrefix(at, "/hfsdata0/"), "/", "-")
			s.on(of, nil, "zfs snapshot "+s.dataset(of, "control")+"@"+tag+" "+s.dataset(of, "journal")+"@"+tag)
			s.on(to, nil, "for n in "+base+"-journal "+base+"-control; do ! zfs list $n >/dev/null 2>&1 || zfs destroy -r $n; done")
			for _, role := range []string{"control", "journal"} {
				where := at
				if role == "journal" {
					where += "/normal-journal"
				}
				raw := s.on(of, nil, "zfs send "+s.dataset(of, role)+"@"+tag)
				s.on(to, bytes.NewReader(raw), "zfs receive -o readonly=on -o mountpoint="+where+" "+base+"-"+role)
				s.t.Logf("%s of %s: %d KiB", role, s.names[of], len(raw)>>10)
			}
		}
	}
}
