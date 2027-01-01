package takeover

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
)

const atC4 = "WAITING(survey-not-built)"

func waitsFor(node byte) string { return "WAITING(open-after-C3:" + id(node).String() + ")" }

// broker stands for C3. It has the proofs that a test gives it, and says done for whatever it was asked: what it
// did not prove is for C4 to find.
type broker struct {
	w       *world
	domains []fence.Domain
	knows   []record.Launch // that it names beside A and the launches that live
	replies []fence.Reply
	proofs  []fence.Attestation
	refused map[record.Hash]bool // attestations that the verifier does not take
	err     error                // of the domains
	asked   int
	class   uint8 // of its evidence, 0 for an acknowledgement
	onAsk   func()
	again   int          // answers to the question of I5
	says    func() error // in place of the next of them
}

func (b *broker) Again(context.Context, Case) ([]transition.Evidence, error) {
	if b.says != nil {
		if err := b.says(); err != nil {
			return nil, err
		}
	}
	b.again++
	return []transition.Evidence{{Class: transition.ClassFence, Digest: record.Hash{33}, Locator: make([]byte, 32)}}, nil
}

func (b *broker) StoredBytes(context.Context, record.UUID, record.UUID) ([]record.Hash, error) {
	return nil, nil
}

func (b *broker) tells(context.Context, record.NormalAuthority, [2]record.Launch) ([]fence.Domain, error) {
	b.w.mu.Lock()
	defer b.w.mu.Unlock()
	launches := append([]record.Launch{launch(nodeA, lifeA)}, b.knows...)
	for _, n := range b.w.nodes {
		launches = append(launches, n.facts.By)
	}
	out := slices.Clone(b.domains)
	for _, l := range launches {
		out = append(out, fence.Domain{Key: fence.Key{Kind: fence.OriginChoice, Launch: l, Predecessor: b.w.hash}})
	}
	return out, b.err
}

func (b *broker) evidence() []transition.Evidence {
	return []transition.Evidence{{Class: cmp.Or(b.class, transition.ClassAcknowledge), Digest: record.Hash{3}, Locator: make([]byte, 32)}}
}

func (b *broker) Exclude(context.Context, Case, record.UUID) (transition.Outcome, error) {
	if b.asked++; b.onAsk != nil {
		b.onAsk()
	}
	return transition.Outcome{Evidence: b.evidence()}, nil
}

func (b *broker) Verify(context.Context, record.UUID, record.UUID, []transition.Evidence) (bool, error) {
	return true, nil
}

type attests struct{ b *broker }

func (v attests) Verify(a fence.Attestation) error {
	if v.b.refused[a.Ref] {
		return errors.New("a bad signature")
	}
	return nil
}

func proof(l record.Launch, n byte, views ...record.UUID) fence.Attestation {
	return fence.Attestation{Ref: record.Hash{n}, Launch: l, Views: views}
}

// fenced is a world whose controllers go to C4, with a proof that A is over.
func fenced(t *testing.T) (*world, *broker) {
	t.Helper()
	w := closing(t)
	b := &broker{w: w, proofs: []fence.Attestation{proof(launch(nodeA, lifeA), 1)}, refused: map[record.Hash]bool{}}
	w.close.Exclusion = &Exclusion{Step: b, Verifier: attests{b},
		Domains: b.tells,
		Proofs: func(context.Context, Case) ([]fence.Reply, []fence.Attestation, error) {
			return b.replies, b.proofs, nil
		}}
	return w, b
}

// waits runs an attempt until it waits for the third time, and says for what.
func (s *seat) waits(a *Attempt) string {
	s.w.t.Helper()
	ctx, leave := context.WithCancel(s.w.t.Context())
	defer leave()
	from := s.clock.waits
	s.clock.onWait = func(n int) {
		if n >= from+3 {
			s.clock.stuck = true
			leave()
		}
	}
	defer func() { s.clock.onWait, s.clock.stuck = nil, false }()
	at, err := a.Run(ctx)
	if err == nil && !at.Over {
		s.w.t.Fatalf("%v", at)
	}
	return at.Name()
}

func (s *seat) closedBy(t *testing.T, a *Attempt) map[fence.Key]fence.Completion {
	t.Helper()
	all, err := s.asks.Closed(a.ID())
	if err != nil {
		t.Fatal(err)
	}
	out := map[fence.Key]fence.Completion{}
	for _, c := range all {
		out[c.Domain] = c
	}
	if len(out) != len(all) {
		t.Fatal("a domain was closed twice")
	}
	return out
}

// B and C are closed by their answers, A by the exclusion, and each close has its record. Then the attempt
// ends, and nothing of S1 is begun.
func TestToC4AndNoFurther(t *testing.T) {
	for _, self := range []record.Launch{launch(nodeB, lifeB), launch(nodeC, lifeC)} {
		w, b := fenced(t)
		s := w.sit(self, newDisk(t, 1, vfs.Lose, vfs.Lose))
		a := s.start(w.command())
		if got := s.run(a); got != atC4 || b.asked != 1 {
			t.Fatal(got, b.asked)
		}
		closed := s.closedBy(t, a)
		for _, l := range []record.Launch{launch(nodeA, lifeA), launch(nodeB, lifeB), launch(nodeC, lifeC)} {
			for _, k := range participant.Rights(w.authority, w.hash, l) {
				want := fence.Completion{Method: fence.Cooperative}
				if l.Node == id(nodeA) {
					want = fence.Completion{Method: fence.Fenced, Ref: record.Hash{1}}
				}
				if c, ok := closed[k]; !ok || c.Method != want.Method || c.Ref != want.Ref {
					t.Errorf("%s: %+v", k, c)
				}
				delete(closed, k)
			}
		}
		if len(closed) != 0 {
			t.Fatalf("closed too: %v", closed)
		}
		for _, r := range a.log.Records() {
			if r.Step > codeC4 {
				t.Fatalf("%+v", r)
			}
		}
	}
}

// Whatever C3 says, C4 waits by the name of the node until every right and every view of every launch is
// closed as a whole, and goes on once it is.
func TestC4WaitsForEachLaunch(t *testing.T) {
	view := func(l record.Launch, n byte, mounted bool) fence.Domain {
		return fence.Domain{Key: fence.Key{Kind: fence.View, Launch: l, View: id(n)}, Mounted: mounted}
	}
	a, b, c, older := launch(nodeA, lifeA), launch(nodeB, lifeB), launch(nodeC, lifeC), launch(nodeC, 88)
	for what, x := range map[string]struct {
		domains []fence.Domain
		set     func(*broker)
		waits   byte
		cure    func(*broker)
	}{
		"no proof for A":              {nil, func(b *broker) { b.proofs = nil }, nodeA, func(b *broker) { b.proofs = []fence.Attestation{proof(a, 1)} }},
		"a proof that is not taken":   {nil, func(b *broker) { b.refused[record.Hash{1}] = true }, nodeA, func(b *broker) { b.refused = nil }},
		"a proof for another launch":  {nil, func(b *broker) { b.proofs[0].Launch.Incarnation = id(77) }, nodeA, func(b *broker) { b.proofs[0].Launch = a }},
		"a view of A not covered":     {[]fence.Domain{view(a, 50, true)}, func(*broker) {}, nodeA, func(b *broker) { b.proofs = append(b.proofs, proof(a, 2, id(50))) }},
		"a view of B without a close": {[]fence.Domain{view(b, 50, false)}, func(*broker) {}, nodeB, nil},
		"a mounted view that answered": {[]fence.Domain{view(b, 50, true)}, func(x *broker) { x.replies = []fence.Reply{{Domain: x.domains[0].Key, Answer: fence.AnswerClosed}} }, nodeB, func(x *broker) {
			x.proofs = append(x.proofs, proof(b, 2, id(50)))
		}},
		"half by an answer, half by an exclusion": {[]fence.Domain{view(b, 50, false), view(b, 51, false)}, func(x *broker) {
			x.replies, x.proofs = []fence.Reply{{Domain: x.domains[0].Key, Answer: fence.AnswerClosed}}, append(x.proofs, proof(b, 2, id(51)))
		}, nodeB, func(x *broker) { x.proofs = append(x.proofs, proof(b, 3, id(50), id(51))) }},
		"an earlier launch of C that no log has": {[]fence.Domain{{Key: fence.Key{Kind: fence.OriginChoice, Launch: older}}}, func(x *broker) { x.proofs = append(x.proofs, proof(c, 2)) }, nodeC, func(x *broker) {
			x.proofs = append(x.proofs, proof(older, 3))
		}},
	} {
		w, k := fenced(t)
		for _, d := range x.domains {
			d.Predecessor = w.hash
			k.domains = append(k.domains, d)
		}
		x.set(k)
		s := w.atC()
		at := s.start(w.command())
		// The answers of a view have the promise of the attempt.
		k.onAsk = func() {
			for i := range k.replies {
				k.replies[i].Promise = w.sent(at.ID())[0]
			}
		}
		if got := s.waits(at); got != waitsFor(x.waits) {
			t.Errorf("%s: %s", what, got)
			continue
		}
		if x.cure == nil {
			x.cure = func(b *broker) {
				b.replies = []fence.Reply{{Domain: b.domains[0].Key, Answer: fence.AnswerClosed, Promise: w.sent(at.ID())[0]}}
			}
		}
		x.cure(k)
		if got := s.run(at); got != atC4 {
			t.Errorf("%s, cured: %s", what, got)
		}
		ways := map[record.Launch]fence.Method{}
		for key, c := range s.closedBy(t, at) {
			if way, ok := ways[key.Launch]; ok && way != c.Method {
				t.Errorf("%s: %s is closed in two ways", what, key.Launch.Node)
			}
			ways[key.Launch] = c.Method
		}
	}
}

// What cannot be told is no empty inventory, and one of another authority is a fault.
func TestC4NeedsTheWholeInventory(t *testing.T) {
	w, b := fenced(t)
	s := w.atC()
	b.err = errors.New("a journal cannot be read")
	a := s.start(w.command())
	if got := s.waits(a); got != BlockDiscovery {
		t.Fatal(got)
	}
	b.err, b.domains = nil, []fence.Domain{{Key: fence.Key{Kind: fence.OriginChoice, Launch: launch(nodeC, 88), Predecessor: record.Hash{9}}}}
	if at, err := a.Run(t.Context()); err == nil {
		t.Fatal(at)
	}
	b.domains = nil
	if got := s.run(a); got != atC4 {
		t.Fatal(got)
	}
}

// A view that refuses the promise for good ends the attempt, though everything else is proved.
func TestARefusalAtC3EndsTheAttempt(t *testing.T) {
	for answer, want := range map[fence.Answer]string{fence.AnswerSuperseded: "SUPERSEDED(refused-at-C3)", fence.AnswerLowRevision: "SUPERSEDED(refused-at-C3)", fence.AnswerConflict: "QUARANTINED(conflict-at-C3)"} {
		w, b := fenced(t)
		b.domains = []fence.Domain{{Key: fence.Key{Kind: fence.View, Launch: launch(nodeA, lifeA), View: id(50), Predecessor: w.hash}}}
		b.proofs[0].Views = []record.UUID{id(50)}
		b.replies = []fence.Reply{{Domain: b.domains[0].Key, Answer: answer, Epoch: 9, Term: 9}}
		s := w.atC()
		a := s.start(w.command())
		if got := s.run(a); got != want {
			t.Errorf("answer %d: %s", answer, got)
		}
	}
}

// The controller at C was started again, so C had an earlier launch, which can have rights. The new launch answers
// C1 and C2 for itself only. C4 finds the earlier one in the log of the asks or in that of the attempt, however
// far the first attempt came, and waits for a proof of its end. One for the new launch is none.
func TestC4CountsTheLaunchBefore(t *testing.T) {
	first, second := launch(nodeC, lifeC), launch(nodeC, 90)
	for _, steps := range []string{"started", "found", "whole"} {
		w, b := fenced(t)
		disk := newDisk(t, 1, vfs.Lose, vfs.Lose)
		s := w.sit(first, disk)
		a := s.start(w.command())
		switch steps {
		case "found":
			s.client.before = func(call string) {
				if call == "reserve" {
					disk.Left = 0
				}
			}
			if _, err := a.Run(t.Context()); err == nil {
				t.Fatal("no end")
			}
		case "whole":
			if got := s.run(a); got != atC4 {
				t.Fatal(got)
			}
		}
		_ = s.asks.Close()
		disk.Left = -1
		disk.Crash()
		w.nodes[id(nodeC)].facts.By = second
		s = w.sit(second, disk)
		b.proofs = append(b.proofs, proof(second, 2))
		cmd := w.command()
		cmd.Supersedes = []record.UUID{a.ID()}
		next := s.start(cmd)
		if got := s.waits(next); got != BlockDiscovery || !strings.Contains(next.detail, first.Incarnation.String()) {
			t.Fatalf("%s, and C3 does not know the first launch: %s, %s", steps, got, next.detail)
		}
		b.knows = []record.Launch{first}
		if got := s.waits(next); got != waitsFor(nodeC) {
			t.Fatalf("%s: %s", steps, got)
		}
		b.proofs = append(b.proofs, proof(first, 3))
		if got := s.run(next); got != atC4 {
			t.Fatalf("%s: %s", steps, got)
		}
		closed := s.closedBy(t, next)
		k := fence.Key{Kind: fence.OriginChoice, Launch: first, Predecessor: w.hash}
		if c := closed[k]; c.Method != fence.Fenced || c.Ref != (record.Hash{3}) {
			t.Fatalf("%s: %+v", steps, c)
		}
		if k.Launch = second; closed[k].Method != fence.Cooperative {
			t.Fatalf("%s: %+v", steps, closed[k])
		}
	}
}

// The attempt before was one of another node, which this node's logs do not have. Etcd names its controller.
func TestC4CountsTheControllerOfAnotherNode(t *testing.T) {
	w, b := fenced(t)
	w.reserve(id(201), launch(nodeC, 88), nil)
	w.reserve(id(202), launch(nodeC, 89), []record.UUID{id(201)})
	s := w.atB()
	cmd := w.command()
	cmd.Supersedes, cmd.NodesGone = []record.UUID{id(202)}, []record.UUID{id(nodeC)}
	a := s.start(cmd)
	for _, l := range []byte{88, 89} {
		if got := s.waits(a); got != BlockDiscovery {
			t.Fatal(got)
		}
		b.knows = append(b.knows, launch(nodeC, l))
	}
	for _, l := range []byte{88, 89} {
		if got := s.waits(a); got != waitsFor(nodeC) {
			t.Fatal(got)
		}
		b.proofs = append(b.proofs, proof(launch(nodeC, l), l))
	}
	if got := s.run(a); got != atC4 {
		t.Fatal(got)
	}
	closed := s.closedBy(t, a)
	for _, l := range []byte{88, 89} {
		k := fence.Key{Kind: fence.OriginChoice, Launch: launch(nodeC, l), Predecessor: w.hash}
		if closed[k].Method != fence.Fenced {
			t.Errorf("nobody missed launch %d", l)
		}
	}
}

// B or C is started again between C2 and C4. Nobody is stopped for the attempt afterwards, and it ends.
func TestANodeStartsAgainBeforeC4(t *testing.T) {
	for _, node := range []byte{nodeB, nodeC} {
		for _, late := range []bool{false, true} { // before C3, and while it runs
			w, b := fenced(t)
			s := w.atB()
			if node == nodeB {
				s = w.atC()
			}
			restart := func() { w.nodes[id(node)].facts.By = launch(node, 77) }
			if b.onAsk = restart; !late {
				b.onAsk = nil
				w.nodes[id(nodeC)].onAsk = func(r participant.Request) {
					if r.Key.Code == participant.StepRights && node == nodeB { // C is the last one that is asked
						restart()
					}
				}
				if node == nodeC {
					answer := w.nodes[id(nodeC)]
					answer.reply = func(r participant.Request) any {
						raw := answer.answer(t, r)
						if r.Key.Code == participant.StepRights {
							s.client.before = func(string) { w.mu.Lock(); restart(); w.mu.Unlock() }
						}
						return raw
					}
				}
			}
			a := s.start(w.command())
			if got := s.run(a); got != "NEEDS_OPERATOR(other-launch:"+id(node).String()+")" || b.asked != map[bool]int{true: 1}[late] {
				t.Errorf("node %d, late %v: %s, C3 was asked %d times", node, late, got, b.asked)
			}
		}
	}
}

// Without the records of the closes C4 does not stand, and neither if a proof is not taken any more.
func TestTheCheckOfC4HasNoEffect(t *testing.T) {
	w, b := fenced(t)
	s := w.atC()
	a := s.start(w.command())
	b.proofs = nil
	if got := s.waits(a); got != waitsFor(nodeA) {
		t.Fatal(got)
	}
	if err := a.ready(t.Context()); err != nil {
		t.Fatal(err)
	}
	b.proofs = []fence.Attestation{proof(launch(nodeA, lifeA), 1)}
	before := len(s.closedBy(t, a))
	if ok, err := a.closeStands(t.Context()); ok || err != nil || len(s.closedBy(t, a)) != before || before == 0 {
		t.Fatal(ok, err, before)
	}
	if got := s.run(a); got != atC4 {
		t.Fatal(got)
	}
	if ok, err := a.closeStands(t.Context()); !ok || err != nil {
		t.Fatal(ok, err)
	}
	b.refused[record.Hash{1}] = true
	if ok, err := a.closeStands(t.Context()); ok || err != nil {
		t.Fatal(ok, err)
	}
}

// Each write fails while the process lives: C4 comes to the same end, each domain with one record. Then the process
// ends at each write and the power is cut: the next attempt waits for the launch before.
func TestC4AtEveryWrite(t *testing.T) {
	for _, power := range []bool{false, true} {
		late := 0
		for at := 60; ; at++ { // what comes before is in the tests of D5 and of C2
			w, b := fenced(t)
			disk := newDisk(t, uint64(at), vfs.Tear, vfs.Random)
			s := w.sit(launch(nodeC, lifeC), disk)
			disk.Left, disk.Part = at, 1
			a, err := s.Start(t.Context(), w.command())
			if err == nil {
				_, err = a.Run(t.Context())
			}
			if !disk.Hit {
				if err != nil {
					t.Fatal(err)
				}
				break
			}
			if disk.Left = -1; a == nil {
				t.Fatalf("write %d was before the attempt", at)
			}
			if b.asked > 0 {
				late++
			}
			if !power {
				if got := s.run(a); got != atC4 || len(s.closedBy(t, a)) != 5 {
					t.Fatalf("write %d: %s", at, got)
				}
				continue
			}
			_ = s.asks.Close()
			disk.Crash()
			w.nodes[id(nodeC)].facts.By = launch(nodeC, 90)
			next := w.sit(launch(nodeC, 90), disk)
			cmd := w.command()
			cmd.Supersedes = []record.UUID{a.ID()}
			again := next.start(cmd)
			if got := next.waits(again); got != BlockDiscovery {
				t.Fatalf("write %d: no log knows the launch before: %s", at, got)
			}
			b.knows = []record.Launch{launch(nodeC, lifeC)}
			if got := next.waits(again); got != waitsFor(nodeC) {
				t.Fatalf("write %d: the launch before was not missed: %s", at, got)
			}
			_ = next.asks.Close()
		}
		if late < 20 {
			t.Fatalf("only %d writes behind C3", late)
		}
	}
}

func TestAnExclusionIsWhole(t *testing.T) {
	w, _ := fenced(t)
	s := w.atC()
	for i := range 4 {
		x := *w.close.Exclusion
		switch i {
		case 0:
			x.Step = nil
		case 1:
			x.Domains = nil
		case 2:
			x.Proofs = nil
		case 3:
			x.Verifier = nil
		}
		cfg := s.cfg
		cfg.Close = &CloseConfig{Selected: w.close.Selected, Exclusion: &x}
		if _, err := New(cfg); err == nil {
			t.Errorf("%d: a controller with half of C3", i)
		}
	}
	if strings.Contains(atC4, atC2) || slices.Contains([]string{atC2, atD5}, atC4) {
		t.Fatal("the ends have one name")
	}
}
