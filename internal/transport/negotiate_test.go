package transport

import (
	"bytes"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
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

func TestNormalControlKindDefaultDeny(t *testing.T) {
	cfg := config(t, 2)
	cfg.Authorizer = nil
	e, b := endpoint(t, cfg), endpoint(t, config(t, 3))
	c, _ := connect(t, e, b, Control)
	if err := e.authorize(c, Frame{Kind: NormalControl, Class: Control}, Outgoing); err == nil {
		t.Fatal("tag 22 allowed without an authorizer")
	}
}
