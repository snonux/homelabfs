package normalnode

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

func (h *heldNode) facts(n *Node) takeover.Facts {
	h.t.Helper()
	f, err := n.ownFacts(h.t.Context(), record.Launch{})
	if err != nil {
		h.t.Fatal(err)
	}
	return f
}

func factNames(f takeover.Facts) (out []string) {
	for _, b := range f.Blocks {
		out = append(out, b.Name)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// noJournals is what a node of these tests always names: it has no roles, so no permanent ledger and nothing to serve a
// successor with, and neither journals nor a checkpoint.
var noJournals = []string{takeover.BlockCannotServe, BlockRetirement, BlockNamelessEnd, BlockDiscovery}

// A node says what it runs under, and after a step of a takeover that it was stopped by an attempt that it
// names: that alone is no block, while a plan has it as one. A closed floor is one.
func TestOwnFactsBeforeAndAfterTheSteps(t *testing.T) {
	h, n := inRole(t, roleC)
	h.grants.say(nil)
	if ok, err := n.InstallAuthority(); !ok || err != nil {
		t.Fatal(ok, err)
	}
	f := h.facts(n)
	if f.By != n.repl.local || f.Authority.Closure != h.auth.Closure || !f.Room || f.Registry != 1 || len(f.Answered) != 0 || len(f.Members) != 0 || !slices.Equal(factNames(f), noJournals) {
		t.Fatalf("%+v", f)
	}
	margin := func() bool {
		a, hash, _, _ := n.repl.installedAt()
		return !n.planDisk(t.Context(), a, hash).stopped
	}
	if !margin() {
		t.Fatal("no margin at a node that serves")
	}
	if _, err := askDoor(t.Context(), h.steps(n), h.ask(n, participant.StepGate)); err != nil {
		t.Fatal(err)
	}
	if margin() {
		t.Fatal("D5 has the margin of D1 at a node that is stopped")
	}
	if f = h.facts(n); !slices.Equal(f.Answered, []record.UUID{id(92)}) || !slices.Equal(factNames(f), noJournals) {
		t.Fatalf("after D3: %v %v", f.Answered, factNames(f))
	}
	if p, err := n.TakeoverPlan(t.Context(), admin.TakeoverPlanRequest{}, PlanOptions{}); err != nil || !slices.Contains(planNames(p.Blocks), BlockStopped) {
		t.Fatalf("a plan: %+v %v", p.Blocks, err)
	}
}

// gateAnswered is a node that answered D3 and has ended.
func gateAnswered(t *testing.T) *heldNode {
	t.Helper()
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.grants.say(errAway) // a node of these tests has steps only as long as it waits
	n := h.start()
	if _, err := askDoor(t.Context(), h.steps(n), h.ask(n, participant.StepGate)); err != nil {
		t.Fatal(err)
	}
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	h.grants.say(nil)
	return h
}

// The next launch is held by the answer alone, and that is no block either. After a promise it is one.
func TestOwnFactsOfALaterLaunch(t *testing.T) {
	h := gateAnswered(t)
	n := h.start()
	h.held(n, HeldGates, FloorComplete)
	f := h.facts(n)
	if !slices.Equal(f.Answered, []record.UUID{id(92)}) || !slices.Equal(factNames(f), noJournals) {
		t.Fatalf("a later launch: %v %+v", f.Answered, f.Blocks)
	}
	p, err := record.DecodeTransitionPromise(h.promise(5))
	if err != nil {
		t.Fatal(err)
	}
	if r, err := n.Promises().Promise(t.Context(), h.auth, p, h.grants); err != nil || r.Outcome != promise.Accepted {
		t.Fatal(r, err)
	}
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	n = h.start()
	if f = h.facts(n); f.Epoch != 5 || f.Term != 5 || !slices.Contains(factNames(f), BlockNotInstalled) {
		t.Fatalf("after a promise: %d %d %v", f.Epoch, f.Term, factNames(f))
	}
}

// promised is a held node that answered C1 with counters 5.
func promised(t *testing.T) (*heldNode, *Node) {
	t.Helper()
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.grants.say(errAway)
	n := h.start()
	h.grants.say(nil)
	if err := n.completeFloor(t.Context(), h.auth); err != nil {
		t.Fatal(err)
	}
	if _, err := askDoor(t.Context(), h.steps(n), h.ask(n, participant.StepPromise)); err != nil {
		t.Fatal(err)
	}
	return h, n
}

type oneGrant coord.Allocation

func (g oneGrant) GetGrant(context.Context, record.UUID) (coord.Allocation, error) {
	return coord.Allocation(g), nil
}

// A grant above the authority is a block also beside such a promise: a successor was activated, or somebody else has the volume.
func TestOwnFactsBehindAGrantAboveThePromise(t *testing.T) {
	h, n := promised(t)
	v := h.auth.Volumes[0]
	grant := coord.Allocation{Revision: 9, Grant: coord.Grant{Format: 1, Cluster: h.auth.Cluster, Volume: v.Volume, Owner: id(4), Incarnation: id(40),
		History: cluster.History{Generation: h.auth.RecoveryGeneration, Configuration: id(16), Epoch: 7, CoordinatorTerm: 7}}}
	lineage := promise.Lineage{Cluster: h.auth.Cluster, Generation: h.auth.RecoveryGeneration, Volume: v.Volume}
	if st, err := n.promises.TryStartup(t.Context(), lineage, nil, oneGrant(grant)); err != nil || st != promise.StartupRecoveryOnly {
		t.Fatal(st, err)
	}
	if f := h.facts(n); f.Epoch != 7 || !slices.Contains(factNames(f), BlockNotInstalled) {
		t.Fatalf("%d %v", f.Epoch, factNames(f))
	}
}

// A node that only stopped has not closed the authority, so it still keeps room for its starts.
func TestAStoppedNodeIsNotClosed(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.grants.say(errAway)
	n := h.start()
	h.grants.say(nil)
	if err := n.completeFloor(t.Context(), h.auth); err != nil {
		t.Fatal(err)
	}
	if _, err := askDoor(t.Context(), h.steps(n), h.ask(n, participant.StepGate)); err != nil {
		t.Fatal(err)
	}
	if d := n.planDisk(t.Context(), h.auth, h.hash()); !d.stopped || d.closed || d.mostStarts() != record.MaxReportStarts-startsUnderWay {
		t.Fatalf("stopped %t, closed %t", d.stopped, d.closed)
	}
}

// A floor that the promise of an answered attempt closed is no block, at once and for a later launch, and the epoch says it. A
// promise above it of an attempt that this node never answered is one.
func TestOwnFactsBehindAPromise(t *testing.T) {
	h, n := promised(t)
	for _, again := range []bool{false, true} {
		if again {
			if err := n.Close(); err != nil {
				t.Fatal(err)
			}
			n = h.start()
			h.held(n, HeldClosed, FloorComplete)
		}
		if f := h.facts(n); f.Epoch != 5 || !slices.Equal(f.Answered, []record.UUID{id(90)}) || slices.Contains(factNames(f), BlockStopped) || again && !slices.Equal(factNames(f), noJournals) {
			t.Fatalf("again %v: %d %v %+v", again, f.Epoch, f.Answered, f.Blocks)
		}
		if d := n.planDisk(t.Context(), h.auth, h.hash()); !d.stopped || !d.closed {
			t.Fatalf("again %v: the disk is not that of a closed authority", again)
		}
	}
	p, err := record.DecodeTransitionPromise(h.promiseOf(laterAttempt, 6, h.auth.RegistryRevision))
	if err != nil {
		t.Fatal(err)
	}
	if r, err := n.Promises().Promise(t.Context(), h.auth, p, h.grants); err != nil || r.Outcome != promise.Accepted {
		t.Fatal(r, err)
	}
	if f := h.facts(n); f.Epoch != 6 || !slices.Contains(factNames(f), BlockNotInstalled) {
		t.Fatalf("a promise of nobody: %d %v", f.Epoch, factNames(f))
	}
}

// What closed the floor besides: each is a block, whatever was answered.
func TestOnlyAPromiseOfAnAnsweredAttemptIsNoBlock(t *testing.T) {
	why := fmt.Errorf("x: %w", promise.ErrClosed)
	for what, c := range map[string]struct {
		s     floorShut
		block bool
	}{
		"open":                   {floorShut{}, false},
		"of an answered attempt": {floorShut{why, []record.UUID{id(90)}}, false},
		"of another one":         {floorShut{why, []record.UUID{id(91)}}, true},
		"of both":                {floorShut{why, []record.UUID{id(90), id(91)}}, true},
		"by no promise":          {floorShut{err: why}, true},
		"retired":                {floorShut{err: promise.ErrRetired}, true},
	} {
		if got := c.s.unless([]record.UUID{id(90)}); (got.err != nil) != c.block || c.block && len(got.by) != 0 {
			t.Errorf("%s: %+v", what, got)
		}
	}
}

// An answer that cannot be read is a block, and its attempt is in the list.
func TestOwnFactsWithAnUnreadableAnswer(t *testing.T) {
	h := gateAnswered(t)
	if err := os.WriteFile(h.answerFile("s*"), []byte("junk"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := h.facts(h.start())
	if !slices.Contains(factNames(f), takeover.BlockAnswerUnread) || !slices.Contains(factNames(f), BlockNotInstalled) || !slices.Equal(f.Answered, []record.UUID{id(92)}) {
		t.Fatalf("%v %+v", f.Answered, f.Blocks)
	}
}

// Room is asked in the same look. Without an answer to that there is none, and it is said why.
func TestOwnFactsRoom(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond, FrontEnd: true})
	n := h.start()
	for i := range maxSuccessorFiles {
		if f := h.facts(n); !f.Room || !slices.Contains(factNames(f), BlockFrontEnd) {
			t.Fatalf("%d files: %+v", i, f)
		}
		if err := os.WriteFile(n.takeover.successors.path(record.Hash{byte(i)}), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if f := h.facts(n); f.Room || !slices.Contains(factNames(f), takeover.BlockRoom) {
		t.Fatalf("%+v", f)
	}
	n.takeover.successors, n.takeover.noSuccessor = nil, errors.New("no name")
	f := h.facts(n)
	if f.Room || !slices.ContainsFunc(f.Blocks, func(l takeover.Line) bool { return l.Name == takeover.BlockRoom && l.Reason == "no name" }) {
		t.Fatalf("%+v", f)
	}
}

// The facts have the activation that this node keeps. A damaged one is a block, and never "none".
func TestOwnFactsOfAKeptActivation(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	n := h.start()
	if f := h.facts(n); f.Activated != nil || slices.Contains(factNames(f), takeover.BlockKeptUnread) {
		t.Fatalf("%+v", f)
	}
	next := nextPair(h.auth, 2)
	x := sawActive(t, next, h.auth, 7)
	if err := n.takeover.successors.Store(next, []record.Hash{h.hash()}); err != nil {
		t.Fatal(err)
	}
	if _, err := n.takeover.successors.KeepActivation(x); err != nil {
		t.Fatal(err)
	}
	if f := h.facts(n); f.Activated == nil || !reflect.DeepEqual(*f.Activated, x) {
		t.Fatalf("%+v", f)
	}
	writeRaw(t, n.takeover.successors.name+activationSuffix, "junk", 0o600)
	if f := h.facts(n); f.Activated != nil || !slices.Contains(factNames(f), takeover.BlockKeptUnread) {
		t.Fatalf("%+v", f)
	}
}

// Only an emergency that is there is one. What a look came to otherwise is a wait, never a leave.
func TestAnEmergencyLookThatFailedIsNoEmergency(t *testing.T) {
	there, changed := errors.New("there"), errors.New("changed")
	var says error
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond, Barred: func() error { return says }, IsEmergency: func(err error) bool { return errors.Is(err, there) },
		EmergencyChanged: func(err error) bool { return errors.Is(err, changed) }})
	n := h.start()
	for _, c := range []struct {
		says  error
		block string
	}{{nil, ""}, {fmt.Errorf("x: %w", there), BlockEmergency}, {fmt.Errorf("x: %w", changed), takeover.BlockEmergencyChanged}, {errors.New("slow"), takeover.BlockEmergencyUnknown}} {
		says = c.says
		err := n.TakeoverEmergency(t.Context())
		if !errors.Is(err, says) || errors.Is(err, takeover.ErrEmergencyUnknown) != (c.block == takeover.BlockEmergencyUnknown) || errors.Is(err, takeover.ErrEmergencyChanged) != (c.block == takeover.BlockEmergencyChanged) {
			t.Errorf("%v: %v", says, err)
		}
		names := factNames(h.facts(n))
		for _, name := range []string{BlockEmergency, takeover.BlockEmergencyUnknown, takeover.BlockEmergencyChanged} {
			if slices.Contains(names, name) != (c.block == name) {
				t.Errorf("%v: %v", says, names)
			}
		}
	}
	n.takeover.isEmergency, says = nil, there
	if err := n.TakeoverEmergency(t.Context()); !errors.Is(err, takeover.ErrEmergencyUnknown) {
		t.Errorf("nobody can tell: %v", err)
	}
	n.emergencyActive = true
	if err := n.TakeoverEmergency(t.Context()); err == nil || errors.Is(err, takeover.ErrEmergencyUnknown) {
		t.Errorf("one from the start: %v", err)
	}
}

// Beside a disk that hangs the node says only that, in its time; it makes no second look, and the end of the
// daemon ends the first one's time.
func TestOwnFactsAtADiskThatHangs(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	n := h.start()
	sim, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	free := make(chan struct{})
	n.journal, n.takeover.looks.grace = &reviewT3Disk{Backend: sim, look: func(string) error { <-free; return nil }}, 20*time.Millisecond
	ctx, end := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer end()
	f, err := n.ownFacts(ctx, record.Launch{})
	if err != nil || ctx.Err() != nil || !slices.Equal(factNames(f), []string{takeover.BlockCannotServe, BlockDiskHangs, BlockRetirement}) || f.Room || len(f.Members) != 0 {
		t.Fatalf("%+v %v", f, err)
	}
	if _, err := n.ownFacts(t.Context(), record.Launch{}); !errors.Is(err, ErrPlanHangs) || !errors.Is(err, takeover.ErrLookRuns) {
		t.Fatal(err)
	}
	if m := n.tellFacts(t.Context(), record.Launch{Node: id(3), Incarnation: id(31)}); m.State != record.FactsBusy || m.By != n.repl.local {
		t.Fatalf("%+v", m)
	}
	close(free)
	if err := n.takeover.looks.end(time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := n.ownFacts(t.Context(), record.Launch{}); err == nil || errors.Is(err, ErrPlanHangs) || errors.Is(err, takeover.ErrLookRuns) {
		t.Fatalf("behind the end: %v", err)
	}
}

// The end of the daemon ends a look that hears it, long before its own time.
func TestTheEndOfADaemonEndsALookForFacts(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	n := h.start()
	begun, over := make(chan struct{}), make(chan struct{})
	ctx, stop := context.WithTimeout(t.Context(), time.Minute)
	defer stop()
	go func() {
		defer close(over)
		n.diskInTime(ctx, stop, time.Minute, h.hash(), func() planDisk { close(begun); <-ctx.Done(); return planDisk{} })
	}()
	<-begun
	since := time.Now()
	if err := n.takeover.looks.end(since.Add(30 * time.Second)); err != nil || time.Since(since) > 20*time.Second {
		t.Fatal(err)
	}
	<-over
}

// A checkpoint that was only not read in time is a wait, in a plan too: another look can find it whole.
func TestACheckpointNotReadInTimeIsAWait(t *testing.T) {
	f := planGood(t)
	f.disk.checkpoint, f.disk.checkpointErr = nil, fmt.Errorf("the checkpoint store cannot be read: %w", context.DeadlineExceeded)
	if got := planNames(f.blocks()); !slices.Equal(got, []string{BlockDiscovery}) {
		t.Fatal(got)
	}
}

// wire is another node of the registry that dials n, which serves its sessions.
func wire(t *testing.T, h *heldNode, n *Node, node byte) func(context.Context, record.UUID) (participant.Ends, participant.Carrier, error) {
	t.Helper()
	registry, err := cluster.Load(t.Context(), h.cfg.Loader)
	if err != nil {
		t.Fatal(err)
	}
	self := record.Launch{Node: id(node), Incarnation: id(77)}
	peer, err := transport.New(transport.Config{Registry: registry, Identity: cluster.Identity{Cluster: id(1), Node: self.Node, Incarnation: self.Incarnation},
		Local: netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, node}), 0), Network: transport.TCP{}, Limits: h.cfg.Transport.Limits, MaxConnections: 4, Timeout: 30 * time.Second, Authorizer: noNormal{}, Normal: true, Takeover: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = peer.Close() })
	return func(ctx context.Context, to record.UUID) (participant.Ends, participant.Carrier, error) {
		at, err := n.Transport().Address()
		if err != nil {
			return participant.Ends{}, nil, err
		}
		s, err := peer.DialTakeover(ctx, to, at)
		if err != nil {
			return participant.Ends{}, nil, err
		}
		i := s.Info()
		return participant.Ends{Cluster: id(1), Session: i.Session, Self: self, Peer: record.Launch{Node: i.Peer, Incarnation: i.Incarnation}}, s, nil
	}
}

type noNormal struct{}

func (noNormal) Check(cluster.Identity, transport.Frame, transport.Direction) error {
	return errors.New("no authority")
}
func (noNormal) Advertise() ([]byte, error) { return nil, errors.New("no authority") }
func (noNormal) Negotiate(cluster.Identity, record.UUID, []byte) error {
	return errors.New("no authority")
}

// Over real sessions: a node of the authority gets the facts of the launch that serves, one that the
// authority does not admit is refused, and a node that ends the session at the question is told as that.
func TestAskingAnotherNodeForItsFacts(t *testing.T) {
	h, _ := gatedNode(t)
	members := h.cfg.Loader.(loader)
	members.cfg.Nodes = append(members.cfg.Nodes, cluster.Node{ID: id(5), Admission: cluster.Admitted, Addresses: []netip.Addr{netip.AddrFrom4([4]byte{127, 0, 0, 5})}})
	h.cfg.Loader = members
	h.cfg.Transport.Takeover = true
	h.cfg.Transport.Limits.Message, h.cfg.Transport.Limits.Bytes = 1<<20, 4<<20
	n := h.start()
	ctx, end := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- n.ServeTakeovers(ctx, slog.New(slog.DiscardHandler), TakeoverHooks{}) }()
	ask := func(node byte) (takeover.Facts, error) {
		return takeover.Question{ID: id(70), Node: id(2), Authority: record.Hash{1}, Closure: id(12), Dial: wire(t, h, n, node)}.Facts(t.Context())
	}
	f, err := ask(3)
	if err != nil || f.By != n.repl.local || f.Registry != 1 || f.Authority.Closure != h.auth.Closure || !slices.Contains(factNames(f), BlockNotInstalled) {
		t.Fatalf("%+v %v", f, err)
	}
	if _, err := ask(5); err == nil || !strings.Contains(err.Error(), "does not take this one for a node of its authority") {
		t.Fatalf("a node outside of the authority: %v", err)
	}
	end()
	if err := <-served; err != nil {
		t.Fatal(err)
	}
	go func() { // as a build that does not know the question
		if s, err := n.Transport().AcceptTakeover(t.Context()); err == nil {
			_, _ = s.Receive(t.Context())
			_ = s.Close()
		}
	}()
	if _, err := ask(3); err == nil || !strings.Contains(err.Error(), "ended the session at the question") {
		t.Fatalf("an earlier build: %v", err)
	}
}

// A node says every launch that its own logs know under the authority: the controller and the pair of an attempt that began here
// in an earlier launch, and whoever answered a step. A damaged log is a block that names what to move, also for the other
// node, and one that is away again is none.
func TestOwnFactsHaveTheLaunchesOfTheLogs(t *testing.T) {
	h := gateAnswered(t)
	hash, err := record.NormalAuthorityHash(h.auth)
	if err != nil {
		t.Fatal(err)
	}
	earlier, b := record.Launch{Node: id(2), Incarnation: id(61)}, record.Launch{Node: id(3), Incarnation: id(62)}
	root, err := vfs.NewOS(t.Context(), h.cfg.ControlDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	store, err := transition.NewStore(root, id(1))
	if err != nil {
		t.Fatal(err)
	}
	begin := func(attempt byte, by record.Launch, of record.Hash, supersedes ...record.UUID) {
		_, err := store.Create(t.Context(), id(attempt), by, transition.AttemptHeader{Trigger: transition.TriggerSequencer, Members: []record.UUID{h.auth.Volumes[0].Volume}, Predecessors: []record.Hash{of}, Supersedes: supersedes}, by, b)
		if err != nil {
			t.Fatal(err)
		}
	}
	begin(80, record.Launch{Node: id(2), Incarnation: id(63)}, record.Hash{9}) // against another authority
	begin(81, earlier, hash, id(80))
	n := h.start()
	answered := n.takeover.answers.Traces()[0].Launches[0]
	if answered == n.repl.local {
		t.Fatal("the answer is of this launch")
	}
	f := h.facts(n)
	want := []record.Launch{answered, earlier, b}
	if len(f.Launches) != len(want) || slices.ContainsFunc(want, func(l record.Launch) bool { return !slices.Contains(f.Launches, l) }) || !slices.Equal(factNames(f), noJournals) {
		t.Fatalf("%v, not %v; %v", f.Launches, want, factNames(f))
	}
	a, foreign := record.Launch{Node: id(3), Incarnation: id(77)}, record.Launch{Node: id(9), Incarnation: id(78)}
	if got := n.factsLaunches(planFacts{authority: h.auth, hash: hash, peers: map[record.UUID]record.Launch{a.Node: a, foreign.Node: foreign}}); !slices.Contains(got, a) || slices.Contains(got, foreign) {
		t.Fatalf("with a session: %v", got)
	}
	dir := transition.Directory + "/" + id(1).String() + "/attempts/" + id(81).String()
	kept := t.TempDir() + "/kept"
	if err := os.WriteFile(h.cfg.ControlDir+"/"+dir+"/strange", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	f = h.facts(n)
	i := slices.IndexFunc(f.Blocks, func(l takeover.Line) bool { return l.Name == takeover.BlockAttemptLog })
	if i < 0 || !strings.HasPrefix(f.Blocks[i].Reason, dir) || !strings.Contains(f.Blocks[i].Needs, dir) {
		t.Fatalf("damage: %+v", f.Blocks)
	}
	if m := f.Message(id(1)).Blocks[i]; m.Name != takeover.BlockAttemptLog || !strings.Contains(m.Reason, dir) {
		t.Fatalf("for the other node: %+v", m)
	}
	if err := os.Rename(h.cfg.ControlDir+"/"+dir, kept); err != nil {
		t.Fatal(err)
	}
	if f = h.facts(n); !slices.Equal(factNames(f), noJournals) || !slices.Contains(f.Launches, earlier) {
		t.Fatalf("moved away: %v %v", f.Launches, factNames(f))
	}
}

// TakeoverFacts is what a controller gets: this node without a session, every other one by the question.
func TestTakeoverFactsOfBothNodes(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	n := h.start()
	away := errors.New("away")
	var dialled record.UUID
	facts := n.TakeoverFacts(TakeoverRoute{NewID: func() (record.UUID, error) { return id(70), nil }, Dial: func(_ context.Context, to record.UUID) (participant.Ends, participant.Carrier, error) {
		dialled = to
		return participant.Ends{}, nil, away
	}})
	if f, err := facts(t.Context(), id(2)); err != nil || f.By != n.repl.local || f.Asks != record.AsksLast || dialled.Valid() {
		t.Fatalf("%+v %v", f, err)
	}
	if _, err := facts(t.Context(), id(4)); !errors.Is(err, away) || dialled != id(4) {
		t.Fatal(err)
	}
	if _, err := (&Node{}).TakeoverFacts(TakeoverRoute{})(t.Context(), id(2)); !errors.Is(err, ErrNoTakeover) {
		t.Fatal(err)
	}
}
