package daemoncli

// D04 of docs/Integration-tests.md in VMs (task 205): the resync of a replica (hb5) that is interrupted again and again.

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
)

const (
	rowBase = 320 << 10         // bytes that the checkpoint has at least; the volume has room for 512 KiB
	rowPipe = "200Kbit/s"       // to the replica, so that the fetch takes long enough to be cut
	rowCuts = 6                 // of the fetch
	rowSlot = 100 * time.Second // for one answer about a slot
)

// rowSaves is labSaves beside the file "base".
var rowSaves = strings.Replace(labSaves, `["log", "saved"]`, `["base", "log", "saved"]`, 1)

// startsAll starts the four VMs, which must be off, and has them off afterwards.
func (v *labVMs) startsAll() {
	v.t.Helper()
	each := func(command string, bad func(string, ...any)) {
		var all sync.WaitGroup
		for _, name := range v.names {
			all.Go(func() {
				c := exec.CommandContext(context.Background(), "../../tools/cloud/vm.sh", command, name) //nolint:gosec // the names come from who runs the test
				if err := c.Run(); err != nil {
					bad("%s %s: %v", command, name, err)
				}
			})
		}
		all.Wait()
	}
	v.t.Cleanup(func() { each("stop", v.t.Errorf) })
	each("start", v.t.Errorf)
	if v.t.Failed() {
		v.t.FailNow()
	}
}

// inspects asks node m for its view at one slot.
func (v *labVMs) inspects(m int, slot uint64) (admin.ReplicaInspection, error) {
	v.t.Helper()
	var r admin.ReplicaInspection
	out, err := v.try(m, nil, v.program()+"replica-inspect --config "+v.dir+"/config.json --volume "+v.configs[m].VolumeID+" --slot "+fmt.Sprint(slot))
	if err == nil {
		err = json.Unmarshal(out, &r)
	}
	return r, err
}

// newest is the last slot that A has.
func (v *labVMs) newest() (slot uint64) {
	v.t.Helper()
	low, high := uint64(0), uint64(1)
	has := func(n uint64) bool { _, err := v.inspects(0, n); return err == nil }
	for has(high) {
		low, high = high, 2*high
	}
	for low+1 < high {
		if mid := (low + high) / 2; has(mid) {
			low = mid
		} else {
			high = mid
		}
	}
	return low
}

// B falls behind what A keeps, and is ordered to fetch A's checkpoint over a slow link, which is cut again and again on the way. It never
// has a view before all is there. Clients write through both mounts all the time, and in the end B has the same files as A.
func TestLabRowResyncInterruptedThreeVMs(t *testing.T) {
	v := newLabVMs(t, func(c *Config, listen string) { withLabMount(c, listen); withLabResync(c); withLabLarge(c) })
	v.startsAll()
	v.on(3, nil, "command -v mount.nfs >/dev/null || dnf -y -q install nfs-utils")
	v.start()
	a, c, umount := v.mountBoth()
	v.on(3, nil, "set -e; dd if=/dev/urandom of="+a+"/base bs=64k count="+itoa(rowBase>>16)+" conv=fsync 2>/dev/null; sha256sum <"+a+"/base >"+v.dir+"/base.sum")

	turn := 0
	saves := func(turns int) {
		t.Helper()
		first := turn
		turn += turns
		out := v.on(3, strings.NewReader(rowSaves), "python3 - "+a+" "+c+" "+itoa(first)+" "+itoa(turn))
		if !strings.Contains(string(out), "SAVES "+itoa(first)+" to "+itoa(turn)+" OK") {
			t.Fatalf("%s", out)
		}
		t.Logf("%s", out)
	}
	saves(10)
	v.on(1, nil, "kenv net.inet.ip.fw.default_to_accept=1 && kldload ipfw dummynet && ipfw -q pipe 1 config bw "+rowPipe+" queue 100")
	cut := func() {
		t.Helper()
		v.on(1, nil, "ipfw -q add 100 deny ip from any to 10.77.0.0/24 && ipfw -q add 100 deny ip from 10.77.0.0/24 to any")
	}
	heal := func() { t.Helper(); v.on(1, nil, "ipfw -q delete 100") }
	cut()
	saves(40)

	var order admin.ReplicaResync
	if err := json.Unmarshal(v.homelabfs(0, "replica-resync --config "+v.dir+"/config.json --volume "+v.configs[0].VolumeID+" --replica "+v.configs[1].NodeID), &order); err != nil {
		t.Fatal(err)
	}
	t.Logf("A ordered %+v", order)
	at := v.newest()
	want, err := v.inspects(0, at)
	if err != nil {
		t.Fatal(err)
	}
	v.on(1, nil, "ipfw -q add 50 pipe 1 ip from 10.77.0.0/24 to me in")
	for n := range rowCuts {
		heal()
		time.Sleep(3 * time.Second)
		cut()
		if got, err := v.inspects(1, at); err == nil {
			t.Fatalf("B has a view after %d s of the fetch: %+v", 3*(n+1), got)
		}
		t.Logf("cut %d, B has: %s", n+1, v.on(1, nil, "cd "+v.dir+"/control && find . -newer "+v.dir+"/config.json -type f -size +32k | xargs ls -l | awk '{print $5, $9}' | tail -5"))
		saves(2)
	}
	v.on(1, nil, "ipfw -q delete 50")
	heal()
	var got admin.ReplicaInspection
	for end := time.Now().Add(10 * time.Minute); ; time.Sleep(5 * time.Second) {
		if got, err = v.inspects(1, at); err == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("B never had slot %d: %v", at, err)
		}
	}
	if got.Digest != want.Digest || got.Checkpoint == (admin.CheckpointOfView{}) {
		t.Fatalf("slot %d: A has %+v and B has %+v", at, want, got)
	}
	t.Logf("B has slot %d as A has it, from checkpoint %+v", at, got.Checkpoint)

	saves(6)
	at = v.newest()
	if want, err = v.inspects(0, at); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(rowSlot); ; time.Sleep(2 * time.Second) {
		if got, err = v.inspects(1, at); err == nil || time.Now().After(end) {
			break
		}
	}
	if err != nil || got.Digest != want.Digest {
		t.Errorf("slot %d behind the resync: A has %+v and B has %+v, %v", at, want, got, err)
	}
	v.on(3, nil, "sha256sum <"+c+"/base | cmp - "+v.dir+"/base.sum")
	umount()
	v.notOver(0)
	v.notOver(2)
	for _, m := range []int{1, 2, 0} {
		v.term(m)
	}
}
