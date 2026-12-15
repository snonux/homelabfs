package normalnode

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"sync"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/storage"
)

// RoleConfig is the role state a running node constructs per installed
// authority (task x25; Replication-protocol.md, "Daemon wiring (R11)"). It is
// nil in ReplicationConfig by default, and then nothing below is built.
//
// On A (the installed sequencer) each install captures A's committed state
// from Committed as the logical view's verified baseline and builds, bound to
// that authority: the committed view, its planner, the evidence verifier, A's
// shared stream (SerialStream over Journals), the PUBLISHED-first history
// (PublishedLog), the sequencer Machine, A's memory recipient for remote
// origins and the read server, which serves from that same committed view.
// Every node builds its origin when its first session with its memory
// recipient M is READY (A for O != A, B for O = A, on A's shared stream).
//
// Owner defaults of 2026-12-15 (Paul's standing rule, "always assume the
// default"), recorded in the spec and plan report:
//
//   - Trust is the external trust delegate (logicalview.Verifier) for the
//     baseline, read and handle phases. There is deliberately no default: a
//     nil Trust fails A's install closed.
//   - Carrier is the outbound carrier for A's and the origin's messages. The
//     socket carrier (G-01) is task y25; a nil Carrier refuses every send, so
//     a Machine or origin built without one never issues a message.
//   - One closure volume per authority; any other count fails A's install.
//   - One origin per installed authority: when the session it is bound to
//     closes it is revoked (gated, durable state kept), and only the next
//     install builds a new one. Recovery reopening it is RC/W work.
//   - A's closure starts at its committed baseline with no trusted selected
//     cut; restoring an existing normal3 history (RC21, W1) is not wired.
type RoleConfig struct {
	Committed      Committed
	Trust          logicalview.Verifier
	Journals       Journals
	Carrier        Carrier
	Journal        fsapi.UUID // this node's origin journal ID
	PermissionView fsapi.UUID // namespace view of the Unix permission policy
	Budget         *admission.Budget
	Limits         logicalview.Limits
}

// Committed supplies A's committed state as a verified baseline snapshot.
// StoreBaseline is the production implementation over the real store.
type Committed interface {
	Baseline(ctx context.Context) (storage.Snapshot, storage.Limits, error)
}

// StoreBaseline captures the real local store's installed cut
// (storage.Store.Capture). The caller excludes all other Store use while the
// capture runs, as Capture requires.
type StoreBaseline struct {
	Store    *storage.Store
	Limits   storage.Limits
	MaxBytes int64
}

// Baseline captures the store.
func (b StoreBaseline) Baseline(ctx context.Context) (storage.Snapshot, storage.Limits, error) {
	if b.Store == nil {
		return storage.Snapshot{}, storage.Limits{}, fmt.Errorf("normalnode: no committed store")
	}
	s, err := b.Store.Capture(ctx, b.MaxBytes)
	return s, b.Limits, err
}

// Journals opens this node's durable origin stream and reports its next
// free position. *segment.OriginSource satisfies origin.Source.
type Journals interface {
	Open(ctx context.Context, stream record.OriginStream) (origin.Source, uint64, error)
}

// Carrier carries A's messages (sequencer.Network, with acceptances as Data)
// and the origin's (origin.Peer) on the current authenticated sessions. It
// must not call back into the node synchronously.
type Carrier interface {
	sequencer.Network
	origin.Peer
}

// defaultLimits bound A's committed view when RoleConfig.Limits is zero.
var defaultLimits = logicalview.Limits{MaxSnapshotBytes: 8 << 20, MaxClaimBytes: 1 << 20, Versions: 64, Claims: 64, Handles: 256, Readers: 8, Dependencies: 64, Identities: 4096}

func (c RoleConfig) check() error {
	if c.Committed == nil || c.Journals == nil || !c.Journal.Valid() || !c.PermissionView.Valid() {
		return fmt.Errorf("normalnode: incomplete role configuration")
	}
	return nil
}

// baselineHash is the closure baseline hash every grant and M's acceptance
// name: a domain-separated SHA-256 over the canonical image and each payload.
func baselineHash(s storage.Snapshot, limits storage.Limits) (record.Hash, error) {
	image, err := storage.EncodeImage(s.Image, limits)
	if err != nil {
		return record.Hash{}, err
	}
	h := sha256.New()
	_, _ = h.Write([]byte("HOMELABFS-NORMAL-BASELINE\x00"))
	for _, part := range append([][]byte{image}, s.Data...) {
		_ = binary.Write(h, binary.BigEndian, uint64(len(part)))
		_, _ = h.Write(part)
	}
	var out record.Hash
	h.Sum(out[:0])
	return out, nil
}

// roleState is one lifetime's constructed role state. Its own lock never calls
// back into Replication.
type roleState struct {
	cfg   RoleConfig
	local record.Launch

	mu      sync.Mutex
	closure *closure // A's closure state of the last built authority
	origin  *boundOrigin
}

// boundOrigin is this node's origin for one installed authority, bound to
// the session with M it was built on.
type boundOrigin struct {
	origin  *origin.Origin
	hash    record.Hash
	session fsapi.UUID
}

// ReadConfig builds A's closure state for authority and returns the read
// configuration over its committed view (ReadSource). It runs under the
// replication lock before the authorizer sees the authority.
func (s *roleState) ReadConfig(a record.NormalAuthority) (sequencer.ReadConfig, error) {
	c, err := s.build(context.Background(), a)
	if err != nil {
		return sequencer.ReadConfig{}, err
	}
	s.mu.Lock()
	s.closure = c
	s.mu.Unlock()
	return c.readConfig(), nil
}

// closureFor returns A's closure state for the installed authority hash.
func (s *roleState) closureFor(hash record.Hash) (*closure, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closure == nil || s.closure.hash != hash {
		return nil, fmt.Errorf("%w: no sequencer role for the installed authority", ErrNotReady)
	}
	return s.closure, nil
}

// originFor returns this node's origin for the installed authority hash.
func (s *roleState) originFor(hash record.Hash) (*origin.Origin, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.origin == nil || s.origin.hash != hash {
		return nil, fmt.Errorf("%w: no origin role for the installed authority", ErrNotReady)
	}
	return s.origin.origin, nil
}

// carrier is the configured carrier or one that refuses every send.
func (s *roleState) carrier() Carrier {
	if s.cfg.Carrier == nil {
		return noCarrier{}
	}
	return s.cfg.Carrier
}

// sessionClosed revokes the origin bound to a closed session.
func (s *roleState) sessionClosed(id fsapi.UUID) {
	s.mu.Lock()
	o := s.origin
	s.mu.Unlock()
	if o != nil && o.session == id {
		o.origin.Revoke(fmt.Errorf("session with the memory recipient closed"))
	}
}

// errNoCarrier refuses a send when no carrier is attached (G-01, task y25).
var errNoCarrier = fmt.Errorf("%w: no replication carrier attached (G-01)", ErrNotReady)

type noCarrier struct{}

func (noCarrier) Reply(context.Context, record.Launch, record.RequestReply) error {
	return errNoCarrier
}
func (noCarrier) Grant(context.Context, record.Launch, []byte) error    { return errNoCarrier }
func (noCarrier) Selected(context.Context, record.Launch, []byte) error { return errNoCarrier }
func (noCarrier) Published(context.Context, record.Launch, record.Published) error {
	return errNoCarrier
}
func (noCarrier) Data(context.Context, record.Launch, []byte) error { return errNoCarrier }
func (noCarrier) Control(context.Context, record.Launch, record.NormalControl) error {
	return errNoCarrier
}
