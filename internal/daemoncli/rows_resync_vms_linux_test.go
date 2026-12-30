package daemoncli

// D04 of docs/Integration-tests.md in VMs (task 205): the resync of a replica (hb5) that is interrupted again and again.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
)

const (
	rowBase = 192 << 10   // bytes of the file "base". The volume has room for 512 KiB, and what a rename replaced keeps its room
	rowPipe = "400Kbit/s" // to the replica, so that the fetch takes long enough to be cut
	rowPart = 64 << 10    // bytes of the checkpoint that reach the replica before a cut
	rowCuts = 6           // of the fetch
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

// errRowLacks is the answer of a daemon that lives and has no view of a slot. Its own time limit is no such answer.
var errRowLacks = errors.New("the node has no such slot")

// inspects asks node m for its view at one slot. An error other than errRowLacks ends the test.
func (v *labVMs) inspects(m int, slot uint64) (r admin.ReplicaInspection, err error) {
	v.t.Helper()
	out, err := v.try(m, nil, v.program()+"replica-inspect --config "+v.dir+"/config.json --volume "+v.configs[m].VolumeID+" --slot "+fmt.Sprint(slot))
	if err != nil {
		if text := err.Error(); strings.Contains(text, "homelabfs: replica inspection: ") && !strings.Contains(text, context.DeadlineExceeded.Error()) {
			return r, fmt.Errorf("%w: %w", errRowLacks, err)
		}
		v.t.Fatal(err)
	}
	if err := json.Unmarshal(out, &r); err != nil {
		v.t.Fatal(err)
	}
	return r, nil
}

// newest is the last slot that A has. A begins its view at its checkpoint, which holds at least the slots that it gave up.
func (v *labVMs) newest(x *takeoverVMs) uint64 {
	v.t.Helper()
	lag, err := x.lag(0)
	if err != nil || lag.Retirement == nil {
		v.t.Fatalf("A tells nothing of its retirement: %+v, %v", lag, err)
	}
	v.t.Logf("A's retirement: %+v", *lag.Retirement)
	has := func(n uint64) bool { _, err := v.inspects(0, n); return err == nil }
	low := lag.Retirement.Through
	for step := uint64(1); has(low + step); step *= 2 {
		low += step
	}
	for has(low + 1) {
		low++
	}
	return low
}

// stage lists the files of the checkpoint that B fetches: their sizes and their names.
func (v *labVMs) stage() string {
	v.t.Helper()
	return string(v.on(1, nil, "find "+v.dir+" -path '*/replica-gated-v3/*' -type f | xargs ls -l | awk 'NF > 5 {sub(\".*/\", \"\", $NF); print $5, $NF}'"))
}

// B falls behind and is ordered to fetch A's checkpoint over a slow link, which is cut again and again on the way. It never has a view
// before all is there. Nothing trims a journal here, so C, whose own journal B lacks too, stays out of B's reach until then: else B gets
// every frame after all and has no need of the checkpoint. Clients write through both mounts before, between and behind the cuts, and in
// the end B has the same files as A.
func TestLabRowResyncInterruptedThreeVMs(t *testing.T) {
	v := newLabVMs(t, func(c *Config, listen string) { withLabMount(c, listen); withLabResync(c); withLabLarge(c) })
	v.startsAll()
	v.on(3, nil, "command -v mount.nfs >/dev/null || dnf -y -q install nfs-utils")
	v.start()
	x := &takeoverVMs{labVMs: v} // for its status and its patience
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
	saves(5) // few, since B builds its view up to the first slot that it lacks within 30 s
	v.on(1, nil, "kenv net.inet.ip.fw.default_to_accept=1 && kldload ipfw dummynet && ipfw -q pipe 1 config bw "+rowPipe+" queue 100")
	cut := func() {
		t.Helper()
		v.on(1, nil, "ipfw -q add 100 deny ip from any to 10.77.0.0/24 && ipfw -q add 100 deny ip from 10.77.0.0/24 to any")
	}
	heal := func() { t.Helper(); v.on(1, nil, "ipfw -q delete 100") }
	cut()
	saves(25)
	at := v.newest(x)
	want, err := v.inspects(0, at)
	if err != nil {
		t.Fatal(err)
	}
	if want.Checkpoint == (admin.CheckpointOfView{}) {
		t.Fatalf("A has no checkpoint at slot %d: %+v", at, want)
	}
	if got, err := v.inspects(1, at); err == nil {
		t.Fatalf("B is not behind: %+v", got)
	}

	var order admin.ReplicaResync
	if err := json.Unmarshal(v.homelabfs(0, "replica-resync --config "+v.dir+"/config.json --volume "+v.configs[0].VolumeID+" --replica "+v.configs[1].NodeID), &order); err != nil {
		t.Fatal(err)
	}
	t.Logf("A has slot %d and ordered %+v", at, order)
	// Rules behind that of the cut: C is away, and what comes from A takes its time and is counted.
	v.on(1, nil, "ipfw -q add 110 deny ip from any to "+v.addresses[2]+" && ipfw -q add 110 deny ip from "+v.addresses[2]+" to any && ipfw -q add 150 pipe 1 ip from "+v.addresses[0]+" to me in")
	came := func() (bytes int) {
		t.Helper()
		if _, err := fmt.Sscan(string(v.on(1, nil, "ipfw show 150 | awk '{print $3}'")), &bytes); err != nil {
			t.Fatal(err)
		}
		return bytes
	}
	const installed = " ROOT\n"
	fetched := func(has string) bool { return strings.Contains(has, "STAGED") || strings.Contains(has, installed) }
	halves := 0
	for n := range rowCuts {
		heal()
		x.until("a fetch that goes on", func() error {
			if e := x.behind(0, 1); e.FramesBehind != 0 {
				return fmt.Errorf("B lacks %d frames of A", e.FramesBehind)
			}
			// B has every frame of A now, and nobody writes. So what still comes is the checkpoint.
			before := came()
			for range 20 {
				if came() >= before+rowPart || fetched(v.stage()) {
					return nil
				}
			}
			return fmt.Errorf("%d bytes came: %s", came()-before, v.stage())
		})
		cut()
		has := v.stage()
		t.Logf("cut %d. B has of the checkpoint:\n%s", n+1, has)
		if got, err := v.inspects(1, at); err == nil {
			t.Fatalf("B has a view and lacks frames of C: %+v", got)
		} else {
			t.Log(err)
		}
		if fetched(has) {
			break
		}
		if strings.Contains(has, "INTENT") {
			halves++
		}
		saves(1)
	}
	if halves < 3 {
		t.Errorf("only %d cuts met the fetch", halves)
	}
	v.on(1, nil, "ipfw -q delete 150")
	heal()
	saves(4)
	x.until("the checkpoint at B", func() error {
		if has := v.stage(); !strings.Contains(has, installed) {
			return errors.New(has)
		}
		return nil
	})
	t.Logf("B has installed the checkpoint:\n%s", v.stage())
	v.on(1, nil, "ipfw -q delete 110")
	got := v.agrees(x, 1, at, want)
	if got.Checkpoint.SHA256 != order.Checkpoint {
		t.Errorf("B's view began at %+v, and A ordered %+v", got.Checkpoint, order)
	}
	saves(6)
	at = v.newest(x)
	if want, err = v.inspects(0, at); err != nil {
		t.Fatal(err)
	}
	v.agrees(x, 1, at, want)
	v.on(3, nil, "sha256sum <"+c+"/base | cmp - "+v.dir+"/base.sum")
	umount()
	v.notOver(0)
	v.notOver(2)
	for _, m := range []int{1, 2, 0} {
		v.term(m)
	}
}

// agrees waits until node m has the slot, which must be as want says.
func (v *labVMs) agrees(x *takeoverVMs, m int, slot uint64, want admin.ReplicaInspection) (got admin.ReplicaInspection) {
	v.t.Helper()
	x.until("slot "+fmt.Sprint(slot)+" at "+v.names[m], func() (err error) { got, err = v.inspects(m, slot); return err })
	if got.Digest != want.Digest || got.Objects != want.Objects || got.Bytes != want.Bytes {
		v.t.Fatalf("slot %d: A has %+v and %s has %+v", slot, want, v.names[m], got)
	}
	v.t.Logf("%s has slot %d as A has it: %+v", v.names[m], slot, got)
	return got
}
