package takeover

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
)

const atD5 = "WAITING(close-not-built)"

var fourAsks = []string{"19@3", "19@4", "20@3", "20@4"}

// The whole way: both nodes that live are asked for D3 and D4, A never, and behind D5 nothing is
// begun. Then nothing more comes of it.
func TestToD5AndNoFurther(t *testing.T) {
	for _, from := range []byte{nodeB, nodeC} {
		w := newWorld(t)
		s := w.atB()
		if from == nodeC {
			s = w.atC()
		}
		a := s.start(w.command())
		if got, _ := w.reservedBy(); got.Valid() || len(w.asked) != 0 {
			t.Fatal("the start alone reserved or asked something")
		}
		if got := s.run(a); got != atD5 {
			t.Fatalf("from %d: %s", from, got)
		}
		if got := w.steps(a.ID()); !slices.Equal(got, fourAsks) {
			t.Fatalf("asks: %v", got)
		}
		if by, epoch := w.reservedBy(); by != a.ID() || epoch != 2 {
			t.Fatalf("reserved by %v with epoch %d", by, epoch)
		}
		for _, r := range a.log.Records() {
			if r.Step > codeD5 || r.Type == transition.TypeFinished {
				t.Fatalf("a record behind D5: %+v", r)
			}
		}
		all, err := s.asks.Attempts()
		if err != nil || len(all) != 1 || all[0].End != nil || all[0].Found.Pair != [2]record.Launch{launch(nodeB, lifeB), launch(nodeC, lifeC)} || all[0].Reserved.Epoch != 2 {
			t.Fatalf("%+v %v", all, err)
		}
		if got := s.run(a); got != atD5 || len(w.asked) != 4 {
			t.Fatalf("again: %s, %d asks", got, len(w.asked))
		}
	}
}

// against is one thing that stands against a takeover.
type against struct {
	what string
	set  func(*world, *seat, *Command)
	want string
	wait bool // it can pass
}

func fact(node byte, set func(*Facts)) func(*world, *seat, *Command) {
	return func(w *world, _ *seat, _ *Command) { set(&w.nodes[id(node)].facts) }
}

func putPolicy(set func(*coord.Policy)) func(*world, *seat, *Command) {
	return func(w *world, _ *seat, _ *Command) {
		w.t.Helper()
		now, err := w.operator.GetPolicy(context.Background())
		if err != nil {
			w.t.Fatal(err)
		}
		set(&now.Policy)
		if _, err := w.operator.PutPolicy(context.Background(), now.Revision, now.Policy); err != nil {
			w.t.Fatal(err)
		}
	}
}

func everyLine() []against {
	otherAuthority := func(f *Facts) { f.Authority.ManifestVersion = 2 }
	return []against{
		{"another registry at C", fact(nodeC, func(f *Facts) { f.Registry = 2 }), BlockRegistry, false},
		{"another registry here", fact(nodeB, func(f *Facts) { f.Registry = 2 }), BlockRegistry, false},
		{"another authority at C", fact(nodeC, otherAuthority), BlockAuthority, false},
		{"another authority here", fact(nodeB, otherAuthority), BlockAuthority, false},
		{"C cannot tell the closure", fact(nodeC, func(f *Facts) { f.Members = nil }), BlockDiscovery, true},
		{"C ties two volumes", fact(nodeC, func(f *Facts) { f.Members = append(f.Members, id(9)) }), BlockVolumes, false},
		{"no room at C", fact(nodeC, func(f *Facts) { f.Room = false }), BlockRoom, false},
		{"no room here", fact(nodeB, func(f *Facts) { f.Room = false }), BlockRoom, false},
		{"C runs without the etcd gate", fact(nodeC, func(f *Facts) { f.Gate = false }), BlockNoGate, false},
		{"this node runs without the etcd gate", fact(nodeB, func(f *Facts) { f.Gate = false }), BlockNoGate, false},
		{"C is of a build from before it told its asks", fact(nodeC, func(f *Facts) { f.Asks = 0 }), BlockOlderBuild, false},
		{"C knows the asks up to C1 only", fact(nodeC, func(f *Facts) { f.Asks = record.ReportLast - 1 }), BlockOlderBuild, false},
		{"C has a block", fact(nodeC, func(f *Facts) { f.Blocks = []Line{{Name: "TRANSACTION"}} }), "TRANSACTION", false},
		{"C has no slot", fact(nodeC, func(f *Facts) { f.Blocks = []Line{{Name: "NEEDS_OPERATOR(no-selected-slot)"}} }), "NEEDS_OPERATOR(no-selected-slot)", false},
		{"C has a slow disk", fact(nodeC, func(f *Facts) { f.Blocks, f.Room, f.Members = []Line{{Name: BlockDiskHangs}}, false, nil }), BlockDiskHangs, true},
		{"C does not answer", func(w *world, _ *seat, _ *Command) { w.nodes[id(nodeC)].err = errors.New("away") }, BlockPartner, true},
		{"another node answers for C", fact(nodeC, func(f *Facts) { f.By = launch(nodeA, lifeA) }), BlockPartner, true},
		{"this node does not answer", func(w *world, _ *seat, _ *Command) { w.nodes[id(nodeB)].err = errors.New("away") }, BlockDiscovery, true},
		{"facts of an earlier launch here", fact(nodeB, func(f *Facts) { f.By = launch(nodeB, 77) }), BlockOwnLaunch, false},
		{"a promise at C is as high", fact(nodeC, func(f *Facts) { f.Epoch, f.Term = 2, 1 }), BlockRestored, false},
		{"a term at C is as high", fact(nodeC, func(f *Facts) { f.Term = 2 }), BlockRestored, false},
		{"C answered an attempt that etcd does not know", fact(nodeC, func(f *Facts) { f.Answered = []record.UUID{id(88)} }), BlockRestored, false},
		{"an emergency here", func(_ *world, s *seat, _ *Command) { s.emergency = errors.New("a fork") }, BlockEmergency, false},
		{"etcd is away", func(w *world, _ *seat, _ *Command) { w.etcd.SetQuorum(false) }, BlockEtcdAnswer, true},
		{"another registry everywhere but in this controller", func(w *world, s *seat, c *Command) {
			for _, n := range w.nodes {
				n.facts.Registry = 2
			}
			putPolicy(func(p *coord.Policy) { p.Registry.Revision = 2 })(w, s, c)
		}, BlockRegistry, false},
		{"another registry revision in etcd", putPolicy(func(p *coord.Policy) { p.Registry.Revision++ }), BlockRegistry, false},
	}
}

// second is a node set whose authority came from a takeover, one node of which has no base of it, and the command that names it.
func second(w *world, _ *seat, c *Command) {
	w.t.Helper()
	next := w.authority
	next.ManifestVersion = 2
	hash, err := record.NormalAuthorityHash(next)
	if err != nil {
		w.t.Fatal(err)
	}
	for _, n := range w.nodes {
		n.facts.Authority = next
	}
	c.Authority = hash
	w.nodes[id(nodeC)].facts.Blocks = []Line{{Name: BlockNoBase}}
}

// Each refusal has its name, and nothing is written for it: not on the disk, not in etcd, not at a node.
func TestARefusedCommandWritesNothing(t *testing.T) {
	rows := append(everyLine(),
		against{what: "a takeover made this authority, and a node lacks its base", set: second, want: BlockNoBase},
		against{what: "another volume", set: func(_ *world, _ *seat, c *Command) { c.Volume = id(9) }, want: BlockVolume},
		against{what: "another authority", set: func(_ *world, _ *seat, c *Command) { c.Authority[0]++ }, want: BlockAuthority},
		against{what: "another lost node", set: func(_ *world, _ *seat, c *Command) { c.LostNode = id(nodeC) }, want: BlockLostNode},
		against{what: "an attempt that is not there", set: func(_ *world, _ *seat, c *Command) { c.Supersedes = []record.UUID{id(88)} }, want: BlockNotLive},
	)
	for _, r := range rows {
		w := newWorld(t)
		s, cmd := w.atB(), w.command()
		s.disk.Left = 1000
		r.set(w, s, &cmd)
		before := w.etcd.SaveRevision().Revision()
		a, err := s.Start(t.Context(), cmd)
		safeAdvice(t, err)
		if got := names(err); a != nil || !slices.Contains(got, r.want) {
			t.Errorf("%s: %v %v", r.what, got, err)
		}
		if s.disk.Left != 1000 || w.etcd.SaveRevision().Revision() != before || len(w.asked) != 0 {
			t.Errorf("%s: something was written or asked", r.what)
		}
		if _, ok, err := s.Last(t.Context(), id(volume)); ok || err != nil {
			t.Errorf("%s: an attempt is there: %v", r.what, err)
		}
	}
}

// The same things between the command and D1: no reservation is made and nobody is asked. What can
// pass is waited for, and the attempt goes on.
func TestD1LooksAgain(t *testing.T) {
	for _, r := range everyLine() {
		w := newWorld(t)
		s, cmd := w.atB(), w.command()
		a := s.start(cmd)
		good := map[record.UUID]node{}
		for n, x := range w.nodes {
			good[n] = *x
		}
		r.set(w, s, &cmd)
		s.clock.onWait = func(n int) {
			if by, _ := w.reservedByNow(); by.Valid() || len(w.asked) != 0 {
				t.Errorf("%s: reserved or asked while it waits", r.what)
			}
			if n == 3 {
				w.etcd.SetQuorum(true)
				w.mu.Lock()
				defer w.mu.Unlock()
				for id, x := range good {
					*w.nodes[id] = x
				}
			}
		}
		got := s.run(a)
		if r.wait {
			if got != atD5 || s.clock.waits != 3 {
				t.Errorf("%s: %s after %d waits", r.what, got, s.clock.waits)
			}
			continue
		}
		want := strings.TrimSuffix(strings.TrimPrefix(r.want, "NEEDS_OPERATOR("), ")")
		if by, _ := w.reservedBy(); got != "NEEDS_OPERATOR("+want+")" || by.Valid() || len(w.asked) != 0 || s.clock.waits != 0 {
			t.Errorf("%s: %s, reserved by %v, %d asks", r.what, got, by, len(w.asked))
		}
	}
}

// reservedByNow is reservedBy without a quorum.
func (w *world) reservedByNow() (record.UUID, error) {
	r, err := w.connect(coord.Daemon).GetReservation(context.Background(), id(volume))
	return r.Reservation.Attempt, err
}

// Only a node of the authority that is not A can give the command, and B only in the launch with the RAM.
func TestWhereACommandIsRefused(t *testing.T) {
	w := newWorld(t)
	w.nodes[id(nodeA)] = &node{facts: Facts{By: launch(nodeA, lifeA), Authority: w.authority, Members: []record.UUID{id(volume)}, Room: true, Gate: true, Asks: record.ReportLast, Registry: 1}}
	w.nodes[id(8)] = &node{facts: Facts{By: launch(8, 38), Authority: w.authority, Members: []record.UUID{id(volume)}, Room: true, Gate: true, Asks: record.ReportLast, Registry: 1}}
	for _, c := range []struct {
		self record.Launch
		want string
	}{{launch(nodeA, lifeA), BlockOnA}, {launch(8, 38), BlockNotInS}} {
		if _, err := w.sit(c.self, newDisk(t, 1, vfs.Lose, vfs.Lose)).Start(t.Context(), w.command()); !slices.Contains(names(err), c.want) {
			t.Fatal(err)
		}
	}
	w.nodes[id(nodeB)].facts.By = launch(nodeB, 77)
	if _, err := w.atC().Start(t.Context(), w.command()); !slices.Equal(names(err), []string{BlockOtherLaunch}) {
		t.Fatal(err)
	}
	if _, err := w.sit(launch(nodeB, 77), newDisk(t, 1, vfs.Lose, vfs.Lose)).Start(t.Context(), w.command()); !slices.Equal(names(err), []string{BlockOwnLaunch}) {
		t.Fatal(err)
	}
}

// Whatever becomes of the answer of etcd to D2, the volume is reserved once and the attempt goes on.
func TestD2AnswersOfEtcd(t *testing.T) {
	away := fmt.Errorf("away: %w", coord.ErrUnavailable)
	for what, set := range map[string]func(*world, *seat){
		"the answer is lost": func(_ *world, s *seat) { s.client.LoseNextCommitReply() },
		"the request is lost": func(_ *world, s *seat) {
			s.client.reserve = func(context.Context, coord.ReserveRequest) (coord.AttemptRecord, error) {
				s.client.reserve = nil
				return coord.AttemptRecord{}, away
			}
		},
		"the request arrives behind the next one": func(_ *world, s *seat) {
			var late coord.ReserveRequest
			s.client.reserve = func(ctx context.Context, r coord.ReserveRequest) (coord.AttemptRecord, error) {
				if !late.Attempt.Valid() {
					late = r
					return coord.AttemptRecord{}, away
				}
				if fmt.Sprint(late) != fmt.Sprint(r) {
					t.Errorf("another request the second time: %v %v", late, r)
				}
				if _, err := s.client.MemoryClient.Reserve(ctx, late); err != nil {
					t.Error(err)
				}
				return s.client.MemoryClient.Reserve(ctx, r)
			}
		},
		"the quorum is lost behind the transaction": func(w *world, s *seat) {
			s.client.reserve = func(ctx context.Context, r coord.ReserveRequest) (coord.AttemptRecord, error) {
				rec, err := s.client.MemoryClient.Reserve(ctx, r)
				w.etcd.SetQuorum(false)
				return rec, err
			}
			s.clock.onWait = func(n int) { w.etcd.SetQuorum(n >= 4) }
		},
		"the quorum is lost before it": func(w *world, s *seat) {
			once := true
			s.client.before = func(call string) {
				if call == "reserve" && once {
					once = false
					w.etcd.SetQuorum(false)
				}
			}
			s.clock.onWait = func(n int) { w.etcd.SetQuorum(n >= 4) }
		},
	} {
		w := newWorld(t)
		s := w.atB()
		a := s.start(w.command())
		set(w, s)
		got := s.run(a)
		by, epoch := w.reservedBy()
		if got != atD5 || by != a.ID() || epoch != 2 || !slices.Equal(w.steps(a.ID()), fourAsks) {
			t.Errorf("%s: %s, %v has epoch %d, asks %v", what, got, by, epoch, w.steps(a.ID()))
		}
	}
}

// What is no success and no wait ends the attempt, and nobody was asked.
func TestD2Ends(t *testing.T) {
	for what, c := range map[string]struct {
		set  func(*world, *seat)
		want string
	}{
		"another attempt is first": {func(w *world, s *seat) {
			s.client.reserve = func(ctx context.Context, r coord.ReserveRequest) (coord.AttemptRecord, error) {
				w.other(nil)
				return s.client.MemoryClient.Reserve(ctx, r)
			}
		}, "SUPERSEDED(race-lost)"},
		"the policy changes": {func(w *world, s *seat) {
			s.client.reserve = func(ctx context.Context, r coord.ReserveRequest) (coord.AttemptRecord, error) {
				putPolicy(func(p *coord.Policy) { p.Registry.Revision++ })(w, s, nil)
				return s.client.MemoryClient.Reserve(ctx, r)
			}
		}, "SUPERSEDED(race-lost)"},
		"another attempt is first, and the answer was lost": {func(w *world, s *seat) {
			s.client.reserve = func(ctx context.Context, r coord.ReserveRequest) (coord.AttemptRecord, error) {
				rec, err := s.client.MemoryClient.Reserve(ctx, r)
				w.other([]record.UUID{r.Attempt})
				return rec, errors.Join(err, coord.ErrUnavailable)
			}
		}, "SUPERSEDED(reserved-by " + id(200).String() + ")"},
		"no right": {func(w *world, s *seat) { s.client.MemoryClient = w.connect(coord.Daemon) }, "NEEDS_OPERATOR(ETCD_DENIED)"},
		"a yes, and nothing is there": {func(w *world, s *seat) {
			s.client.reserve = func(ctx context.Context, r coord.ReserveRequest) (coord.AttemptRecord, error) {
				before := w.etcd.SaveRevision()
				rec, err := s.client.MemoryClient.Reserve(ctx, r)
				return rec, errors.Join(err, w.etcd.RestoreRevision(before))
			}
		}, "NEEDS_OPERATOR(etcd-restored)"},
		"an emergency": {func(_ *world, s *seat) {
			s.client.before = func(string) { s.emergency = errors.New("a fork") }
		}, "NEEDS_OPERATOR(EMERGENCY)"},
	} {
		w := newWorld(t)
		s := w.atB()
		a := s.start(w.command())
		c.set(w, s)
		if got := s.run(a); got != c.want || len(w.asked) != 0 {
			t.Errorf("%s: %s, %d asks", what, got, len(w.asked))
		}
		if got := s.run(a); got != c.want {
			t.Errorf("%s: another end the second time: %s", what, got)
		}
	}
}

// other reserves the volume for an attempt of C.
func (w *world) other(supersedes []record.UUID) { w.reserve(id(200), launch(nodeC, 77), supersedes) }

func (w *world) reserve(attempt record.UUID, by record.Launch, supersedes []record.UUID) {
	ctx, c := context.Background(), w.connect(coord.Controller)
	p, err1 := c.GetPolicy(ctx)
	o, err2 := c.Observe(ctx, id(volume))
	if err1 != nil || err2 != nil {
		w.t.Fatal(err1, err2)
	}
	if _, err := c.Reserve(ctx, coord.ReserveRequest{Attempt: attempt, Controller: coord.Launch(by), Trigger: 1, PolicyRevision: p.Revision, Supersedes: supersedes,
		Members: []coord.MemberRevision{{Volume: id(volume), Revision: o.Grant.Revision}}, Predecessors: []string{fmt.Sprintf("%x", w.hash[:])}}); err != nil {
		w.t.Fatal(err)
	}
}

// activate makes the attempt the active authority, as somebody would who does not wait.
func (w *world) activate(attempt record.UUID) {
	ctx, c := context.Background(), w.connect(coord.Controller)
	o, err := c.Observe(ctx, id(volume))
	if err == nil {
		_, err = c.Activate(ctx, coord.ActivateRequest{Attempt: attempt, Authority: strings.Repeat("ab", 32), Manifest: strings.Repeat("cd", 32), Sequencer: coord.Launch(launch(nodeB, lifeB)),
			Partner: coord.Launch(launch(nodeC, lifeC)), Activations: []coord.MemberRevision{{Volume: id(volume), Revision: o.Activation.Revision}}})
	}
	if err != nil {
		w.t.Error(err)
	}
}

// What changes in etcd behind D2 is seen before the next ask, and before D5. The ask that ran is the last one.
func TestEtcdChangesBehindD2(t *testing.T) {
	for what, c := range map[string]struct {
		change func(w *world, before coord.MemoryRevision, attempt record.UUID)
		want   string
	}{
		"another authority is active": {func(w *world, _ coord.MemoryRevision, a record.UUID) { w.activate(a) }, "SUPERSEDED(changed:activation)"},
		"an old copy of etcd": {func(w *world, before coord.MemoryRevision, _ record.UUID) {
			if err := w.etcd.RestoreRevision(before); err != nil {
				t.Error(err)
			}
		}, "NEEDS_OPERATOR(etcd-restored)"},
		"an old copy, and another attempt in it": {func(w *world, before coord.MemoryRevision, _ record.UUID) {
			if err := w.etcd.RestoreRevision(before); err != nil {
				t.Error(err)
			}
			w.other(nil)
		}, "NEEDS_OPERATOR(etcd-restored)"},
		"an old copy, and the lost request in it": {func(w *world, before coord.MemoryRevision, a record.UUID) {
			if err := w.etcd.RestoreRevision(before); err != nil {
				t.Error(err)
			}
			w.reserve(a, launch(nodeB, lifeB), nil)
		}, "NEEDS_OPERATOR(etcd-restored)"},
		"another attempt": {func(w *world, _ coord.MemoryRevision, a record.UUID) { w.other([]record.UUID{a}) }, "SUPERSEDED(reserved-by " + id(200).String() + ")"},
	} {
		for asks := 0; asks <= 4; asks++ { // how many were sent when it changes
			w := newWorld(t)
			before := w.etcd.SaveRevision()
			s := w.atB()
			a := s.start(w.command())
			change := func() { c.change(w, before, a.ID()) }
			if asks == 0 {
				s.client.reserve = func(ctx context.Context, r coord.ReserveRequest) (coord.AttemptRecord, error) {
					rec, err := s.client.MemoryClient.Reserve(ctx, r)
					observed := false
					s.client.before = func(call string) { // behind D2, which reads the attempt and the reservation, and its Verify
						if call == "observe" && !observed {
							observed = true
							change()
						}
					}
					return rec, err
				}
			}
			for _, n := range w.nodes {
				n.onAsk = func(participant.Request) {
					if len(w.asked) == asks {
						change()
					}
				}
			}
			if got := s.run(a); got != c.want || len(w.asked) != asks {
				// The change at 0 comes between the two reads before the first ask, which sees only the second.
				if asks != 0 || !strings.Contains(got, "(") || len(w.asked) > 1 {
					t.Errorf("%s behind %d asks: %s, %d asks", what, asks, got, len(w.asked))
				}
			}
		}
	}
}

// D5 compares with D1. That a node is stopped by this attempt is no difference.
func TestD5Compares(t *testing.T) {
	for what, c := range map[string]struct {
		set  func(*world, *seat, *Command)
		want string
	}{
		"C was started again": {fact(nodeC, func(f *Facts) { f.By = launch(nodeC, 77) }), "NEEDS_OPERATOR(other-launch:" + id(nodeC).String() + ")"},
		"an emergency":        {func(_ *world, s *seat, _ *Command) { s.emergency = errors.New("a fork") }, "NEEDS_OPERATOR(EMERGENCY)"},
		"a transaction":       {fact(nodeC, func(f *Facts) { f.Blocks = []Line{{Name: "TRANSACTION"}} }), "NEEDS_OPERATOR(TRANSACTION)"},
		"the policy":          {putPolicy(func(p *coord.Policy) { p.Registry.Revision++ }), "NEEDS_OPERATOR(OTHER_REGISTRY_REVISION)"},
	} {
		w := newWorld(t)
		s := w.atB()
		a := s.start(w.command())
		w.nodes[id(nodeC)].onAsk = func(r participant.Request) {
			if r.Key.Code == participant.StepPreserve {
				w.nodes[id(nodeC)].onAsk = nil
				c.set(w, s, nil)
			}
		}
		// The last answer is of the launch that was asked.
		if got := s.run(a); got != c.want {
			t.Errorf("%s: %s", what, got)
		}
	}
}

// A reply that is no answer ends the attempt, or is asked for again.
func TestRepliesToAnAsk(t *testing.T) {
	for what, c := range map[string]struct {
		reply record.StepRefusal
		want  string
	}{
		"another launch":  {record.StepRefusal{Verdict: record.StepOtherLaunch}, "NEEDS_OPERATOR(other-launch:" + id(nodeC).String() + ")"},
		"never, kept":     {record.StepRefusal{Verdict: record.StepNever, Reason: record.StepNeverRevision, Kept: 9}, "SUPERSEDED"},
		"never, reserved": {record.StepRefusal{Verdict: record.StepNever, Reason: record.StepNeverReserved}, "SUPERSEDED"},
		"a person":        {record.StepRefusal{Verdict: record.StepPerson, Reason: record.StepPersonDamage}, "NEEDS_OPERATOR"},
	} {
		w := newWorld(t)
		s := w.atB()
		a := s.start(w.command())
		w.nodes[id(nodeC)].reply = func(participant.Request) any { return c.reply }
		w.nodes[id(nodeB)].onAsk = func(participant.Request) {
			if c.reply.Verdict == record.StepOtherLaunch {
				w.nodes[id(nodeC)].facts.By = launch(nodeC, 77)
			}
		}
		if got := s.run(a); !strings.HasPrefix(got, c.want) || !slices.Equal(w.steps(a.ID()), []string{"19@3", "19@4"}) {
			t.Errorf("%s: %s after %v", what, got, w.steps(a.ID()))
		}
		cmd := w.command()
		if by, _ := w.reservedBy(); by == a.ID() {
			cmd.Supersedes = []record.UUID{by}
		}
		_, err := s.Start(t.Context(), cmd)
		if what == "never, kept" != slices.Contains(names(err), BlockKept) {
			t.Errorf("%s: the next command: %v", what, err)
		}
	}
}

// A node that says nothing is asked again, and between two rounds the activation is read again.
func TestARoundOfAsksEnds(t *testing.T) {
	w := newWorld(t)
	s := w.atB()
	s.clock.round = 30 * time.Millisecond
	a := s.start(w.command())
	w.nodes[id(nodeC)].reply = func(participant.Request) any { return errors.New("cut") }
	s.clock.onWait = func(n int) {
		if n == 2 {
			w.activate(a.ID())
		}
	}
	if got := s.run(a); got != "SUPERSEDED(changed:activation)" || s.clock.waits != 2 {
		t.Fatalf("%s after %d waits", got, s.clock.waits)
	}
}

// A live attempt is given up only by name. Whoever has it does not go on with it.
func TestALiveAttemptIsNamed(t *testing.T) {
	w := newWorld(t)
	s := w.atB()
	first := s.start(w.command())
	s.run(first)
	_, err := s.Start(t.Context(), w.command())
	if !slices.Equal(names(err), []string{BlockAttempt}) {
		t.Fatal(err)
	}
	cmd := w.command()
	cmd.Supersedes = []record.UUID{first.ID()}
	second := s.start(cmd)
	if _, err := first.Run(t.Context()); !errors.Is(err, ErrNotCurrent) {
		t.Fatal(err)
	}
	if got := s.run(second); got != atD5 || !slices.Equal(w.steps(second.ID()), fourAsks) || len(w.steps(first.ID())) != 4 {
		t.Fatalf("%s %v", got, w.asked)
	}
	if by, epoch := w.reservedBy(); by != second.ID() || epoch != 3 {
		t.Fatalf("%v %d", by, epoch)
	}
	all, err := s.asks.Attempts()
	if err != nil || len(all) != 2 || all[0].End == nil || all[0].End.Action != participant.AskSuperseded {
		t.Fatalf("%+v %v", all, err)
	}
}

// The attempt of another node needs more than its name, and never one whose controller lives.
func TestAnAttemptOfAnotherNode(t *testing.T) {
	w := newWorld(t)
	at := w.atC()
	theirs := at.start(w.command())
	at.run(theirs)
	s, cmd := w.atB(), w.command()
	cmd.Supersedes, cmd.NodesGone = []record.UUID{theirs.ID()}, []record.UUID{id(nodeC)}
	if _, err := s.Start(t.Context(), cmd); !slices.Equal(names(err), []string{BlockControllerUp}) {
		t.Fatal(err)
	}
	w.nodes[id(nodeC)].facts.By = launch(nodeC, 77)
	cmd.NodesGone = nil
	if _, err := s.Start(t.Context(), cmd); !slices.Equal(names(err), []string{BlockOtherNode}) {
		t.Fatal(err)
	} else {
		safeAdvice(t, err)
	}
	cmd.Supersedes, cmd.NodesGone = nil, []record.UUID{id(nodeC)}
	if _, err := s.Start(t.Context(), cmd); !slices.Equal(names(err), []string{BlockAttempt}) {
		t.Fatal(err)
	}
	cmd.Supersedes = []record.UUID{theirs.ID()}
	a := s.start(cmd)
	if got := s.run(a); got != atD5 {
		t.Fatal(got)
	}
}

// Two nodes at once: one attempt reserves the volume, and the other one has asked nobody.
func TestTwoControllersAtOnce(t *testing.T) {
	wins := map[byte]int{}
	for range 40 {
		w := newWorld(t)
		seats := []*seat{w.atB(), w.atC()}
		var attempts [2]*Attempt
		for i, s := range seats {
			attempts[i] = s.start(w.command())
		}
		var ends [2]string
		var wg sync.WaitGroup
		for i, a := range attempts {
			wg.Go(func() {
				at, err := a.Run(t.Context())
				ends[i] = at.Name()
				if err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		by, _ := w.reservedBy()
		won := slices.IndexFunc(attempts[:], func(a *Attempt) bool { return a.ID() == by })
		if won < 0 || ends[won] != atD5 || !strings.HasPrefix(ends[1-won], "SUPERSEDED(race-lost") && ends[1-won] != "NEEDS_OPERATOR(ATTEMPT_LIVE)" || len(w.steps(attempts[1-won].ID())) != 0 {
			t.Fatalf("%v, reserved by %v", ends, by)
		}
		wins[seats[won].self.Node[15]]++
	}
	t.Log(wins)
}

// Two commands at one node: the second is refused while the first is at work, before it looks.
func TestTwoCommandsAtOneNode(t *testing.T) {
	w := newWorld(t)
	s := w.atB()
	a := s.start(w.command())
	w.nodes[id(nodeC)].onAsk = func(participant.Request) {
		if _, err := s.Start(t.Context(), w.command()); !errors.Is(err, ErrRuns) {
			t.Errorf("a second command: %v", err)
		}
		if _, err := a.Run(t.Context()); !errors.Is(err, ErrRuns) {
			t.Errorf("a second run: %v", err)
		}
	}
	if got := s.run(a); got != atD5 {
		t.Fatal(got)
	}
}

// An etcd from an old copy is refused also later, by what this node and the others still know.
func TestAnOldCopyOfEtcdBeforeTheNextCommand(t *testing.T) {
	for _, forget := range []bool{false, true} { // the nodes, what they answered
		w := newWorld(t)
		before := w.etcd.SaveRevision()
		s := w.atB()
		a := s.start(w.command())
		s.run(a)
		if err := w.etcd.RestoreRevision(before); err != nil {
			t.Fatal(err)
		}
		if forget {
			for _, n := range w.nodes {
				n.facts.Answered = nil
			}
		}
		cmd := w.command()
		cmd.Supersedes = []record.UUID{a.ID()}
		want := []string{BlockRestored, BlockRestored} // its counters, and its record
		if _, err := s.Start(t.Context(), cmd); !slices.Equal(names(err), want) {
			t.Fatal(err)
		}
		// The same attempt again at a later revision is not the one that this node read.
		w.other(nil)
		w.reserve(a.ID(), s.self, []record.UUID{id(200)})
		if _, err := s.Start(t.Context(), cmd); !slices.Equal(names(err), want[:1]) {
			t.Fatal(err)
		}
	}
}

// This node looks at its own emergencies before the reservation and before every ask (C91).
func TestAnEmergencyStopsTheNextStep(t *testing.T) {
	for at := 2; at <= 9; at++ {
		w := newWorld(t)
		s := w.atB()
		a := s.start(w.command())
		s.atLook = at
		got, want := s.run(a), "NEEDS_OPERATOR(EMERGENCY)"
		if at == 9 { // there were eight looks: the command, D1, D2, four asks and D5
			want = atD5
		}
		by, _ := w.reservedBy()
		if got != want || by.Valid() != (at > 3) || len(w.asked) != min(max(at-4, 0), 4) {
			t.Errorf("look %d: %s, reserved by %v, %d asks", at, got, by, len(w.asked))
		}
	}
}

// What cannot be of the etcd that D2 wrote to.
func TestAnotherEtcdBehindD2(t *testing.T) {
	for what, bend := range map[string]func(*coord.Observation, *coord.ReservationRecord){
		"another store":              func(o *coord.Observation, _ *coord.ReservationRecord) { o.Store = 7 },
		"a reservation of its own":   func(_ *coord.Observation, r *coord.ReservationRecord) { r.Revision++ },
		"a reservation with a count": func(_ *coord.Observation, r *coord.ReservationRecord) { r.Reservation.History.Epoch++ },
	} {
		w := newWorld(t)
		s := w.atB()
		a := s.start(w.command())
		w.nodes[id(nodeB)].onAsk = func(participant.Request) { s.client.bend = bend }
		if got := s.run(a); got != "NEEDS_OPERATOR(etcd-restored)" || len(w.asked) != 1 {
			t.Errorf("%s: %s after %d asks", what, got, len(w.asked))
		}
	}
}

// The write behind D2 fails, and an old copy of etcd comes. The attempt does not reserve once more.
func TestD2IsMadeOnce(t *testing.T) {
	made := 0
	for at := 0; ; at++ {
		w := newWorld(t)
		before := w.etcd.SaveRevision()
		s := w.atB()
		a := s.start(w.command())
		s.client.reserve = func(ctx context.Context, r coord.ReserveRequest) (coord.AttemptRecord, error) {
			s.disk.Left = at
			return s.client.MemoryClient.Reserve(ctx, r)
		}
		if _, err := a.Run(t.Context()); err == nil {
			break
		}
		s.disk.Left, made = -1, made+1
		asks := len(w.asked)
		if err := w.etcd.RestoreRevision(before); err != nil {
			t.Fatal(err)
		}
		got := s.run(a)
		if got == atD5 && asks == 4 {
			continue // the last record is there, only its sync failed
		}
		if by, _ := w.reservedBy(); got != "NEEDS_OPERATOR(etcd-restored)" || by.Valid() || len(w.asked) != asks {
			t.Errorf("write %d: %s, reserved by %v, %d asks", at, got, by, len(w.asked)-asks)
		}
	}
	if made < 20 {
		t.Fatalf("only %d writes behind the transaction", made)
	}
}

// A node that never answered may have stopped, and so may one that an earlier attempt asked. Also a wait and an
// interrupted run name them, and what is said while the log of the asks has failed.
func TestAStandNamesWhoMayHaveStopped(t *testing.T) {
	w := newWorld(t)
	s := w.atB()
	s.clock.round = 50 * time.Millisecond
	a := s.start(w.command())
	w.nodes[id(nodeC)].reply = func(participant.Request) any { return errors.New("the line is cut") }
	ctx, leave := context.WithCancel(t.Context())
	s.clock.onWait = func(n int) {
		if n == 2 {
			leave()
		}
	}
	both := []record.UUID{id(nodeB), id(nodeC)}
	at, err := a.Run(ctx)
	if err == nil || at.Over || at.Person || !slices.Equal(at.Stopped, both) {
		t.Fatalf("interrupted: %v %v", at, err)
	}
	s.clock.onWait = nil
	// The next attempt loses at its D1, before it asked anybody. The nodes of the first are stopped all the same.
	b := s.start(naming(w, nil, a.ID()))
	w.nodes[id(nodeC)].facts.Blocks = []Line{{Name: "TRANSACTION"}}
	at, err = b.Run(t.Context())
	if err != nil || at.Name() != "NEEDS_OPERATOR(TRANSACTION)" || !at.Person || !slices.Equal(at.Stopped, both) || len(w.steps(b.ID())) != 0 {
		t.Fatalf("the next one: %v %v", at, err)
	}
	// And so after a restart.
	_ = s.asks.Close()
	w.nodes[id(nodeB)].facts.By = launch(nodeB, 90)
	at, ok, err := w.sit(launch(nodeB, 90), s.disk).Last(t.Context(), id(volume))
	if err != nil || !ok || !at.Person || !slices.Equal(at.Stopped, both) {
		t.Fatalf("after a restart: %v %v %v", at, ok, err)
	}
}

func TestAStandNamesTheStoppedWhileTheLogFails(t *testing.T) {
	for left := 0; ; left++ {
		w := newWorld(t)
		s := w.atB()
		a := s.start(w.command())
		w.nodes[id(nodeB)].onAsk = func(participant.Request) {
			w.nodes[id(nodeB)].onAsk = nil
			s.disk.Left = left
		}
		at, err := a.Run(t.Context())
		if err == nil {
			if left < 10 {
				t.Fatalf("only %d writes", left)
			}
			return
		}
		asked := map[record.UUID]bool{}
		for _, x := range w.asked {
			asked[x.to] = true
		}
		for n := range asked {
			if !slices.Contains(at.Stopped, n) {
				t.Fatalf("write %d: node %v was asked, and %v: %v", left, n, at, err)
			}
		}
	}
}

// Who asked nobody and lost needs nobody.
func TestALostRaceNeedsNobody(t *testing.T) {
	w := newWorld(t)
	s := w.atB()
	a := s.start(w.command())
	s.client.before = func(call string) {
		if call == "reserve" {
			w.other(nil)
		}
	}
	at, err := a.Run(t.Context())
	if err != nil || !at.Superseded || at.Person || at.Reserved || len(at.Stopped) != 0 || !strings.HasSuffix(at.String(), "; nobody needs to look") {
		t.Fatal(at, err)
	}
}

// An attempt that ends between its reservation and D3 asked nobody to stop. All the same the reservation closes the volume, and
// the stand says so: also if nobody knows whether etcd took the transaction, and in the next launch of the node.
func TestAReservedAttemptNeedsAPerson(t *testing.T) {
	for what, set := range map[string]func(w *world, s *seat, leave func()){
		"an emergency behind it": func(_ *world, s *seat, _ func()) {
			s.client.reserve = func(ctx context.Context, r coord.ReserveRequest) (coord.AttemptRecord, error) {
				s.emergency = errors.New("a fork")
				return s.client.MemoryClient.Reserve(ctx, r)
			}
		},
		"no answer, and a person ends it": func(w *world, s *seat, leave func()) {
			s.client.reserve = func(context.Context, coord.ReserveRequest) (coord.AttemptRecord, error) {
				w.etcd.SetQuorum(false)
				return coord.AttemptRecord{}, coord.ErrUnavailable
			}
			s.clock.onWait = func(int) { leave() }
		},
	} {
		t.Run(what, func(t *testing.T) {
			w := newWorld(t)
			s := w.atB()
			a := s.start(w.command())
			ctx, leave := context.WithCancel(t.Context())
			defer leave()
			set(w, s, leave)
			at, err := a.Run(ctx)
			if !at.Over {
				if at, err = s.End(t.Context(), id(volume), a.ID()); err == nil && at.Name() != "NEEDS_OPERATOR("+reasonEnded+")" {
					t.Fatal(at)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			said := func(when string, at Stand) {
				t.Helper()
				if !at.Over || !at.Reserved || !at.Person || len(at.Stopped) != 0 || !strings.Contains(at.Needs(), NeedsReserved) || !strings.Contains(at.String(), "reserved in etcd") {
					t.Fatalf("%s: %v; %s", when, at, at.Needs())
				}
			}
			said("at its end", at)
			_ = s.asks.Close()
			w.nodes[id(nodeB)].facts.By = launch(nodeB, 90)
			at, _, err = w.sit(launch(nodeB, 90), s.disk).Last(t.Context(), id(volume))
			if err != nil {
				t.Fatal(err)
			}
			said("after a restart", at)
		})
	}
}
