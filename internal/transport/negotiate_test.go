package transport

import (
	"bytes"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/compat"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// negotiator records the exact peer binding the Endpoint hook passes through.
type negotiator struct {
	allow
	descriptor []byte
	peer       cluster.Identity
	session    fsapi.UUID
	got        []byte
	err        error
}

func (n *negotiator) Advertise() ([]byte, error) { return bytes.Clone(n.descriptor), nil }
func (n *negotiator) Negotiate(peer cluster.Identity, session fsapi.UUID, descriptor []byte) error {
	n.peer, n.session, n.got = peer, session, bytes.Clone(descriptor)
	return n.err
}

func TestNormalNegotiationHookDefaultDeny(t *testing.T) {
	for _, a := range []Authorizer{nil, allow{}} {
		cfg := config(t, 2)
		cfg.Authorizer = a
		e, b := endpoint(t, cfg), endpoint(t, config(t, 3))
		c, _ := connect(t, e, b, Control)
		if _, err := e.AdvertiseNormal(); err == nil {
			t.Fatalf("%T advertised a normal capability", a)
		}
		if err := e.NegotiateNormal(c, []byte("HFSNCAP\x00")); err == nil {
			t.Fatalf("%T negotiated without a Negotiator", a)
		}
	}
}

func TestNormalNegotiationHookBindsCurrentSession(t *testing.T) {
	descriptor, err := EncodeNormalCapability(NormalCapability{3, 3, 3, 3, 3})
	if err != nil {
		t.Fatal(err)
	}
	n := &negotiator{descriptor: descriptor}
	cfg := config(t, 2)
	cfg.Authorizer = n
	e, b := endpoint(t, cfg), endpoint(t, config(t, 3))
	c, _ := connect(t, e, b, Control)
	got, err := e.AdvertiseNormal()
	if err != nil || !bytes.Equal(got, descriptor) {
		t.Fatalf("advertise = %x, %v", got, err)
	}
	if err := e.NegotiateNormal(c, descriptor); err != nil {
		t.Fatal(err)
	}
	info := c.Info()
	want := cluster.Identity{Cluster: uid(1), Node: uid(3), Incarnation: uid(13)}
	if n.peer != want || n.session != info.Session || !bytes.Equal(n.got, descriptor) {
		t.Fatalf("negotiated %+v %x %x", n.peer, n.session, n.got)
	}
	n.err = fmt.Errorf("refused")
	if err := e.NegotiateNormal(c, descriptor); err == nil {
		t.Fatal("negotiator refusal ignored")
	}
	n.err = nil
	_ = c.Close()
	if err := e.NegotiateNormal(c, descriptor); err == nil {
		t.Fatal("negotiated on a closed connection")
	}
}

// compatAuthorizer installs the compat.Binder implementation of the
// Negotiator hook next to an allowing test Authorizer (EM08).
type compatAuthorizer struct {
	allow
	*compat.Binder
}

var _ Negotiator = (*compat.Binder)(nil)

func TestCompatBinderBindsEndpointSession(t *testing.T) {
	local := compat.Descriptor{Family: compat.FamilyNormal, Major: 3, Features: 3}
	binder, err := compat.NewBinder(local)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config(t, 2)
	cfg.Authorizer = compatAuthorizer{Binder: binder}
	e, b := endpoint(t, cfg), endpoint(t, config(t, 3))
	c1, d1 := connect(t, e, b, Control)
	c2, d2 := connect(t, e, b, Live)
	advert, err := e.AdvertiseNormal()
	want, _ := EncodeNormalCapability(NormalCapability{3, 3, 3, 3, 3})
	if err != nil || !bytes.Equal(advert, want) {
		t.Fatalf("advertise = %x, %v", advert, err)
	}
	if err := e.NegotiateNormal(c1, want); err != nil {
		t.Fatal(err)
	}
	peer := cluster.Identity{Cluster: uid(1), Node: uid(3), Incarnation: uid(13)}
	session := c1.Info().Session
	if d, ok := binder.Bound(peer, session); !ok || d != local {
		t.Fatalf("session not bound: %+v %v", d, ok)
	}
	// A session spans every connection class of the peer: c2 sees the same
	// binding, and cannot change it in place (Versioning rule 5).
	if c2.Info().Session != session {
		t.Fatal("live connection opened another session")
	}
	records, _ := EncodeNormalCapability(NormalCapability{3, 3, 3, 3, 1})
	if err := e.NegotiateNormal(c2, records); err == nil {
		t.Fatal("feature mismatch negotiated")
	}
	if d, ok := binder.Bound(peer, session); !ok || d != local {
		t.Fatal("refused negotiation changed the binding")
	}
	for _, c := range []*Conn{c1, c2, d1, d2} {
		_ = c.Close()
	}
	if err := e.NegotiateNormal(c1, want); err == nil {
		t.Fatal("negotiated on a closed connection")
	}
	checkFreshSession(t, binder, cfg, peer, session, want)
}

// checkFreshSession: after the old session ended, the next one starts unbound.
// It redials on fresh endpoints with the same identities and the same Binder,
// so the test never races the old endpoints' session teardown.
func checkFreshSession(t *testing.T, binder *compat.Binder, cfg Config, peer cluster.Identity, session fsapi.UUID, want []byte) {
	t.Helper()
	// Session end clears the binding (the Endpoint has no end hook yet; EW2
	// calls Forget). The next session negotiates from nothing.
	binder.Forget(session)
	e, b := endpoint(t, cfg), endpoint(t, config(t, 3))
	c3, _ := connect(t, e, b, Control)
	if c3.Info().Session == session {
		t.Fatal("reconnect reused the session")
	}
	if _, ok := binder.Bound(peer, c3.Info().Session); ok {
		t.Fatal("new session inherited a binding")
	}
	if err := e.NegotiateNormal(c3, want); err != nil {
		t.Fatal(err)
	}
	if _, ok := binder.Bound(peer, session); ok {
		t.Fatal("forgotten session bound again")
	}
}

func TestNormalControlKindDefaultDeny(t *testing.T) {
	cfg := config(t, 2)
	cfg.Authorizer = nil
	e, b := endpoint(t, cfg), endpoint(t, config(t, 3))
	c, _ := connect(t, e, b, Control)
	if err := e.authorize(c, Frame{Kind: NormalControl, Class: Control}, Outgoing); err == nil {
		t.Fatal("tag 22 allowed without an authorizer")
	}
}
