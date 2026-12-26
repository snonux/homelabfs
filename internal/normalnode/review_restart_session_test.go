package normalnode

import (
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// A sees C's initial launch through the ordinary handshake. Its recovery
// hello is a later launch, under the same installed authority.
func reviewRestartHello(t *testing.T) (*simWorld, RestartSessions, cluster.Identity, transport.Frame) {
	t.Helper()
	w := newSimWorld(t, 9961)
	w.installBare()
	a := w.nodes[roleA]
	old := w.nodes[roleC].identity()
	next := old
	next.Incarnation = id(184)
	s := RestartSessions{Node: &Node{repl: a.r}}
	desc, err := s.Advertise()
	if err != nil {
		t.Fatal(err)
	}
	if s.Negotiate(next, id(185), desc) == nil {
		t.Fatal("no independently known predecessor")
	}
	if err := w.negotiate(roleA, old, "ordinary"); err != nil {
		t.Fatal(err)
	}
	if err := s.Negotiate(next, id(186), desc); err != nil {
		t.Fatal(err)
	}
	h, err := record.NormalAuthorityHash(w.authority)
	if err != nil {
		t.Fatal(err)
	}
	f := transport.Frame{Kind: transport.Status, Class: transport.Control, Session: id(186), Correlation: id(186), Connection: id(187), Source: next.Node, SourceIncarnation: next.Incarnation, Destination: a.launch.Node, DestinationIncarnation: a.launch.Incarnation, Binding: old.Incarnation, Body: h[:]}
	if err := s.Check(next, f, transport.Incoming); err != nil {
		t.Fatal(err)
	}
	return w, s, next, f
}

func TestReviewRestartChangedExpectation(t *testing.T) {
	w, s, next, f := reviewRestartHello(t)
	r := w.nodes[roleA].r
	if err := r.ExpectIncarnation(record.Launch{Node: next.Node, Incarnation: id(188)}); err != nil {
		t.Fatal(err)
	}
	if s.Check(next, f, transport.Incoming) == nil {
		t.Fatal("confirmed a predecessor that A no longer expects")
	}
}

func TestReviewRestartReinstalled(t *testing.T) {
	w, s, next, f := reviewRestartHello(t)
	if err := w.nodes[roleA].r.Install(w.authority); err != nil {
		t.Fatal(err)
	}
	if s.Check(next, f, transport.Incoming) == nil {
		t.Fatal("old restart session survived reinstallation")
	}
}

func TestReviewRestartClosedCandidate(t *testing.T) {
	w, s, next, f := reviewRestartHello(t)
	if err := w.nodes[roleA].r.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := s.Candidate(); ok {
		t.Error("closed replication still offered a restart candidate")
	}
	if s.Check(next, f, transport.Incoming) == nil {
		t.Error("closed replication confirmed predecessor")
	}
}
