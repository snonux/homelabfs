package daemoncli

import (
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
)

// D01 and F05, for the third node of a volume that decides transactions (hb5, docs/spec/Takeover/25-a-third-node-given-up.md). The disk of C fails
// within a write of its own: its pool stands still, its daemon hangs, and every write of every node waits. One command at A, with --owner-stays, gives C
// up. The broker cannot stop a guest that hangs, so somebody
// switches it off at its host. A and B run on in their launches, the clients of B go on, and each transaction keeps its answer. C comes back on a new disk, with a third copy of
// all. Then A loses its power, and C leads the takeover from that disk.
func TestLabRowThirdGivenUpThreeVMs(t *testing.T) {
	s := &vmSnapshots{}
	x := newDiskVMsWith(t, true, withVMTransactions, func(x *takeoverVMs) func(int) {
		s.labVMs = x.labVMs
		return s.datasets
	})
	asks := newVMAsks(x)
	asks.goesOn(0, 3)
	for try := 1; ; try++ { // whether the disk goes while C has its slot is a matter of the moment
		x.breaks(2)
		time.Sleep(rowLives)
		before := x.confirmed(1)
		time.Sleep(rowQuiet)
		if n := x.confirmed(1) - before; n == 0 {
			break
		}
		if try == 8 {
			t.Fatal("the disk of C never failed within a write")
		}
		x.mends(2)
		x.goesOn(1, vmFiles)
		x.rowsGoOn(2, 3)
	}
	t.Logf("the disk of C failed within a write, and B's clients wait. C's have no answer to %v", x.rowsOpen(2))
	was := [2]codec.Target{x.guestOf(0), x.guestOf(1)}
	asks.begins(0)

	x.at, x.lost, x.next, x.gone[2] = 0, 2, 1, true
	x.until("a plan of A without a block", x.unblocked)
	began := time.Now()
	attempt := x.begins(" --owner-stays")
	x.hangs = func() { // it does not follow the power button, as its kernel waits for the disk
		t.Logf("the broker could not stop the guest of C in %v, and somebody switches it off", time.Since(began).Round(time.Second))
		x.host("cut", 2)
	}
	x.finishes(attempt, func() { x.quiet("A and B are stopped", 1) })
	x.hangs = nil
	asks.goesOnBehind(3)
	asks.again(0)
	asks.shows(1)
	x.at, x.next = 1, 0
	x.goesOn(1, 2*vmFiles)
	x.rowsGoOn(1, 5)
	t.Logf("B's clients go on, %v after the command", time.Since(began).Round(time.Second))
	x.holdsAll()
	x.rowsShow(1, "bc")
	if is := [2]codec.Target{x.guestOf(0), x.guestOf(1)}; is != was || x.again[0] != 0 || x.again[1] != 0 {
		t.Errorf("A or B was started again: %v, %v", was, is)
	}

	x.backOnANewDisk(s, 2, 4)
	x.on(2, nil, "touch "+x.client(2)+"/rows")
	x.goesOn(1, 2*vmFiles)
	x.rowsGoOn(1, 5)
	asks.goesOn(0, 3)
	x.at, x.lost, x.next = 2, 0, 1
	x.until("a plan of C without a block", x.unblocked)
	x.gone[0] = true
	x.host("cut", 0)
	t.Logf("A has lost its power. B's clients have no answer to %v", x.rowsOpen(1))
	x.takesOver(nil)
	asks.again(1)
	asks.goesOn(1, 3)
	x.rowsGoOn(2, 5)
	x.rowsShow(2, "bc"+x.letter(2))
	asks.shows(2)
}

// The same command with a Linux client that has the volume mounted at A, at B and at C (key all_origin_nfs_lab_partner). Programs at A and B change the
// same names and files, and each round of them is judged as one history (rows_shared_vms_linux_test.go). Another one writes at C without a pause. C
// loses its power within a write, in the middle of a round, so the programs at A and B wait. One command at A gives C up. Both go on in the calls that
// wait, without a new mount; only a call of the one at A that went by way of C may be in doubt. What C's program was told of is there. Then C comes back with its old
// disk and keeps copies.
func TestLabRowThirdDiesUnderMountsThreeVMs(t *testing.T) {
	x := newTakeoverVMsWith(t, func(c *Config, listen string) {
		withVMTakeover(c, listen)
		withLabMount(c, listen)
		c.AllOriginNFSLabTakeover, c.AllOriginNFSLabPartner, c.AllOriginNamelessEnd = true, true, true
	}, false)
	x.startsClient()
	x.opened()
	x.on(3, nil, "umask 022; mkdir -p -m 700 "+x.dir)
	x.newGuests()
	x.put(3, "shared.py", strings.NewReader(sharedMount))
	x.put(3, "rounds.py", strings.NewReader(labRounds))
	var dirs []string
	for _, name := range x.names[:3] {
		dirs = append(dirs, x.dir+"/"+name)
	}
	t.Cleanup(func() { // C's mount has no server any more, so nobody can unmount it well
		_, _ = x.try(3, nil, "pkill -KILL -f '(rounds|shared).p[y]'; umount -f -l "+strings.Join(dirs, " "))
	})
	for m, dir := range dirs {
		x.logged(m, labReady)
		x.on(3, nil, "mkdir "+dir+" && mount -t nfs -o "+labMountOptions+" "+x.addresses[m]+":/ "+dir)
	}
	var unknown atomic.Int64 // errors of the program at A
	both := []*sharedClient{x.sharedIn(1, 0, dirs[1], &unknown), x.sharedIn(0, 0, dirs[0], &unknown)}
	run := newSharedRun(t, x.volume)
	run.does(4, both)
	x.on(3, nil, "cd "+x.dir+" && mkdir "+dirs[2]+"/work && : >rounds && { setsid nohup env ROUND_TIMES=50 python3 rounds.py "+dirs[2]+"/work "+x.dir+"/stop >rounds 2>&1 </dev/null & }")
	x.moreRounds(3)
	was := [2]codec.Target{x.guestOf(0), x.guestOf(1)}

	x.at, x.lost, x.next = 0, 2, 1
	x.until("a plan of A without a block", x.unblocked)
	var began time.Time
	for try := 1; !x.gone[2]; try++ { // whether C goes while it has the slot is a matter of the moment
		if try == 8 {
			t.Fatal("C never went within a write")
		}
		run.across(both, false, func() {
			const holds = "WAITING(slot-holder)"
			before := strings.Count(x.logs[0].String(), holds)
			x.cuts(2, wireOff)
			for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(time.Second) {
				if strings.Count(x.logs[0].String(), holds) > before {
					x.gone[2] = true
					x.host("cut", 2)
					began = time.Now()
					return
				}
			}
			x.heals(2, wireOff)
		}, func() {
			if !x.gone[2] {
				return
			}
			t.Logf("C lost its power within a write, at try %d", try)
			attempt := x.begins(" --owner-stays")
			x.finishes(attempt, func() {})
		})
		if !x.gone[2] {
			x.moreRounds(2)
		}
	}
	t.Logf("the round that C's loss met is done, %v behind it", time.Since(began).Round(time.Second))
	run.does(4, both)
	if is := [2]codec.Target{x.guestOf(0), x.guestOf(1)}; is != was || x.again[0] != 0 || x.again[1] != 0 {
		t.Errorf("A or B was started again: %v, %v", was, is)
	}
	told, _ := x.rounds()
	for m, dir := range dirs[:2] {
		log := strings.Fields(string(x.on(3, nil, "cat "+dir+"/work/log")))
		if len(log) < len(told) || len(log) > len(told)+1 || !slices.Equal(log[:len(told)], numbersTo(len(told))) {
			t.Errorf("C's program was told of %d rounds, and the mount at %s has %v", len(told), x.names[m], log)
		}
	}
	t.Logf("all %d rounds that C's program was told of are there", len(told))

	x.comesBack(2)
	run.does(2, both)
	run.all.said(t, both)
	t.Logf("%d of %d calls in doubt were errors at A", unknown.Load(), run.all.doubts)
	if run.all.doubts != int(unknown.Load()) {
		t.Error("a call at B was in doubt")
	}
	x.on(3, nil, "umount "+dirs[0]+" "+dirs[1])
}

func numbersTo(n int) (out []string) {
	for i := range n {
		out = append(out, strconv.Itoa(i))
	}
	return out
}

// guestOf says in which launch of its guest node m runs.
func (x *takeoverVMs) guestOf(m int) codec.Target {
	x.t.Helper()
	target, err := x.fences.Target(x.names[m])
	if err != nil {
		x.t.Fatal(err)
	}
	return target
}
