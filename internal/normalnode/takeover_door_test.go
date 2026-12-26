package normalnode

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/emergency/gate"
	"git.buetow.org/homelabfs/internal/emergency/hostreg"
	"git.buetow.org/homelabfs/internal/emergency/hostreg/hostregtest"
	"git.buetow.org/homelabfs/internal/emergency/registry"
	"git.buetow.org/homelabfs/internal/fsapi"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/transport"
)

type testGuard struct{}

func (testGuard) Guard(context.Context, em.NodeLaunch) (registry.Guard, error) {
	return registry.Guard{Revision: 3, SHA256: hostregtest.Hash(0x9a)}, nil
}

// gatedNode is a held node with an enrolled emergency registry for its cluster.
func gatedNode(t *testing.T) (*heldNode, *hostregtest.Fixture) {
	t.Helper()
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.grants.say(errAway) // it stays without an authority
	h.cfg.Transport.Normal = true
	h.cfg.Transport.Limits = transport.Limits{Message: 1 << 16, Queue: 4, Bytes: 1 << 20, Operations: 4}
	f := hostregtest.NewFor(t, em.UUID(id(1)), [3]em.UUID{em.UUID(id(2)), em.UUID(id(3)), em.UUID(id(4))}, em.UUID(id(3)))
	f.Enroll()
	members := h.cfg.Loader.(loader)
	for _, n := range []byte{3, 4} {
		members.cfg.Nodes = append(members.cfg.Nodes, cluster.Node{ID: id(n), Admission: cluster.Admitted, Addresses: []netip.Addr{netip.AddrFrom4([4]byte{127, 0, 0, n})}})
	}
	h.cfg.Loader = members
	return h, f
}

func openRegistry(t *testing.T, f *hostregtest.Fixture) *hostreg.Installed {
	t.Helper()
	in, err := hostreg.Open(t.Context(), f.Binding, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = in.Close() })
	return in
}

// realBoot is the hook of the daemon (daemoncli/bootgate.go) over f.
func realBoot(t *testing.T, f *hostregtest.Fixture) EmergencyGate {
	in := openRegistry(t, f)
	return func(ctx context.Context, self cluster.Identity) (*EmergencyBoot, error) {
		b, err := in.Boot(ctx, self, "51515151-5151-4151-8151-515151515151", testGuard{}, uint32(os.Geteuid()))
		if err != nil {
			return nil, err
		}
		return &EmergencyBoot{Active: b.Active(), Barred: b.Barred, Authorizer: b.Authorizer,
			Install: func(s EmergencySessions) error { return b.Install(s) }}, nil
	}
}

var everyStep = []uint16{participant.StepGate, participant.StepPreserve, participant.StepPromise, participant.StepRights}

// promiseSteps keep a promise, so a launch that served refuses them (C70).
var promiseSteps = everyStep[2:]

// C31 with the real boot gate: it lets the steps through in normal mode, and once an emergency is
// declared the next launch answers none, not even what is stored.
func TestDoorBehindTheRealBootGate(t *testing.T) {
	h, f := gatedNode(t)
	h.cfg.Emergency = realBoot(t, f)
	n := h.start()
	if _, err := askDoor(t.Context(), h.steps(n), h.ask(n, participant.StepGate)); err != nil {
		t.Fatalf("in normal mode: %v", err)
	}
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	f.Intent()
	h.cfg.Emergency = realBoot(t, f)
	n = h.start()
	if !n.emergencyActive || n.emergencyBarred() == nil {
		t.Fatal("no emergency")
	}
	tree := h.tree()
	for _, step := range everyStep {
		if r, err := askDoor(t.Context(), n.takeover.door, h.ask(n, step)); !errors.Is(err, participant.ErrEmergency) || r.Answer != nil {
			t.Fatalf("step %d in an emergency: %+v, %v", step, r, err)
		}
	}
	if h.tree() != tree || h.answers() != 1 {
		t.Fatal("a refused ask wrote something")
	}
	if ok, err := n.InstallAuthority(); ok || !errors.Is(err, ErrEmergencyActive) {
		t.Fatalf("installed %v, %v", ok, err)
	}
}

// C31 with the real gate of a running node, whose start saw no emergency: it denies all before
// its first policy, lets the steps through, and turns while an ask runs.
func TestDoorWhenTheGateTurns(t *testing.T) {
	h, f := gatedNode(t)
	policy := func() gate.Policy {
		control, _, err := openRegistry(t, f).Registry.CurrentObject(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return gate.Policy{Minor: f.Binding.Minor, Control: control}
	}
	normal := policy()
	f.Intent()
	emergency := policy()
	var auth *gate.Authorizer
	asked, turn := 0, 0
	var n *Node
	install := func(p gate.Policy) {
		if err := auth.Install(p, n.endpoint); err != nil {
			t.Fatal(err)
		}
	}
	h.cfg.Emergency = func(_ context.Context, self cluster.Identity) (*EmergencyBoot, error) {
		return &EmergencyBoot{
			Authorizer: func(inner transport.Authorizer) (_ transport.Authorizer, err error) {
				auth, err = gate.New(gate.Config{Local: self, Peers: []fsapi.UUID{id(3), id(4)}, Normal: inner})
				return gated{inner}, err
			},
			Install: func(EmergencySessions) error { return nil },
			Barred: func() error {
				if asked++; asked == turn {
					install(emergency)
				}
				return auth.Barred()
			}}, nil
	}
	n = h.start()
	refused := func(when string) {
		t.Helper()
		for _, step := range everyStep {
			if r, err := askDoor(t.Context(), h.steps(n), h.ask(n, step)); !errors.Is(err, participant.ErrEmergency) || !errors.Is(err, gate.ErrDenied) || r.Answer != nil {
				t.Fatalf("%s, step %d: %+v, %v", when, step, r, err)
			}
		}
	}
	refused("no policy yet")
	if h.answers() != 0 {
		t.Fatal("a refused ask left an answer")
	}
	install(normal)
	turn = asked + 3 // after the step, before its answer goes out
	if r, err := askDoor(t.Context(), h.steps(n), h.ask(n, participant.StepGate)); !errors.Is(err, participant.ErrEmergency) || r.Answer != nil || h.answers() != 1 {
		t.Fatalf("overtaken: %+v, %v, %d answers", r, err, h.answers())
	}
	refused("the emergency")
	if err := auth.Install(gate.Policy{Minor: f.Binding.Minor, Control: []byte("damaged")}, n.endpoint); err == nil || auth.Mode() != gate.DenyAll {
		t.Fatalf("a damaged policy: %v in %v", err, auth.Mode())
	}
	refused("deny all")
}

// With the takeover key a gate that does not tell its mode refuses the start.
func TestDoorNeedsTheGatesMode(t *testing.T) {
	h, f := gatedNode(t)
	boot := realBoot(t, f)
	h.cfg.Emergency = func(ctx context.Context, self cluster.Identity) (*EmergencyBoot, error) {
		b, err := boot(ctx, self)
		if b != nil {
			b.Barred = nil
		}
		return b, err
	}
	if n, err := Start(t.Context(), h.cfg); err == nil || !strings.Contains(err.Error(), "complete decision") {
		if err == nil {
			_ = n.Close()
		}
		t.Fatalf("started: %v", err)
	}
}

// An ask that runs keeps an install out: the node says so, and does not wait.
func TestInstallWhileAsked(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.grants.say(errAway)
	n := h.start()
	h.grants.say(nil)
	inside, leave, ended := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	calls := 0
	n.emergencyBarred = func() error {
		if calls++; calls == 2 {
			close(inside)
			<-leave
		}
		return nil
	}
	// It begins after the first look for a stopped gate, which would refuse otherwise.
	n.repl.earlier = func(context.Context, record.NormalAuthority) error {
		n.repl.earlier = nil
		go func() {
			_, err := askDoor(context.Background(), h.steps(n), h.ask(n, participant.StepGate))
			ended <- err
		}()
		<-inside
		return nil
	}
	if ok, err := n.InstallAuthority(); ok || !errors.Is(err, participant.ErrAsked) {
		t.Fatalf("installed %v, %v", ok, err)
	}
	h.held(n, HeldAsked, FloorComplete)
	close(leave)
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
	if ok, err := n.InstallAuthority(); ok || !errors.Is(err, participant.ErrGatesStopped) {
		t.Fatalf("over the answer: %v, %v", ok, err)
	}
}

// An ask that stopped rights and got no answer holds its launch, and only that one.
func TestAskWithoutAnAnswerHoldsItsLaunch(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.grants.say(errAway)
	n := h.start()
	// An ask that is refused before anything is stopped holds nobody.
	other := h.ask(n, participant.StepGate)
	other.To.Incarnation = id(99)
	if _, err := askDoor(t.Context(), h.steps(n), other); err == nil {
		t.Fatal("answered for another launch")
	}
	if err := n.takeover.answers.Held(n.takeover.known); err != nil {
		t.Fatalf("held by a refused ask: %v", err)
	}
	if _, err := askDoor(t.Context(), h.steps(n), h.ask(n, participant.StepPreserve)); !errors.Is(err, errNoLedger) || h.answers() != 0 {
		t.Fatalf("D4 without a ledger: %v, %d answers", err, h.answers())
	}
	h.grants.say(nil)
	if ok, err := n.InstallAuthority(); ok || !errors.Is(err, participant.ErrGatesStopped) {
		t.Fatalf("installed %v, %v", ok, err)
	}
	h.held(n, HeldUnanswered, FloorComplete) // C41: a restart helps, as it does below
	if s := n.AdminTakeover(); len(s.Attempts) != 1 || len(s.Attempts[0].Answered) != 0 || len(s.Attempts[0].Unanswered) != 1 || s.Attempts[0].Refused != "PERSON(other)" {
		t.Fatalf("%+v", s)
	}
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	if n = h.start(); !n.Replication().Installed() || !permitted(n) {
		t.Fatal("the next launch is held, and nothing was answered")
	}
	if s := n.AdminTakeover(); len(s.Attempts) != 0 {
		t.Fatalf("the next launch knows %+v", s)
	}
}

// Whatever becomes of an install, the door is open after it: with the steps of before if it was refused or
// failed. A node without roles that serves has none, and learns none while an authority is there (C38). Once
// that one is lost it has steps again, which keep no promise about what it served (C70), but stop it.
func TestDoorAfterAnInstall(t *testing.T) {
	gate := func(h *heldNode, n *Node, want error) {
		t.Helper()
		if _, err := askDoor(t.Context(), n.takeover.door, h.ask(n, participant.StepGate)); !errors.Is(err, want) {
			t.Fatalf("asked: %v, want %v", err, want)
		}
	}
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.grants.say(errAway)
	n := h.start()
	// The authorizer refuses it, after the door was shut: the floor is not complete.
	if err := n.repl.Install(h.auth); !errors.Is(err, promise.ErrIncomplete) {
		t.Fatalf("installed: %v", err)
	}
	gate(h, n, nil)
	if err := n.repl.Install(h.auth); !errors.Is(err, participant.ErrGatesStopped) {
		t.Fatalf("installed: %v", err)
	}
	gate(h, n, nil)

	h = newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.grants.say(errAway)
	n = h.start()
	h.grants.say(nil)
	if ok, err := n.InstallAuthority(); !ok || err != nil {
		t.Fatal(ok, err)
	}
	gate(h, n, participant.ErrNoSteps)
	if err := n.knowClosure(h.auth); err != nil {
		t.Fatal(err)
	}
	if n.takeover.known != (record.Hash{}) {
		t.Fatal("a node without steps says that it has them")
	}
	gate(h, n, participant.ErrNoSteps)
	// An install that fails leaves no authority.
	other := successorOf(h)
	other.Volumes = slices.Clone(other.Volumes)
	other.Volumes[0].Volume = id(77) // without a floor
	if err := n.repl.Install(other); !errors.Is(err, promise.ErrIncomplete) || n.repl.Installed() {
		t.Fatalf("installed: %v", err)
	}
	gate(h, n, participant.ErrNoSteps)
	if err := n.knowClosure(h.auth); err != nil {
		t.Fatal(err)
	}
	h.refusesAll(n, "it is on the disk", participant.ErrServed)
	gate(h, n, nil)
}

// An emergency that was active at the start bars the steps whatever its gate says later.
func TestBarredByTheStart(t *testing.T) {
	n := &Node{emergencyActive: true, emergencyBarred: func() error { return nil }}
	if err := n.barred(); !errors.Is(err, ErrEmergencyActive) {
		t.Fatal(err)
	}
}

// C19. The door of a node asks etcd whose the attempt is, and a node without a client for etcd
// answers nobody.
func TestDoorAsksWhoAsks(t *testing.T) {
	for _, client := range []bool{true, false} {
		h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
		h.grants.say(errAway)
		if !client {
			h.cfg.Replication.Takeover.Attempts = nil
		}
		n := h.start()
		r := h.ask(n, participant.StepGate)
		for _, from := range []record.Launch{{Node: asker.Node, Incarnation: id(99)}, {Node: id(4), Incarnation: asker.Incarnation}, r.To} {
			if _, err := h.steps(n).Ask(t.Context(), from, r); err == nil || h.answers() != 0 {
				t.Fatalf("%v was answered", from)
			}
		}
		if _, err := askDoor(t.Context(), h.steps(n), r); client != (err == nil) || !client && h.answers() != 0 {
			t.Fatalf("the controller, with a client for etcd %v: %v", client, err)
		}
	}
}
