package takeover

// Attacks of the independent review of T9a and T9b (docs/reviews/REVIEW-ad5-t3.md, "T9a and T9b").
// A test with Shows in its name passes while the finding is there; the cure turns it round.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

func (w *world) needs(err error, name string) string {
	w.t.Helper()
	var r *Refused
	if errors.As(err, &r) {
		for _, l := range r.Lines {
			if l.Name == name {
				return l.Needs
			}
		}
	}
	w.t.Fatalf("no line %s: %v", name, err)
	return ""
}

// lastWait lets the caller leave in a wait, which then does not end.
type lastWait struct {
	*clock
	last  int
	leave func()
}

func (c *lastWait) NewTimer(d time.Duration) transport.Timer {
	if c.last--; c.last > 0 {
		return c.clock.NewTimer(d)
	}
	c.leave()
	return make(timer)
}

func naming(w *world, gone []record.UUID, attempts ...record.UUID) Command {
	cmd := w.command()
	cmd.Supersedes, cmd.NodesGone = attempts, gone
	return cmd
}

// Finding 14, cured. Where an attempt ended names every node that may have stopped, the one that was being asked, and
// whether a person has to look. A kept registry revision still reads SUPERSEDED, but not that nobody needs to look.
func TestReviewT9AnEndNamesTheStoppedNodes(t *testing.T) {
	b, c := id(nodeB), id(nodeC)
	for what, x := range map[string]struct {
		set        func(w *world)
		superseded bool
		stopped    []record.UUID
		node       record.UUID
		person     bool
	}{
		"a transaction at D5": {func(w *world) {
			w.nodes[c].onAsk = func(r participant.Request) {
				if r.Key.Code == participant.StepPreserve {
					w.nodes[c].facts.Blocks = []Line{{Name: "TRANSACTION"}}
				}
			}
		}, false, []record.UUID{b, c}, record.UUID{}, true},
		"C keeps a higher registry": {func(w *world) {
			w.nodes[c].reply = func(participant.Request) any {
				return record.StepRefusal{Verdict: record.StepNever, Reason: record.StepNeverRevision, Kept: 9}
			}
		}, true, []record.UUID{b, c}, c, true},
		"another attempt has the volume": {func(w *world) {
			w.nodes[b].onAsk = func(r participant.Request) {
				if r.Key.Code == participant.StepGate {
					w.other([]record.UUID{r.Key.Attempt})
				}
			}
		}, true, []record.UUID{b}, record.UUID{}, false},
	} {
		w := newWorld(t)
		s := w.atB()
		a := s.start(w.command())
		x.set(w)
		at, err := a.Run(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		again, _, err := s.Last(t.Context(), id(volume))
		if err != nil {
			t.Fatal(err)
		}
		for which, at := range map[string]Stand{"Run": at, "Last": again} {
			if which == "Last" && at.Attempt != a.ID() {
				continue
			}
			if at.Superseded != x.superseded || !slices.Equal(at.Stopped, x.stopped) || at.Node != x.node || at.Person != x.person {
				t.Errorf("%s, %s: %v", what, which, at)
			}
			for _, n := range x.stopped {
				if !strings.Contains(at.String(), n.String()) {
					t.Errorf("%s: %v does not name node %v", what, at, n)
				}
			}
			if strings.Contains(at.String(), "nobody needs to look") == x.person {
				t.Errorf("%s: %v", what, at)
			}
		}
		for n, x := range w.nodes { // the real stops are among those named
			if _, ok := x.keeps[transition.Key{Attempt: a.ID(), Code: participant.StepGate, Instance: n}]; ok && !slices.Contains(at.Stopped, n) {
				t.Errorf("%s: node %v stopped, and %v", what, n, at)
			}
		}
	}
}

// Finding 13, cured by the text of rule 11: after a restart of B there is no way on, at no node, and each node says so by name.
func TestReviewT9NoWayOnAfterARestartOfB(t *testing.T) {
	w := newWorld(t)
	s := w.atB()
	a := s.start(w.command())
	s.run(a)
	_ = s.asks.Close()
	w.nodes[id(nodeB)].facts.By = launch(nodeB, 90)
	next := w.sit(launch(nodeB, 90), s.disk)
	if last, ok, err := next.Last(t.Context(), id(volume)); err != nil || !ok || last.Name() != "NEEDS_OPERATOR(controller-restarted)" {
		t.Fatal(last, ok, err)
	}
	if _, err := next.Start(t.Context(), naming(w, nil, a.ID())); !slices.Contains(names(err), BlockOwnLaunch) {
		t.Fatalf("at B: %v", err)
	}
	if _, err := w.atC().Start(t.Context(), naming(w, []record.UUID{id(nodeB)}, a.ID())); !slices.Contains(names(err), BlockOtherLaunch) {
		t.Fatalf("at C: %v", err)
	}
}

// Finding 12, cured. At C the refusal CONTROLLER_LIVES says what a stop of B's daemon costs, as after it there is no takeover.
func TestReviewT9TheAdviceKeepsTheLaunchOfB(t *testing.T) {
	w := newWorld(t)
	b := w.atB()
	a := b.start(w.command())
	b.run(a)
	c := w.atC()
	cmd := naming(w, []record.UUID{id(nodeB)}, a.ID())
	_, err := c.Start(t.Context(), cmd)
	if needs := w.needs(err, BlockControllerUp); !strings.HasPrefix(needs, "give the command on that node") || !strings.Contains(needs, "It is B. Do not stop or restart") {
		t.Fatal(needs)
	}
	// What the advice says works, and what it warns of is so.
	b.again("the command on that node")
	w.nodes[id(nodeB)].err = errors.New("its daemon was stopped")
	if _, err := c.Start(t.Context(), cmd); !slices.Contains(names(err), BlockPartner) {
		t.Fatal(err)
	}
	w.nodes[id(nodeB)].err = nil
	w.nodes[id(nodeB)].facts.By = launch(nodeB, 90)
	if _, err := c.Start(t.Context(), cmd); !slices.Contains(names(err), BlockOtherLaunch) {
		t.Fatal(err)
	}
}

// Finding 12 too, cured. participant.WayOut says of a kept registry revision: raise nothing yet, there is no safe way today, and do not
// restart the daemons. The controller says the same.
func TestReviewT9TheAdviceForAKeptRevision(t *testing.T) {
	w := newWorld(t)
	s := w.atB()
	a := s.start(w.command())
	refusal := record.StepRefusal{Verdict: record.StepNever, Reason: record.StepNeverRevision, Kept: 9}
	w.nodes[id(nodeC)].reply = func(participant.Request) any { return refusal }
	s.run(a)
	_, err := s.Start(t.Context(), naming(w, nil, a.ID()))
	if needs := w.needs(err, BlockKept); !strings.HasPrefix(needs, "raise nothing") || !strings.Contains(needs, "no safe way yet to raise a registry") || !strings.Contains(needs, RestartCost) {
		t.Fatal(needs)
	}
	if way := participant.WayOut(refusal); !strings.Contains(way, "Today there is no safe way to raise the registry") {
		t.Fatal(way)
	}
}

// No refusal at all advises a restart, a stop or a raised registry.
func safeAdvice(t *testing.T, err error) {
	t.Helper()
	var r *Refused
	if !errors.As(err, &r) {
		return
	}
	for _, l := range r.Lines {
		rest := strings.ReplaceAll(strings.ReplaceAll(l.Needs, noRaise, ""), RestartCost, "")
		for _, bad := range []string{"restart", "stop", "raise"} {
			if strings.Contains(rest, bad) {
				t.Errorf("%s: %s", l.Name, l.Needs)
			}
		}
	}
}

func damage(t *testing.T, s *seat, name string) {
	t.Helper()
	f, err := s.disk.Open(t.Context(), name, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(t.Context(), []byte{0xff, 0xff}, 40); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(f.Sync(t.Context()), f.Close()); err != nil {
		t.Fatal(err)
	}
}

// Finding 17, cured. One damaged record of the attempt log at B, of the attempt or of the volume: the refusal and the stand have a
// name, and the refusal the one directory. Moved away by hand, with the daemon running, the next command that names the attempt
// of etcd comes to D5. What was moved is whole for a person.
func TestReviewT9DamageOfTheAttemptLogHasAWayOut(t *testing.T) {
	for _, of := range []string{"attempts", "volumes"} {
		w := newWorld(t)
		s := w.atB()
		a := s.start(w.command())
		s.run(a)
		dir, ordinal := "transition-v1/"+id(theCluster).String()+"/"+of+"/"+a.ID().String(), 3
		if of == "volumes" {
			dir, ordinal = "transition-v1/"+id(theCluster).String()+"/volumes/"+id(volume).String(), 1
		}
		damage(t, s, fmt.Sprintf("%s/r%020d.hfsntrx", dir, ordinal))
		cmd := naming(w, nil, a.ID())
		_, err := s.Start(t.Context(), cmd)
		needs := w.needs(err, BlockAttemptLog)
		if !strings.Contains(needs, "move the directory "+dir+", and no other, out of the control root and keep it") || !strings.Contains(needs, RestartCost) {
			t.Fatal(needs)
		}
		last, ok, err := s.Last(t.Context(), id(volume))
		if err != nil || !ok || last.Name() != BlockAttemptLog || !last.Person || !slices.Equal(last.Stopped, []record.UUID{id(nodeB), id(nodeC)}) {
			t.Fatal(last, ok, err)
		}
		if _, err := w.atC().Start(t.Context(), naming(w, []record.UUID{id(nodeB)}, a.ID())); !slices.Equal(names(err), []string{BlockControllerUp}) {
			t.Fatal(err)
		}
		if err := errors.Join(s.disk.Rename(t.Context(), dir, "kept-for-a-person"), s.disk.SyncDir(t.Context(), dir[:strings.LastIndexByte(dir, '/')]), s.disk.SyncDir(t.Context(), ".")); err != nil {
			t.Fatal(err)
		}
		b := s.again("with the log moved away: " + of)
		if by, _ := w.reservedBy(); by != b.ID() {
			t.Fatal(by)
		}
		_ = s.asks.Close()
		s.disk.Crash()
		w.nodes[id(nodeB)].facts.By = launch(nodeB, 90)
		if last, ok, err := w.sit(launch(nodeB, 90), s.disk).Last(t.Context(), id(volume)); err != nil || !ok || last.Attempt != b.ID() {
			t.Fatal(last, ok, err)
		}
	}
}

// The damage comes while an attempt is interrupted: it ends by that name, and asks nobody any more.
func TestReviewT9DamageUnderAnAttempt(t *testing.T) {
	w := newWorld(t)
	s := w.atB()
	a := s.start(w.command())
	ctx, leave := context.WithCancel(t.Context())
	w.nodes[id(nodeC)].onAsk = func(participant.Request) { leave() }
	if _, err := a.Run(ctx); err == nil {
		t.Fatal("not interrupted")
	}
	w.nodes[id(nodeC)].onAsk = nil
	damage(t, s, "transition-v1/"+id(theCluster).String()+"/attempts/"+a.ID().String()+fmt.Sprintf("/r%020d.hfsntrx", 2))
	asks := len(w.asked)
	at, err := a.Run(t.Context())
	if err != nil || at.Name() != BlockAttemptLog || !at.Person || len(at.Stopped) != 2 || len(w.asked) != asks {
		t.Fatal(at, err, w.asked)
	}
}

// Finding 18, cured. A deadline that is over says whose it was: the own node, the emergency look, etcd, the other node, or
// the caller. Each but the last is a wait by its name, and the attempt goes on when it is over.
func TestReviewT9EachTimeoutHasItsName(t *testing.T) {
	late := fmt.Errorf("late: %w", context.DeadlineExceeded)
	at := func(nth int) func() error { // only that call is late
		n := 0
		return func() error {
			if n++; n == nth {
				return late
			}
			return nil
		}
	}
	factsErr := func(s *seat, node byte, nth int, late error) {
		was, is := s.cfg.Facts, at(nth)
		s.cfg.Facts = func(ctx context.Context, n record.UUID) (Facts, error) {
			if n == id(node) {
				if is() != nil {
					return Facts{}, late
				}
			}
			return was(ctx, n)
		}
	}
	facts := func(s *seat, node byte, nth int) { factsErr(s, node, nth, late) }
	emergency := func(nth int, err error) func(*world, *seat) {
		return func(_ *world, s *seat) {
			is := at(nth)
			s.cfg.Emergency = func(context.Context) error {
				if is() != nil {
					return err
				}
				return nil
			}
		}
	}
	for what, c := range map[string]struct {
		set  func(*world, *seat)
		want string
	}{
		// The command and D1 look first; then D1 is verified.
		"the own node":              {func(_ *world, s *seat) { facts(s, nodeB, 3) }, "discovery"},
		"the other node":            {func(_ *world, s *seat) { facts(s, nodeC, 2) }, "partner-unavailable"},
		"a look of somebody else":   {func(_ *world, s *seat) { factsErr(s, nodeC, 2, fmt.Errorf("%w: busy", ErrLookRuns)) }, reasonOtherLook},
		"one at the own node":       {func(_ *world, s *seat) { factsErr(s, nodeB, 3, fmt.Errorf("%w: busy", ErrLookRuns)) }, reasonOtherLook},
		"the emergency look at D1":  {emergency(2, late), reasonUnknown},
		"the emergency look at D2":  {emergency(3, ErrEmergencyUnknown), reasonUnknown},
		"the emergency look at D3":  {emergency(4, late), reasonUnknown},
		"etcd, two reads later":     {func(_ *world, s *seat) { etcdLate(s, 5, late) }, BlockEtcdAnswer},
		"the answer to a D3 from C": {func(w *world, s *seat) { s.clock.round = 100 * time.Millisecond; silentOnce(w, s) }, "no-answer:" + id(nodeC).String()},
		"etcd, the read before":     {func(_ *world, s *seat) { etcdLate(s, 2, late) }, BlockEtcdAnswer},
		"etcd, as D2 is verified":   {func(_ *world, s *seat) { etcdLate(s, 3, late) }, BlockEtcdAnswer},
		"etcd, one read later":      {func(_ *world, s *seat) { etcdLate(s, 4, late) }, BlockEtcdAnswer},
	} {
		w := newWorld(t)
		s := w.atB()
		c.set(w, s)
		a := s.start(w.command())
		ctx, leave := context.WithCancel(t.Context())
		s.cfg.Clock = &lastWait{clock: s.clock, last: 1, leave: leave}
		got, err := a.Run(ctx)
		if !errors.Is(err, context.Canceled) || got.Over || got.Hold != transition.Waiting || got.Reason != c.want {
			t.Errorf("%s: %v %v", what, got, err)
			continue
		}
		s.cfg.Clock = s.clock
		if got := s.run(a); got != atD5 {
			t.Errorf("%s: and then %s", what, got)
		}
	}
}

// etcdLate makes the nth read of an attempt late.
func etcdLate(s *seat, nth int, err error) {
	n := 0
	s.cfg.Etcd = lateEtcd{s.client, func() error {
		if n++; n == nth {
			return err
		}
		return nil
	}}
}

type lateEtcd struct {
	*client
	late func() error
}

func (e lateEtcd) GetAttempt(ctx context.Context, a record.UUID) (coord.AttemptRecord, error) {
	if err := e.late(); err != nil {
		return coord.AttemptRecord{}, err
	}
	return e.client.GetAttempt(ctx, a)
}

// silentOnce: C gives no answer until the attempt waits for the first time.
func silentOnce(w *world, s *seat) {
	w.nodes[id(nodeC)].reply = func(participant.Request) any {
		s.clock.mu.Lock()
		defer s.clock.mu.Unlock()
		if s.cfg.Clock == s.clock {
			return nil
		}
		return errors.New("the line is cut")
	}
}

// A caller that leaves in the emergency look ends nothing.
func TestReviewT9ACallerWhoLeavesInTheEmergencyLook(t *testing.T) {
	for nth := 2; nth < 8; nth++ {
		w := newWorld(t)
		s := w.atB()
		a := s.start(w.command())
		ctx, leave := context.WithCancel(t.Context())
		n := 1
		s.cfg.Emergency = func(ctx context.Context) error {
			if n++; n == nth {
				leave()
			}
			return ctx.Err()
		}
		if at, err := a.Run(ctx); !errors.Is(err, context.Canceled) || at.Over {
			t.Fatalf("look %d: %v %v", nth, at, err)
		}
		if got := s.run(a); got != atD5 {
			t.Fatalf("look %d: %s", nth, got)
		}
	}
}

// An old copy of etcd comes at each call, and in it another attempt reserves, and may activate. The attempt never comes to
// D5 then, and at most the ask that already ran goes out.
func TestReviewT9AnOldCopyWithAnotherAttemptAtEveryCall(t *testing.T) {
	for _, activate := range []bool{false, true} {
		calls := 0
		for at := 1; ; at++ {
			w := newWorld(t)
			s := w.atB()
			before := w.etcd.SaveRevision()
			a := s.start(w.command())
			n, asks, hit := 0, 0, false
			s.client.before = func(string) {
				if n++; n != at {
					return
				}
				hit, asks = true, len(w.asked)
				if err := w.etcd.RestoreRevision(before); err != nil {
					t.Error(err)
				}
				w.other(nil)
				if activate {
					w.activate(id(200))
				}
			}
			got := s.run(a)
			if !hit {
				calls = at
				break
			}
			if got == atD5 && n > at || len(w.asked) > asks+1 {
				t.Errorf("activate %v, call %d of %d: %s, %d asks before and %d in all", activate, at, n, got, asks, len(w.asked))
			}
		}
		if calls < 30 {
			t.Fatalf("only %d calls", calls)
		}
	}
}

// The controller at C ends at every write, the power goes, and then etcd comes from a copy of before the attempt. Once
// anybody was asked the next command is refused, with nothing asked.
func TestReviewT9EndsAtEveryWriteThenAnOldCopy(t *testing.T) {
	refused, free := 0, 0
	for _, power := range []bool{false, true} {
		for at := 0; ; at++ {
			w := newWorld(t)
			before := w.etcd.SaveRevision()
			disk := newDisk(t, uint64(at+1), vfs.Tear, vfs.Random)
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
			disk.Left = -1
			_ = s.asks.Close()
			if power {
				disk.Crash()
			}
			if err := w.etcd.RestoreRevision(before); err != nil {
				t.Fatal(err)
			}
			w.nodes[id(nodeC)].facts.By = launch(nodeC, 90)
			next, asked := w.sit(launch(nodeC, 90), disk), len(w.asked)
			cmd := w.command()
			if last, ok, err := next.Last(t.Context(), id(volume)); err != nil {
				t.Fatal(err)
			} else if ok {
				cmd.Supersedes = []record.UUID{last.Attempt}
			}
			_, err = next.Start(t.Context(), cmd)
			switch {
			case slices.Contains(names(err), BlockRestored):
				refused++
			case err != nil:
				t.Fatalf("write %d: %v", at, err)
			case asked != 0:
				t.Fatalf("write %d: %d asks were sent, and a restored etcd is taken for good", at, asked)
			default:
				free++
			}
			_ = next.asks.Close()
		}
	}
	if refused == 0 || free == 0 {
		t.Fatalf("%d refused, %d not", refused, free)
	}
}

// A controller at a node may not take what another process of the same launch has open, and an Attempt that a later command
// replaced asks nobody, at whatever point it was left.
func TestReviewT9AReplacedAttemptAsksNobody(t *testing.T) {
	for at := 1; at < 40; at++ {
		w := newWorld(t)
		s := w.atB()
		a := s.start(w.command())
		ctx, leave := context.WithCancel(t.Context())
		n := 0
		s.client.before = func(string) {
			if n++; n == at {
				leave()
			}
		}
		_, err := a.Run(ctx)
		leave()
		if err == nil {
			break
		}
		s.client.before = nil
		asks := len(w.steps(a.ID()))
		b := s.again("after call " + fmt.Sprint(at))
		if _, err := a.Run(t.Context()); !errors.Is(err, ErrNotCurrent) || len(w.steps(a.ID())) != asks || !slices.Equal(w.steps(b.ID()), fourAsks) {
			t.Fatalf("call %d: %v, %v", at, err, w.asked)
		}
	}
}

// deaf is a log whose write of a reply came too late (finding 16).
type deaf struct{ participant.AskLog }

func (deaf) Sync(context.Context, transition.Key, participant.AskNote) error {
	return context.DeadlineExceeded
}

// Finding 16, at the controller, cured: a stopped Asker is no wait for etcd, whatever its reason is. The run ends with an
// error, and the next one has a new Asker and goes on.
func TestReviewT9AStoppedAskerIsReplaced(t *testing.T) {
	w := newWorld(t)
	s := w.atB()
	a := s.start(w.command())
	cfg := s.cfg.Ask
	cfg.Log = deaf{s.asks}
	asker, err := participant.NewAsker(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s.asker = asker
	at, err := a.Run(t.Context())
	if !errors.Is(err, participant.ErrAskerStopped) || at.Over || at.Reason == BlockEtcdAnswer || len(w.asked) != 1 || s.clock.waits != 0 {
		t.Fatalf("%v %v, %d asks, %d waits", at, err, len(w.asked), s.clock.waits)
	}
	if got := s.run(a); got != atD5 || len(w.asked) != 5 { // the reply that was lost is asked for again
		t.Fatalf("%s, %v", got, w.asked)
	}
}

// Second part of the review, on finding 18. The emergency look fails at each point, three times in a row, and then there is an emergency or
// there is none. No ask and no reservation goes out behind a look that did not say that there is none.
func TestReviewT9NothingGoesOutBehindAFailedEmergencyLook(t *testing.T) {
	for _, joined := range []bool{false, true} {
		for _, real := range []bool{false, true} {
			points := 0
			for at := 2; ; at++ {
				w := newWorld(t)
				s := w.atB()
				looks, clear := 0, false
				s.cfg.Emergency = func(context.Context) error {
					looks++
					clear = false
					switch {
					case looks >= at && looks < at+3 && joined:
						return errors.Join(errors.New("a fork"), context.DeadlineExceeded)
					case looks >= at && looks < at+3:
						return fmt.Errorf("the registry: %w", ErrEmergencyUnknown)
					case looks >= at+3 && real:
						return errors.New("a fork")
					}
					clear = true
					return nil
				}
				for _, n := range w.nodes {
					n.onAsk = func(participant.Request) {
						if !clear {
							t.Errorf("look %d: an ask behind a look that failed", at)
						}
					}
				}
				s.client.before = func(call string) {
					if call == "reserve" && !clear {
						t.Errorf("look %d: a reservation behind a look that failed", at)
					}
				}
				a := s.start(w.command())
				at2, err := a.Run(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				if looks < at {
					if points < 7 {
						t.Fatalf("only %d looks", points)
					}
					break
				}
				points++
				want := atD5
				if real {
					want = "NEEDS_OPERATOR(EMERGENCY)"
				}
				if at2.Name() != want {
					t.Errorf("look %d, real %v: %s", at, real, at2)
				}
			}
		}
	}
}
