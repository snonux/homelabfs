package daemoncli

// The disk of a node in VMs (task br3; rows D01 and D05 of docs/Integration-tests.md): full, slow, and gone, on ZFS, while clients
// at B and C write. Before this only tmpfs and failpoints inside one process had shown a part of it.

import (
	"context"
	"errors"
	"fmt"
	"path"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
)

var (
	rowBallast = rowPool() + "/ballast" // a dataset that only reserves room
	rowNop     = rowDisk() + ".nop"     // the disk of the pool behind a layer that can fail each read and write
)

// newDiskVMs is newRowVMs with the logs of the daemons and the folders of the clients off the pool, so that a pool that stands still
// stops neither. With nop each pool can fail (breaks).
func newDiskVMs(t *testing.T, nop bool) *takeoverVMs {
	t.Helper()
	return newDiskVMsWith(t, nop, withVMTakeover, func(*takeoverVMs) func(int) { return func(int) {} })
}

// newDiskVMsWith is newDiskVMs with other keys, and with what prepares gives for each node before its first start.
func newDiskVMsWith(t *testing.T, nop bool, keys func(*Config, string), prepares func(*takeoverVMs) func(m int)) *takeoverVMs {
	t.Helper()
	x := newRowVMsWith(t, keys, func(x *takeoverVMs) {
		if x.logsIn == "" {
			x.logsIn = "/var/tmp/" + path.Base(x.dir)
		}
		prepare := prepares(x)
		x.prepared = func(m int) {
			x.on(m, nil, "mkdir -p -m 700 "+x.logsIn)
			prepare(m)
		}
		if !nop {
			return
		}
		x.build()
		x.buildDaemon()
		x.starts3()
		for m := range x.configs {
			if !standing() { // there the driver of the window made the pool on such a layer
				x.on(m, nil, "kldload -n geom_nop && zpool export "+rowPool()+" && gnop create "+rowDisk()+" && zpool import -d /dev/"+rowNop+" "+rowPool())
			}
			x.on(m, nil, "zpool status "+rowPool()+" | grep -q "+rowNop)
			t.Cleanup(func() { // before the VM is switched off, which a pool that stands still would hold up
				if t.Failed() {
					ctx, cancel := context.WithTimeout(context.Background(), vmStep)
					defer cancel()
					_ = x.vm(ctx, "ssh", x.names[m], mendPool).Run()
				}
			})
		}
	})
	for _, m := range []int{1, 2} {
		x.on(m, nil, "mount -t tmpfs -o mode=700 tmpfs "+x.client(m)+" && touch "+x.client(m)+"/rows")
	}
	return x
}

// room is what node m knows of the room on its disk.
func (x *takeoverVMs) room(m int) (admin.ArchiveRoom, error) {
	lag, err := x.lag(m)
	if err != nil || lag.Retention == nil || lag.Retention.Archive == nil {
		return admin.ArchiveRoom{}, fmt.Errorf("no room in %+v: %w", lag.Retention, err)
	}
	return *lag.Retention.Archive, nil
}

// leaves takes room on the pool of m until no more than free bytes are left, and waits until the node has seen that.
func (x *takeoverVMs) leaves(m int, free uint64) {
	x.t.Helper()
	take := fmt.Sprintf(`zfs list %[1]s >/dev/null 2>&1 || zfs create -o mountpoint=none %[1]s
for i in 1 2 3; do
	have=$(zfs get -Hpo value refreservation %[1]s); avail=$(zfs get -Hpo value available %[3]s)
	[ "$have" != none ] || have=0
	[ "$avail" -le %[2]d ] || zfs set refreservation=$((have + avail - %[2]d)) %[1]s || exit 1
	zpool sync %[3]s
done
[ "$(zfs get -Hpo value available %[3]s)" -le %[2]d ]`, rowBallast, free, rowPool())
	x.until("a look at the full disk of "+x.names[m], func() error {
		if _, err := x.try(m, nil, take); err != nil { // again each time, as the node can free something meanwhile
			return err
		}
		a, err := x.room(m)
		if err == nil && (a.Error != "" || a.Free > free) {
			err = fmt.Errorf("%+v", a)
		}
		return err
	})
}

// D01, a full disk, at C, B and A in turn. A full B or C refuses the writes of its own clients with NO_SPACE, and the clients of the
// other go on, far beyond the room of A's view. A full A refuses all. That is so below the floor, where a node begins no write, and with
// not one byte left. Reads go on at the full node. With room again all goes on by itself, the copies too, under the same authority.
func TestLabRowFullDiskThreeVMs(t *testing.T) {
	x := newDiskVMs(t, false)
	for m := range x.configs {
		t.Cleanup(func() { // a reservation that stays would fill the disk of the next test
			ctx, cancel := context.WithTimeout(context.Background(), vmStep)
			defer cancel()
			_ = x.vm(ctx, "ssh", x.names[m], "! zfs list "+rowBallast+" || zfs set refreservation=none "+rowBallast).Run()
		})
	}
	first := x.authority()
	for _, m := range []int{2, 1, 0} {
		a, err := x.room(m)
		if err != nil || a.Floor == 0 {
			t.Fatalf("%+v, %v", a, err)
		}
		t.Logf("%s has %d bytes free, its floor is %d", x.names[m], a.Free, a.Floor)
		told := func(client int) int {
			return strings.Count(x.logs[client].String(), "refused "+x.letter(client)+" NO_SPACE\n")
		}
		before := [3]int{1: told(1), 2: told(2)}
		refuses := func(free uint64) {
			t.Helper()
			x.leaves(m, free)
			what := fmt.Sprintf("the disk of %s has %d bytes free", x.names[m], free)
			if m == 0 {
				x.quiet(what, 1, 2)
			} else {
				x.quiet(what, m)
				x.goesOnFar(3 - m)
			}
			for _, client := range []int{1, 2} {
				if (m == 0 || m == client) && told(client) == before[client] {
					t.Errorf("%s: the client at %s was not told NO_SPACE", what, x.names[client])
				}
			}
			x.at = max(m, 1)
			x.holdsAll()
			x.at = 2
		}
		refuses(a.Floor * 3 / 4)
		// The copies and checkpoints of others stop at half the floor. The last bytes go only when nothing that looked before is on its way.
		x.leaves(m, a.Floor/4)
		x.leaves(m, a.Floor/8)
		refuses(0)
		x.on(m, nil, "zfs destroy "+rowBallast)
		for _, client := range []int{1, 2} {
			x.goesOn(client, vmFiles)
			x.rowsGoOn(client, 3)
		}
		if m != 0 {
			x.catchesUp(m)
		}
		t.Logf("%s has room again, and all go on", x.names[m])
	}
	x.endsWhole(first)
}

// endsWhole is the end of a test of the disks: every confirmed call is there, the authority is first, and the frames on the three disks are whole.
// What a daemon says comes from its memory too. So each journal of each node must be on its own disk without a gap, and the copies of
// it must be the same, byte for byte. What a copy may lack is the end, as it comes with a later delivery.
func (x *takeoverVMs) endsWhole(first coord.Observation) {
	t := x.t
	t.Helper()
	x.holdsAll()
	x.rowsHold(2, 1)
	if is := x.authority(); !reflect.DeepEqual(is, first) {
		t.Errorf("etcd had %+v, %+v and has %+v, %+v", first.Grant, first.Activation, is.Grant, is.Activation)
	}
	for _, m := range []int{1, 2} {
		x.on(m, nil, "touch "+x.client(m)+"/hold "+x.client(m)+"/rows-hold")
	}
	x.rests(1)
	x.restsWell(2)
	type journal struct{ origin, name string }
	frames := func(m int, tree string) map[journal]map[uint64]string {
		got := map[journal]map[uint64]string{}
		sums := "find " + x.dir + "/control/normal-journal/" + tree + " -name 's*.hfsn' -exec sha256 -r {} +"
		out, err := x.try(m, nil, sums)
		if err != nil { // once sha256 could not read one of 11000 files, that was whole on all three disks (2027-01-01): "Invalid argument"
			said := err.Error()
			t.Logf("once more: %s", said[max(0, len(said)-1000):])
			out = x.on(m, nil, sums)
		}
		for line := range strings.Lines(string(out)) {
			sum, file, _ := strings.Cut(strings.TrimSpace(line), " ")
			parts := strings.Split(file, "/")
			number, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimPrefix(parts[len(parts)-1], "s"), ".hfsn"), 10, 64)
			if err != nil || len(parts) < 3 {
				t.Fatalf("%s: %q: %v", x.names[m], line, err)
			}
			at := journal{parts[len(parts)-3], parts[len(parts)-2]}
			if got[at] == nil {
				got[at] = map[uint64]string{}
			}
			got[at][number] = sum
		}
		for at, all := range got {
			for n := range uint64(len(all)) {
				if all[n+1] == "" {
					t.Errorf("%s: %s has %d frames of %v, and frame %d is missing", x.names[m], tree, len(all), at, n+1)
					break
				}
			}
		}
		return got
	}
	var own, copies [3]map[journal]map[uint64]string
	for m := range x.configs {
		own[m], copies[m] = frames(m, "origin-v3"), frames(m, "replica-v3")
	}
	for of := range x.configs {
		written := 0
		for at, all := range own[of] {
			written += len(all)
			for m := range x.configs {
				if m == of {
					continue
				}
				if lacks := len(all) - len(copies[m][at]); lacks < 0 || lacks > rowBehind {
					t.Errorf("%s has %d frames in its journal %s, and %s has %d of them", x.names[of], len(all), at.name, x.names[m], len(copies[m][at]))
				}
				for n, sum := range copies[m][at] {
					if all[n] != sum {
						t.Errorf("frame %d of the journal %s is another one at %s than at %s, which wrote it", n, at.name, x.names[m], x.names[of])
						break
					}
				}
			}
		}
		if written < 2*rowBehind {
			t.Errorf("%s has only %d frames of its own", x.names[of], written)
		}
		t.Logf("%s wrote %d frames, and its disk and the copies at the other two agree", x.names[of], written)
	}
}

// catchesUp waits until node m has nearly all of A's journal.
func (x *takeoverVMs) catchesUp(m int) {
	x.t.Helper()
	x.until("the copy at "+x.names[m], func() error {
		if e := x.behind(0, m); e.FramesBehind >= rowBehind/2 {
			return fmt.Errorf("%+v", e)
		}
		return nil
	})
}

var mendPool = "gnop configure -r 0 -w 0 " + rowNop + " && timeout 60 zpool clear " + rowPool()

func (x *takeoverVMs) pool(m int, state string) {
	x.t.Helper()
	x.until("the pool of "+x.names[m]+" to be "+state, func() error {
		out, err := x.try(m, nil, "timeout 20 zpool list -Ho health "+rowPool())
		if is := strings.TrimSpace(string(out)); err == nil && is != state {
			err = errors.New(is)
		}
		return err
	})
}

// breaks lets each read and write of the disk of m fail from now on. ZFS then stops the pool (failmode=wait): each call that needs the
// disk hangs.
func (x *takeoverVMs) breaks(m int) {
	x.t.Helper()
	x.on(m, nil, "mkdir -p /"+rowPool()+"/broken.d && gnop configure -e 5 -r 100 -w 100 "+rowNop)
	// Something to write, if the node has nothing. In a folder of its own: the call hangs with its folder locked, and behind the top of the pool
	// all others would wait, also those to the clients' folders in memory.
	x.on(m, nil, "touch /"+rowPool()+"/broken.d/$$ >/dev/null 2>&1 </dev/null & true")
	x.pool(m, "SUSPENDED")
	x.t.Logf("the disk of %s fails, and its pool stands still", x.names[m])
}

func (x *takeoverVMs) mends(m int) {
	x.t.Helper()
	x.on(m, nil, mendPool)
	x.pool(m, "ONLINE")
	x.t.Logf("the disk of %s is back", x.names[m])
}

// D01, a disk that fails: ZFS stops the whole pool, and each call that needs it hangs. First C and B in turn, while their clients rest. Those of the
// other go on, far beyond the room of A's view. Then the clients of that node write again, and after that C and B break in the middle of
// writes. A write that gets its slot keeps it until the disk is back, and then all writes wait, by design as for a node that dies with a write
// open. Whether one gets that far is a matter of the moment, so the test only logs what the other node confirmed. Last A: nothing is
// confirmed without its disk. Each time the disk comes back, all goes on by itself under the same authority, and nothing that was confirmed is lost.
func TestLabRowBrokenDiskThreeVMs(t *testing.T) {
	x := newDiskVMs(t, true)
	first := x.authority()
	goOn := func(m int) {
		t.Helper()
		x.mends(m)
		for _, client := range []int{1, 2} {
			x.goesOn(client, vmFiles)
			x.rowsGoOn(client, 3)
		}
		if m != 0 {
			x.catchesUp(m)
		}
	}
	others := func(m int) {
		n := x.confirmed(3 - m)
		time.Sleep(rowQuiet)
		t.Logf("the clients of %s got %d confirmations in %v meanwhile", x.names[3-m], x.confirmed(3-m)-n, rowQuiet)
	}
	for _, m := range []int{2, 1} {
		hold := x.client(m) + "/hold " + x.client(m) + "/rows-hold"
		x.on(m, nil, "touch "+hold)
		x.restsWell(m)
		x.breaks(m)
		x.goesOnFar(3 - m)
		x.on(m, nil, "rm "+hold)
		x.quiet("the disk of "+x.names[m]+" is gone, and its clients write", m)
		others(m)
		goOn(m)
	}
	for _, m := range []int{2, 1} {
		x.breaks(m)
		x.quiet("the disk of "+x.names[m]+" went under writes", m)
		others(m)
		goOn(m)
	}
	x.breaks(0)
	x.quiet("the disk of A is gone", 1, 2)
	goOn(0)
	x.endsWhole(first)
	for m := range x.configs { // what ZFS held back while it stood still is on the disk now
		if out, err := x.tryFor(5*vmStep, m, nil, "P="+rowPool()+"; zpool scrub -w $P && zpool scrub -w $P && zpool status -v $P && zpool status $P | grep -q 'No known data errors'"); err != nil {
			t.Errorf("%v\n%s", err, out)
		}
	}
}

// D05, a slow disk at the sequencer, and then at its partner (TestLabRowSlowReplicaThreeVMs has the third node). A syncs each grant and each
// certificate before another node hears of it, so with its disk slow all writes are slow, by design, and go on. With B's disk slow the clients of C
// wait for the writes of B that have a slot, by design too, but not for the disk itself: while the clients of B rest, those of C get at least
// half of their confirmations of before. Each time C reads what the clients were told of.
func TestLabRowSlowPairThreeVMs(t *testing.T) {
	x := newRowVMs(t)
	first := x.authority()
	const long = 2 * time.Minute
	count := func() (got [3]int) {
		from := [3]int{1: x.confirmed(1), 2: x.confirmed(2)}
		time.Sleep(long)
		return [3]int{1: x.confirmed(1) - from[1], 2: x.confirmed(2) - from[2]}
	}
	syncs := func(m int) time.Duration { // the time of some small writes that wait for the disk
		t.Helper()
		began := time.Now()
		x.on(m, nil, "for i in $(jot 20); do echo $i >"+x.dir+"/slow && fsync "+x.dir+"/slow || exit 1; done")
		return time.Since(began)
	}
	before := count()
	for _, m := range []int{0, 1} {
		fast := syncs(m)
		x.slows(m, rowSlowDisk, guestSlowPair)
		n, slow := count(), syncs(m)
		t.Logf("the disk of %s is slow: 20 small writes take %v, and %v before. The clients of B and C got %v confirmations in %v, and %v before", x.names[m], slow, fast, n[1:], long, before[1:])
		if slow < fast+2*time.Second {
			t.Errorf("the disk of %s was not slow", x.names[m])
		}
		if m == 1 {
			hold := x.client(m) + "/hold " + x.client(m) + "/rows-hold"
			x.on(m, nil, "touch "+hold)
			x.restsWell(m)
			alone := count()[2]
			x.on(m, nil, "rm "+hold)
			t.Logf("while the clients of %s rest, those of C got %d confirmations in %v", x.names[m], alone, long)
			if alone < before[2]/2 {
				t.Error("the clients of C wait for the disk of B")
			}
		}
		for _, client := range []int{1, 2} {
			x.goesOn(client, vmFiles)
			x.rowsGoOn(client, 3)
		}
		x.rowsHold(2, 1)
		x.slows(m, 0, 0)
	}
	x.until("nothing blocks a takeover", x.unblocked)
	x.endsWhole(first)
}
