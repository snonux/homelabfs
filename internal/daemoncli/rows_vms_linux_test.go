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
	"path"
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

	rowUnsynced = 5 // frames of A that B, with its slow disk, did not say to have synced

	rowSlowDisk = 10 // reads and writes in a second
)

// rowsAgain starts the daemon of VM m again, with both clients.
func (x *takeoverVMs) rowsAgain(m int) {
	x.t.Helper()
	x.relaunches(m)
	x.on(m, nil, "touch "+x.client(m)+"/rows")
}

// newRowVMs is the volume of a takeover test with the second client at B and C, ready.
func newRowVMs(t *testing.T, changes ...func(*takeoverVMs)) *takeoverVMs {
	t.Helper()
	return newRowVMsWith(t, withVMTakeover, changes...)
}

// newRowVMsWith is newRowVMs with other keys.
func newRowVMsWith(t *testing.T, keys func(*Config, string), changes ...func(*takeoverVMs)) *takeoverVMs {
	t.Helper()
	x := newTakeoverVMsWith(t, keys, true, changes...)
	for _, m := range []int{1, 2} {
		x.on(m, nil, "touch "+x.client(m)+"/rows")
	}
	x.ready()
	x.rowsGoOn(1, 5)
	x.rowsGoOn(2, 5)
	return x
}

func (x *takeoverVMs) rowsOf(m int) rowsSaid { return rowsOf(x.logs[m].String(), x.letter(m)) }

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

// quiet holds that no client of the nodes gets a confirmation for some time, although each lives and asks. What was on its way when the
// fault came may still arrive before.
func (x *takeoverVMs) quiet(why string, nodes ...int) {
	x.t.Helper()
	time.Sleep(rowLives)
	var before [4]int
	var asked [4]rowAlive
	for _, m := range nodes {
		before[m], asked[m] = x.confirmed(m), x.alive(m)
	}
	time.Sleep(rowQuiet)
	for _, m := range nodes {
		if n := x.confirmed(m) - before[m]; n != 0 {
			x.t.Errorf("%s: the clients of %s got %d confirmations", why, x.names[m], n)
		}
		if is := x.alive(m); is.said < asked[m].said+3 || is.begun == asked[m].begun && is.ended == asked[m].ended && is.begun == is.ended { // one that was open and got its error meanwhile was asked too
			x.t.Errorf("%s: the client of %s asks for nothing: %+v, before %+v", why, x.names[m], is, asked[m])
		} else {
			x.t.Logf("%s: %s confirmed nothing for %v. Its client began %d calls meanwhile, and %d are open", why, x.names[m], rowQuiet, is.begun-asked[m].begun, is.begun-is.ended)
		}
	}
}

// rowAlive is what the second client said last of itself.
type rowAlive struct{ said, begun, ended int }

func (x *takeoverVMs) alive(m int) (is rowAlive) {
	for line := range strings.Lines(x.logs[m].String()) {
		var of string
		var now rowAlive
		if _, err := fmt.Sscanf(line, "lives %s %d %d %d", &of, &now.said, &now.begun, &now.ended); err == nil && of == x.letter(m) {
			is = now
		}
	}
	return is
}

// letter is the name of the client at m, which is another one after a new start.
func (x *takeoverVMs) letter(m int) string { return path.Base(x.client(m)) }

// rowsHold reads at node at what the second clients of B and C left, and judges it. The client there and those at others, all that are
// served, rest meanwhile. One that is not served says nothing new either.
func (x *takeoverVMs) rowsHold(at int, others ...int) {
	x.t.Helper()
	clients := ""
	for m := range x.configs {
		if r := x.rowsOf(m); len(r.logSent) != 0 {
			clients += x.letter(m)
		}
	}
	if len(clients) != 2 {
		x.t.Errorf("the clients %q wrote records", clients)
	}
	x.rowsShow(at, clients, others...)
}

// rowsShow is rowsHold for the clients with these letters, and says what node at shows of them.
func (x *takeoverVMs) rowsShow(at int, clients string, others ...int) (got rowsShown) {
	x.t.Helper()
	for _, m := range append(others, at) {
		x.on(m, nil, "touch "+x.client(m)+"/rows-hold")
		defer x.on(m, nil, "rm "+x.client(m)+"/rows-hold")
	}
	for _, m := range append(others, at) {
		x.until("a second client that rests at "+x.names[m], func() error {
			n := lastOf(x.rowsOf(m).nameSent)
			if !strings.Contains(x.logs[m].String(), "rests "+x.letter(m)+" "+itoa(n)+"\n") {
				return fmt.Errorf("at %d", n)
			}
			return nil
		})
	}
	ask, said := rowsShown{Logs: map[string][]byte{}}, map[string]rowsSaid{}
	for _, c := range clients {
		client := string(c)
		said[client], ask.Logs[client] = rowsOf(x.earlier[(c-'a')%3]+x.logs[(c-'a')%3].String(), client), nil
		ask.Names = append(ask.Names, rowsAsked(client)...)
	}
	got = x.rowsAsk(at, ask)
	for client, r := range said {
		faults, late := r.judge(client, got)
		for _, fault := range faults {
			x.t.Error(fault)
		}
		x.t.Logf("client %s: %d of %d records and %d of %d renames were confirmed. Without an answer, and over a later record that has one: %v", client, len(r.logDone), len(r.logSent), len(r.nameDone), len(r.nameSent), late)
	}
	return got
}

// rowsAsk has the second client at node at look for these names and logs.
func (x *takeoverVMs) rowsAsk(at int, ask rowsShown) (got rowsShown) {
	x.t.Helper()
	dir := x.client(at)
	raw, err := json.Marshal(ask)
	if err != nil {
		x.t.Fatal(err)
	}
	x.on(at, bytes.NewReader(raw), "rm -f "+dir+"/rows-shown; cat >"+dir+"/rows-read.part && mv "+dir+"/rows-read.part "+dir+"/rows-read")
	if err := json.Unmarshal(x.on(at, nil, "for i in $(jot 150); do test -s "+dir+"/rows-shown && exec cat "+dir+"/rows-shown; sleep 1; done; exit 1"), &got); err != nil || got.Error != "" {
		x.t.Fatalf("%v %s", err, got.Error)
	}
	return got
}

// rests waits until both clients at m, which are told to hold, have no call open and send no other one.
func (x *takeoverVMs) rests(m int) {
	x.t.Helper()
	sent := -1
	x.until("clients that rest at "+x.names[m], func() error {
		r := x.rowsOf(m)
		n := len(x.writes(m, "sent")) + len(r.logSent) + len(r.nameSent)
		if open := x.rowsOpen(m); len(open) != 0 || n != sent {
			sent = n
			return fmt.Errorf("%d calls, open %v", n, open)
		}
		// The second client says that it rests. Between two calls at a steady pace it looks as if it did.
		if last := lastOf(r.nameSent); last > 0 && !strings.Contains(x.earlier[m]+x.logs[m].String(), "rests "+x.letter(m)+" "+itoa(last)+"\n") {
			return fmt.Errorf("the second client is at %d", last)
		}
		return nil
	})
}

// rowsOpen are the calls of the clients at m that are sent and have no answer. Each of the two has one at most: a later one says that the
// earlier one ended.
func (x *takeoverVMs) rowsOpen(m int) (open []string) {
	r := x.rowsOf(m)
	for what, calls := range map[string][2][]int{"write": {x.writes(m, "sent"), append(x.writes(m, "done"), x.writes(m, "ended")...)}, "record": {r.logSent, r.logDone}, "rename": {r.nameSent, r.nameDone}} {
		if n := lastOf(calls[0]); n != 0 && !slices.Contains(calls[1], n) && (what != "record" || lastOf(r.nameSent) < (n+1)/2) {
			open = append(open, what+" "+itoa(n))
		}
	}
	slices.Sort(open)
	return open
}

// eachSum behind a find on a guest gives a line "SUM *FILE" for each file. Not with sha256(1): on FreeBSD 15.1 a helper hands it its files,
// some 128 at a time, and for some lengths and numbers of names the helper gives up. Then one file is an "Invalid argument" and no more
// is read, though all are whole on the disk (docs/todo-notes/br3.md, 2027-01-02). openssl(1) opens its files itself.
const eachSum = " -exec openssl dgst -sha256 -r {} +"

// copied is how many bytes of the journals of node of are in its copies on the disk of node at.
func (x *takeoverVMs) copied(of, at int) (bytes int) {
	x.t.Helper()
	if _, err := fmt.Sscan(string(x.on(at, nil, "find "+x.dir+"/control -path '*/replica-v3/*"+x.configs[of].NodeID+"*' -type f -exec cat {} + | wc -c")), &bytes); err != nil {
		x.t.Fatal(err)
	}
	return bytes
}

// The firewall of a VM takes one of its two ways out: the private wire to the other nodes, or etcd. ssh stays.
const (
	wireOff = 7641 // also the numbers of the rules: nothing else on a guest uses them, and native-suite-guest.sh takes them away
	etcdOff = 7642
)

func (x *takeoverVMs) cuts(m, way int) {
	x.t.Helper()
	var rules []string
	for other := range x.addresses { // by address, as the ssh of the lab comes over the same wire
		if other != m && x.addresses[other] != "" {
			rules = append(rules, "deny ip from any to "+x.addresses[other], "deny ip from "+x.addresses[other]+" to any")
		}
	}
	if way == etcdOff {
		rules = nil
		for _, endpoint := range x.configs[m].AllOriginEtcdEndpoints {
			_, port, err := net.SplitHostPort(strings.TrimPrefix(endpoint, "https://"))
			if err != nil {
				x.t.Fatal(err)
			}
			rules = append(rules, "deny tcp from any to "+etcdFromVM()+" dst-port "+port)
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

// behind is what node of knows of the copy of its own stream at node at.
func (x *takeoverVMs) behind(of, at int) (e admin.LagEntry) {
	x.t.Helper()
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
		e = lag.Entries[i]
		return nil
	})
	return e
}

// gate waits until the etcd gate of m has the state.
func (x *takeoverVMs) gate(m int, state string) {
	x.t.Helper()
	x.until("the etcd gate of "+x.names[m]+" to be "+state, func() error {
		lag, err := x.lag(m)
		if err == nil && (lag.EtcdGate == nil || lag.EtcdGate.State != state) {
			err = fmt.Errorf("%+v", lag.EtcdGate)
		}
		return err
	})
}

// looksAgain waits until the etcd gates of all have looked at etcd once more and are open.
func (x *takeoverVMs) looksAgain() {
	x.t.Helper()
	for m := range x.configs {
		first := ""
		x.until("a new look of "+x.names[m]+" at etcd", func() error {
			lag, err := x.lag(m)
			if err != nil || lag.EtcdGate == nil {
				return fmt.Errorf("%+v, %w", lag.EtcdGate, err)
			}
			if first == "" {
				first = lag.EtcdGate.Checked
			}
			if g := lag.EtcdGate; g.State != etcdgate.Open || g.Checked == first {
				return fmt.Errorf("%+v", g)
			}
			return nil
		})
	}
}

// blocked waits until the plan at x.at has a block, by the name block or one of others, and until takeover-start there is refused by the
// name block. It begins nothing. The command asks the other node, and the plan only knows whether there is a session with it.
func (x *takeoverVMs) blocked(block string, others ...string) {
	x.t.Helper()
	x.until("a plan with "+block, func() error {
		has, err := x.plan(x.at)
		if err == nil && !slices.ContainsFunc(append(others, block), func(b string) bool { return slices.Contains(has, b) }) {
			err = fmt.Errorf("%v", has)
		}
		return err
	})
	x.until("a refusal with "+block, func() error {
		out, err := x.try(x.at, nil, x.program()+"takeover-start"+x.named())
		if err == nil {
			x.t.Fatalf("takeover-start at %s says %s", x.names[x.at], out)
		} else if !strings.Contains(err.Error(), `"`+block+`"`) {
			return err
		}
		return nil
	})
	lag, err := x.lag(x.at)
	if err != nil || lag.Takeover == nil || lag.Takeover.Controller == nil {
		x.t.Fatalf("%+v, %v", lag.Takeover, err)
	}
	if c := lag.Takeover.Controller; c.Attempt != "" || len(c.Stopped) != 0 || c.Reserved {
		x.t.Errorf("a refused command began something: %+v", c)
	}
	x.t.Logf("a takeover at %s is refused by %s", x.names[x.at], block)
}

// R04, R01 and R02: C is cut off from both others while A and the client of B go on, and B has a slow disk. Then A loses its power, with
// calls of B's client open and the end of its journal not on B's disk, as far as A knows. C, which lacks much of A's journal, takes over
// with B. It confirms nothing before the last step opens it. The open calls count or do not, and nothing that was confirmed is gone.
//
// The clients of C have no call open as C is cut off, and ask again behind it. A node that is away with a write open keeps its slot, and
// then A refuses every other write until it is back or there is a new authority (WAITING(slot-holder)). So B could not go on.
func TestLabRowLaggingSuccessorThreeVMs(t *testing.T) {
	x := newRowVMs(t)
	hold := x.client(2) + "/hold " + x.client(2) + "/rows-hold"
	x.on(2, nil, "touch "+hold)
	x.restsWell(2)
	x.cuts(2, wireOff)
	x.on(2, nil, "rm "+hold)
	x.quiet("C is cut off", 2)
	if err := x.fences.SlowDisk(t.Context(), x.names[1], vmSlowDisk); err != nil {
		t.Fatal(err)
	}
	x.goesOn(1, 3*vmFiles)
	x.rowsGoOn(1, 10)
	if e := x.behind(0, 2); e.FramesBehind < rowBehind {
		t.Fatalf("C lacks only %d frames of A", e.FramesBehind)
	} else {
		t.Logf("B goes on without C, which lacks %d frames of A", e.FramesBehind)
	}
	lacking, confirmed := x.copied(0, 2), x.confirmed(2)
	var b admin.LagEntry
	var open []string
	x.until("a new call at B, and frames that B did not say to have on its disk", func() error {
		if b = x.behind(0, 1); b.FramesBehind < rowUnsynced {
			return fmt.Errorf("%+v", b)
		}
		before := x.rowsOpen(1)
		for range 300 { // the call has just begun, so A dies in the middle of it
			time.Sleep(5 * time.Millisecond)
			open = x.rowsOpen(1)
			if slices.ContainsFunc(open, func(call string) bool { return !slices.Contains(before, call) }) {
				return nil
			}
		}
		return errors.New("no new call")
	})
	x.gone[0] = true
	x.host("cut", 0)
	open = slices.DeleteFunc(open, func(call string) bool { return !slices.Contains(x.rowsOpen(1), call) }) // answered in the last moment
	t.Logf("A has lost its power. Its last word of B was that B has its journal on the disk up to frame %d, %d frames before the end. Open are %v", b.Through, b.FramesBehind, open)
	if len(open) == 0 {
		t.Error("no call at B was open when A died")
	}
	x.heals(2, wireOff)
	x.until("a plan without a block", x.unblocked)
	if n := x.copied(0, 2); n != lacking || n == 0 {
		t.Errorf("C has %d bytes of A's journal before the takeover, and had %d as it was cut off", n, lacking)
	}
	attempt := x.begins("")
	x.sees = func(step string, n int) {
		if n != confirmed && step != "V1" && step != "" {
			t.Errorf("C confirmed %d calls before step V1: at %s", n-confirmed, step)
			confirmed = n
		}
	}
	x.ends(attempt, nil)
	x.sees = nil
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
	t.Cleanup(func() { _ = x.fences.Resume(context.Background(), x.names[0]) }) // else nobody can switch it off
	pause(x.fences.Pause, "is paused")
	x.quiet("A is paused", 1, 2)
	attempt := x.begins("")
	want := x.asks(attempt)
	t.Log("the pair is stopped, and C waits for ", want.File)

	pause(x.fences.Resume, "goes on")
	x.gate(0, etcdgate.Superseded) // for good, whatever it says next
	x.quiet("A is back with an authority that ended", 1, 2)
	x.gate(0, etcdgate.Superseded)
	pause(x.fences.Pause, "is paused")

	before := x.confirmed(1) + x.confirmed(2)
	x.approves(want, attempt)
	ctx, cancel := context.WithCancel(t.Context())
	var carrier sync.WaitGroup
	carrier.Go(func() { x.carries(ctx, x.at, x.fence()) })
	defer func() { cancel(); carrier.Wait() }()
	pressed := "fence host: stop " + x.names[0]
	x.until("the stop of A by the broker", func() error {
		if !strings.Contains(x.said.String(), pressed) {
			return errors.New("it was not tried")
		}
		return nil
	})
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

// authority is what etcd has of the volume. Nobody may have reserved a takeover.
func (x *takeoverVMs) authority() coord.Observation {
	x.t.Helper()
	c := (&proof{e: x.etcd, catchUpCluster: &catchUpCluster{serveCluster: x.serveCluster}}).attemptsAt("controller", x.etcd.endpoints[0])
	is, err := c.Observe(x.t.Context(), uuidN(7))
	if err != nil {
		x.t.Fatal(err)
	}
	if r, err := c.GetReservation(x.t.Context(), uuidN(7)); !errors.Is(err, coord.ErrNotFound) {
		x.t.Errorf("somebody has reserved the volume: %+v, %v", r, err)
	}
	return is
}

// F04 and F03: etcd loses its leader, then its majority; then A alone loses etcd, and then the other nodes. Nobody takes over, nothing is
// confirmed that may not be, and each time the same authority goes on by itself.
func TestLabRowEtcdAndLinksThreeVMs(t *testing.T) {
	x := newRowVMs(t, func(x *takeoverVMs) { x.members = 3 })
	goOn := func(after string) {
		t.Helper()
		x.looksAgain()
		for _, m := range []int{1, 2} {
			x.goesOn(m, vmFiles)
			x.rowsGoOn(m, 3)
		}
		t.Log("both clients go on after ", after)
	}
	first := x.authority()

	leader := slices.IndexFunc(x.etcd.servers, func(s *embed.Etcd) bool { return s.Server.Leader() == s.Server.MemberID() })
	if leader < 0 {
		t.Fatal("etcd has no leader")
	}
	was := x.etcd.servers[leader].Server.MemberID()
	x.etcd.servers[leader].Server.HardStop() // Close alone would hand the lead over first
	x.etcd.stop(leader)
	x.until("another leader of etcd", func() error {
		for i, s := range x.etcd.servers {
			if i != leader && (s.Server.Leader() == 0 || s.Server.Leader() == was) {
				return fmt.Errorf("member %d follows %s", i, s.Server.Leader())
			}
		}
		return nil
	})
	goOn("the loss of etcd's leader")
	x.etcd.stop((leader + 1) % 3)
	for m := range x.configs {
		x.gate(m, etcdgate.Closed)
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
	x.gate(0, etcdgate.Closed)
	x.gate(1, etcdgate.Open)
	x.gate(2, etcdgate.Open)
	x.quiet("A alone has no etcd", 1, 2)
	x.heals(0, etcdOff)
	goOn("the return of A's etcd")

	x.cuts(0, wireOff)
	x.quiet("A reaches etcd and no other node", 1, 2)
	for m := range x.configs {
		x.gate(m, etcdgate.Open)
	}
	x.heals(0, wireOff)
	goOn("the return of A's links")

	if is := x.authority(); !reflect.DeepEqual(is, first) {
		t.Errorf("etcd had %+v, %+v and has %+v, %+v", first.Grant, first.Activation, is.Grant, is.Activation)
	}
	x.holdsAll()
	x.rowsHold(2, 1)
}

// R08: A and B lose their power together, and only B's guest comes back. What B had in its memory alone is gone, and A's disk is out of reach, so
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
	x.rowsAgain(1)
	x.at, x.next = 1, 2
	x.blocked(normalnode.BlockOwnLaunch)
	x.at, x.next = 2, 1
	x.blocked(normalnode.BlockOtherLaunch, normalnode.BlockPartner)
	x.quiet("A is lost and B has forgotten", 1, 2)
}

// R10, the partner: B loses its power in the middle of a takeover, as C waits for a person. The attempt ends by the name of
// B's new launch, no other one begins, and the volume stays closed.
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
	x.rowsAgain(1)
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
		if !end.Over {
			return fmt.Errorf("%+v", end)
		}
		return nil
	})
	t.Logf("%+v", end)
	if want := "NEEDS_OPERATOR(other-launch:" + x.configs[1].NodeID + ")"; end.State != want {
		t.Errorf("the attempt ended with %s, not %s", end.State, want)
	}
	out, err := x.try(2, nil, x.program()+"takeover-start"+x.named()+" --supersede "+attempt)
	if err == nil || !strings.Contains(err.Error(), `"`+normalnode.BlockOtherLaunch+`"`) {
		t.Errorf("the next command says %s, %v", out, err)
	}
	x.quiet("A and the memory of B are lost", 1, 2)
}

// D05, a slow replica: C's disk is slow for minutes, and C falls behind. The client of B goes on, and C has all afterwards. The memory of
// the daemons is only told: these writes are small, so a queue without a bound would hardly show.
func TestLabRowSlowReplicaThreeVMs(t *testing.T) {
	x := newRowVMs(t)
	memory := func(m int) (kib int) {
		if _, err := fmt.Sscan(string(x.on(m, nil, "ps -o rss= -p $(cat "+x.dir+"/pid)")), &kib); err != nil {
			t.Fatal(err)
		}
		return kib
	}
	before := [3]int{memory(0), memory(1), memory(2)}
	peak := before
	x.slows(2, rowSlowDisk, guestSlow)
	began, most := time.Now(), uint64(0)
	for time.Since(began) < 4*time.Minute {
		x.goesOn(1, 4)
		most = max(most, x.behind(0, 2).FramesBehind)
		for m := range peak {
			peak[m] = max(peak[m], memory(m))
		}
	}
	t.Logf("C lacked up to %d frames of A. The daemons had %v KiB before and %v at most", most, before, peak)
	if most < rowBehind {
		t.Errorf("the slow disk did not make C lag")
	}
	x.slows(2, 0, 0)
	for _, m := range []int{1, 2} {
		x.goesOn(m, vmFiles)
		x.rowsGoOn(m, 3)
	}
	x.until("copies at C", func() error {
		if e := x.behind(0, 2); e.FramesBehind >= rowBehind/2 {
			return fmt.Errorf("%+v", e)
		}
		return nil
	})
	x.holdsAll()
	x.rowsHold(2, 1)
}
