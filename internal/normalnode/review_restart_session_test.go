package normalnode

import (
	"bytes"
	"slices"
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

// A hello can neither displace a live ordinary session nor change the
// ordinary pin. Once the old session drains, stick to a single successor.
func TestReviewRestartDrained(t *testing.T) {
	w := newSimWorld(t, 9962)
	w.installBare()
	r := w.nodes[roleA].r
	s := RestartSessions{Node: &Node{repl: r}}
	old := w.nodes[roleC].identity()
	next := old
	next.Incarnation = id(184)
	hello, err := s.Advertise()
	if err != nil {
		t.Fatal(err)
	}
	ordinary, err := r.Authorizer().Advertise()
	if err != nil {
		t.Fatal(err)
	}
	r.pinFirst(old)
	if err := r.Open(old, id(183), ordinary); err != nil {
		t.Fatal(err)
	}
	if s.Negotiate(next, id(185), hello) == nil || r.excluding(old.Node) {
		t.Fatal("excluded during ordinary session")
	}
	r.CloseSession(id(183))
	if s.Negotiate(old, id(186), hello) == nil || s.Negotiate(next, id(187), ordinary) == nil || r.excluding(old.Node) {
		t.Fatal("wrong hello changed the latch")
	}
	if err := s.Negotiate(next, id(188), hello); err != nil {
		t.Fatal(err)
	}
	other := next
	other.Incarnation = id(189)
	if s.Negotiate(other, id(190), hello) == nil {
		t.Fatal("successor replaced")
	}
	if err := s.Negotiate(next, id(191), hello); err != nil {
		t.Fatal("same successor retry", err)
	}
	if w.negotiate(roleA, old, "old-again") == nil || r.Open(old, id(192), ordinary) == nil {
		t.Fatal("old session returned")
	}
	if l, ok := r.Authorizer().Expected(old.Node); !ok || l.Incarnation != old.Incarnation {
		t.Fatal("ordinary pin replaced")
	}
}

func TestReviewRestartStatusMismatch(t *testing.T) {
	_, s, next, f := reviewRestartHello(t)
	for name, edit := range map[string]func(*transport.Frame){
		"predecessor": func(f *transport.Frame) { f.Binding = id(197) },
		"authority":   func(f *transport.Frame) { f.Body = make([]byte, len(f.Body)) },
		"correlation": func(f *transport.Frame) { f.Correlation = id(198) },
		"direction":   func(f *transport.Frame) { f.Kind = transport.StatusReply },
		"class":       func(f *transport.Frame) { f.Class = transport.Live },
	} {
		bad := f
		edit(&bad)
		if s.Check(next, bad, transport.Incoming) == nil {
			t.Error(name)
		}
	}
	if err := s.Check(next, f, transport.Incoming); err != nil {
		t.Fatal(err)
	}
}

func TestReviewRestartScope(t *testing.T) {
	for _, extra := range []bool{false, true} {
		w := newSimWorld(t, 9963)
		a := &w.authority
		if extra {
			a.Admitted = append(slices.Clone(a.Admitted), id(199))
			slices.SortFunc(a.Admitted, func(a, b record.UUID) int { return bytes.Compare(a[:], b[:]) })
		} else {
			v := a.Volumes[0]
			v.Volume = id(200)
			a.Volumes = append(a.Volumes, v)
			slices.SortFunc(a.Volumes, func(a, b record.NormalVolume) int { return bytes.Compare(a.Volume[:], b.Volume[:]) })
		}
		w.installBare()
		r := w.nodes[roleA].r
		s := RestartSessions{Node: &Node{repl: r}}
		old := w.nodes[roleC].identity()
		next := old
		next.Incarnation = id(184)
		r.pinFirst(old)
		hello, err := s.Advertise()
		if err == nil && s.Negotiate(next, id(185), hello) == nil {
			t.Errorf("accepted %d volumes %d nodes", len(a.Volumes), len(a.Admitted))
		}
		if r.excluding(old.Node) {
			t.Error("wrong scope changed exclusion")
		}
	}
}
