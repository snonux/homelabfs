package transport

import (
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

func TestKeepaliveOnlyWithTheFrontendFeature(t *testing.T) {
	ping := Frame{Kind: Ping, Class: Live, Session: uid(9), Connection: uid(8), Source: uid(1), SourceIncarnation: uid(11),
		Destination: uid(2), DestinationIncarnation: uid(12), Correlation: uid(8)}
	capability := func(features uint64) NormalCapability {
		return NormalCapability{Journal: 3, Protocol: 3, Control: 3, Recovery: 3, Features: features}
	}
	for _, class := range []Class{Control, Live, Bulk} {
		f := ping
		f.Class = class
		wire, err := EncodeNormalFrame(f, 1<<20, capability(FrontendFeatures))
		if err != nil {
			t.Fatal(err)
		}
		for _, features := range []uint64{1, 3, 7, 15, takeoverFeatures, RestartFeatures} {
			if _, err := EncodeNormalFrame(f, 1<<20, capability(features)); err == nil {
				t.Errorf("features %d send a PING", features)
			}
			if _, err := DecodeNormalFrame(wire, 1<<20, capability(features)); err == nil {
				t.Errorf("features %d take a PING", features)
			}
		}
		if _, err := DecodeNormalFrame(wire, 1<<20, capability(FrontendFeatures)); err != nil {
			t.Error(err)
		}
	}
	for name, change := range map[string]func(*Frame){
		"a body":              func(f *Frame) { f.Body = []byte{1} },
		"a binding":           func(f *Frame) { f.Binding = uid(4) },
		"another correlation": func(f *Frame) { f.Correlation = uid(5) },
		"no session":          func(f *Frame) { f.Session = fsapi.UUID{} },
		"PONG":                func(f *Frame) { f.Kind = Pong },
	} {
		f := ping
		change(&f)
		if _, err := EncodeNormalFrame(f, 1<<20, capability(FrontendFeatures)); err == nil {
			t.Errorf("PING with %s", name)
		}
	}
}

const keepaliveLimit = 1500 * time.Millisecond

// keepaliveSession returns both ends of the control and of the live connection
// of one session, whose Endpoints have the given time limit.
func keepaliveSession(t *testing.T, features uint64, limit time.Duration) [4]*Conn {
	t.Helper()
	x, y := normalConfig(t, 2, features), normalConfig(t, 3, features)
	x.Timeout, y.Timeout = limit, limit
	a, b := endpoint(t, x), endpoint(t, y)
	c, d := connect(t, a, b, Control)
	e, f := connect(t, a, b, Live)
	return [4]*Conn{c, d, e, f}
}

// Both connections of a session that says nothing outlive the time limit with
// the frontend feature, and only with it. No PING reaches the owner.
func TestKeepaliveOutlivesTheTimeLimit(t *testing.T) {
	for features, lives := range map[uint64]bool{FrontendFeatures: true, OrderFrontendFeatures: true, 3: false} {
		const limit = keepaliveLimit
		conns := keepaliveSession(t, features, limit)
		time.Sleep(4 * limit)
		for i, c := range conns {
			if c.stopped() == lives {
				t.Errorf("features %d, connection %d: stopped %v after four time limits", features, i, c.stopped())
			}
			select {
			case f := <-c.incoming:
				t.Errorf("features %d, connection %d: the owner got kind %d", features, i, f.Kind)
			default:
			}
		}
	}
}

// A peer that sends nothing any more still ends the session.
func TestKeepaliveSilentPeerEnds(t *testing.T) {
	const limit = keepaliveLimit
	conns := keepaliveSession(t, FrontendFeatures, limit)
	control := conns[1]
	control.idle <- nil // the writer now waits with an empty PING: nothing reaches the peer
	deadline := time.Now().Add(5 * limit)
	for !conns[0].stopped() {
		if time.Now().After(deadline) {
			t.Fatal("a session with a silent peer lives on")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
