package nativesuite

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
)

// What the daemon logs of a node that its interface has no way to, and once it has (internal/daemoncli/replinterface.go).
const (
	wayLost = "security: the replication does not leave its interface"
	wayBack = "security: the way of the replication is back on its interface"
)

// wayLine is such a line of the daemon's log.
type wayLine struct {
	Time  time.Time `json:"time"`
	Msg   string    `json:"msg"`
	Node  string    `json:"node"` // its address in the tunnel
	Error string    `json:"error"`
}

func (l wayLine) lost() bool { return strings.HasPrefix(l.Msg, wayLost) }

func wayLines(name string) ([]wayLine, error) {
	raw, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	var out []wayLine
	for line := range bytes.Lines(raw) {
		var l wayLine
		if json.Unmarshal(line, &l) == nil && (l.lost() || strings.HasPrefix(l.Msg, wayBack)) {
			out = append(out, l)
		}
	}
	return out, nil
}

// moves are the changes of the way in interface-key. The stage of that name begins just before the change, and
// the stage NAME-back just before it is taken back. peers are, for each node, those that it has no way to in
// between. It says so of whom it has a connection with or connects to. must are those of whom that is sure: who
// lost its way first in a pair ends the connections of the two, and the transport ends each that was idle for 30 s,
// which the ones under load are not. seeds is how many seeded journals each node had by then; busy says that node 1
// was sending the last one to node 0.
var moves = []struct {
	name        string
	peers, must [Nodes][]int
	seeds       int
	busy        bool
}{
	{"gone", tunnelGone, tunnelGone, 1, false},
	{"moved", routesMoved, [Nodes][]int{0: {1}, 2: {0}}, 1, false},
	{"busy-gone", tunnelGone, [Nodes][]int{1: {0}}, 2, true},
	{"busy-moved", routesMoved, [Nodes][]int{1: {0}}, 3, true},
}

var (
	tunnelGone  = [Nodes][]int{1: {0, 2}}
	routesMoved = [Nodes][]int{{1}, {0}, {0}}
)

// changed is when the guest's script began to take node n's way away. The daemon can notice before it is done.
func (c *Check) changed(n int, label string) (at time.Time, ok bool) {
	for _, e := range c.facts(n, "changed-"+label) {
		var begun, done float64
		if _, err := fmt.Sscanf(e.Text, "%f %f", &begun, &done); err != nil {
			c.unproven("node %d, %s: no time of the change: %q", n, label, e.Text)
			return at, false
		}
		at, ok = time.UnixMicro(int64(begun*1e6)), true
	}
	return at, ok
}

// said is the first line of node n's daemon in the stage that the way to that address is lost, or that it is back.
func (c *Check) said(n int, stage, address string, lost bool, since time.Time) (time.Time, bool) {
	s, ok := c.span(n, stage)
	for _, l := range c.Nodes[n].Ways {
		if ok && s.holds(l.Time) && l.lost() == lost && l.Node == address && !l.Time.Before(since) {
			return l.Time, true
		}
	}
	return time.Time{}, false
}

// ways: the daemon of node n said after the change that the way to each of these nodes is lost, and after the
// repair that it is back.
func (c *Check) ways(n int, stage string, since time.Time, peers, must []int) {
	for _, p := range peers {
		address := tunnelNodes[p].Replication
		at, lost := c.said(n, stage, address, true, since)
		switch {
		case lost:
			c.note("node %d, %s: the log says that the way to %s is lost %.2f s after the change began", n, stage, address, at.Sub(since).Seconds())
		case slices.Contains(must, p):
			c.absent(n, stage, "the log says that the way to "+address+" is lost")
		default:
			c.note("node %d, %s: no word of the way to %s: no connection was left to look at, and node %d is the one that connects", n, stage, address, p)
			continue
		}
		if at, back := c.said(n, stage+"-back", address, false, since); back {
			c.note("node %d, %s: the log says at %s that the way to %s is back", n, stage, at.Format(time.TimeOnly), address)
		} else {
			c.absent(n, stage+"-back", "the log says that the way to "+address+" is back")
		}
	}
}

// strayWays: what a daemon says of its interface where nothing of the kind happened is a fault.
func (c *Check) strayWays() {
	for n, r := range c.Nodes {
		for _, l := range r.Ways {
			stage, expected := r.stageAt(l.Time), false
			for _, m := range moves {
				if stage == m.name && l.lost() || stage == m.name+"-back" && !l.lost() {
					expected = slices.ContainsFunc(m.peers[n], func(p int) bool { return tunnelNodes[p].Replication == l.Node })
				}
			}
			if !expected {
				c.fail("node %d, %s: the log has, for %s: %s %s", n, stage, l.Node, l.Msg, l.Error)
			}
		}
	}
}

// seededBy gives what makes the first count seeded journals of each node the ones that a stage is judged by,
// since those of later stages were not there yet.
func (c *Check) seededBy() func(count int) {
	var all [Nodes][]Seed
	for n := range all {
		all[n] = c.Nodes[n].Seeds
	}
	return func(count int) {
		for n := range all {
			c.Nodes[n].Seeds = all[n][:min(count, len(all[n]))]
		}
	}
}

// underWay: when the way between nodes 0 and 1 went, node 0 had a part of node 1's last seeded journal, not all.
func (c *Check) underWay(stage string, at time.Time) {
	through, all := uint64(0), uint64(0)
	for _, v := range c.Nodes[1].Samples {
		if v.T.Before(at) && v.Err == "" {
			through, all = v.sent(1, 0, c.Nodes[1].Seeds)
		}
	}
	say := c.note
	if through == 0 || through >= all {
		say = c.unproven
	}
	say("%s: node 0 had %d of the %d frames of node 1's journal when the way went", stage, through, all)
}

// goesOn: node n was READY through the stage, but for blinks.
func (c *Check) goesOn(n int, stage string) {
	s, ok := c.span(n, stage)
	if !ok {
		return
	}
	r := c.Nodes[n]
	away, from, is := time.Duration(0), s.from, r.ready(s.from)
	for _, l := range r.Ready {
		if !s.holds(l.Time) {
			continue
		}
		if !is {
			away += l.Time.Sub(from)
		}
		from, is = l.Time, l.Ready
	}
	if !is {
		away += s.to.Sub(from)
	}
	if away > blink {
		c.fail("node %d, %s: not READY for %.0f s", n, stage, away.Seconds())
		return
	}
	c.sees(n, stage, "it has a session with both others", func(v Sample) bool { return v.Err == "" && len(v.Disconnected) == 0 })
	c.note("node %d, %s: READY for %.0f s, away for %.1f s of them", n, stage, s.to.Sub(s.from).Seconds(), away.Seconds())
}

func checkInterfaceKey(c *Check) {
	c.refusedStarts(1, 2)
	for _, v := range []struct{ label, reason string }{{"down", "interface wg0 is down"}, {"gone", "interface wg0: "}} {
		for _, e := range c.facts(1, "said-"+v.label) {
			if !strings.Contains(e.Text, v.reason) {
				c.fail("the refused start with wg0 %s does not say why: %s", v.label, e.Text)
			} else {
				c.note("the refused start with wg0 %s: %s", v.label, e.Text)
			}
		}
		c.count(1, "left-"+v.label, zero, c.fail)
	}
	had := c.seededBy()
	had(1)
	c.allGood("start")
	for _, stage := range []string{"healthy", "six"} {
		for n := range Nodes {
			c.goesOn(n, stage)
		}
	}
	for _, m := range moves {
		had(m.seeds)
		c.apart(m.name)
		c.allGood(m.name + "-back")
		for n, peers := range m.peers {
			if len(peers) > 0 {
				at, _ := c.changed(n, m.name)
				c.ways(n, m.name, at, peers, m.must[n])
				if m.busy && n == 1 {
					c.underWay(m.name, at)
				}
			}
			c.count(n, "seen-"+m.name, some, c.unproven) // tcpdump saw the probes that carry nothing
			c.count(n, "late-"+m.name, zero, c.fail)
			c.count(n, "reset-"+m.name, zero, c.fail) // the daemon's own end of a connection, however early, has none
			for _, e := range c.facts(n, "early-"+m.name) {
				c.note("node %d, %s: %d packets with data in clear until 2 s after the change%s", n, m.name, e.Code, e.Text)
			}
		}
	}
	had(len(moves)) // all of them
	c.strayWays()
	c.listens(0, "[fd78::1]:32443")
	c.quiet("gone", "moved", "busy-gone", "busy-moved")
	c.frames()
}
