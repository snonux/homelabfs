// Package allorigin is the fsservice all-origin adapter (R10 part 2). It sits
// between a node's filesystem frontend and the replication roles: admitted
// commands go to the origin state machine (internal/replication/origin), and
// a non-owner's reads go to A's committed view through the sequencer's
// READ_REQUEST server (sequencer.ReadServer), never to the node's own applied
// tree.
//
// It is off by default: New refuses a Config without Enabled, and only
// normalnode's client path builds one, for its reads (task 9d5; sequencer's
// TestR10FirstCutIsLinkedOnlyBehindOffByDefaultConfig pins that). Owner
// decisions taken under Paul's standing rule of 2026-12-15 ("always assume the
// default"; Replication-protocol.md, "All-origin adapter (R10 part 2)"):
//
//   - G-07: the non-owner role is thin. It verifies and journals A's grant
//     through the origin state machine (HandleGrant) and is not a full
//     fsservice.Service: it holds no Service, planner or storage and never
//     applies application state itself.
//   - G-08: only empty mounted (cache) domains are supported. A Config naming
//     any mounted domain is refused Unsupported.
//   - G-09: application writes are refused Unsupported. The adapter does not
//     turn a filesystem mutation into a request document, and a public
//     (class 1) request document is refused; only an already admitted
//     internal (class 2) request reaches the origin. normalnode's client path
//     builds such requests itself and gives them to the origin, not to this
//     adapter (normalnode/client_intent.go has the operations). Class 1 stays
//     refused.
//
// Everything else fails closed: an unknown operation or document class, a
// read outside the first cut (handles, a required source cut, another
// mount), and a read on A itself (A reads locally). A READ_REPLY code
// outside fsapi's Errno set fails Unavailable. READDIR returns kind and
// revision of every entry and continues past A's page while the directory
// revision is unchanged.
//
// Fidelity gaps to close before this serves a mounted frontend (README,
// "Open for R11"). Task x25 carries them: the node wiring constructs the
// Machine, origin and read server but routes no frontend through this
// adapter yet, so neither gap is reachable:
//
//   - fsapi.Read is a handle read, and fsservice answers Handle 0 with Stale.
//     The adapter routes only handle-less reads, so a wired kernel READ (which
//     always carries a handle) would be refused Unsupported.
package allorigin

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

const errPrefix = "allorigin"

// ErrDisabled reports a Config without Enabled; the adapter is off by default.
var ErrDisabled = errors.New(errPrefix + ": all-origin adapter is off by default")

// Origin is the origin state machine. *origin.Origin implements it.
type Origin interface {
	Submit(ctx context.Context, req record.Request) (origin.Status, error)
	HandleGrant(ctx context.Context, frame []byte) error
}

// Reads carries one READ_REQUEST to A and returns A's READ_REPLY.
// *sequencer.ReadServer implements it in process; a session transport later.
type Reads interface {
	Serve(ctx context.Context, request record.NormalControl) (record.NormalControl, error)
}

var (
	_ Origin = (*origin.Origin)(nil)
	_ Reads  = (*sequencer.ReadServer)(nil)
)

// Config binds the adapter to the installed authority, this node's launch and
// session, one closure volume, the volume generation and the namespace view
// its reads name. Domains lists the mounted cache domains this node serves;
// it must be empty (G-08). NewID returns a fresh READ_REQUEST identity.
type Config struct {
	Enabled    bool
	Authority  record.NormalAuthority
	Launch     record.Launch
	Session    record.UUID
	Volume     record.UUID
	Generation record.UUID
	View       record.UUID
	Domains    []logicalview.Domain
	Origin     Origin
	Reads      Reads
	NewID      func() record.UUID
}

// Adapter routes one node's admitted commands and reads. It holds no
// application state (G-07).
type Adapter struct {
	cfg  Config
	hash record.Hash

	mu   sync.Mutex
	seen *record.SelectedRef // newest cut a read reply named
}

// New validates the configuration; it refuses everything outside the first cut.
func New(c Config) (*Adapter, error) {
	switch {
	case !c.Enabled:
		return nil, ErrDisabled
	case len(c.Domains) != 0:
		return nil, reject(fsapi.Unsupported, "mounted cache domains wait for G-08; only empty domains are supported")
	case c.Origin == nil || c.Reads == nil || c.NewID == nil:
		return nil, reject(fsapi.Invalid, "incomplete adapter configuration")
	case !c.Volume.Valid() || !c.Generation.Valid() || !c.View.Valid() || !c.Session.Valid() || !c.Launch.Node.Valid() || !c.Launch.Incarnation.Valid():
		return nil, reject(fsapi.Invalid, "incomplete adapter configuration")
	case !slices.Contains(c.Authority.Admitted, c.Launch.Node):
		return nil, reject(fsapi.Permission, "launch is not an admitted origin")
	case !slices.ContainsFunc(c.Authority.Volumes, func(v record.NormalVolume) bool { return v.Volume == c.Volume && v.Generation == c.Generation }):
		return nil, reject(fsapi.Invalid, "volume outside the closure")
	}
	hash, err := record.NormalAuthorityHash(c.Authority)
	if err != nil {
		return nil, fmt.Errorf("%s: installed authority: %w", errPrefix, err)
	}
	return &Adapter{cfg: c, hash: hash}, nil
}

// Submit routes one admitted internal (class 2) request to the origin state
// machine. A public (class 1) document is refused Unsupported (G-09); any
// other document fails closed Invalid. Nothing refused reaches the origin.
func (a *Adapter) Submit(ctx context.Context, req record.Request) (origin.Status, error) {
	d := req.Document
	switch {
	case d.Class == 1 && d.Original != nil && d.Internal == nil:
		return origin.Status{}, reject(fsapi.Unsupported, "public request documents wait for G-09")
	case d.Class != 2 || d.Internal == nil || d.Original != nil:
		return origin.Status{}, reject(fsapi.Invalid, "unknown request document")
	}
	return a.cfg.Origin.Submit(ctx, req)
}

// HandleGrant hands A's grant frame to the origin state machine, which
// verifies it against its own request and the installed authority and
// journals it (G-07). The adapter applies nothing.
func (a *Adapter) HandleGrant(ctx context.Context, frame []byte) error {
	return a.cfg.Origin.HandleGrant(ctx, frame)
}

func reject(code fsapi.Errno, reason string) error {
	return fmt.Errorf("%s: %s: %w", errPrefix, reason, code)
}
