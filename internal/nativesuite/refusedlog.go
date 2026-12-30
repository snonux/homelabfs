package nativesuite

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"git.buetow.org/homelabfs/internal/transport"
)

// What the security log of a daemon calls the refusals that this suite provokes (docs/Security.md).
const (
	sourceRefused    = "transport-source-refused"    // an address of no node
	handshakeRefused = "transport-handshake-refused" // a node's address, and a claim that does not fit
)

// greetings are what one knock at an open port sends, each on a connection of its own.
const greetings = 3

// securityLine is a line of the daemon's security log (all_origin_security_log): what one
// address was refused for since the line before, at most one in 10 s.
type securityLine struct {
	Time   time.Time `json:"time"`
	Msg    string    `json:"msg"`
	Reason string    `json:"reason"`
	New    int       `json:"new"`
	Last   string    `json:"last"` // the last event's fixed fields, as KEY=VALUE
}

func (l securityLine) field(key string) string {
	for f := range strings.FieldsSeq(l.Last) {
		if v, ok := strings.CutPrefix(f, key+"="); ok {
			return v
		}
	}
	return ""
}

// incoming says that the other side had opened the connection, as a knock does.
func (l securityLine) incoming() bool {
	return l.field("direction") == fmt.Sprint(uint8(transport.Incoming))
}

func securityLines(name string) ([]securityLine, error) {
	raw, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	var out []securityLine
	for line := range bytes.Lines(raw) {
		var l securityLine
		if json.Unmarshal(line, &l) == nil && l.Reason != "" && strings.HasPrefix(l.Msg, "security: ") {
			out = append(out, l)
		}
	}
	return out, nil
}

// told wants the refusals of these knocks of node from in the log of node 0, in the stage in
// which they were made: under that reason, with the address that they came from. It counts all
// of them, so that no knock hides behind another one from the same address. A knock that did
// not reach the port, or got in, is judged by knock alone.
func (c *Check) told(stage, reason, source string, from int, labels ...string) {
	want := 0
	for _, e := range c.Nodes[from].Events {
		if e.What == "knock" && slices.Contains(labels, e.Name) && e.TCP == TCPOpen && !e.OK {
			want += greetings
		}
	}
	s, ok := c.span(0, stage)
	if want == 0 || !ok {
		return
	}
	found := 0
	for i, l := range c.Nodes[0].Security {
		if s.holds(l.Time) && l.Reason == reason && l.field("source") == source && l.incoming() {
			found += l.New
			c.claimed = append(c.claimed, i)
		}
	}
	if who := strings.Join(labels, ", "); found < want {
		c.fail("%s: the log of node 0 has %d refusals %s of %s, want %d", who, found, reason, source, want)
	} else {
		c.note("%s: the log of node 0 has %d refusals %s of %s", who, found, reason, source)
	}
}

// quiet tells what else the security logs have. In ordinary operation that ought to be nothing,
// so it is a finding there; troubled are the stages with a fault, where it only is a fact.
// It decides nothing.
func (c *Check) quiet(troubled ...string) {
	type kind struct{ stage, what string }
	loud := false
	for n, r := range c.Nodes {
		var order []kind
		counts := map[kind]int{}
		for i, l := range r.Security {
			if n == 0 && slices.Contains(c.claimed, i) {
				continue
			}
			k := kind{r.stageAt(l.Time), fmt.Sprintf("%s, direction %s, source %s", l.Reason, l.field("direction"), l.field("source"))}
			if counts[k] == 0 {
				order = append(order, k)
			}
			counts[k] += l.New
		}
		for _, k := range order {
			if slices.Contains(troubled, k.stage) {
				c.note("node %d, %s: its security log has %d %s", n, k.stage, counts[k], k.what)
				continue
			}
			loud = true
			c.note("FINDING (the security log is not quiet in ordinary operation): node %d, %s: %d %s", n, k.stage, counts[k], k.what)
		}
	}
	if !loud {
		c.note("the security logs are quiet in ordinary operation")
	}
}

// stageAt is the stage that ran at t.
func (r NodeRecord) stageAt(t time.Time) string {
	name := "start"
	for _, e := range r.Events {
		if e.What == "stage" && !e.T.After(t) {
			name = e.Name
		}
	}
	return name
}
