package powercycle

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"git.buetow.org/homelabfs/internal/admin"
)

// Tail is how far one journal of its own a node has written, and that another node has all of it on its disk.
type Tail struct {
	Origin  string `json:"origin"`
	Journal string `json:"journal"`
	At      string `json:"at"`
	Through uint64 `json:"through"`
}

// Cut is what the drain found durable: each journal of each node, whole, at both other nodes.
type Cut struct {
	Tails []Tail `json:"tails"`
}

// look is the status of one daemon, and what it says against a clean stop.
type look struct {
	passes uint64
	tails  []Tail
	holds  []string
	owed   map[Tail]uint64 // where each of them ends here, by the tail without its Through
}

// readStatus takes the raw answer of the admin socket.
func readStatus(raw []byte) (admin.ReplicationLag, error) {
	var r admin.Response
	if err := json.Unmarshal(raw, &r); err != nil {
		return admin.ReplicationLag{}, fmt.Errorf("no status: %w", err)
	}
	if r.Error != "" || r.ReplicationLag == nil {
		return admin.ReplicationLag{}, errors.Join(errors.New("no status"), errors.New(r.Error))
	}
	return *r.ReplicationLag, nil
}

// Holds says what the status of the daemon at node has against the claim that both others have all that it wrote. Nothing is what it has to be.
func Holds(lag admin.ReplicationLag, node string, others []string) []string {
	return lookAt(lag, node, others).holds
}

// lookAt judges the status of the daemon at node, whose frames both others have to have. What it does not know holds the drain up.
func lookAt(lag admin.ReplicationLag, node string, others []string) look {
	l := look{passes: lag.Passes}
	hold := func(format string, a ...any) { l.holds = append(l.holds, fmt.Sprintf(format, a...)) }
	if !lag.Enabled || lag.Stopped != "" {
		hold("it delivers nothing: %s", lag.Stopped)
	}
	if !lag.Converged || lag.LastPassCut {
		hold("not all of its frames are at both other nodes")
	}
	l.holds = append(l.holds, sick(lag)...)
	at := map[string]bool{}
	for _, e := range lag.Entries {
		if e.State != "CURRENT" || e.FramesBehind != 0 || e.Through != e.OwedTail || e.FirstHole != 0 {
			hold("%s lacks frames of journal %s", e.ReplicaNode, e.StreamJournal)
		}
		if e.StreamOrigin == node {
			at[e.ReplicaNode] = true
		}
		l.tails = append(l.tails, Tail{Origin: e.StreamOrigin, Journal: e.StreamJournal, At: e.ReplicaNode, Through: e.Through})
	}
	for _, other := range others {
		if !at[other] {
			hold("it names nothing that %s has of it", other)
		}
	}
	slices.SortFunc(l.tails, compareTails)
	return l
}

// sick is what a status says against a node that serves with both others, whatever goes on meanwhile.
func sick(lag admin.ReplicationLag) (holds []string) {
	hold := func(format string, a ...any) { holds = append(holds, fmt.Sprintf(format, a...)) }
	if len(lag.Disconnected)+lag.DisconnectedOmitted != 0 {
		hold("it has no session with %v and %d more", lag.Disconnected, lag.DisconnectedOmitted)
	}
	if lag.Omitted+lag.CopiesOmitted+lag.MarkedOmitted != 0 {
		hold("its status has no room for all that it knows")
	}
	if len(lag.Copies) != 0 {
		hold("it does not rest on %d copies of other journals", len(lag.Copies))
	}
	if len(lag.Marked) != 0 || lag.MarkedUnread != "" {
		hold("%d journals on its disk have a mark or a note of a loss %s", len(lag.Marked), lag.MarkedUnread)
	}
	if lag.EarlierUnknown != "" {
		hold("it does not know all of its earlier journals: %s", lag.EarlierUnknown)
	}
	if lag.NotInstalled != nil {
		hold("no authority: %s", lag.NotInstalled.Reason)
	}
	if lag.EtcdGate == nil || lag.EtcdGate.State != "OPEN" {
		hold("its etcd gate is not open")
	}
	if tx := lag.Transactions; tx != nil && (tx.PartnerWait != nil || tx.Restart != "") {
		hold("a write waits for the partner, or the node for a new start")
	}
	switch t := lag.Takeover; {
	case t == nil:
		hold("it cannot be taken over, so no cold start would open it again")
	case t.Stopped != nil:
		hold("a takeover has stopped it: %s", t.Stopped.Reason)
	case t.Restart != "":
		hold("this launch can never lead again: %s", t.Restart)
	case t.Controller != nil && t.Controller.Attempt != "" && !t.Controller.Over:
		hold("attempt %s of a takeover is not over", t.Controller.Attempt)
	}
	return holds
}

func compareTails(a, b Tail) int {
	return slices.Compare([]string{a.Origin, a.Journal, a.At}, []string{b.Origin, b.Journal, b.At})
}

// settled says whether two looks at every daemon, one behind the other, show the same whole cut. Two passes of each lie between them, so one
// began behind the first look: a pass that was already on its way then may have read a journal before its last frame.
func settled(before, now map[string]look) (Cut, bool) {
	var cut Cut
	if len(before) != len(now) {
		return cut, false
	}
	for _, node := range slices.Sorted(maps.Keys(now)) {
		a, ok := before[node]
		b := now[node]
		if !ok || len(a.holds)+len(b.holds) != 0 || b.passes < a.passes+2 || !slices.Equal(a.tails, b.tails) {
			return cut, false
		}
		cut.Tails = append(cut.Tails, b.tails...)
	}
	slices.SortFunc(cut.Tails, compareTails)
	return cut, true
}

// of gives what the daemon at node said for the cut.
func (c Cut) of(node string) (out []Tail) {
	for _, t := range c.Tails {
		if t.Origin == node {
			out = append(out, t)
		}
	}
	return out
}

// short compares what a daemon that started again says of its own journals with the cut. A journal that it does not name is no proof of
// anything, and counts in unseen.
func (c Cut) short(lag admin.ReplicationLag, node string) (short []string, unseen int) {
	has := map[string]uint64{}
	for _, e := range lag.Entries {
		if e.StreamOrigin == node {
			has[e.StreamJournal] = max(has[e.StreamJournal], e.OwedTail)
		}
	}
	want := map[string]uint64{}
	for _, t := range c.of(node) {
		want[t.Journal] = t.Through
	}
	for _, journal := range slices.Sorted(maps.Keys(want)) {
		got, ok := has[journal]
		switch {
		case !ok:
			unseen++
		case got < want[journal]:
			short = append(short, fmt.Sprintf("journal %s ends at %d, and had %d at the power-off", journal, got, want[journal]))
		}
	}
	return short, unseen
}
