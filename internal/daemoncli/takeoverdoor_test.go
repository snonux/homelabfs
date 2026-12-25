package daemoncli

import (
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/emergency/gate"
	"git.buetow.org/homelabfs/internal/recovery/participant"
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
