package daemoncli

// Rows of docs/Integration-tests.md in VMs (task 205), on the takeover of takeover_vms_linux_test.go: faults of a node, of its links
// and of etcd under two clients that write at B and C. docs/lab/Native-suite.md says which part of each row a test shows.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.etcd.io/etcd/server/v3/embed"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
)

const (
	rowQuiet  = 30 * time.Second // in which nothing may be confirmed
	rowPaused = 3 * time.Minute  // more than the 120 s that the broker gives a stop
	rowBehind = 20               // frames
)

// newRowVMs is the volume of a takeover test with the second client at B and C, ready.
func newRowVMs(t *testing.T, changes ...func(*takeoverVMs)) *takeoverVMs {
	t.Helper()
	x := newTakeoverVMs(t, changes...)
	for _, m := range []int{1, 2} {
		x.on(m, nil, "touch "+x.client(m)+"/rows")
	}
	x.ready()
	x.rowsGoOn(1, 5)
	x.rowsGoOn(2, 5)
	return x
}

func (x *takeoverVMs) rowsOf(m int) rowsSaid { return rowsOf(x.logs[m].String(), string(rune('a'+m))) }

// rowsGoOn waits for more confirmed calls of the second client at m, of each kind.
func (x *takeoverVMs) rowsGoOn(m, more int) {
	x.t.Helper()
	was := x.rowsOf(m)
	x.until("calls of the second client at "+x.names[m], func() error {
		is := x.rowsOf(m)
		if len(is.logDone) < len(was.logDone)+more || len(is.nameDone) < len(was.nameDone)+more {
			return fmt.Errorf("%d records and %d renames, before %d and %d", len(is.logDone), len(is.nameDone), len(was.logDone), len(was.nameDone))
		}
		return nil
	})
}

// confirmed is how many calls the clients of a node were told of.
func (x *takeoverVMs) confirmed(m int) int {
	r := x.rowsOf(m)
	return len(x.writes(m, "done")) + len(r.logDone) + len(r.nameDone)
}

// quiet holds that no client of the nodes gets a confirmation for some time. What was on its way when the fault came may still arrive before.
func (x *takeoverVMs) quiet(why string, nodes ...int) {
	x.t.Helper()
	time.Sleep(5 * time.Second)
	var before [3]int
	for _, m := range nodes {
		before[m] = x.confirmed(m)
	}
	time.Sleep(rowQuiet)
	for _, m := range nodes {
		if n := x.confirmed(m) - before[m]; n != 0 {
			x.t.Errorf("%s: the clients of %s got %d confirmations", why, x.names[m], n)
		}
	}
	x.t.Logf("%s: nothing was confirmed for %v", why, rowQuiet)
}

// rowsHold reads at node at what the second clients of B and C left, and judges it.
func (x *takeoverVMs) rowsHold(at int) {
	x.t.Helper()
	ask, said := rowsShown{Logs: map[string][]byte{}}, map[string]rowsSaid{}
	for m := range x.configs {
		client := string(rune('a' + m))
		if r := x.rowsOf(m); len(r.logSent) != 0 { // before the read, so what is confirmed is there; what is sent later is not judged
			said[client], ask.Logs[client] = r, nil
		}
	}
	dir := x.client(at)
	x.on(at, nil, "touch "+dir+"/rows-hold")
	defer x.on(at, nil, "rm "+dir+"/rows-hold")
	x.until("a second client that rests", func() error { // else its file moves on while it is looked for
		r := x.rowsOf(at)
		if !strings.Contains(x.logs[at].String(), "rests "+string(rune('a'+at))+" "+itoa(lastOf(r.nameSent))+"\n") {
			return fmt.Errorf("at %d", lastOf(r.nameSent))
		}
		said[string(rune('a'+at))] = r
		return nil
	})
	for client, r := range said {
		ask.Names = append(ask.Names, r.asked(client)...)
	}
	raw, err := json.Marshal(ask)
	if err != nil {
		x.t.Fatal(err)
	}
	x.on(at, bytes.NewReader(raw), "rm -f "+dir+"/rows-shown; cat >"+dir+"/rows-read.part && mv "+dir+"/rows-read.part "+dir+"/rows-read")
	var got rowsShown
	if err := json.Unmarshal(x.on(at, nil, "for i in $(jot 150); do test -s "+dir+"/rows-shown && exec cat "+dir+"/rows-shown; sleep 1; done; exit 1"), &got); err != nil || got.Error != "" {
		x.t.Fatalf("%v %s", err, got.Error)
	}
	if len(said) != 2 {
		x.t.Errorf("%d clients wrote records", len(said))
	}
	for client, r := range said {
		for _, fault := range r.judge(client, got) {
			x.t.Error(fault)
		}
		x.t.Logf("client %s: %d of %d records and %d of %d renames were confirmed", client, len(r.logDone), len(r.logSent), len(r.nameDone), len(r.nameSent))
	}
}

// doubt is how many calls of the second client at m have no answer.
func (x *takeoverVMs) doubt(m int) int {
	r := x.rowsOf(m)
	return len(r.logSent) - len(r.logDone) + len(r.nameSent) - len(r.nameDone)
}

// The firewall of a VM takes one of its two ways out: the private wire to the other nodes, or etcd. ssh stays.
const (
	wireOff = 100
	etcdOff = 200
)

func (x *takeoverVMs) cuts(m, way int) {
	x.t.Helper()
	rules := []string{"deny ip from any to 10.77.0.0/24", "deny ip from 10.77.0.0/24 to any"}
	if way == etcdOff {
		rules = nil
		for _, endpoint := range x.configs[m].AllOriginEtcdEndpoints {
			_, port, err := net.SplitHostPort(strings.TrimPrefix(endpoint, "https://"))
			if err != nil {
				x.t.Fatal(err)
			}
			rules = append(rules, "deny tcp from any to "+hostFromVM+" dst-port "+port)
		}
	}
	script := "kldstat -q -m ipfw || { kenv net.inet.ip.fw.default_to_accept=1 && kldload ipfw; }"
	for _, rule := range rules {
		script += " && ipfw -q add " + itoa(way) + " " + rule
	}
	if way == wireOff {
		script += " && ! nc -z -w 2 " + x.addresses[(m+1)%3] + " 7640"
	}
	x.on(m, nil, script)
}

func (x *takeoverVMs) heals(m, way int) {
	x.t.Helper()
	x.on(m, nil, "ipfw -q delete "+itoa(way))
}

// behind is how many frames of its own stream node of says that node at lacks.
func (x *takeoverVMs) behind(of, at int) uint64 {
	x.t.Helper()
	var n uint64
	x.until("the lag of "+x.names[at], func() error {
		lag, err := x.lag(of)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(lag.Entries, func(e admin.LagEntry) bool {
			return e.ReplicaNode == x.configs[at].NodeID && e.StreamOrigin == x.configs[of].NodeID
		})
		if i < 0 {
			return fmt.Errorf("no entry in %+v", lag.Entries)
		}
		n = lag.Entries[i].FramesBehind
		return nil
	})
	return n
}

// gate waits until the etcd gate of m is open, or is not.
func (x *takeoverVMs) gate(m int, open bool) {
	x.t.Helper()
	x.until("the etcd gate of "+x.names[m], func() error {
		lag, err := x.lag(m)
		if err == nil && (lag.EtcdGate == nil || (lag.EtcdGate.State == etcdgate.Open) != open) {
			err = fmt.Errorf("%+v", lag.EtcdGate)
		}
		return err
	})
}

// blocked waits until the plan at x.at names a block, and holds that takeover-start is refused there and begins nothing.
func (x *takeoverVMs) blocked(blocks ...string) {
	x.t.Helper()
	block := ""
	x.until("a plan with "+strings.Join(blocks, " or "), func() error {
		has, err := x.plan(x.at)
		if i := slices.IndexFunc(blocks, func(b string) bool { return slices.Contains(has, b) }); err == nil && i < 0 {
			err = fmt.Errorf("%v", has)
		} else if err == nil {
			block = blocks[i]
		}
		return err
	})
	named := func(text string) bool {
		return slices.ContainsFunc(blocks, func(b string) bool { return strings.Contains(text, b) })
	}
	out, err := x.try(x.at, nil, x.program()+"takeover-start"+x.named())
	if err == nil || !named(err.Error()) {
		x.t.Errorf("takeover-start at %s says %s, %v", x.names[x.at], out, err)
	}
	x.t.Logf("takeover-start at %s: %v", x.names[x.at], err)
	lag, err := x.lag(x.at)
	if err != nil || lag.Takeover == nil || lag.Takeover.Controller == nil {
		x.t.Fatalf("%+v, %v", lag.Takeover, err)
	}
	if c := lag.Takeover.Controller; c.Attempt != "" || len(c.Stopped) != 0 || c.Reserved {
		x.t.Errorf("a refused command began something: %+v", c)
	}
	x.t.Logf("a takeover at %s is refused by %s", x.names[x.at], block)
}

// R04, R01 and R02: C is cut off from both others while A and the client of B go on, and B has a slow disk. Then A loses its power, and C,
// which lacks much, takes over with B. C confirms nothing before it has all, and the calls that had no answer count once or not at all.
func TestLabRowLaggingSuccessorThreeVMs(t *testing.T) {
	x := newRowVMs(t)
	x.cuts(2, wireOff)
	x.quiet("C is cut off", 2)
	if err := x.fences.SlowDisk(t.Context(), x.names[1], vmSlowDisk); err != nil {
		t.Fatal(err)
	}
	x.goesOn(1, 3*vmFiles)
	x.rowsGoOn(1, 10)
	if n := x.behind(0, 2); n < rowBehind {
		t.Fatalf("C lacks only %d frames of A", n)
	} else {
		t.Logf("B goes on without C, which lacks %d frames of A", n)
	}
	x.gone[0] = true
	at := x.confirmed(2)
	x.host("cut", 0)
	t.Log("A has lost its power")
	x.heals(2, wireOff)
	x.until("a plan without a block", x.unblocked)
	x.takesOver(func() {
		if n := x.confirmed(2) - at; n != 0 {
			t.Errorf("C confirmed %d calls before it was the successor", n)
		}
		if x.doubt(1) == 0 {
			t.Error("no call at B was open when A died")
		}
	})
	x.rowsGoOn(2, 5)
	x.rowsHold(2)
}

// F02: the guest of A is paused, and so is what it has not said or heard yet. It goes on once while B and C are stopped, and A then has no way back.
// Then it is paused again. The broker cannot stop it, and elapsed time is no proof, so the volume waits. As the guest goes on, it follows.
func TestLabRowPausedOwnerThreeVMs(t *testing.T) {
	x := newRowVMs(t)
	pause := func(do func(context.Context, string) error, what string) {
		t.Helper()
		if err := do(t.Context(), x.names[0]); err != nil {
			t.Fatal(err)
		}
		t.Log("the guest of A ", what)
	}
	pause(x.fences.Pause, "is paused")
	x.quiet("A is paused", 1, 2)
	attempt := x.begins("")
	want := x.asks(attempt)
	t.Log("the pair is stopped, and C waits for ", want.File)

	pause(x.fences.Resume, "goes on")
	x.gate(0, false)
	x.quiet("A is back with an authority that ends", 1, 2)
	pause(x.fences.Pause, "is paused")

	x.approves(want, attempt)
	ctx, cancel := context.WithCancel(t.Context())
	var carrier sync.WaitGroup
	carrier.Go(func() { x.carries(ctx, x.at, x.fence()) })
	defer func() { cancel(); carrier.Wait() }()
	before := x.confirmed(1) + x.confirmed(2)
	said := ""
	for end := time.Now().Add(rowPaused); time.Now().Before(end); time.Sleep(5 * time.Second) {
		lag, err := x.lag(2)
		if err != nil {
			t.Fatal(err)
		}
		c := lag.Takeover.Controller
		if c.Over {
			t.Fatalf("over while A is only paused: %+v", c)
		}
		if now := c.Step + " " + c.State; now != said {
			t.Log(now, " ", c.Detail)
			said = now
		}
	}
	if n := x.confirmed(1) + x.confirmed(2) - before; n != 0 {
		t.Errorf("%d calls were confirmed while the stop of A was open", n)
	}
	x.gone[0] = true
	pause(x.fences.Resume, "goes on")
	did := map[string]bool{want.File: true}
	x.comesTo(attempt, "the end", func(c *admin.TakeoverController) bool {
		if a := c.Approval; a != nil && !did[a.File] {
			did[a.File] = true
			x.approves(*a, attempt)
		}
		return c.Over
	})
	x.goesOn(2, 2*vmFiles)
	x.rowsGoOn(2, 5)
	x.holdsAll()
	x.rowsHold(2)
}

// F04 and F03: etcd loses its leader, then its majority; then A alone loses etcd, and then the other nodes. Nobody takes over, nothing is
// confirmed that may not be, and each time the same authority goes on by itself.
func TestLabRowEtcdAndLinksThreeVMs(t *testing.T) {
	x := newRowVMs(t, func(x *takeoverVMs) { x.members = 3 })
	authority := func() coord.Observation {
		c := (&proof{e: x.etcd, catchUpCluster: &catchUpCluster{serveCluster: x.serveCluster}}).attemptsAt("controller", x.etcd.endpoints[0])
		is, err := c.Observe(t.Context(), uuidN(7))
		if err != nil {
			t.Fatal(err)
		}
		if r, err := c.GetReservation(t.Context(), uuidN(7)); !errors.Is(err, coord.ErrNotFound) {
			t.Errorf("somebody has reserved the volume: %+v, %v", r, err)
		}
		return is
	}
	goOn := func(after string) {
		t.Helper()
		for m := range x.configs {
			x.gate(m, true)
		}
		for _, m := range []int{1, 2} {
			x.goesOn(m, vmFiles)
			x.rowsGoOn(m, 3)
		}
		t.Log("both clients go on after ", after)
	}
	first := authority()

	leader := slices.IndexFunc(x.etcd.servers, func(s *embed.Etcd) bool { return s.Server.Leader() == s.Server.MemberID() })
	if leader < 0 {
		t.Fatal("etcd has no leader")
	}
	x.etcd.stop(leader)
	goOn("the loss of etcd's leader")
	x.etcd.stop((leader + 1) % 3)
	for m := range x.configs {
		x.gate(m, false)
	}
	x.quiet("etcd has no majority", 1, 2)
	blocks, err := x.plan(2)
	if err != nil || len(blocks) == 0 {
		t.Errorf("a takeover without etcd: %v, %v", blocks, err)
	}
	t.Log("the plan of a takeover has ", blocks)
	x.etcd.start(leader, (leader+1)%3)
	goOn("the return of etcd")

	x.cuts(0, etcdOff)
	x.gate(0, false)
	x.gate(1, true)
	x.gate(2, true)
	x.quiet("A alone has no etcd", 1, 2)
	x.heals(0, etcdOff)
	goOn("the return of A's etcd")

	x.cuts(0, wireOff)
	x.quiet("A reaches etcd and no other node", 1, 2)
	for m := range x.configs {
		x.gate(m, true)
	}
	x.heals(0, wireOff)
	goOn("the return of A's links")

	if is := authority(); !reflect.DeepEqual(is, first) {
		t.Errorf("etcd had %+v, %+v and has %+v, %+v", first.Grant, first.Activation, is.Grant, is.Activation)
	}
	x.holdsAll()
	x.rowsHold(2)
}

// R08: A and B lose their power together, and only B's guest comes back. What B had in its memory alone is gone, and A's disk too, so
// nobody can know that nothing is missing: no takeover begins, nobody serves, and nothing is made up.
func TestLabRowLostHistoryThreeVMs(t *testing.T) {
	x := newRowVMs(t)
	x.gone[0], x.gone[1] = true, true
	x.host("cut", 0)
	x.host("cut", 1)
	t.Log("A and B have lost their power")
	x.blocked(normalnode.BlockPartner)
	if _, err := x.fences.Start(t.Context(), x.names[1]); err != nil {
		t.Fatal(err)
	}
	x.saysLaunch(1)
	x.relaunches(1)
	x.at, x.next = 1, 2
	x.blocked(normalnode.BlockOwnLaunch)
	x.at, x.next = 2, 1
	x.blocked(normalnode.BlockOtherLaunch, normalnode.BlockPartner) // the second as long as B has no session with C that is ready
	x.quiet("A is lost and B has forgotten", 1, 2)
}

// R10, the partner: B loses its power in the middle of a takeover, as C waits for a person. The attempt ends by name, though A's stop is
// proven, and the volume stays closed.
func TestLabRowPartnerDiesThreeVMs(t *testing.T) {
	x := newRowVMs(t)
	x.gone[0] = true
	x.host("cut", 0)
	attempt := x.begins("")
	want := x.asks(attempt)
	x.gone[1] = true
	x.host("cut", 1)
	t.Log("B has lost its power in the middle of the takeover")
	if _, err := x.fences.Start(t.Context(), x.names[1]); err != nil {
		t.Fatal(err)
	}
	x.saysLaunch(1)
	x.relaunches(1)
	ctx, cancel := context.WithCancel(t.Context())
	var carrier sync.WaitGroup
	carrier.Go(func() { x.carries(ctx, x.at, x.fence()) })
	defer func() { cancel(); carrier.Wait() }()
	x.approves(want, attempt)
	var end admin.TakeoverController
	x.until("the end of the attempt", func() error {
		lag, err := x.lag(2)
		if err != nil {
			return err
		}
		end = *lag.Takeover.Controller
		if !end.Over && end.Runs {
			return fmt.Errorf("%+v", end)
		}
		return nil
	})
	t.Logf("%+v", end)
	if !strings.HasPrefix(end.State, "NEEDS_OPERATOR(") {
		t.Errorf("the attempt ended with %s", end.State)
	}
	out, err := x.try(2, nil, x.program()+"takeover-start"+x.named()+" --supersede "+attempt)
	if err == nil || !strings.Contains(err.Error(), normalnode.BlockOtherLaunch) && !strings.Contains(err.Error(), normalnode.BlockPartner) { // as in R08
		t.Errorf("the next command says %s, %v", out, err)
	}
	t.Log("the next command: ", err)
	x.quiet("A and the memory of B are lost", 1, 2)
}

// D05, a slow replica: C's disk is slow for minutes. The client of B goes on, no daemon grows, and C has all afterwards.
func TestLabRowSlowReplicaThreeVMs(t *testing.T) {
	x := newRowVMs(t)
	memory := func(m int) (kib int) {
		if _, err := fmt.Sscan(string(x.on(m, nil, "ps -o rss= -p $(cat "+x.dir+"/pid)")), &kib); err != nil {
			t.Fatal(err)
		}
		return kib
	}
	before := [3]int{memory(0), memory(1), memory(2)}
	if err := x.fences.SlowDisk(t.Context(), x.names[2], 10); err != nil {
		t.Fatal(err)
	}
	began, most := time.Now(), uint64(0)
	for time.Since(began) < 4*time.Minute {
		x.goesOn(1, 4)
		most = max(most, x.behind(0, 2))
	}
	t.Logf("C lacked up to %d frames of A", most)
	for m := range before {
		if n := memory(m); n > before[m]+64<<10 {
			t.Errorf("the daemon of %s grew from %d to %d KiB", x.names[m], before[m], n)
		} else {
			t.Logf("the daemon of %s has %d KiB, before %d", x.names[m], n, before[m])
		}
	}
	if err := x.fences.SlowDisk(t.Context(), x.names[2], 0); err != nil {
		t.Fatal(err)
	}
	for _, m := range []int{1, 2} {
		x.goesOn(m, vmFiles)
		x.rowsGoOn(m, 3)
	}
	x.until("copies at C", func() error {
		if n := x.behind(0, 2); n >= rowBehind {
			return fmt.Errorf("%d frames behind", n)
		}
		return nil
	})
	x.holdsAll()
	x.rowsHold(2)
}
