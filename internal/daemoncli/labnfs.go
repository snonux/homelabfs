package daemoncli

// The NFS export of the distributed core for milestone M1 (keys
// all_origin_nfs_lab*, off by default; docs/design/Core-client-io.md, "M1 for
// one disposable volume"): one uncached client that confirms every reply. A and
// C have one export each; both lead to the single gate at C
// (normalnode.LabEndpoint). B has none, but with all_origin_nfs_lab_partner.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/nfsfront"
	"git.buetow.org/homelabfs/internal/normalnode"
)

const (
	// labIOBytes is the largest READ or WRITE of the export: what one message
	// between A and C carries of a WRITE.
	labIOBytes = 16 << 10
	// labReplyTimeout ends C's wait for a write that it submitted. The run is
	// over then. It is shorter than the 15 s that the test client waits.
	labReplyTimeout = 10 * time.Second
	// labIdleTimeout: the export takes one connection ever, so a client that
	// says nothing for a while at one end must not lose it.
	labIdleTimeout = 24 * time.Hour
	// labStopWait is how long an export that ends waits for the calls that run, while a node leads.
	labStopWait = 2 * time.Second
)

type labNFSSettings struct {
	listen netip.AddrPort
	client netip.Addr
	second netip.Addr // of another guest, or zero
	mount  bool       // for a kernel client (labmount.go)
	again  bool       // C may come back with its data (labrestart.go)
	over   bool       // it goes on over a takeover
	bytes  int64
	// retires: node A forgets what its checkpoints prove, so the volume goes on.
	retires bool
	// partner: B serves too, and A goes on with it while C is gone.
	partner bool
	// outlived: with transactions the volume goes on where this node's export has ended.
	outlived bool
}

func hasLabNFSKey(c Config) bool {
	return c.AllOriginNFSLab || c.AllOriginNFSLabMount || c.AllOriginNFSLabRestart || c.AllOriginNFSLabTakeover || c.AllOriginNFSLabPartner || c.AllOriginNFSLabLarge || c.AllOriginNFSLabListen != "" || c.AllOriginNFSLabClient != "" || c.AllOriginNFSLabSecondClient != ""
}

// labNFSSettingsOf validates the lab export's keys: nil without them. The nodes
// do not know yet which of them will be B, so each names an address.
func labNFSSettingsOf(c Config) (*labNFSSettings, error) {
	if !hasLabNFSKey(c) {
		return nil, nil
	}
	if !c.AllOriginNFSLab || !c.AllOriginClientIO || c.AllOriginNFSLabListen == "" || c.AllOriginNFSLabClient == "" {
		return nil, errors.New("all_origin_nfs_lab, all_origin_nfs_lab_listen and all_origin_nfs_lab_client go together, all_origin_nfs_lab_mount needs them, and all require all_origin_client_io")
	}
	if err := checkLabRestart(c); err != nil {
		return nil, err
	}
	if c.AllOriginNFSLabTakeover && (!c.AllOriginNFSLabMount || !hasFenceKey(c) || c.AllOriginNFSLabRestart || c.AllOriginNFSLabLarge) {
		return nil, fmt.Errorf("all_origin_nfs_lab_takeover needs all_origin_nfs_lab_mount and %s, and excludes all_origin_nfs_lab_restart and all_origin_nfs_lab_large", fenceDirField)
	}
	if c.AllOriginNFSLabPartner && (!c.AllOriginNFSLabMount || !c.AllOriginNFSLabTakeover && !c.AllOriginTransactions) {
		return nil, errors.New("all_origin_nfs_lab_partner needs all_origin_nfs_lab_mount and all_origin_nfs_lab_takeover or all_origin_transactions")
	}
	if c.AllOriginNFSLabLarge && (!c.AllOriginNFSLabMount || c.AllOriginSnapshotHolder != "" || c.AllOriginTakeover) {
		return nil, errors.New("all_origin_nfs_lab_large needs all_origin_nfs_lab_mount and excludes all_origin_snapshot_holder and all_origin_takeover")
	}
	if c.AllOriginCheckpoints && (!c.AllOriginRetirement || !c.AllOriginNFSLabMount || c.AllOriginTakeover && !c.AllOriginNFSLabTakeover) {
		return nil, errors.New("all_origin_nfs_lab takes all_origin_checkpoints only with all_origin_retirement and all_origin_nfs_lab_mount, and beside all_origin_takeover only with all_origin_nfs_lab_takeover")
	}
	if c.AllOriginReadiness && !c.AllOriginNFSLabRestart && !c.AllOriginNFSLabTakeover || c.AllOriginEmergency || c.AllOriginAcceptLoss || c.Trim {
		return nil, errors.New("all_origin_nfs_lab excludes all_origin_readiness (but for a restart or a takeover), _emergency, _accept_loss and trim")
	}
	listen, err := netip.ParseAddrPort(c.AllOriginNFSLabListen)
	if err == nil {
		err = labAddress(listen.Addr())
	}
	if err != nil {
		return nil, fmt.Errorf("all_origin_nfs_lab_listen %q: %w", c.AllOriginNFSLabListen, err)
	}
	if p := listen.Port(); p < 1024 || p == nfsReservedPort {
		return nil, fmt.Errorf("all_origin_nfs_lab_listen port must be 1024-65535 and not %d: %d", nfsReservedPort, p)
	}
	client, err := labClient("all_origin_nfs_lab_client", c.AllOriginNFSLabClient, listen.Addr())
	if err != nil {
		return nil, err
	}
	var second netip.Addr
	if c.AllOriginNFSLabSecondClient != "" {
		if !c.AllOriginNFSLabMount {
			return nil, errors.New("all_origin_nfs_lab_second_client needs all_origin_nfs_lab_mount")
		}
		if second, err = labClient("all_origin_nfs_lab_second_client", c.AllOriginNFSLabSecondClient, listen.Addr()); err != nil {
			return nil, err
		}
		if second == client {
			return nil, errors.New("all_origin_nfs_lab_second_client must differ from all_origin_nfs_lab_client")
		}
	}
	return &labNFSSettings{listen, client, second, c.AllOriginNFSLabMount, c.AllOriginNFSLabRestart, c.AllOriginNFSLabTakeover, labLogicalBytes(c), c.AllOriginRetirement, c.AllOriginNFSLabPartner, c.AllOriginTransactions}, nil
}

// labClient is one address that an export at listen may admit.
func labClient(key, value string, listen netip.Addr) (netip.Addr, error) {
	a, err := netip.ParseAddr(value)
	if err == nil {
		err = labAddress(a)
	}
	if err != nil {
		return a, fmt.Errorf("%s %q: %w", key, value, err)
	}
	if a.Is4() != listen.Is4() || a.IsLoopback() != listen.IsLoopback() {
		return a, fmt.Errorf("%s must be of the family and the kind (loopback or private) of the listen address", key)
	}
	return a, nil
}

// labConnections is how many connections a kernel client has at once: one for its mount, one
// while it mounts or unmounts, and room for those that a power cut left behind.
const labConnections = 4

// connections is the limit of all clients together, so one that uses its share leaves the
// other one its own. Zero is the front end's default: the M1 client has one.
func (n *labNFSSettings) connections() int {
	if !n.mount {
		return 0
	}
	return labConnections * len(n.clients())
}

// clients are all addresses that the export admits.
func (n *labNFSSettings) clients() []netip.Addr {
	if n.second.IsValid() {
		return []netip.Addr{n.client, n.second}
	}
	return []netip.Addr{n.client}
}

// labAddress admits loopback, for three processes on one host, and the private
// addresses that nfs_listen admits, for test VMs.
func labAddress(a netip.Addr) error {
	if a.IsLoopback() && a.Zone() == "" && !a.Is4In6() {
		return nil
	}
	return hostOnly(a)
}

// labEnd is what the front end of this node leads to: the gate's endpoint, or
// for a kernel client the relay of A or the mount of C.
type labEnd interface {
	Failed() bool // for good
	Lost()        // ends it
}

// labNFS is one node's export. Its loop starts it, once; close ends it.
type labNFS struct {
	labNFSSettings
	auth     *nfsfront.Authority
	launches int      // of this node before this one
	waits    labState // with over: labAgain, labAAgain, labBAgain or labBehind if this node ran before, else labStarts
	facts    labFacts // what the admin socket says of it
	space    askSpace // of the file system that holds the journal

	mu     sync.Mutex
	closed bool
	epoch  uint64 // of the last front end
	server *nfsfront.Server
	served chan error
	// mounted is what server leads to at C.
	mounted *normalnode.LabMount

	// Of the loop alone.
	endpoint labEnd
	told     bool // nothing is left to say: this node is B for good, or the run is over
	isB      bool // it said so
}

// openLabNFS prepares the export of a node that starts for the first time.
// newRoot says that nothing was ever written into the journal root. A node that
// ran before stays out: the export cannot serve a volume again (no restart with
// data in M1), and a second launch must not pass for the first. replication is
// this node's own listener.
//
// With all_origin_nfs_lab_takeover such a node starts if it has an authority, and its
// export stays closed until a takeover names this launch (normalnode.Client.mountsHere).
// Without one there is nothing that a takeover could take over, so it stays out too.
//
// restart says that the operator asked for a restart with data. The restart pass
// then decides, before this node is ready, so the export only waits for it.
func openLabNFS(c Config, newRoot, restart bool, replication netip.AddrPort) (*labNFS, error) {
	settings, err := labNFSSettingsOf(c)
	if err != nil || settings == nil {
		return nil, err
	}
	if settings.listen == replication {
		return nil, fmt.Errorf("all_origin_nfs_lab_listen %v is this node's replication address", replication)
	}
	launches, err := incarnations(c.ControlDir)
	if err != nil {
		return nil, err
	}
	waits := labStarts
	if first := newRoot && len(launches) == 0; settings.again && restart == first {
		return nil, errors.New("all_origin_nfs_lab_restart: the first start of a node takes no --restart, and every later one needs it")
	} else if !first && settings.over {
		if waits, err = labWaitsFor(c); err != nil { // also of a node without an authority
			return nil, err
		}
	} else if !first && !settings.again {
		return nil, errors.New("all_origin_nfs_lab: this node ran before, so it stays out: the lab export takes only the first start of three empty nodes. Its data is kept; a new run needs a new control_dir on every node")
	}
	return &labNFS{labNFSSettings: *settings, auth: nfsfront.NewAuthority(), launches: len(launches), waits: waits}, nil
}

// run starts the export once this node is ready, and says when the run is over.
func (l *labNFS) run(ctx context.Context, s *replicationServe) {
	if l == nil {
		return
	}
	t := time.NewTicker(s.opts.tick)
	defer t.Stop()
	defer l.facts.stop()
	l.saysWhy(s.log)
	away, alone := false, false
	var by fsapi.UUID // who takes this node's calls, with partner
	for !l.told {
		if m, ok := l.endpoint.(*normalnode.LabMount); ok && m.Leads() && ctx.Err() == nil {
			s.log.Info("lab NFS: this node leads now, so its export passes the calls of its clients on from now on")
			if err := l.turns(ctx, m); err != nil {
				if ctx.Err() != nil {
					return // close does the rest
				}
				l.told = true
				l.facts.saw(labEnded)
				s.log.Error("lab NFS: this node's export is over: it could not be closed to pass calls on", "err", err)
				continue
			}
			alone = false
		}
		if m, ok := l.endpoint.(*normalnode.LabMount); ok && m.Away() != alone {
			if alone = !alone; alone {
				l.facts.saw(labAlone)
				lost := "start a takeover"
				if !l.over {
					lost = "the volume is over: with transactions no takeover goes under a mount yet"
				}
				s.log.Warn("lab NFS: there is no session with a leading node. The clients of this node wait. If the node that leads is lost, " + lost)
			} else if !m.Failed() {
				l.facts.saw(labServes)
				s.log.Info("lab NFS: this node has a leading node again, and serves")
			}
		}
		if r, ok := l.endpoint.(*normalnode.LabRelay); ok && r.Away() != away {
			if away = !away; away {
				if l.partner {
					l.facts.saw(labNobody)
					s.log.Warn("lab NFS: neither of the other two nodes takes calls. The clients of this node wait. If one of them is lost, a takeover names the one that serves")
				} else {
					l.facts.saw(labAway)
					s.log.Warn("lab NFS: node C is gone. The clients of this node wait. Start C again with --restart")
				}
			} else if !r.Failed() {
				l.facts.saw(labServes)
				if !l.partner {
					s.log.Info("lab NFS: node C is back with its data")
				}
			}
			if l.partner && !away && !r.Failed() {
				by = fsapi.UUID{} // say again who serves
			}
		}
		if r, ok := l.endpoint.(*normalnode.LabRelay); ok && l.partner && !away {
			if now := r.By(); now != by {
				by = now
				s.log.Info("lab NFS: the calls of this node's clients go to another node", "node", by.String())
			}
		}
		if l.endpoint == nil {
			s.report("lab NFS export", fsapi.UUID{}, l.start(ctx, s))
		} else if err := l.stopped(); err != nil && ctx.Err() == nil {
			l.told = true
			l.facts.saw(labEnded)
			l.endpoint.Lost() // the client cannot come back, so the other end stops too
			s.log.Error("lab NFS: the run is over: this node's export stopped by itself; every call gets an error from now on", "err", err)
		} else if l.endpoint.Failed() && ctx.Err() == nil {
			l.told = true
			l.facts.saw(labEnded)
			if l.again && !s.opts.restart {
				if _, ok := l.endpoint.(*normalnode.LabMount); ok {
					s.log.Error("lab NFS: this node's export is over: an answer or its confirmation is in doubt, or the session with A ended; every call gets an error from now on. The run can go on: stop this node, reboot it and start it with --restart")
					continue
				}
			}
			if l.over || l.outlived {
				s.log.Error("lab NFS: this node's export is over: it relayed to node C and that session ended, or this node leads now, or its own disk failed; every call gets an error from now on. The clients mount at a node that serves: C, or behind a takeover the partner. If the disk of a fourth node failed, they mount at one of these too")
				continue
			}
			s.log.Error("lab NFS: the run is over: an answer or its confirmation is in doubt, or the session between A and C ended; every call gets an error from now on, and a new run needs three empty nodes")
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// start returns nil while it only has to wait. A waits until all three nodes
// said that their disks are empty; C cannot see that, and its first write
// waits at A.
func (l *labNFS) start(ctx context.Context, s *replicationServe) error {
	r, client := s.node.Replication(), s.node.Client()
	l.seesCopies(client, s.log)
	if client.NoRight() != nil {
		if labState(l.facts.state.Load()) != labDLater {
			s.log.Warn("lab NFS: another start of this node, D, had the right to serve behind this takeover, so the export of this one stays closed. Clients with a hard mount here hang until the next takeover. The others go on without it, unless the other start went down within a write or a sync of its own: then give takeover-start (docs/design/Fourth-node.md)")
		}
		l.facts.saw(labDLater)
		return nil
	}
	if r.Ready() != nil || r.FirstWriteWait() != nil {
		return nil
	}
	front, endpoint, err := l.front(ctx, client)
	if errors.Is(err, fsapi.Unsupported) {
		l.told = !l.over // a takeover that gives C up makes B the one that serves
		l.facts.saw(labNoPart)
		if !l.isB {
			l.isB = true
			s.log.Info("lab NFS: this node is B and has no export")
		}
		return nil
	}
	if l.isB { // not any more: clients come here
		l.facts.saw(labStarts)
	}
	if errors.Is(err, normalnode.ErrNotReady) || errors.Is(err, fsapi.Unavailable) {
		return nil
	}
	if err != nil {
		return err
	}
	if serving, err := l.serve(client, front); err != nil || !serving {
		if l.isB && errors.Is(err, errLabListen) {
			return err // nobody saw before that the address is not there, and a new start of this node would serve only behind one more takeover
		}
		if err != nil && l.mount { // else a hard mount at the other node would wait for this one for ever
			l.told = true
			l.facts.saw(labEnded)
			endpoint.Lost()
			err = fmt.Errorf("the run is over: %w", err)
		}
		return err
	}
	l.endpoint = endpoint
	if r, ok := endpoint.(*normalnode.LabRelay); ok {
		l.facts.relay.Store(r)
	}
	l.facts.serves(ctx, s.log)
	facts := []any{"listen", l.listen.String(), "client", l.client.String()}
	if l.second.IsValid() {
		facts = append(facts, "second_client", l.second.String())
	}
	s.log.Info("lab NFS export ready", facts...)
	return nil
}

// front returns the front end of this node, without what serve adds, and what it
// leads to. Unsupported says that this node is B.
func (l *labNFS) front(ctx context.Context, client *normalnode.Client) (nfsfront.Config, labEnd, error) {
	if l.mount {
		return mountFront(ctx, client)
	}
	endpoint, err := client.LabEndpoint()
	if err != nil {
		return nfsfront.Config{}, nil, err
	}
	service := labService{endpoint}
	return nfsfront.Config{ObjectMode: true, Service: service, ObjectObserver: service, FinalRefusal: service, IdleTimeout: labIdleTimeout}, endpoint, nil
}

// errLabListen says that the address of the export is not to be had now.
var errLabListen = errors.New("the address of the lab export")

// serve starts the front end c. false without an error: the node is stopping.
func (l *labNFS) serve(client *normalnode.Client, c nfsfront.Config) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return false, nil
	}
	root, err := client.Root()
	if err != nil {
		return false, err
	}
	c.Enabled, c.Volume, c.Root, c.IOBytes, c.Clients, c.Authority = true, root.Home, root, labIOBytes, l.clients(), l.auth
	c.AllowUnreservedPorts = testNFSLoopback && testNFSUnreservedPorts
	c.MaxConnections = l.connections()
	listener, err := net.Listen("tcp", l.listen.String())
	if err != nil {
		return false, errors.Join(errLabListen, err)
	}
	server, err := newNFSFront(c)
	if err != nil {
		return false, errors.Join(err, listener.Close())
	}
	if err := l.auth.Grant(l.epoch + 1); err != nil {
		return false, errors.Join(err, listener.Close())
	}
	l.epoch++
	l.server, l.served = server, make(chan error, 1)
	if m, ok := c.Service.(*normalnode.LabMount); ok {
		l.mounted = m
		m.Serve(server.Relayed) // from now on A's client gets answers too
	}
	go func() { l.served <- server.Serve(listener) }()
	return true, nil
}

// turns closes the export of m, whose node leads now. The loop then starts one that passes the calls on. The
// clients connect again and keep their handles. Those whose change was under way are told IO.
func (l *labNFS) turns(ctx context.Context, m *normalnode.LabMount) error {
	l.mu.Lock()
	closed, server, served := l.closed, l.server, l.served
	l.mu.Unlock()
	if closed {
		return nil
	}
	m.Quit()
	err := errors.Join(closes(server), l.auth.Revoke(ctx))
	end := <-served
	served <- end // close may wait for it too
	if err = errors.Join(err, end); err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.closed {
		l.server, l.mounted = nil, nil
	}
	l.endpoint = nil
	l.facts.saw(labStarts)
	return nil
}

// stopped returns the error of a front end that no longer listens. close reads
// the same result, so it goes back.
func (l *labNFS) stopped() error {
	select {
	case err := <-l.served:
		l.served <- err
		return err
	default:
		return nil
	}
}

// closes closes a front end that turns or close may have closed already.
func closes(server *nfsfront.Server) error {
	if err := server.Close(); !errors.Is(err, net.ErrClosed) {
		return err
	}
	return nil
}

// close ends the export while the node still has its sessions. An error says
// that the client may hold an answer that it never confirmed.
func (l *labNFS) close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	l.closed = true
	server, served, mount := l.server, l.served, l.mounted
	l.mu.Unlock()
	if server == nil {
		return nil
	}
	if mount != nil { // a call that waits for a takeover would hold the front end
		if mount.Away() {
			mount.Quit()
		} else { // the calls that run get their true answers, so that no client has to repeat one at the next launch
			defer time.AfterFunc(labStopWait, mount.Quit).Stop()
		}
	}
	err := errors.Join(closes(server), l.auth.Revoke(context.Background()))
	end := <-served
	served <- end // turns may wait for it too
	err = errors.Join(err, end)
	if err != nil {
		return fmt.Errorf("lab NFS export: %w", err)
	}
	return nil
}

// labService gives the front end the endpoint as its filesystem, its observer
// and its reporter of a final refusal.
type labService struct{ endpoint *normalnode.LabEndpoint }

// Dispatch runs the command to its end before it returns. The front end has one
// connection with one call at a time, so nothing waits behind it.
func (s labService) Dispatch(ctx context.Context, r *fsapi.Request, q fsapi.Command) error {
	if err := r.Validate(); err != nil {
		return err
	}
	xid, ok := nfsfront.ObjectXID(ctx)
	if !ok {
		return fsapi.Unsupported
	}
	return r.Completion().Complete(s.endpoint.Call(ctx, xid, r.Credentials(), q))
}

func (s labService) Observed(ctx context.Context, xid uint32) error {
	return s.endpoint.Observed(ctx, xid)
}

func (s labService) Lost() { s.endpoint.Lost() }

// FinalRefusal is final once the endpoint has ended: a client that is told to
// wait (JUKEBOX) would wait for ever.
func (s labService) FinalRefusal() (fsapi.Errno, bool) { return fsapi.IO, s.endpoint.Failed() }
