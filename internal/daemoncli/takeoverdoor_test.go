package daemoncli

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/emergency/gate"
	"git.buetow.org/homelabfs/internal/emergency/hostreg"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/vfs"
)

// A daemon with the takeover key and the boot gate starts only if the gate's mode reaches the door
// to the takeover steps (normalnode checks that there is a way), and its boot tells that mode.
func TestTakeoverWithTheBootGate(t *testing.T) {
	for _, active := range []bool{false, true} {
		s := newServeCluster(t)
		f := gateFixture(t, s, 1)
		f.Enroll()
		if active {
			f.Intent()
		}
		opts := takeoverOptions()
		opts.guard = readableGuard(3)
		takeover, gated := takeoverKeys(t, newEtcdPKI(t), closedEndpoint(t)), gateKeys(writePolicy(t, ew1Policy(), 0o600), f.BindingFile, testLaunch)
		serve, stop := runSolo(t, s, 0, opts, func(c *Config) { takeover(c); gated(c) })
		if serve.boot == nil || (serve.boot.Outcome == gate.Barred) != active || (serve.boot.Barred() != nil) != active {
			t.Fatalf("active %v: %+v", active, serve.boot)
		}
		awaitHeld(t, s.configs[0], "no authority", func(h *admin.NotInstalled) bool { return h != nil })
		if err := stop(); err != nil {
			t.Fatal(err)
		}
	}
}

// C40: with a registry, behind the boot gate or without it, the door is given a look at the disk, which finds an
// emergency that began after the start. Without one there is nothing to look at.
func TestTakeoverLooksAtTheRegistry(t *testing.T) {
	for _, keys := range []string{"none", "registry", "gate"} {
		s := newServeCluster(t)
		f := gateFixture(t, s, 1)
		f.Enroll()
		opts := takeoverOptions()
		opts.timeout, opts.guard = time.Minute, readableGuard(3)
		var barred func() error
		var emergency func(error) bool
		opts.assemble = func(_ Config, _ *vfs.OS, r *normalnode.ReplicationConfig) {
			barred, emergency = r.Takeover.Barred, r.Takeover.IsEmergency
		}
		takeover, policy := takeoverKeys(t, newEtcdPKI(t), closedEndpoint(t)), writePolicy(t, ew1Policy(), 0o600)
		_, stop := runSolo(t, s, 0, opts, func(c *Config) {
			takeover(c)
			switch keys {
			case "registry":
				emergencyControlKeys(policy, f.BindingFile)(c)
			case "gate":
				gateKeys(policy, f.BindingFile, testLaunch)(c)
			}
		})
		if (barred == nil) != (keys == "none") {
			t.Fatalf("%s: a look %v", keys, barred != nil)
		}
		if barred != nil {
			if err := barred(); err != nil {
				t.Fatal(err)
			}
			f.Intent()
			if err := barred(); !errors.Is(err, hostreg.ErrEmergency) || !emergency(err) {
				t.Fatalf("%s: %v", keys, err)
			}
		}
		if err := stop(); err != nil {
			t.Fatal(err)
		}
	}
}

// The door reads etcd by the client of the grants, and without one it knows no controller.
func TestTakeoverReadsAttemptsByTheGrantClient(t *testing.T) {
	g := &reopeningGrants{}
	c := Config{AllOriginTakeover: true}
	if got := serveReplication(c, nil, g).Takeover.Attempts; got != participant.Attempts(g) {
		t.Fatalf("%T", got)
	}
	if got := serveReplication(c, nil, nil).Takeover.Attempts; got != nil {
		t.Fatalf("%T", got)
	}
	if got := serveReplication(Config{}, nil, g).Takeover; got != nil {
		t.Fatal("without the key")
	}
}

// hungGrants answers no read from hang on, not even at the end of its ctx.
type hungGrants struct {
	hang   atomic.Bool
	inside chan struct{}
	let    chan struct{}
}

func (g *hungGrants) GetGrant(context.Context, fsapi.UUID) (coord.Allocation, error) {
	if g.hang.Load() {
		g.inside <- struct{}{}
		<-g.let
	}
	return coord.Allocation{}, coord.ErrUnavailable
}

// C68: a takeover step hangs at the disk at the end of the daemon. It ends all the same, also while its
// dial loop waits for something, as it does behind such a step, and it closes nothing: all may be in use.
func TestTheDaemonEndsBesideAStepThatHangs(t *testing.T) {
	for _, hangs := range []bool{true, false} {
		s := newServeCluster(t)
		opts, grants := takeoverOptions(), &hungGrants{inside: make(chan struct{}, 1), let: make(chan struct{})}
		opts.assemble = func(_ Config, _ *vfs.OS, r *normalnode.ReplicationConfig) { r.Promises.Grants = grants }
		asked := 0
		opts.endSteps = func(*normalnode.Node) error {
			asked++
			if hangs {
				return participant.ErrHangs
			}
			return nil
		}
		takeoverKeys(t, newEtcdPKI(t), closedEndpoint(t))(&s.configs[0])
		writeAllOrigin(t, configName(s.configs[0]), s.configs[0])
		c, err := loadConfig(t.Context(), configName(s.configs[0]))
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		serve, err := startReplicationServe(ctx, c, slog.New(slog.DiscardHandler), opts)
		if err != nil {
			t.Fatal(err)
		}
		if s.serves[0] = serve; hangs {
			grants.hang.Store(true)
			soloAuthority(t, s, 0) // the dial loop finds it, and asks for its floor
		}
		done := make(chan error, 1)
		go func() { done <- serve.run(ctx) }()
		if hangs {
			<-grants.inside
		}
		cancel()
		select {
		case err = <-done:
		case <-time.After(time.Minute):
			t.Fatal("the daemon does not end")
		}
		if errors.Is(err, participant.ErrHangs) != hangs || !hangs && err != nil || asked != 1 {
			t.Fatalf("hangs %v: %v, asked %d times", hangs, err, asked)
		}
		if !hangs {
			continue
		}
		nothingClosed(t, s, serve)
		grants.hang.Store(false)
		close(grants.let)
		if err := serve.closeJournal(errors.Join(serve.admin.close(), serve.node.Close())); err != nil {
			t.Fatal(err)
		}
	}
}

// A look at the registry that came to nothing is no emergency: a takeover waits for the next one.
func TestALookThatFailedIsNoEmergency(t *testing.T) {
	for _, err := range []error{hostreg.ErrSlowLook, hostreg.ErrChanged, gate.ErrDenied, errors.New("other")} {
		if isEmergency(err) {
			t.Errorf("%v", err)
		}
	}
	if !isEmergency(gate.ErrInEmergency) {
		t.Error("the gate of an emergency")
	}
}

// The node is told of a front end as a takeover-plan is.
func TestTakeoverKnowsOfAFrontEnd(t *testing.T) {
	for _, front := range []bool{false, true} {
		c := Config{AllOriginTakeover: true, AllOriginNFSLab: front}
		if got := serveReplication(c, nil, nil).Takeover.FrontEnd; got != front {
			t.Errorf("a front end %v: %v", front, got)
		}
	}
}
