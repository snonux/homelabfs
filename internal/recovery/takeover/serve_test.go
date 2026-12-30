package takeover

// I5 and V1 over two nodes on paper (task ad5, T12). internal/normalnode has what a real node does with the two asks.

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

const served = "FINISHED"

// activates is what a node does with an ask of I5 or V1.
func (p *paper) activates(d *desk, q record.ReportAsk) ([]byte, error) {
	c, err := record.DecodeReportActive(q.Bytes)
	if err != nil {
		return nil, err
	}
	n := d.nodes[p.self.Node]
	ends := func(name string) ([]byte, error) {
		return record.EncodeReportServing(record.ReportServing{Ends: name + ":" + p.self.Node.String()})
	}
	if p.serves == nil {
		if at := p.manifestOf(d, q.Attempt); at == nil {
			return ends("no-manifest")
		} else if _, ok := p.stores[c.Activation.Authority]; !ok {
			return ends("no-successor")
		}
	}
	if had := n.facts.Activated; had == nil {
		n.facts.Activated = &c.Activation
		d.order = append(d.order, fmt.Sprintf("kept@%d", p.self.Node[15]))
	} else if !reflect.DeepEqual(*had, c.Activation) {
		return ends("activation-other")
	}
	hash, err := record.SeenActivationHash(c.Activation)
	if err != nil {
		return nil, err
	}
	says := record.ReportServing{Kept: hash}
	if q.What == record.ReportServe {
		if !d.serve {
			return ends(serveNotBuilt)
		}
		if p.serves == nil {
			p.serves = &c.Activation.Authority
			n.facts.Authority = p.stores[c.Activation.Authority]
			d.order = append(d.order, fmt.Sprintf("serves@%d", p.self.Node[15]))
		}
		says.Authority, says.Last, says.View = *p.serves, c.Through, c.View
	}
	if d.active != nil {
		if err := d.active(p, q.What, &c, &says); err != nil {
			return nil, err
		}
	}
	return record.EncodeReportServing(says)
}

func serving(t *testing.T) *desk { d := surveyed3(t); d.serve = true; return d }

// done: both kept the activation of etcd before either served, C before B, each once, and etcd has the attempt that finished.
func (d *desk) done(where string, a *Attempt) {
	d.t.Helper()
	if want := []string{"kept@3", "kept@4", "serves@4", "serves@3"}; !slices.Equal(d.order, want) {
		d.t.Fatalf("%s: %v", where, d.order)
	}
	by, active := d.activated()
	for _, n := range []byte{nodeB, nodeC} {
		if x := d.nodes[id(n)].facts.Activated; x == nil || x.Attempt != by || x.Authority != active || by != a.ID() {
			d.t.Fatalf("%s: node %d keeps %+v", where, n, x)
		}
	}
}

// The whole way: the attempt ends FINISHED, nobody has to look, and nothing stands as stopped or reserved. The broker was asked again.
func TestTheSuccessorIsServed(t *testing.T) {
	for _, node := range []byte{nodeB, nodeC} {
		d := serving(t)
		s := map[byte]func() *seat{nodeB: d.atB, nodeC: d.atC}[node]()
		a := s.start(d.command())
		at, err := a.Run(t.Context())
		if err != nil || at.Name() != served || !at.Over || at.Person || len(at.Stopped) != 0 || at.Reserved || at.String() != served+"; nobody needs to look" {
			t.Fatalf("%+v (%s), %v", at, a.detail, err)
		}
		d.done("the whole way", a)
		if d.b.again != 2 { // at each of the two
			t.Fatalf("the broker confirmed %d times", d.b.again)
		}
		if again, err := a.Run(t.Context()); err != nil || again.Name() != served {
			t.Fatal(again, err)
		}
		if at, there, err := s.Last(t.Context(), id(volume)); err != nil || there {
			t.Fatal("an attempt is shown behind the end:", at, err)
		}
		_, err = s.Start(t.Context(), d.command())
		if len(names(err)) == 0 {
			t.Fatal("a second takeover of the old authority:", err)
		}
	}
}

// No node has a server: the activation is kept at both, then the attempt waits for good, also in the log of a later process.
func TestNothingServesHere(t *testing.T) {
	d := surveyed3(t)
	disk := newDisk(t, 3, vfs.Lose, vfs.Lose)
	s := d.sit(launch(nodeC, lifeC), disk)
	a := s.start(d.command())
	if got := s.run(a); got != atI4 || !slices.Equal(d.order, []string{"kept@3", "kept@4"}) {
		t.Fatal(got, a.detail, d.order)
	}
	d.over("the same launch", s, a)
	_ = s.asks.Close()
	d.again(nodeC, 90)
	next := d.sit(launch(nodeC, 90), disk)
	if at, _, err := next.Last(t.Context(), id(volume)); err != nil || at.Name() != atI4 || at.Step != "V1" || !at.Over {
		t.Fatal(at, err)
	}
}

// A node that can serve no successor is found out while an end does no harm yet: at the command, and at the look before the transaction of
// I4. A controller that goes no further than C4 does not ask for it.
func TestWhoCannotServeIsRefusedBeforeTheCommit(t *testing.T) {
	cannot := Line{Name: BlockCannotServe, Reason: "a mount"}
	for _, n := range []byte{nodeB, nodeC} {
		d := serving(t)
		d.nodes[id(n)].facts.Blocks = []Line{cannot}
		if _, err := d.atC().Start(t.Context(), d.command()); !slices.Equal(names(err), []string{BlockCannotServe}) || len(d.asked) != 0 {
			t.Fatalf("node %d: %v", n, err)
		}
		d.close.Survey = nil
		s := d.atC()
		if got := s.run(s.start(d.command())); !strings.Contains(got, surveyNotBuilt) {
			t.Fatalf("node %d, up to C4: %s", n, got)
		}

		d = serving(t)
		s = d.atC()
		a := s.start(d.command())
		d.after = func(q ReportCall, _ *record.ReportPart) error {
			if q.Ask.What == record.ReportStored {
				d.nodes[id(n)].facts.Blocks = []Line{cannot}
			}
			return nil
		}
		if got := s.run(a); got != "NEEDS_OPERATOR("+BlockCannotServe+")" || len(d.order) != 0 {
			t.Fatalf("node %d behind I3: %s, %v", n, got, d.order)
		}
		if by, _ := d.activated(); by == a.ID() {
			t.Fatalf("node %d: activated", n)
		}
	}
}

// Each ask of I5 and V1, and its answer, is lost once; and etcd is away at each call. One takeover comes of it, in the same order.
func TestAWordIsLostBehindTheCommit(t *testing.T) {
	for _, lost := range []string{"ask", "answer", "etcd"} {
		for at := 1; ; at++ {
			d := serving(t)
			s := d.atC()
			a := s.start(d.command())
			n, hit := 0, false
			count := func(what uint8) error {
				if what < record.ReportActivated {
					return nil
				}
				if n++; n == at {
					hit = true
					return errors.New("lost")
				}
				return nil
			}
			switch lost {
			case "ask":
				d.before = func(q *ReportCall) error { return count(q.Ask.What) }
			case "answer":
				d.after = func(q ReportCall, _ *record.ReportPart) error { return count(q.Ask.What) }
			case "etcd":
				s.client.before = func(string) {
					if a.last(codeI4, nil) != nil {
						n++
						d.etcd.SetQuorum(n != at)
						hit = hit || n == at
					}
				}
			}
			got := s.run(a)
			if !hit {
				if at < 5 {
					t.Fatalf("%s: only %d places", lost, at-1)
				}
				break
			}
			if got != served {
				t.Fatalf("%s %d: %s (%s)", lost, at, got, a.detail)
			}
			d.done(fmt.Sprintf("%s %d", lost, at), a)
		}
	}
}

// Every write of the controller behind I4 fails, whole or in part, and the process lives: the same attempt comes to its end, and B and C
// are asked for nothing before I4 again.
func TestAWriteFailsBehindTheCommit(t *testing.T) {
	for at := 0; ; at++ {
		d := serving(t)
		disk := newDisk(t, uint64(at+1), vfs.Tear, vfs.Random)
		s := d.sit(launch(nodeC, lifeC), disk)
		a := s.start(d.command())
		s.client.activate = func(ctx context.Context, q coord.ActivateRequest) (coord.ActivatedClosure, error) {
			out, err := s.client.MemoryClient.Activate(ctx, q)
			disk.Left, disk.Part = at, 1
			return out, err
		}
		_, err := a.Run(t.Context())
		if !disk.Hit {
			if at < 12 || err != nil {
				t.Fatalf("only %d writes, %v", at, err)
			}
			return
		}
		disk.Left = -1
		d.before = func(q *ReportCall) error {
			if q.Ask.What < record.ReportActivated {
				t.Errorf("write %d: ask %d behind the commit", at, q.Ask.What)
			}
			return nil
		}
		if got := s.run(a); got != served {
			t.Fatalf("write %d: %s (%s)", at, got, a.detail)
		}
		d.done(fmt.Sprint("write ", at), a)
	}
}

// etcd is set back to a copy from before I4 at each call behind it. No node begins to serve after that, the attempt ends by the name of it, and
// no command makes a second successor, given at C or at B.
func TestEtcdIsSetBackBehindTheCommit(t *testing.T) {
	for at := 1; ; at++ {
		d := serving(t)
		s := d.atC()
		a := s.start(d.command())
		var old coord.MemoryRevision
		n, hit, had := 0, false, 0
		s.client.before = func(call string) {
			if call == "activate" {
				old = d.etcd.SaveRevision()
			}
			if a.last(codeI4, nil) == nil {
				return
			}
			if n++; n == at {
				hit, had = true, len(d.order)
				if err := d.etcd.RestoreRevision(old); err != nil {
					t.Fatal(err)
				}
			}
		}
		got := s.run(a)
		if !hit {
			if at < 5 {
				t.Fatalf("only %d calls", at-1)
			}
			return
		}
		s.client.before = nil
		if got != "NEEDS_OPERATOR(etcd-restored)" && got != served {
			t.Fatalf("call %d: %s (%s)", at, got, a.detail)
		}
		if got != served && len(d.order) != had {
			t.Fatalf("call %d: %v behind the copy, before it %d", at, d.order, had)
		}
		cmd := d.command()
		cmd.Supersedes = []record.UUID{a.ID()}
		if _, err := s.Start(t.Context(), cmd); !slices.Contains(names(err), BlockRestored) && !slices.Contains(names(err), BlockAuthority) {
			t.Fatalf("call %d, at C: %v", at, err)
		}
		if had >= 1 { // from the first receipt on another node knows it too
			b := d.atB()
			cmd.NodesGone = []record.UUID{id(nodeC)}
			if _, err := b.Start(t.Context(), cmd); !slices.Contains(names(err), BlockRestored) && !slices.Contains(names(err), BlockAuthority) {
				t.Fatalf("call %d, at B: %v", at, err)
			}
		}
	}
}

// What a node keeps is held against etcd by whoever looks: gone, of another attempt, or at another revision is one refusal, and one behind
// it is none.
func TestTheLookReadsWhatANodeKeeps(t *testing.T) {
	d := surveyed3(t)
	s := d.atC()
	o, err := s.client.Observe(t.Context(), id(volume))
	if err != nil {
		t.Fatal(err)
	}
	kept := record.SeenActivation{Attempt: id(77), Authority: record.Hash{7}, Manifest: record.Hash{8}, Revision: uint64(o.Activation.Revision) + 5, Sequencer: launch(nodeB, lifeB), Partner: launch(nodeC, lifeC), Lineage: []record.Hash{d.hash}}
	for _, n := range []byte{nodeB, nodeC} {
		d.nodes[id(n)].facts.Activated = &kept
		if _, err := s.Start(t.Context(), d.command()); !slices.Contains(names(err), BlockRestored) {
			t.Errorf("node %d keeps one that etcd lacks: %v", n, err)
		}
		d.nodes[id(n)].facts.Activated = nil
	}
	now := coord.Activation{Attempt: id(77), Authority: strings.Repeat("07", 1) + strings.Repeat("00", 31), Manifest: "08" + strings.Repeat("00", 31)}
	later := coord.Activation{Attempt: id(78), Authority: strings.Repeat("ab", 32), Lineage: []string{now.Authority}}
	other := now
	other.Manifest = strings.Repeat("00", 32)
	for what, x := range map[string]struct {
		is       coord.Activation
		revision int64
		lost     bool
	}{
		"the same": {now, int64(kept.Revision), false}, "the same, elsewhere": {now, int64(kept.Revision) + 1, true}, "another manifest": {other, int64(kept.Revision), true},
		"one behind it": {later, int64(kept.Revision) + 9, false}, "one behind it, and older": {later, int64(kept.Revision) - 1, true},
		"one of the same authority": {coord.Activation{Attempt: id(78), Lineage: []string{strings.Repeat("ab", 32)}}, int64(kept.Revision) + 9, true},
	} {
		if why := Lost(kept, x.is, x.revision); (why != "") != x.lost {
			t.Errorf("%s: %q", what, why)
		}
	}
	d.serve = true
	if got := s.run(s.start(d.command())); got != served {
		t.Fatal(got)
	}
}

// The broker does not confirm at I5: nobody serves, and the attempt waits by the name of the node. It goes on once the broker does.
func TestTheBrokerDoesNotConfirm(t *testing.T) {
	d := serving(t)
	s := d.atC()
	a := s.start(d.command())
	d.b.says = func() error { return WaitFor("close:"+id(nodeA).String(), errors.New("it lost the stop")) }
	if got := s.waits(a); got != "WAITING(close:"+id(nodeA).String()+")" || len(d.order) != 0 {
		t.Fatal(got, d.order)
	}
	d.b.says = nil
	if got := s.run(a); got != served {
		t.Fatal(got, a.detail)
	}
	d.done("behind the wait", a)
}

// A launch that nobody closed is named behind C4: nobody serves, also if it is not named any more.
func TestALaunchThatIsNamedBehindTheCommit(t *testing.T) {
	d := serving(t)
	s := d.atC()
	a := s.start(d.command())
	d.b.says = func() error { d.b.knows = append(d.b.knows, launch(nodeA, 77)); return errors.New("later") }
	if got := s.waits(a); got == "" || len(d.order) != 0 {
		t.Fatal(got, d.order)
	}
	d.b.says = nil
	for range 2 {
		if got := s.waits(a); got != "WAITING(discovery)" || len(d.order) != 0 {
			t.Fatal(got, d.order)
		}
		d.b.knows = nil
	}
}

// An emergency, a command to end, or a word of a node that is none ends the attempt behind I4. The next command does not begin another one:
// the same goes on. What a node says that is not what it was asked for is never a receipt.
func TestTheSameAttemptGoesOnBehindTheCommit(t *testing.T) {
	c := id(nodeC).String()
	for name, x := range map[string]struct {
		do   func(d *desk, s *seat)
		want string
	}{
		"an emergency": {func(_ *desk, s *seat) { s.emergency = errors.New("a fork") }, "NEEDS_OPERATOR(EMERGENCY)"},
		"another view": {func(d *desk, _ *seat) {
			d.active = func(p *paper, what uint8, _ *record.ReportActive, says *record.ReportServing) error {
				if what == record.ReportServe {
					says.View[0]++
				}
				return nil
			}
		}, "NEEDS_OPERATOR(serve-invalid:" + c + ")"},
		"another slot": {func(d *desk, _ *seat) {
			d.active = func(p *paper, what uint8, _ *record.ReportActive, says *record.ReportServing) error {
				if what == record.ReportServe {
					says.Last++
				}
				return nil
			}
		}, "NEEDS_OPERATOR(serve-invalid:" + c + ")"},
		"another activation": {func(d *desk, _ *seat) {
			d.active = func(p *paper, _ uint8, _ *record.ReportActive, says *record.ReportServing) error {
				says.Kept[0]++
				return nil
			}
		}, "NEEDS_OPERATOR(serve-invalid:" + id(nodeB).String() + ")"},
	} {
		d := serving(t)
		s := d.atC()
		a := s.start(d.command())
		s.client.before = func(string) {
			if a.last(codeI4, nil) != nil {
				s.client.before = nil
				x.do(d, s)
			}
		}
		at, err := a.Run(t.Context())
		if err != nil || at.Name() != x.want || !strings.Contains(at.Needs(), "the same attempt goes on") {
			t.Fatalf("%s: %s (%s), %v: %s", name, at.Name(), a.detail, err, at.Needs())
		}
		s.emergency, d.active = nil, nil
		b := s.start(d.command()) // it does not even have to name it
		if b.ID() != a.ID() {
			t.Fatalf("%s: another attempt %v", name, b.ID())
		}
		if got := s.run(b); got != served {
			t.Fatalf("%s: %s (%s)", name, got, b.detail)
		}
		d.done(name, a)
	}
}

// A person ends the attempt while the transaction is open, and it was made. The next command goes on with it.
func TestAnEndInTheOpenTransactionGoesOn(t *testing.T) {
	d := serving(t)
	s := d.atC()
	ctx, leave := context.WithCancel(t.Context())
	s.client.activate = func(_ context.Context, q coord.ActivateRequest) (coord.ActivatedClosure, error) {
		out, err := s.client.MemoryClient.Activate(t.Context(), q)
		leave()
		return out, errors.Join(err, coord.ErrUnavailable)
	}
	a := s.start(d.command())
	if _, err := a.Run(ctx); err == nil {
		t.Fatal("it went on")
	}
	if at, err := s.End(t.Context(), id(volume), a.ID()); err != nil || !at.Over || at.Step != "I4" {
		t.Fatal(at, err)
	}
	b := s.start(d.command())
	if got := s.run(b); b.ID() != a.ID() || got != served {
		t.Fatal(got, b.detail)
	}
	d.done("behind the end", a)
}

// B or C is started again at each call behind I4: the launch in the activation is over. The attempt ends by the name of that, or it
// came to its end before. A command at the node that is left, and one at the new launch, say what helps, and nobody makes a second successor.
func TestALaunchOfTheActivationIsOver(t *testing.T) {
	for _, node := range []byte{nodeB, nodeC} {
		ended := 0
		for at := 1; ; at++ {
			d := serving(t)
			disk := newDisk(t, 3, vfs.Lose, vfs.Lose)
			from := map[byte]byte{nodeB: nodeC, nodeC: nodeB}[node] // the controller is at the other one
			life := map[byte]byte{nodeB: lifeB, nodeC: lifeC}[from]
			s := d.sit(launch(from, life), disk)
			a := s.start(d.command())
			n, hit := 0, false
			s.client.before = func(string) {
				if a.last(codeI4, nil) == nil {
					return
				}
				if n++; n == at {
					hit = true
					d.again(node, 91)
				}
			}
			got := s.stops(a)
			if !hit {
				break
			}
			if s.client.before = nil; got == served {
				continue
			}
			if ended++; got != "NEEDS_OPERATOR(successor-launch-over:"+id(node).String()+")" || !strings.Contains(a.over.Needs(), "T14") {
				t.Fatalf("node %d, call %d: %s (%s)", node, at, got, a.detail)
			}
			_ = s.asks.Close()
			d.again(from, 92)
			later := d.sit(launch(from, 92), disk)
			if at, _, err := later.Last(t.Context(), id(volume)); err != nil || at.Name() != "NEEDS_OPERATOR("+reasonNotServed+")" || !strings.Contains(at.Needs(), "T14") {
				t.Fatal(at, err)
			}
			if d.papers[id(from)].serves != nil { // then it does not run under the old authority any more
				continue
			}
			cmd := d.command()
			cmd.Supersedes = []record.UUID{a.ID()}
			if _, err := later.Start(t.Context(), cmd); !slices.Contains(names(err), BlockSucceeded) || !slices.Contains(names(err), BlockSuccessorOver) {
				t.Fatalf("node %d, call %d: %v", node, at, err)
			}
		}
		if ended < 2 {
			t.Fatalf("node %d: only %d places", node, ended)
		}
	}
}

// Both launches live, and the attempt is of the controller at C. A command at B is refused by the name of that, and C goes on.
func TestTheSuccessorIsOfAnotherController(t *testing.T) {
	d := serving(t)
	s := d.atC()
	a := s.start(d.command())
	s.client.before = func(string) {
		if a.last(codeI4, nil) != nil {
			s.emergency = errors.New("a fork")
		}
	}
	if got := s.run(a); got != "NEEDS_OPERATOR(EMERGENCY)" {
		t.Fatal(got)
	}
	s.client.before, s.emergency = nil, nil
	b := d.atB()
	cmd := d.command()
	cmd.Supersedes, cmd.NodesGone = []record.UUID{a.ID()}, []record.UUID{id(nodeC)}
	if _, err := b.Start(t.Context(), cmd); !slices.Contains(names(err), BlockSucceeded) || !slices.Contains(names(err), BlockSuccessorElsewhere) || slices.Contains(names(err), BlockSuccessorOver) {
		t.Fatal(err)
	}
	if got := s.run(s.start(d.command())); got != served {
		t.Fatal(got)
	}
	d.done("behind B's command", a)
}
