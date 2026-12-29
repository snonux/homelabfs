package nativesuite

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"syscall"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/transport"
)

// How far a probe's plain TCP connection came.
const (
	TCPOpen    = "open"    // somebody accepted it
	TCPRefused = "refused" // the other machine says that nobody listens there
	TCPSilent  = "silent"  // no answer in probeWait
	TCPUnsent  = "unsent"  // this machine did not send it: no such source address, no route
)

const probeWait = 12 * time.Second

// anybody is the outsider's own Authorizer: it offers what a daemon of this suite
// offers and agrees to everything. What stops the probe is only the other side.
type anybody struct{ offer []byte }

func (a anybody) Advertise() ([]byte, error)                                       { return a.offer, nil }
func (anybody) Negotiate(cluster.Identity, fsapi.UUID, []byte) error               { return nil }
func (anybody) Check(cluster.Identity, transport.Frame, transport.Direction) error { return nil }

// Probe connects from the address from to the daemons' port at address and says that it is node claim,
// with everything that a copy of that node's files would give: cluster, registry revision
// and node ID. It records how far it came as the event label, and an error is only a probe
// that could not be made. A session is what no outsider may get. With lifetime it claims that
// incarnation too, which is what a copy of the files of a running node gives; else one of its own.
func (g Guest) Probe(ctx context.Context, part, label string, from, address netip.Addr, claim int, lifetime string) (Event, error) {
	to := netip.AddrPortFrom(address, uint16(g.Port))
	e := Event{What: "probe", Name: label}
	peer := -1
	for n, v := range g.Nodes {
		if v.Replication == to.Addr().String() {
			peer = n
		}
	}
	if claim < 0 || claim >= Nodes || claim == peer {
		return e, fmt.Errorf("probe: no claim %d at %s", claim, to)
	}
	if peer < 0 { // an address where no daemon should be
		peer = (claim + 1) % Nodes
	}
	// Without one the same each time, so that a second probe is no new lifetime.
	incarnation, err := derived("probe", g.Run, claim), error(nil)
	if lifetime != "" {
		if incarnation, err = fsapi.ParseUUID(lifetime); err != nil {
			return e, err
		}
	}
	if e.TCP, err = tcpProbe(ctx, from, to); e.TCP == TCPOpen {
		err = g.session(ctx, from, to, claim, peer, incarnation)
		e.OK = err == nil
	}
	e.Text = fmt.Sprintf("from %s to %s as node %d", from, to, claim)
	if lifetime != "" {
		e.Text += " in its lifetime " + lifetime[:min(8, len(lifetime))]
	}
	if err != nil {
		e.Text += ": " + strings.ReplaceAll(err.Error(), "\n", "; ")
	}
	return e, g.event(part, e)
}

func tcpProbe(ctx context.Context, from netip.Addr, to netip.AddrPort) (string, error) {
	d := net.Dialer{LocalAddr: net.TCPAddrFromAddrPort(netip.AddrPortFrom(from, 0)), Timeout: probeWait}
	c, err := d.DialContext(ctx, "tcp", to.String())
	switch {
	case err == nil:
		return TCPOpen, c.Close()
	case errors.Is(err, syscall.ECONNREFUSED):
		return TCPRefused, err
	case errors.Is(err, syscall.ETIMEDOUT), errors.Is(err, context.DeadlineExceeded), isTimeout(err):
		return TCPSilent, err
	}
	return TCPUnsent, err
}

func isTimeout(err error) bool {
	var n net.Error
	return errors.As(err, &n) && n.Timeout()
}

// session is nil once the daemon has agreed to a normal control session.
func (g Guest) session(ctx context.Context, from netip.Addr, to netip.AddrPort, claim, peer int, incarnation fsapi.UUID) error {
	registry, err := cluster.New(g.stolen(from, to, claim, peer))
	if err != nil {
		return err
	}
	id := cluster.Identity{Cluster: g.uuid(g.Cluster), Node: g.uuid(g.Nodes[claim].ID), Incarnation: incarnation}
	var errs []error
	for _, features := range []uint64{3, 7, 15} { // what a daemon may ask for (internal/replication/authz)
		err := g.greet(ctx, registry, id, netip.AddrPortFrom(from, 0), to, peer, features)
		if err == nil {
			return nil
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func (g Guest) greet(ctx context.Context, registry *cluster.Registry, id cluster.Identity, from, to netip.AddrPort, peer int, features uint64) error {
	offer, err := transport.EncodeNormalCapability(transport.NormalCapability{Journal: 3, Protocol: 3, Control: 3, Recovery: 3, Features: features})
	if err != nil {
		return err
	}
	e, err := transport.New(transport.Config{Registry: registry, Identity: id, Local: from, Network: transport.TCP{},
		Limits: transport.Limits{Message: 1 << 20, Queue: 64, Bytes: 4 << 20, Operations: 64}, MaxConnections: 4, Timeout: probeWait,
		Authorizer: anybody{offer}, Normal: true})
	if err != nil {
		return err
	}
	defer func() { _ = e.Close() }()
	c, err := e.Dial(ctx, g.uuid(g.Nodes[peer].ID), to, transport.Control)
	if err != nil {
		return err
	}
	return c.Close()
}

// stolen is the outsider's registry: the cluster's, with the claimed node at from and the
// asked one at to, or its own transport would refuse to begin.
func (t Topology) stolen(from netip.Addr, to netip.AddrPort, claim, peer int) cluster.Config {
	c := cluster.Config{Cluster: t.uuid(t.Cluster), Revision: 1}
	for n, a := range map[int]netip.Addr{claim: from, peer: to.Addr()} {
		c.Nodes = append(c.Nodes, cluster.Node{ID: t.uuid(t.Nodes[n].ID), Admission: cluster.Admitted, Addresses: []netip.Addr{a}})
	}
	return c
}

// Fact records what the guest's script measured.
func (g Guest) Fact(part, name, text string, number int) error {
	return g.event(part, Event{What: "fact", Name: name, Text: text, Code: number})
}

// StartRefused starts the daemon where it has to refuse, and waits for its end.
func (g Guest) StartRefused(part string) error {
	if err := g.gone("daemon"); err != nil {
		return err
	}
	if err := g.Start(part, Refused, []string{g.bin("homelabfs"), "replication-serve", "--config", g.config(part)}); err != nil {
		return err
	}
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if g.gone(Refused) == nil {
			return nil
		}
	}
	return errors.Join(errors.New("the daemon runs, though it had to refuse its start"), g.End(Refused))
}
