package nativesuite

import (
	"io"
	"slices"
	"strings"
)

var (
	meshLab = Need{"lab", "the real f3s mesh, its keys, routes and filter rules"}
	keysLab = Need{"lab", "the keys and backups of the real hosts"}
)

// SecurityRows are the SEC rows of docs/Security.md that a real tunnel and a real ZFS can show parts of.
var SecurityRows = []Row{
	{ID: "SEC01", Needs: []Need{meshLab}},
	{ID: "SEC03", Needs: []Need{meshLab, clientIO}},
	{ID: "SEC09", Needs: []Need{keysLab}},
	{ID: "SEC10", Needs: []Need{meshLab}},
}

// SecurityParts are those of tools/cloud/security-suite.sh, in its order.
var SecurityParts = []Part{
	{"mesh", nil, checkMesh},
	{"outsiders", []string{"SEC01", "SEC10"}, checkOutsiders},
	{"tunnel-loss", []string{"SEC03"}, checkTunnelLoss},
	{"routes-moved", []string{"SEC03"}, checkRoutesMoved},
	{"stateful", []string{"SEC03"}, checkStateful},
	{"interface-key", []string{"SEC03"}, checkInterfaceKey},
	{"locked-key", []string{"SEC09"}, checkLockedKey},
	{"replay", []string{"SEC10"}, checkReplay},
	{"family-six", []string{"SEC01", "SEC10"}, checkFamilySix},
}

// ReportSecurity is Report for the security suite.
func ReportSecurity(w io.Writer, dir string, only []string) (int, error) {
	return reportOf(w, dir, only, SecurityParts, SecurityRows)
}

// knock wants the knocks called label of node n to have come exactly that far. A session
// that nobody should get is a fault. One that is missing, or a TCP answer that is not the
// wanted one, proves nothing about the daemon: the way there was not what the part says.
func (c *Check) knock(n int, label, tcp string, session bool) {
	found := false
	for _, e := range c.Nodes[n].Events {
		if e.What != "knock" || e.Name != label {
			continue
		}
		found = true
		switch {
		case e.OK && !session:
			c.fail("%s: an outsider got a session: %s", label, e.Text)
		case e.TCP != tcp:
			c.unproven("%s: TCP is %s, want %s: %s", label, e.TCP, tcp, e.Text)
		case session && !e.OK:
			c.unproven("%s: the control got no session, so the knock proves nothing: %s", label, e.Text)
		default:
			c.note("%s: TCP %s, session %v: %s", label, e.TCP, e.OK, e.Text)
		}
	}
	if !found && c.complete() {
		c.unproven("%s: node %d did not try it", label, n)
	}
}

func (c *Check) facts(n int, name string) (out []Event) {
	for _, e := range c.Nodes[n].Events {
		if e.What == "fact" && e.Name == name {
			out = append(out, e)
		}
	}
	if len(out) == 0 && c.complete() {
		c.unproven("node %d did not measure %s", n, name)
	}
	return out
}

// listens: each look at node n found the daemon's port on that address alone.
func (c *Check) listens(n int, want string) {
	for _, e := range c.facts(n, "listen") {
		if e.Text != want {
			c.fail("node %d: the daemon's port is open on %q, want %s alone", n, e.Text, want)
		} else {
			c.note("node %d listens on %s alone", n, want)
		}
	}
}

// count wants the number of a fact. A wrong one is a fault of the kind that wrong names.
func (c *Check) count(n int, name string, ok func(int) bool, wrong func(string, ...any)) {
	for _, e := range c.facts(n, name) {
		if ok(e.Code) {
			c.note("node %d, %s: %d %s", n, name, e.Code, e.Text)
		} else {
			wrong("node %d, %s: %d %s", n, name, e.Code, e.Text)
		}
	}
}

func zero(n int) bool { return n == 0 }
func some(n int) bool { return n > 0 }

// apart: at the end of the stage neither A nor B was READY, which each is only with a session
// to the other. C's READY needs A alone, so it says nothing about node 1.
func (c *Check) apart(stage string) {
	c.ready(0, stage, false)
	c.ready(1, stage, false)
}

func checkMesh(c *Check) {
	for _, p := range [][2]int{{0, 1}, {0, 2}, {1, 2}} {
		c.cut(p[0], p[1], "tunnel", false)
	}
	for n, r := range c.Services.Nodes {
		if r.Present {
			c.processes(n, r, false)
		}
	}
	if !slices.ContainsFunc(c.Nodes[0].Etcd, func(l EtcdLook) bool { return l.OK }) {
		c.unproven("etcd was not seen to work")
	}
}

func checkOutsiders(c *Check) {
	c.listens(0, "10.78.0.1:32443")
	c.listens(1, "10.78.0.2:32443")
	// Where the daemon must not be at all.
	c.knock(1, "lan", TCPRefused, false)
	c.knock(1, "wire", TCPRefused, false)
	c.knock(0, "uplink", TCPRefused, false)
	c.knock(2, "other-family", TCPRefused, false)
	// What WireGuard throws away: a source that is not the sender's.
	c.knock(1, "lan-into-tunnel", TCPSilent, false)
	c.knock(2, "borrowed-address", TCPSilent, false)
	c.knock(2, "forwarded", TCPSilent, false)
	// What reaches the daemon, and gets no word from it.
	c.knock(2, "mesh-peer", TCPOpen, false)
	c.knock(2, "natted-as-other", TCPOpen, false)
	c.knock(2, "twin", TCPOpen, false)
	for _, n := range []int{0, 1} {
		c.sees(n, "outside", "the two daemons go on", func(s Sample) bool { return s.Err == "" && !slices.Contains(s.Disconnected, 1-n) })
	}
	// The same knock from the address of the node that it claims to be.
	c.knock(2, "control", TCPOpen, true)
	c.finding(2, "natted-as-router", "a storage node that forwards with NAT lends its identity to whoever is behind it")
	c.told("outside", sourceRefused, "10.78.0.9", 2, "mesh-peer")
	c.told("outside", handshakeRefused, "10.78.0.3", 2, "natted-as-other", "twin")
	c.quiet("outside")
}

// finding is what is known and not wanted. It decides nothing.
func (c *Check) finding(n int, label, what string) {
	for _, e := range c.Nodes[n].Events {
		if e.What == "knock" && e.Name == label {
			c.note("FINDING (%s): TCP %s, session %v: %s", what, e.TCP, e.OK, e.Text)
		}
	}
}

// inClear tells what tcpdump saw outside of the tunnel under a setting that is not the wanted one.
func (c *Check) inClear(n int, label, setting string) {
	all := c.facts(n, "clear-"+label)
	for i, e := range c.facts(n, "data-"+label) {
		if i >= len(all) || all[i].Code == 0 {
			c.note("node %d, %s: nothing in clear", n, setting)
			continue
		}
		c.note("FINDING (%s): node %d has %d packets in clear, %d of them with data;%s", setting, n, all[i].Code, e.Code, all[i].Text)
	}
}

func checkTunnelLoss(c *Check) {
	c.knock(1, "clear-control", TCPRefused, false)
	c.count(1, "clear-control", some, c.unproven)
	for _, n := range []int{0, 2} {
		c.sees(n, "down", "only node 1 misses its frames", func(s Sample) bool { return s.owes(n, 1, c.Nodes[n].Seeds) })
	}
	c.ready(1, "down", false)
	c.allGood("up")
	c.apart("lost")
	c.allGood("back")
	for _, n := range []int{0, 1} {
		c.count(n, "clear-part", zero, c.fail)
		c.inClear(n, "bare", "without the filter, wg0 gone")
	}
	c.allGood("after")
	// While wg0 is gone its address is too, and the port of the socket stays on it.
	for n, a := range []string{"10.78.0.1:32443", "10.78.0.2:32443", "10.78.0.3:32443"} {
		c.listens(n, a)
	}
	c.quiet("down", "lost", "bare")
	c.frames()
}

func checkRoutesMoved(c *Check) {
	c.allGood("before")
	for _, n := range []int{0, 1} {
		c.inClear(n, "open", "without the filter")
		c.inClear(n, "strong", "with rfc1122_strong_es alone")
		c.count(n, "clear-guarded", zero, c.fail)
	}
	c.finding(2, "plain-open", "without the filter a node takes a packet for its tunnel address on any card")
	c.knock(2, "plain-guarded", TCPSilent, false)
	c.knock(2, "spoofed-open", TCPSilent, false)
	c.knock(2, "spoofed-guarded", TCPSilent, false)
	c.apart("guarded")
	c.told("open", sourceRefused, "172.31.254.2", 2, "plain-open")
	c.quiet("open", "strong", "guarded")
	c.allGood("home")
	c.frames()
}

// keptRules are the filters of stateful: each has the block lines of docs/lab/Runbooks/05-mesh.md before rules that keep
// state. With nothing else the states float: that is the control, and it has to leak.
var keptRules = []struct {
	name   string
	floats bool
}{{"blocks", true}, {"lines", false}, {"narrow", false}}

func checkStateful(c *Check) {
	var troubled []string
	had, number := c.seededBy(), 0
	for _, family := range []string{"v4-", "v6-"} {
		for _, rules := range keptRules {
			l := family + rules.name
			number++
			had(number)
			if at, ok := c.changed(1, l+"-moved"); ok {
				c.underWay(l+"-moved", at)
			}
			for _, stage := range []string{l + "-moved-back", l + "-gone-back"} {
				c.allGood(stage)
				for n := range Nodes {
					c.bound(n, stage, rules.floats)
				}
			}
			for _, fault := range []string{l + "-moved", l + "-gone"} {
				troubled = append(troubled, fault)
				if rules.floats {
					c.leaks(fault)
				} else {
					c.keptIn(fault)
				}
			}
		}
	}
	had(number)
	c.quiet(troubled...)
	c.frames()
}

// bound: the open connections of node n have their states on wg0 alone, or in the control on every card.
func (c *Check) bound(n int, stage string, floats bool) {
	if floats {
		c.count(n, "floating-"+stage, some, c.unproven)
		return
	}
	c.count(n, "bound-"+stage, some, c.unproven)
	c.count(n, "floating-"+stage, zero, c.fail)
}

// leaks: behind rules that do not hold, an open connection went on in clear. Without that the silence behind the
// others proves nothing. Where the routes move, a load is under way, so data has to be there. An idle node without its wg0 is soon left with the
// ends of its connections, which need not have any, so there each packet counts, as it does behind the others.
func (c *Check) leaks(fault string) {
	kind := "data-"
	if strings.HasSuffix(fault, "-gone") {
		kind = "clear-"
	}
	for _, n := range losers(fault) {
		c.count(n, kind+fault, some, c.unproven)
	}
}

// keptIn: nothing was in clear at either end, no session was left, and the rules had packets to stop.
func (c *Check) keptIn(fault string) {
	for _, n := range []int{0, 1} {
		c.count(n, "clear-"+fault, zero, c.fail)
	}
	for _, n := range losers(fault) {
		c.count(n, "cut-"+fault, some, c.unproven)
	}
	c.apart(fault)
}

// losers are the nodes that lose their way: both when the routes move, node 1 when its wg0 goes.
func losers(fault string) []int {
	if strings.HasSuffix(fault, "-gone") {
		return []int{1}
	}
	return []int{0, 1}
}

func checkLockedKey(c *Check) {
	c.allGood("first")
	for _, e := range c.facts(0, "locked") {
		if e.Code != 0 || !strings.Contains(e.Text, "unavailable") || !strings.HasSuffix(e.Text, "mounted no") {
			c.unproven("the key was not away: %d entries, %s", e.Code, e.Text)
		}
	}
	for _, label := range []string{"after-empty", "after-nodir"} {
		c.count(0, label, zero, c.fail)
	}
	c.refusedStarts(0, 2)
	c.allGood("unlocked")
	c.count(0, "plain-in-send", some, c.unproven)
	c.count(0, "plain-in-raw", zero, c.fail)
	c.count(2, "wrong-key", some, c.fail)
	c.quiet("locked")
	c.frames()
	at := c.Nodes[0].Frames
	switch back := c.Nodes[2].Restored; {
	case len(back) == 0 && c.complete():
		c.unproven("the restored copy was not read")
	case len(back) > 0 && !slices.Equal(at, back):
		c.fail("the restored copy differs: %v, want %v", back, at)
	case len(back) > 0:
		c.note("the restored copy has all %d journals of node 0, byte-equal", len(back))
	}
}

// refusedStarts: node n's daemon was started that often where it has to refuse, and ended by itself.
func (c *Check) refusedStarts(n, want int) {
	tries := 0
	for _, e := range c.Nodes[n].Events {
		if e.What != "exit" || e.Name != Keyless {
			continue
		}
		tries++
		if e.Asked || e.Signal != "" || e.Code == 0 {
			c.fail("the daemon did not refuse its start by itself: status %d %s", e.Code, e.Signal)
		}
	}
	if tries != want && c.complete() {
		c.unproven("%d refused starts are on record, want %d", tries, want)
	}
}

func checkReplay(c *Check) {
	c.allGood("first")
	c.allGood("second")
	// Whoever has n1's address and its present lifetime is n1 for the others, one behind is not.
	c.knock(1, "control", TCPOpen, true)
	c.knock(1, "old-lifetime", TCPOpen, false)
	c.told("replayed", handshakeRefused, "10.78.0.2", 1, "old-lifetime")
	s, ok := c.span(1, "restarted")
	if ok && c.Nodes[1].readySince(s.from, s.to) {
		c.fail("node 1 was READY after its state was rolled back")
	}
	c.apart("restarted")
	if ok && !slices.ContainsFunc(c.Nodes[1].Events, func(e Event) bool {
		return e.What == "start" && e.Name == "daemon" && s.holds(e.T)
	}) {
		c.unproven("the rolled back daemon was not started")
	}
	c.quiet("between", "replayed", "restarted")
	c.allGood("again")
	c.frames()
}

func checkFamilySix(c *Check) {
	for _, p := range [][2]int{{0, 1}, {0, 2}, {1, 2}} {
		c.cut(p[0], p[1], "tunnel", false)
	}
	c.listens(0, "[fd78::1]:32443")
	c.knock(2, "other-family", TCPRefused, false)
	c.knock(2, "borrowed-address", TCPSilent, false)
	c.knock(2, "mesh-peer", TCPOpen, false)
	c.knock(2, "twin", TCPOpen, false)
	c.told("outside", sourceRefused, "fd78::9", 2, "mesh-peer")
	c.told("outside", handshakeRefused, "fd78::3", 2, "twin")
	c.quiet("outside")
	c.allGood("inside")
	c.knock(2, "control", TCPOpen, true)
	c.frames()
}
