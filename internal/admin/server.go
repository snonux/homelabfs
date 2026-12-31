package admin

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/sockpath"
)

// Server owns a private listener and at most sixteen short-lived requests.
type Server struct {
	config         Config
	listener       *net.UnixListener
	socket         os.FileInfo
	slots          chan struct{}
	done           chan struct{}
	workers        sync.WaitGroup
	once           sync.Once
	closeErr       error
	control        sync.Mutex
	planning       planTurn
	closing        chan struct{}   // closed by Close
	inspecting     sync.Mutex      // held by the one replica inspection
	transacting    sync.Mutex      // held by the one rename, link or retire of transaction
	transactAsking sync.Mutex      // held by its one status or cancel
	resyncing      sync.Mutex      // held by the one replica-resync
	inspectCtx     context.Context // of an inspection and a replica-resync: Close ends it
	stop           context.CancelFunc
	entrance       *entrance // Config.Recovery, or nil
}

// Listen creates a new socket exclusively. Existing sockets/resources are preserved: a caller whose lock shows that a killed process
// left one calls RemoveStaleSocket before.
// Caller must Close it before releasing the observed service/backing roots.
func Listen(ctx context.Context, c Config) (*Server, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.Status == nil || c.Audit == nil || c.NodeID == "" || c.VolumeID == "" || c.Generation == "" {
		return nil, fmt.Errorf("admin status/audit and target identities required")
	}
	if err := sockpath.Check("admin socket", c.SocketPath); err != nil {
		return nil, err
	}
	if err := privateParent(c.SocketPath); err != nil {
		return nil, err
	}
	if _, err := os.Lstat(c.SocketPath); err == nil {
		return nil, fmt.Errorf("existing admin socket path preserved")
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("inspect admin socket path: %w", err)
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: c.SocketPath, Net: "unix"})
	if err != nil {
		return nil, err
	}
	l.SetUnlinkOnClose(false)
	if err := os.Chmod(c.SocketPath, 0o600); err != nil {
		_ = l.Close()
		return nil, err
	}
	st, err := os.Lstat(c.SocketPath)
	if err != nil {
		_ = l.Close()
		return nil, err
	}
	s := &Server{config: c, listener: l, socket: st, slots: make(chan struct{}, maxConnections), done: make(chan struct{}), closing: make(chan struct{})}
	if c.Recovery != nil {
		if s.entrance, err = openEntrance(*c.Recovery); err != nil {
			return nil, errors.Join(err, l.Close(), os.Remove(c.SocketPath))
		}
	}
	s.inspectCtx, s.stop = context.WithCancel(context.Background())
	go s.accept()
	if s.entrance != nil {
		go s.acceptRecovery(s.entrance)
	}
	return s, nil
}

// Close stops admission, cancels a replica inspection and a replica-resync, drains in-flight requests and removes only this
// listener's unchanged socket. Network inactivity is bounded; injected callbacks
// and native audit I/O retain their own cancellation behavior; only a takeover plan is
// left behind, and a takeover command has its own end (TakeoverHook). Replacements survive.
func (s *Server) Close() error {
	s.once.Do(func() {
		close(s.closing)
		s.closeErr = s.listener.Close()
		if e := s.entrance; e != nil {
			s.closeErr = errors.Join(s.closeErr, e.listener.Close())
			<-e.done
		}
		<-s.done
		s.stop()
		s.workers.Wait()
		if s.entrance != nil {
			s.closeErr = errors.Join(s.closeErr, s.entrance.remove())
		}
		st, err := os.Lstat(s.config.SocketPath)
		if err == nil && os.SameFile(st, s.socket) {
			s.closeErr = errors.Join(s.closeErr, os.Remove(s.config.SocketPath))
		} else if !errors.Is(err, os.ErrNotExist) {
			s.closeErr = errors.Join(s.closeErr, fmt.Errorf("admin socket replaced or inaccessible; preserved"), err)
		}
	})
	return s.closeErr
}
func (s *Server) accept() {
	defer close(s.done)
	for {
		c, err := s.listener.AcceptUnix()
		if err != nil {
			return
		}
		select {
		case s.slots <- struct{}{}:
			s.workers.Add(1)
			go func() { defer s.workers.Done(); defer func() { <-s.slots; _ = c.Close() }(); s.handle(c) }()
		default:
			_ = c.Close()
		}
	}
}
func (s *Server) handle(c *net.UnixConn) {
	if err := c.SetDeadline(time.Now().Add(ioTimeout)); err != nil {
		return
	}
	peer, err := credentials(c)
	if err != nil {
		_ = writeFrame(c, Response{Version: protocolVersion, Error: "peer credentials unavailable"})
		return
	}
	s.serve(c, peer)
}

// serve reads and answers the one request of peer.
func (s *Server) serve(c *net.UnixConn, peer Peer) {
	if s.config.Loss != nil || s.config.Emergency != nil {
		s.handleLossFrame(c, peer, maxLossFrame)
		return
	}
	if s.config.Snapshot != nil {
		s.handleLossFrame(c, peer, maxSnapshotFrame)
		return
	}
	if s.config.BackupRelease != nil {
		s.handleLossFrame(c, peer, maxFrame)
		return
	}
	raw, err := readFrame(c)
	if err != nil {
		_ = writeFrame(c, Response{Version: protocolVersion, Error: "invalid request frame"})
		return
	}
	if s.refusesHere(c, peer, raw) || s.serveTakeoverPlan(c, peer, raw) || s.serveTakeoverCommand(c, peer, raw) || s.serveResync(c, peer, raw) || s.serveTransaction(c, peer, raw) {
		return
	}
	if response, ok := s.serveClaim(peer, raw); ok {
		answerLate(c, response)
		return
	}
	if response, ok := s.serveRefused(peer, raw); ok {
		answerLate(c, response)
		return
	}
	if response, ok := s.serveInspect(c, peer, raw); ok {
		_ = writeFrame(c, response)
		return
	}
	request, err := decodeRequest(raw)
	if err != nil {
		_ = writeFrame(c, Response{Version: protocolVersion, Error: "invalid request"})
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), ioTimeout)
	defer cancel()
	response := s.dispatch(ctx, peer, request)
	_ = writeResponse(c, response)
}

// handleLossFrame is handle for a server with Config.Loss (W2),
// Config.Emergency (EW1) or Config.Snapshot (W10): frames up to limit;
// loss, emergency and snapshot operations go to their hook, every other request
// takes the admin1.0 path unchanged, its 16 KiB frame bound included. Only a
// backup-release (Config.BackupRelease, ab5) of a peer that may send one may
// exceed limit.
func (s *Server) handleLossFrame(c *net.UnixConn, peer Peer, limit int) {
	bound := limit
	if s.mayReleaseBackups(peer) {
		bound = maxBackupReleaseFrame
	}
	raw, err := readFrameLimit(c, bound)
	if err != nil {
		_ = writeFrame(c, Response{Version: protocolVersion, Error: "invalid request frame"})
		return
	}
	if s.refusesHere(c, peer, raw) {
		return
	}
	timeout := ioTimeout
	if len(raw) > limit { // only a backup-release is served; the frame has arrived
		timeout = backupReleaseTimeout
		if err := c.SetDeadline(time.Now().Add(timeout)); err != nil {
			return
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if response, ok := s.serveBackupRelease(ctx, peer, raw); ok {
		_ = writeFrameLimit(c, response, maxSnapshotFrame)
		return
	}
	if len(raw) > limit {
		_ = writeFrame(c, Response{Version: protocolVersion, Error: "invalid request frame"})
		return
	}
	if response, ok := s.serveInspect(c, peer, raw); ok {
		_ = writeFrame(c, response)
		return
	}
	if s.serveTakeoverPlan(c, peer, raw) || s.serveTakeoverCommand(c, peer, raw) || s.serveResync(c, peer, raw) || s.serveTransaction(c, peer, raw) {
		return
	}
	if response, ok := s.serveLoss(ctx, peer, raw); ok {
		_ = writeFrameLimit(c, response, maxLossFrame)
		return
	}
	if response, ok := s.serveEmergency(ctx, peer, raw); ok {
		_ = writeFrameLimit(c, response, maxLossFrame)
		return
	}
	if response, ok := s.serveSnapshot(ctx, peer, raw); ok {
		_ = writeFrameLimit(c, response, maxSnapshotFrame)
		return
	}
	if len(raw) > maxFrame {
		_ = writeFrame(c, Response{Version: protocolVersion, Error: "invalid request frame"})
		return
	}
	request, err := decodeRequest(raw)
	if err != nil {
		_ = writeFrame(c, Response{Version: protocolVersion, Error: "invalid request"})
		return
	}
	_ = writeResponse(c, s.dispatch(ctx, peer, request))
}

// authorized admits only the daemon's UID, and at the recovery entrance only to read and whom
// its policy lists for that, both further restricted by Authorize.
func (s *Server) authorized(peer Peer, level Level) bool {
	admitted := peer.UID == uint32(os.Geteuid())
	if peer.entrance {
		admitted = level == Read && s.entrance.Policy.Allows(peer, Read)
	}
	return admitted && (s.config.Authorize == nil || s.config.Authorize(peer, level))
}
func (s *Server) dispatch(ctx context.Context, peer Peer, r Request) Response {
	response := Response{Version: protocolVersion}
	level := s.level(r.Operation)
	authorized := s.authorized(peer, level)
	if level == Read {
		return s.read(ctx, r, authorized)
	}
	// Serialize controls so intent and result bracket each effect in the audit.
	s.control.Lock()
	defer s.control.Unlock()
	outcome := "denied"
	targetMatches := r.ExpectedNode == "" || r.ExpectedNode == s.config.NodeID && r.ExpectedVolume == s.config.VolumeID && r.ExpectedGeneration == s.config.Generation
	if authorized && targetMatches && level == Control && s.config.EnableTestHooks && s.config.ToggleFault != nil {
		outcome = "requested"
	}
	if err := s.audit(ctx, peer, r, outcome); err != nil {
		response.Error = "audit unavailable; control denied"
		return response
	}
	if outcome == "denied" {
		response.Error = "control denied or unsupported"
		return response
	}
	err := s.config.ToggleFault(ctx, r.Fault, r.Enabled)
	outcome = "applied"
	if err != nil {
		outcome = "rejected"
		response.Error = "test fault rejected"
	}
	if err := s.audit(ctx, peer, r, outcome); err != nil {
		response.Error = "audit completion failed; inspect audit and status before retry"
	}
	return response
}

// level is an operation's privilege level: status and every configured
// opt-in observation are Read, test-fault is Control, and every other name,
// an opt-in observation without its hook included, is Recovery (always
// denied and audited).
func (s *Server) level(op string) Level {
	switch {
	case op == "status",
		op == lagOperation && s.config.ReplicationLag != nil,
		op == readinessOperation && s.config.Readiness != nil,
		op == transitionOperation && s.config.Transition != nil,
		op == nfsOperation && s.config.NFS != nil,
		op == metricsOperation && s.config.Metrics != nil,
		op == placementOperation && s.config.Placement != nil:
		return Read
	case op == "test-fault":
		return Control
	}
	return Recovery
}

// read answers a Read-level operation: status, or replication lag (R21),
// readiness (R22) or transition (W1) when its hook is configured. Reads are
// never audited.
func (s *Server) read(ctx context.Context, r Request, authorized bool) Response {
	response := Response{Version: protocolVersion}
	if !authorized {
		response.Error = "permission denied"
		return response
	}
	switch r.Operation {
	case lagOperation:
		return s.lagResponse(ctx, r)
	case readinessOperation:
		return s.readinessResponse(ctx, r)
	case transitionOperation:
		return s.transitionResponse(ctx, r)
	case nfsOperation:
		return s.nfsResponse(ctx, r)
	case metricsOperation:
		return s.metricsResponse(ctx, r)
	case placementOperation:
		return s.placementResponse(ctx, r)
	}
	status, err := s.config.Status(ctx)
	if err != nil {
		response.Error = "status unavailable"
	} else {
		response.Status = &status
	}
	return response
}
func (s *Server) audit(ctx context.Context, p Peer, r Request, outcome string) error {
	return s.config.Audit(ctx, Event{Time: time.Now().UTC(), Peer: p, NodeID: s.config.NodeID, VolumeID: s.config.VolumeID, Generation: s.config.Generation, Operation: r.Operation, Fault: r.Fault, Enabled: r.Enabled, Outcome: outcome, ExpectedNode: r.ExpectedNode, ExpectedVolume: r.ExpectedVolume, ExpectedGeneration: r.ExpectedGeneration})
}
