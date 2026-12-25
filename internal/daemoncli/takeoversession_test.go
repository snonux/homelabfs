package daemoncli

import (
	"context"
	"errors"
	"net/netip"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// nothingAuthorized is the Authorizer of a node without an authority.
type nothingAuthorized struct{}

func (nothingAuthorized) Check(cluster.Identity, transport.Frame, transport.Direction) error {
	return errors.New("no authority")
}
func (nothingAuthorized) Advertise() ([]byte, error) { return nil, errors.New("no authority") }
func (nothingAuthorized) Negotiate(cluster.Identity, fsapi.UUID, []byte) error {
	return errors.New("no authority")
}

// A held daemon takes the greeting of a takeover session with the key, and only with it. Nobody
// in it reads yet: an ask has no reply, changes nothing, and the session ends by itself.
func TestTakeoverSessionWithADaemon(t *testing.T) {
	for _, on := range []bool{false, true} {
		s := newServeCluster(t)
		set := takeoverKeys(t, newEtcdPKI(t), closedEndpoint(t))
		serve, stop := runSolo(t, s, 0, takeoverOptions(), func(c *Config) { set(c); c.AllOriginTakeover = on })
		node, err := fsapi.ParseUUID(s.configs[1].NodeID)
		if err != nil {
			t.Fatal(err)
		}
		launch := uuidN(77) // no authority and no pin names it
		peer, err := transport.New(transport.Config{Registry: serve.registry, Identity: cluster.Identity{Cluster: serve.registry.Cluster(), Node: node, Incarnation: launch},
			Local: netip.AddrPortFrom(netip.MustParseAddr(serveAddress(1)), 0), Network: transport.TCP{}, Limits: transport.Limits{Message: 1 << 20, Queue: 64, Bytes: 4 << 20, Operations: 64},
			MaxConnections: 4, Timeout: 5 * time.Second, Authorizer: nothingAuthorized{}, Normal: true, Takeover: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = peer.Close() })
		addr, err := serve.node.Transport().Address()
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		id := serve.node.Identity()
		session, err := peer.DialTakeover(ctx, id.Node, addr)
		if (err == nil) != on {
			t.Fatalf("key %v: %v", on, err)
		}
		if on {
			if i := session.Info(); i.Peer != id.Node || i.Incarnation != id.Incarnation {
				t.Fatalf("%+v", i)
			}
			ask := record.StepAsk{Ask: uuidN(1), Attempt: uuidN(2), Step: 19, To: record.Launch{Node: id.Node, Incarnation: id.Incarnation}, Trigger: 1, Closes: []record.StepClose{{Predecessor: record.Hash{1}}}}
			if err := session.Send(ctx, record.Hash{1}, uuidN(3), ask); err != nil {
				t.Fatal(err)
			}
			if c, err := session.Receive(ctx); err == nil || ctx.Err() != nil {
				t.Fatalf("a reply or no end: %+v, %v", c, err)
			}
			awaitHeld(t, s.configs[0], "after an ask", func(h *admin.NotInstalled) bool { return h != nil })
			if len(serve.node.BlockedAttempts()) != 0 || serve.node.Replication().Installed() {
				t.Fatal("the ask did something")
			}
		}
		if err := stop(); err != nil {
			t.Fatal(err)
		}
	}
}
