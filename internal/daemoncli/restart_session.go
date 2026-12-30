package daemoncli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/netip"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/transport"
)

func checkRestartPort(c Config, o serveOptions) error {
	if o.restartPort < 1 || o.restartPort > 65535 || o.restartPort == c.AllOriginPort || !c.AllOriginReadiness ||
		o.versionGate || c.AllOriginTakeover || c.AllOriginTransition || c.AllOriginAcceptLoss ||
		c.AllOriginClientIO && !c.AllOriginNFSLabRestart || c.AllOriginSnapshotHolder != "" ||
		c.AllOriginRetention && !c.AllOriginNFSLabRestart || c.AllOriginEmergency || c.AllOriginEmergencyBootGate || o.assemble != nil || o.retention != nil {
		return errors.New("ordered restart requires a distinct port, readiness and a plain replica-only deployment")
	}
	return nil
}

func (s *replicationServe) restartAddress(peer record.UUID) (netip.AddrPort, error) {
	a, err := s.peerAddress(peer)
	if err != nil {
		return netip.AddrPort{}, err
	}
	return netip.AddrPortFrom(a.Addr(), uint16(s.opts.restartPort)), nil
}

// returnLimit bounds one restart exchange. For a lab mount's C a failed one is final, and it
// scans and syncs its journal in between.
func (s *replicationServe) returnLimit() time.Duration {
	if s.labRestarts() {
		return 4 * s.opts.timeout
	}
	return s.opts.timeout
}

// returnSilence is how long one step of the exchange may be silent: for a lab mount's C the
// longest time that the transport allows, a minute.
func (s *replicationServe) returnSilence() time.Duration {
	return min(s.returnLimit(), max(s.opts.timeout, time.Minute))
}

func (s *replicationServe) startRestartEndpoint(ctx context.Context) error {
	id := s.node.Identity()
	local, err := s.restartAddress(id.Node)
	if err != nil {
		return err
	}
	var latched func()
	if s.labRestarts() { // a return of C began: from now on its clients here wait for a limited time
		latched = func() { s.node.Client().ReturnWithin(s.returnLimit() + 2*s.opts.timeout) }
	}
	e, err := transport.New(transport.Config{
		Identity: id, Registry: s.registry, Local: local, Network: s.network, Normal: true,
		Authorizer: normalnode.RestartSessions{Node: s.node, Latched: latched}, Timeout: s.returnSilence(), MaxConnections: 8,
		Limits: transport.Limits{Message: 1 << 20, Queue: 4, Bytes: 2 << 20, Operations: 4},
	})
	if err != nil {
		return err
	}
	s.recoveryEndpoint = e
	return e.Listen(ctx)
}

// Only restart confirmation, sealing and installation run here.
// No normal carrier or takeover dispatch.
func (s *replicationServe) acceptRestart(ctx context.Context) {
	for {
		c, err := s.recoveryEndpoint.Accept(ctx)
		if err != nil {
			return
		}
		s.report("restart session", c.Info().Peer, s.confirmRestart(ctx, c))
		_ = c.Close()
		if s.labRestarts() { // RestartSessions.Negotiate knows whether a next launch may come
			s.recoveryEndpoint.ForgetIncarnation(c)
		}
	}
}

func (s *replicationServe) confirmRestart(ctx context.Context, c *transport.Conn) error {
	ctx, cancel := context.WithTimeout(ctx, s.returnLimit())
	defer cancel()
	if c.Info().Class != transport.Control {
		return normalnode.ErrNotReady
	}
	f, err := c.Receive(ctx)
	if err != nil {
		return err
	}
	if f.Kind != transport.Status || len(f.Body) != 32 {
		return normalnode.ErrNotReady
	}
	reply := f.Body
	if s.returnsAbove() {
		floor, err := (normalnode.RestartSessions{Node: s.node}).ReturnFloor(record.Launch{Node: f.Source, Incarnation: f.SourceIncarnation})
		if err != nil {
			return err
		}
		if floor != nil {
			raw, err := record.EncodeReportFloor(*floor)
			if err != nil {
				return err
			}
			reply = append(append(bytes.Clone(f.Body), transport.RestartFloor), raw...)
		}
	}
	if err := c.Send(ctx, transport.StatusReply, f.Binding, f.Session, reply); err != nil {
		return err
	}
	return s.sealRestart(ctx, c, f)
}

type restartExchange struct {
	replicaExclusion
	service *replicationServe
	found   recovery.Discovered
	control *transport.Conn
	old     record.UUID
	hash    record.Hash
	floor   *record.ReportFloor // node A's word on where the report starts, or nil
}

func (x *restartExchange) Revoke(ctx context.Context, nodes []record.UUID) ([]record.Launch, error) {
	x.found = recovery.Discovered{}
	old, known, err := x.node.PreviousLaunch(ctx)
	if !known || err != nil {
		return nil, err
	}
	a, h, ok := (normalnode.RestartSessions{Node: x.node}).Candidate()
	if !ok || !slices.Contains(nodes, a.Sequencer.Node) {
		return nil, ctx.Err()
	}
	// B has no acceptance role for this origin. Its absence cannot veto A.
	for _, peer := range a.Admitted {
		if peer == old.Node || peer == a.Sequencer.Node {
			continue
		}
		c, err := x.dial(ctx, peer)
		if err == nil {
			_ = c.Close()
		}
	}
	if err := x.confirm(ctx, a.Sequencer, old.Incarnation, h); err != nil {
		x.service.report("restart confirmation", a.Sequencer.Node, err)
		return nil, ctx.Err()
	}
	x.found = recovery.Discovered{Authority: a, Reachable: true, Continuous: true}
	return []record.Launch{a.Sequencer}, ctx.Err()
}

func (x *restartExchange) dial(ctx context.Context, peer record.UUID) (*transport.Conn, error) {
	addr, err := x.service.restartAddress(peer)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, x.service.opts.timeout)
	defer cancel()
	return x.service.recoveryEndpoint.Dial(ctx, peer, addr, transport.Control)
}

// A may still be draining the ordinary registration when C starts. On
// EOF during the handshake, allow one more dial in the same time budget.
// No STATUS has been sent. A still checks the exact launch and drain on
// every connection. A failed exchange after the handshake stays final.
//
// After a power cut A learns only by its own time limit that the old session is
// gone, or the exchange of the return before, which may be silent for longer. For a
// lab mount's C a failed return is final, so it asks for longer than either.
func (x *restartExchange) connectSequencer(ctx context.Context, a record.Launch, old record.UUID, h record.Hash) (*transport.Conn, error) {
	limit := x.service.opts.timeout
	if x.service.labRestarts() {
		limit += x.service.returnSilence()
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	c, err := x.dial(ctx, a.Node)
	if !errors.Is(err, io.EOF) {
		return c, err
	}
	for {
		x.service.report("restart handshake", a.Node, err)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(x.service.opts.tick):
		}
		prior, known, err := x.node.PreviousLaunch(ctx)
		if err != nil {
			return nil, err
		}
		now, hash, ok := (normalnode.RestartSessions{Node: x.node}).Candidate()
		if !known || prior.Incarnation != old || !ok || hash != h || now.Sequencer != a {
			return nil, normalnode.ErrNotReady
		}
		c, err = x.dial(ctx, a.Node)
		if err == nil {
			x.service.report("restart handshake", a.Node, nil)
		}
		if err == nil || !x.service.labRestarts() || !errors.Is(err, io.EOF) {
			return c, err
		}
	}
}

func (x *restartExchange) confirm(ctx context.Context, a record.Launch, old record.UUID, h record.Hash) error {
	c, err := x.connectSequencer(ctx, a, old, h)
	if err != nil {
		return err
	}
	defer func() {
		if x.control != c {
			_ = c.Close()
		}
	}()
	info := c.Info()
	if info.Peer != a.Node || info.Incarnation != a.Incarnation {
		return normalnode.ErrNotReady
	}
	ctx, cancel := context.WithTimeout(ctx, x.service.opts.timeout)
	defer cancel()
	if err := c.Send(ctx, transport.Status, old, info.Session, h[:]); err != nil {
		return err
	}
	f, err := c.Receive(ctx)
	if err != nil {
		return err
	}
	if f.Kind != transport.StatusReply || f.Binding != old || f.Correlation != info.Session || !bytes.HasPrefix(f.Body, h[:]) {
		return normalnode.ErrNotReady
	}
	var floor *record.ReportFloor
	if more := f.Body[len(h):]; len(more) != 0 {
		got, err := record.DecodeReportFloor(more[1:])
		if err != nil || more[0] != transport.RestartFloor || !x.service.returnsAbove() {
			return normalnode.ErrNotReady
		}
		floor = &got
	}
	x.control, x.old, x.hash, x.floor = c, old, h, floor
	return nil
}

func (x *restartExchange) close() {
	if x.control != nil {
		_ = x.control.Close()
		x.control = nil
	}
}

func (x *restartExchange) Discover(ctx context.Context) (recovery.Discovered, error) {
	_, now, ok := (normalnode.RestartSessions{Node: x.node}).Candidate()
	h, err := record.NormalAuthorityHash(x.found.Authority)
	if !ok || err != nil || h != now {
		return recovery.Discovered{}, ctx.Err()
	}
	return x.found, ctx.Err()
}
