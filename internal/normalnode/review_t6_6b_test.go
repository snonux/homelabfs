package normalnode

// Independent review of T6 slice 6b, the one door to the takeover steps
// (docs/spec/Takeover/12-participant-messages.md). A test with "Shows" in its name passes while
// its finding is open. See REVIEW-ad5-t6.md.

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// grantsThen answers "no grant" and then runs then, once, before it says err.
type grantsThen struct {
	*moodyGrants
	then func()
	err  error
}

func (g *grantsThen) GetGrant(ctx context.Context, v fsapi.UUID) (coord.Allocation, error) {
	if then := g.then; then != nil {
		g.then = nil
		then()
		return coord.Allocation{}, g.err
	}
	return g.moodyGrants.GetGrant(ctx, v)
}

func successorOf(h *heldNode) record.NormalAuthority {
	next := h.auth
	next.Closure = id(112)
	return next
}

// Finding 37: InstallAuthority looks once, at its beginning, whether an authority is installed.
// While it waits for etcd a transition installs the successor. The first one then fails, and puts
// steps behind the door of a node that has an authority. The D3 is answered and stored. Cured with
// C38: the door asks under its own lock whether an authority is installed, and then has no steps.
func TestReviewT66bNoStepsBesideAnAuthority(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.grants.say(errAway)
	grants := &grantsThen{moodyGrants: h.grants, err: errAway}
	h.cfg.Replication.Promises.Grants = grants
	n := h.start()
	h.grants.say(nil)
	successor := successorOf(h)
	n.takeover.installed() // as at a node whose steps were for another file
	grants.then = func() {
		for _, v := range h.auth.Volumes {
			l := promise.Lineage{Cluster: h.auth.Cluster, Generation: h.auth.RecoveryGeneration, Volume: v.Volume}
			if _, err := n.promises.Startup(t.Context(), l, nil, h.grants); err != nil {
				t.Error(err)
			}
		}
		if err := n.repl.Install(successor); err != nil {
			t.Error(err)
		}
		if _, err := askDoor(t.Context(), n.takeover.door, h.ask(n, participant.StepGate)); !errors.Is(err, participant.ErrNoSteps) {
			t.Errorf("right after the install: %v", err)
		}
	}
	if ok, err := n.InstallAuthority(); ok || err == nil {
		t.Fatalf("installed %v, %v", ok, err)
	}
	if now, _, ok := n.repl.InstalledAuthority(); !ok || now != successor.Closure {
		t.Fatal("the successor is gone")
	}
	r, err := askDoor(t.Context(), n.takeover.door, h.ask(n, participant.StepGate))
	if !errors.Is(err, participant.ErrNoSteps) || len(r.Answer) != 0 || h.answers() != 0 || n.takeover.known != (record.Hash{}) {
		t.Fatalf("a node with an authority answers: %v", err)
	}
}

// Finding 38: whoever asks without a pause keeps every install out, also that of a successor
// that no answer is about, and also if he only repeats a request that was answered long ago.
func TestReviewT66bShowsRepeatsKeepASuccessorOut(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.grants.say(errAway)
	n := h.start()
	ask := h.ask(n, participant.StepGate)
	if _, err := askDoor(t.Context(), h.steps(n), ask); err != nil {
		t.Fatal(err)
	}
	h.grants.say(nil)
	for _, v := range h.auth.Volumes {
		l := promise.Lineage{Cluster: h.auth.Cluster, Generation: h.auth.RecoveryGeneration, Volume: v.Volume}
		if _, err := n.promises.Startup(t.Context(), l, nil, h.grants); err != nil {
			t.Fatal(err)
		}
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					_, _ = askDoor(context.Background(), n.takeover.door, ask)
				}
			}
		})
	}
	time.Sleep(10 * time.Millisecond)
	refused, installed := 0, false
	for end := time.Now().Add(time.Second); time.Now().Before(end) && !installed; time.Sleep(20 * time.Millisecond) {
		switch err := n.repl.Install(successorOf(h)); {
		case err == nil:
			installed = true
		case errors.Is(err, participant.ErrAsked):
			refused++
		default:
			t.Fatal(err)
		}
	}
	close(stop)
	wg.Wait()
	t.Logf("%d installs refused, one a tick; installed %v", refused, installed)
	if refused == 0 {
		t.Skip("not met on this machine")
	}
	if !installed {
		reviewDo(t, n.repl.Install(successorOf(h)))
	}
}

// Asks and installs at the same moment, by both ways: never an answer and an authority of the
// same launch, and nobody waits for the other.
//
// KNOWN RARE RED until slice 6i-3 (docs/spec/Takeover/16-the-steps-at-a-serving-node.md, "The place,
// and who goes first"): under load asks and the two installs can refuse each other until all have
// spent their tries. It then says "installed false with 0 answers given and 0 stored", about 1 run
// in 60 on a busy machine, on main too. Nothing false was said. Any other message is a real fault.
func TestReviewT66bAskOrInstall(t *testing.T) {
	asked, installs := 0, 0
	for round := range 60 {
		h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
		h.grants.say(errAway)
		n := h.start()
		door, asks := h.steps(n), make([]participant.Request, 4)
		for i := range asks {
			asks[i] = h.ask(n, participant.StepGate)
			asks[i].Key.Attempt = id(byte(120 + i))
		}
		h.grants.say(nil)
		var wg sync.WaitGroup
		begin := make(chan struct{})
		var mu sync.Mutex
		answers := 0
		for i := range asks {
			wg.Go(func() {
				<-begin
				time.Sleep(time.Duration(round) * 20 * time.Microsecond)
				for range 20 {
					r, err := askDoor(t.Context(), door, asks[i])
					for errors.Is(err, participant.ErrNotYet) { // one look at a time for each node (C45)
						r, err = askDoor(t.Context(), door, asks[i])
					}
					switch {
					case err == nil && len(r.Answer) > 0:
						mu.Lock()
						answers++
						mu.Unlock()
					case errors.Is(err, participant.ErrInstalling), errors.Is(err, participant.ErrNoSteps):
					default:
						t.Errorf("asked: %v", err)
					}
				}
			})
		}
		for i := range 2 {
			wg.Go(func() {
				<-begin
				for range 20 {
					if i == 0 {
						_, _ = n.InstallAuthority()
					} else {
						_ = n.repl.Install(h.auth)
					}
				}
			})
		}
		close(begin)
		wg.Wait()
		has := n.repl.Installed()
		if has && (answers > 0 || h.answers() > 0) || !has && h.answers() == 0 {
			t.Fatalf("installed %v with %d answers given and %d stored", has, answers, h.answers())
		}
		if has {
			installs++
		} else {
			asked++
		}
		reviewDo(t, n.Close())
	}
	t.Logf("%d launches answered, %d installed", asked, installs)
}

// A transition over the running node, beside its admin socket: with the key and without, I3
// installs a successor while a socket is there, is refused by name while a step runs, and the
// same I3 again goes through.
func TestReviewT66bTransition(t *testing.T) {
	for _, key := range []bool{false, true} {
		var o *TakeoverOptions
		if key {
			o = &TakeoverOptions{Pause: time.Nanosecond}
		}
		h := newHeldNode(t, o)
		n := h.start()
		if !n.repl.Installed() {
			t.Fatal("not installed")
		}
		l, err := net.Listen("unix", filepath.Join(h.cfg.ControlDir, "a.sock"))
		reviewDo(t, err)
		t.Cleanup(func() { _ = l.Close() })
		n.answered.known = false // it was asked before the socket was there
		reviewDo(t, n.repl.AttachReadiness(NewReadinessGate()))
		p, err := NewTransitionParticipant(n.repl, TransitionParticipantConfig{})
		reviewDo(t, err)
		self := n.repl.local
		succ := h.auth
		succ.RegistryRevision++
		succ.Volumes = append([]record.NormalVolume(nil), h.auth.Volumes...)
		succ.Volumes[0].Epoch++
		inst := ptInstallation(id(90), succ, h.auth)
		inst.Expected[2] = self
		send := func() error {
			_, err := p.Send(t.Context(), i3(id(90), self.Node), self, transition.InstallRequest{Installation: &inst})
			return err
		}
		if key {
			n.repl.earlier = func(context.Context, record.NormalAuthority) error { return nil }
			// A step that runs: the door is held as by an ask.
			inside, leave, ended := make(chan struct{}), make(chan struct{}), make(chan struct{})
			n.emergencyBarred = func() error { return nil }
			hash, err := record.NormalAuthorityHash(h.auth)
			reviewDo(t, err)
			cfg, err := n.stepsUnder(h.auth, hash)
			reviewDo(t, err)
			reviewDo(t, n.takeover.door.Open(cfg, func() error { return nil })) // the node itself gives it none (C38)
			calls := 0
			n.emergencyBarred = func() error {
				if calls++; calls == 2 {
					close(inside)
					<-leave
				}
				return nil
			}
			other := h.ask(n, participant.StepGate)
			other.To.Incarnation = id(99) // refused, so it stops nothing
			go func() {
				defer close(ended)
				_, _ = askDoor(context.Background(), n.takeover.door, other)
			}()
			<-inside
			// The error of I3 has the words of ErrAsked and not its identity (finding 38).
			if err := send(); err == nil || errors.Is(err, participant.ErrAsked) || !strings.Contains(err.Error(), participant.ErrAsked.Error()) {
				t.Fatalf("I3 beside an ask: %v", err)
			}
			if now, _, _, ok := n.repl.installedAt(); !ok || now.RegistryRevision != h.auth.RegistryRevision {
				t.Fatal("a refused I3 took the authority away")
			}
			close(leave)
			<-ended
		}
		if err := send(); err != nil {
			t.Fatalf("key %v: %v", key, err)
		}
		if now, _, _, ok := n.repl.installedAt(); !ok || now.RegistryRevision != succ.RegistryRevision {
			t.Fatal("no successor")
		}
	}
}
