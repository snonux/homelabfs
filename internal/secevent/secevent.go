// Package secevent defines bounded security events and a rate-limited sink
// (EM22, pr3). An Event holds only a typed reason, fixed-size identifiers and
// small integers: it has no field that can hold file contents, frame bodies,
// error text or credentials (Security.md, "Log security events without
// logging file contents or credentials"). Producers hand events to an
// optional Hook; a nil Hook is a no-op, so wiring a hook never changes an
// authorization decision.
package secevent

import (
	"fmt"
	"net/netip"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Reason is the typed cause of a security event.
type Reason uint8

const (
	// TransportStreamDenied: the Endpoint refused a stream or normal control
	// frame (no Authorizer, or the Authorizer denied it).
	TransportStreamDenied Reason = iota + 1
	// TransportNegotiationRefused: the Negotiator refused a peer's normal
	// capability descriptor.
	TransportNegotiationRefused
	// AuthzFrameDenied: the normal-role Authorizer denied one frame.
	AuthzFrameDenied
	// AuthzNegotiationRefused: the normal-role Authorizer refused negotiation.
	AuthzNegotiationRefused
	// HostAPIConnectionRefused: the CSI host publication API closed a
	// connection unserved: its address is not admitted, or a bound is full.
	HostAPIConnectionRefused
	// HostAPIHandshakeFailed: no TLS session: no certificate, an untrusted or
	// expired one, a wrong protocol, or a timeout.
	HostAPIHandshakeFailed
	// HostAPIWorkerRefused: a trusted certificate that is not the colocated
	// worker's node service.
	HostAPIWorkerRefused
	// HostAPICredentialExpired: a request on an open connection whose client
	// certificate has expired since.
	HostAPICredentialExpired
	// HostAPIRequestMalformed: an oversize, malformed or invalid request.
	HostAPIRequestMalformed
	// HostAPIRequestExpired: a request that missed its deadline before it ran.
	HostAPIRequestExpired
	// HostAPIViewRefused: a volume and view outside the canary allowlist.
	HostAPIViewRefused
	// HostAPIOperationRefused: an unknown operation, or one this host refuses.
	HostAPIOperationRefused
	// TakeoverAskRefused: a takeover session carried what no controller sends, and was ended.
	TakeoverAskRefused
	// TransportSourceRefused: a connection from an address that no admitted node has, or a
	// revoked one. It was closed unread. Peer is the revoked node, zero otherwise.
	TransportSourceRefused
	// TransportSourceBusy: an admitted node's address has too many handshakes open already.
	TransportSourceBusy
	// TransportHandshakeRefused: what came in a handshake is malformed, or claims what does not
	// fit: another node, cluster, lifetime, registry revision or version. Peer is the node that
	// has the address, never the claim. Direction says who had opened the connection.
	TransportHandshakeRefused
	// AdminPeerRefused: a local user whom the admin policy does not list came to the entrance of
	// the recovery administrator. UID is the kernel's word.
	AdminPeerRefused
	reasonEnd
)

var reasonNames = [...]string{
	TransportStreamDenied:       "transport-stream-denied",
	TransportNegotiationRefused: "transport-negotiation-refused",
	AuthzFrameDenied:            "authz-frame-denied",
	AuthzNegotiationRefused:     "authz-negotiation-refused",
	HostAPIConnectionRefused:    "hostapi-connection-refused",
	HostAPIHandshakeFailed:      "hostapi-handshake-failed",
	HostAPIWorkerRefused:        "hostapi-worker-refused",
	HostAPICredentialExpired:    "hostapi-credential-expired",
	HostAPIRequestMalformed:     "hostapi-request-malformed",
	HostAPIRequestExpired:       "hostapi-request-expired",
	HostAPIViewRefused:          "hostapi-view-refused",
	HostAPIOperationRefused:     "hostapi-operation-refused",
	TakeoverAskRefused:          "takeover-ask-refused",
	TransportSourceRefused:      "transport-source-refused",
	TransportSourceBusy:         "transport-source-busy",
	TransportHandshakeRefused:   "transport-handshake-refused",
	AdminPeerRefused:            "admin-peer-refused",
}

// Valid reports whether r is a defined reason.
func (r Reason) Valid() bool { return r > 0 && r < reasonEnd }

func (r Reason) String() string {
	if !r.Valid() {
		return fmt.Sprintf("invalid(%d)", uint8(r))
	}
	return reasonNames[r]
}

// Event is one bounded security event. Zero identifiers mean "not known at
// this layer" (the transport, for example, never knows a volume). Kind and
// Direction are the transport frame kind and direction, when there is one; for
// a HostAPI reason Kind is the operation's number in csihostapi. Source is the
// observed address of the other side where a handshake or less was all there was,
// IPv4 as an IPv4-mapped one, and zero elsewhere. UID counts for AdminPeerRefused
// only. At is stamped by the Sink.
type Event struct {
	Reason                Reason
	Cluster, Peer, Volume fsapi.UUID
	PeerIncarnation       fsapi.UUID
	Kind                  uint16
	Direction             uint8
	Source                [16]byte
	UID                   uint32
	At                    time.Time
}

// SourceOf is the Source of an observed address.
func SourceOf(a netip.Addr) [16]byte {
	if !a.IsValid() {
		return [16]byte{}
	}
	return a.As16()
}

// String renders only the fixed fields.
func (e Event) String() string {
	s := fmt.Sprintf("reason=%s cluster=%x peer=%x incarnation=%x volume=%x kind=%d direction=%d",
		e.Reason, e.Cluster[:], e.Peer[:], e.PeerIncarnation[:], e.Volume[:], e.Kind, e.Direction)
	if e.Source != ([16]byte{}) {
		s += " source=" + netip.AddrFrom16(e.Source).Unmap().String()
	}
	if e.Reason == AdminPeerRefused {
		s += fmt.Sprintf(" uid=%d", e.UID)
	}
	return s
}

// Hook receives security events. Implementations must be concurrency safe,
// bounded and nonblocking; producers call it outside their own locks. A nil
// Hook discards events.
type Hook func(Event)

// Emit calls h if it is set.
func (h Hook) Emit(e Event) {
	if h != nil {
		h(e)
	}
}

// Bounds of a Sink.
const (
	MaxCapacity = 4096
	MaxBurst    = 4096
	MaxInterval = time.Hour
)

// Config bounds a Sink: at most Burst events are recorded per Interval and the
// newest Capacity recorded events are retained. Now defaults to time.Now.
type Config struct {
	Capacity int
	Burst    int
	Interval time.Duration
	Now      func() time.Time
}

// Stats counts what a Sink did with the events it was offered.
type Stats struct {
	Recorded, Suppressed, Overwritten, Invalid uint64
	SuppressedBy                               [reasonEnd]uint64
}

// Sink is a fixed-size, rate-limited, concurrency-safe event ring. Record is
// O(1) and never blocks on I/O, so it is a valid Hook.
type Sink struct {
	mu          sync.Mutex
	cfg         Config
	ring        []Event
	next, count int
	window      time.Time
	used        int
	stats       Stats
}

// NewSink validates cfg and allocates the ring once.
func NewSink(cfg Config) (*Sink, error) {
	if cfg.Capacity < 1 || cfg.Capacity > MaxCapacity || cfg.Burst < 1 || cfg.Burst > MaxBurst || cfg.Interval <= 0 || cfg.Interval > MaxInterval {
		return nil, fmt.Errorf("invalid security event sink bounds")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Sink{cfg: cfg, ring: make([]Event, cfg.Capacity)}, nil
}

// Record stamps and retains e unless its reason is invalid or the current
// window's budget is spent. A window starts at the first event at or after the
// previous window's end; a clock that steps backwards never refills it.
func (s *Sink) Record(e Event) {
	now := s.cfg.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !e.Reason.Valid() {
		s.stats.Invalid++
		return
	}
	if s.window.IsZero() || !now.Before(s.window.Add(s.cfg.Interval)) {
		s.window, s.used = now, 0
	}
	if s.used >= s.cfg.Burst {
		s.stats.Suppressed++
		s.stats.SuppressedBy[e.Reason]++
		return
	}
	s.used++
	e.At = now
	if s.count == len(s.ring) {
		s.stats.Overwritten++
	} else {
		s.count++
	}
	s.ring[s.next] = e
	s.next = (s.next + 1) % len(s.ring)
	s.stats.Recorded++
}

// Snapshot returns a copy of the retained events, oldest first.
func (s *Sink) Snapshot() []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Event, 0, s.count)
	start := (s.next - s.count + len(s.ring)) % len(s.ring)
	for i := range s.count {
		out = append(out, s.ring[(start+i)%len(s.ring)])
	}
	return out
}

// Stats returns the sink counters.
func (s *Sink) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats
}
