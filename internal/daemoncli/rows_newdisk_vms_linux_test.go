package daemoncli

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
)

// newDisk destroys the datasets of VM m, whose daemon is down, and makes new ones, as on a new pool. The node keeps its ID, and nothing else.
func (s *vmSnapshots) newDisk(m int) {
	s.t.Helper()
	control, journal := s.dataset(m, "control"), s.dataset(m, "journal")
	s.on(m, nil, "set -e; cd "+s.dir+"; zfs destroy -r "+journal+"; zfs destroy -r "+control+"; rm -rf made")
	s.homelabfs(m, "node-init --control "+s.dir+"/made --node-id "+s.configs[m].NodeID)
	script := "set -e; "
	for _, one := range [][2]string{{control, roleDir(s.configs[m], "control")}, {journal, roleDir(s.configs[m], "journal")}} {
		script += "zfs create -o mountpoint=" + one[1] + " " + one[0] + "; chmod 700 " + one[1] + "; chown " + s.owner() + " " + one[1] + "; "
	}
	s.on(m, nil, script+"cp -p "+s.dir+"/made/node.json "+s.configs[m].ControlDir+"/; ls -A "+s.configs[m].ControlDir)
}

// floors gives takeover-floors at VM m, whose new disk has none.
func (x *takeoverVMs) floors(m int) {
	x.t.Helper()
	x.until("the floors of "+x.names[m], func() error {
		_, err := x.try(m, nil, x.program()+"takeover-floors --config "+x.dir+"/config.json --volume "+x.volume.String())
		return err
	})
}

// backOnANewDisk starts VM m, which the takeover of now was made without, and its daemon on a new disk with the files of takeover-base --new-disk.
func (x *takeoverVMs) backOnANewDisk(s *vmSnapshots, m, files int) {
	x.t.Helper()
	if err := x.startsGuest(m); err != nil {
		x.t.Fatal(err)
	}
	s.newDisk(m)
	var r admin.TakeoverReply
	if err := json.Unmarshal(x.homelabfs(x.at, "takeover-base --config "+x.dir+"/config.json --volume "+x.volume.String()+" --new-disk"), &r); err != nil || len(r.Files) != files {
		x.t.Fatalf("%+v, %v", r, err)
	}
	for _, name := range r.Files {
		x.on(m, bytes.NewReader(x.on(x.at, nil, "cat "+name)), "umask 077; cat >"+name)
		if text, ok := strings.CutPrefix(filepath.Ext(name), ".base-"); ok {
			if n, err := hex.Decode(x.hash[:], []byte(text)); err != nil || n != len(x.hash) {
				x.t.Fatalf("no hash in %s: %v", name, err)
			}
		}
	}
	x.relaunches(m)
	x.copiesAt(m, x.at, x.next)
	x.floors(m)
	x.t.Logf("%s is back on a new disk and has the copies", x.names[m])
}

// Each of the three nodes loses its disk for good, one after the other (nr3, docs/spec/Takeover/24-a-new-disk.md). C, the third node, gets a new one that
// disk-fill makes from snapshots of the other two, and then A is lost with its disk: C leads the takeover from its new disk. A comes back on a new disk,
// B is lost with its own, and A leads the next takeover. B comes back too, and nothing is in the way of one more. Every write that a client was told of
// is there each time, and at the end no node has a byte of the disk that it began with.
func TestLabRowNewDiskThreeVMs(t *testing.T) {
	s := &vmSnapshots{}
	x := newTakeoverVMsWith(t, withVMTakeover, true, func(x *takeoverVMs) {
		s.labVMs = x.labVMs
		x.prepared = s.datasets
	})
	x.ready()

	t.Log("C loses its power under writes, and its disk")
	x.gone[2] = true
	x.host("cut", 2)
	x.brokerStops(2)
	x.underWrites()
	if err := x.startsGuest(2); err != nil {
		t.Fatal(err)
	}
	s.newDisk(2)
	fill := x.program() + "disk-fill --new-disk --config " + x.dir + "/config.json --a " + x.dir + "/disk-a --b " + x.dir + "/disk-b"
	tries := 0
	x.until("the look of disk-fill", func() error { // A brings its copy of C's journal to its end within some seconds
		tries++
		s.pictures(2, "picture"+itoa(tries), map[string]int{"disk-b": 1}, map[string]int{"disk-a": 0})
		out, err := x.try(2, nil, fill)
		if err != nil {
			t.Logf("picture %d: %v %s", tries, err, out)
		}
		return err
	})
	begin := time.Now()
	out, err := x.tryFor(20*time.Minute, 2, nil, fill+" --confirm")
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	t.Logf("filled in %v\n%s", time.Since(begin).Round(time.Second/10), out)
	x.relaunches(2)
	x.floors(2)

	t.Log("A loses its power, and its disk")
	x.gone[0] = true
	x.host("cut", 0)
	x.ends(x.begins(" --stops-recorded"), nil)
	x.backOnANewDisk(s, 0, 4)
	x.goesOn(2, 2*vmFiles)

	x.at, x.lost, x.next = 0, 1, 2
	x.until("a plan of A without a block", x.unblocked)
	t.Log("B loses its power, and its disk")
	x.gone[1] = true
	x.host("cut", 1)
	x.takesOver(nil)
	x.backOnANewDisk(s, 1, 5)
	x.goesOn(0, vmFiles)
	x.holdsAll()

	x.at, x.lost, x.next = 1, 2, 0
	x.until("a plan of B without a block", x.unblocked)
}
