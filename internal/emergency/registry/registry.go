package registry

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"sync"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// Enrollment pins what an operator enrolled once: registry, cluster and run
// identity, the object minor and the broker frontier key (l.330-334).
type Enrollment struct {
	Registry, Cluster, Run em.UUID
	Minor                  uint16
	KeyID                  em.UUID
	PublicKey              ed25519.PublicKey
}

// Guard is the broker launch-guard state a publish binds into its frontier.
// Its revision starts at 1 and never decreases.
type Guard struct {
	Revision uint64
	SHA256   [32]byte
}

// ApprovalVerifier verifies the broker's signed approval receipt against
// independently maintained audit authority (l.498-514). The registry
// checks the field bindings itself; a nil verifier refuses every approval.
type ApprovalVerifier interface {
	VerifyApproval(a em.Approval, p em.Plan) error
}

// Config is one registry process: the enrollment, this host boot, the host
// and the independent audit store, the frontier signing key, the approval
// verifier and the coordination policy reader.
type Config struct {
	Enrollment
	HostBoot    em.UUID
	Host, Audit Store
	Signer      ed25519.PrivateKey
	Approvals   ApprovalVerifier
	Policy      PolicyReader
}

func (c Config) validate() error {
	switch {
	case c.Host == nil || c.Audit == nil:
		return errors.New("registry: host and audit stores are required")
	case c.Minor != em.Minor20 && c.Minor != em.Minor21:
		return fmt.Errorf("registry: minor %d", c.Minor)
	case c.Registry.IsZero() || c.Cluster.IsZero() || c.Run.IsZero() || c.KeyID.IsZero() || c.HostBoot.IsZero():
		return errors.New("registry: zero enrollment identity")
	case len(c.PublicKey) != ed25519.PublicKeySize:
		return errors.New("registry: frontier public key missing")
	case c.Signer != nil && !bytes.Equal(c.Signer.Public().(ed25519.PublicKey), c.PublicKey):
		return errors.New("registry: signer does not match the enrolled key")
	}
	return nil
}

// view is one verified published state: the Control and its frontier.
type view struct {
	control     em.Control
	ref         em.ObjectRef
	frontier    em.RegistryFrontier
	frontierRef em.ObjectRef
}

// Registry is the host-side singleton. Every method runs under one lock,
// the host lock shared by CAS and namespace allocation (l.486).
type Registry struct {
	mu      sync.Mutex
	cfg     Config
	cur     view
	pending *view // the frontier is one record ahead of CURRENT
	stale   bool  // a publish failed part way: state unknown until Reconcile
	blocked error // continuity lost: permanent
}

// Proposal is one CAS: the exact expected predecessor, the next Control, the
// guard state to bind, and the immutable objects it references that are not
// stored yet. Closures maps each scope-unavailable volume to its closure for
// the loss_hold check (an unknown closure counts as held); Acknowledged and
// SurveyClean carry the D9 source-2 conditions.
type Proposal struct {
	Expected     em.ObjectRef
	Next         em.Control
	Guard        Guard
	Objects      [][]byte
	Closures     map[em.UUID]em.UUID
	Acknowledged bool
	SurveyClean  bool
}

// Enroll is the only operation that creates a registry: it publishes the
// genesis ENROLLED record when neither pointer exists.
func Enroll(ctx context.Context, cfg Config, genesis em.Control, g Guard) (*Registry, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	if cfg.Signer == nil {
		return nil, errors.New("registry: enrollment needs the frontier signer")
	}
	for _, x := range []struct {
		s    Store
		name string
	}{{cfg.Host, CurrentName}, {cfg.Audit, FrontierName}} {
		if _, err := x.s.ReadPointer(ctx, x.name); !errors.Is(err, ErrNotFound) {
			if err == nil {
				return nil, fmt.Errorf("%w: %s exists", ErrEnrolled, x.name)
			}
			return nil, err
		}
	}
	if genesis.Registry != cfg.Registry || genesis.Cluster != cfg.Cluster || genesis.Run != cfg.Run {
		return nil, fmt.Errorf("%w: genesis of another registry", ErrIdentity)
	}
	if genesis.Revision != 1 || g.Revision == 0 {
		return nil, fmt.Errorf("%w: genesis revision %d guard %d", ErrTransition, genesis.Revision, g.Revision)
	}
	b, ref, err := encodeControl(genesis, cfg.Minor)
	if err != nil {
		return nil, err
	}
	r := &Registry{cfg: cfg}
	v, err := r.publish(ctx, nil, genesis, b, ref, g, nil)
	if err != nil {
		return nil, err
	}
	r.cur = v
	return r, nil
}

// Open loads and verifies the registry without writing anything. A missing
// registry is ErrNotEnrolled and lost continuity is ErrContinuity; a pending
// publish opens, but every read and CAS waits for Reconcile.
func Open(ctx context.Context, cfg Config) (*Registry, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	r := &Registry{cfg: cfg}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.reload(ctx); err != nil {
		return nil, err
	}
	return r, nil
}

// Current returns the verified current Control and its ref.
func (r *Registry) Current() (em.Control, em.ObjectRef, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.ready(); err != nil {
		return em.Control{}, em.ObjectRef{}, err
	}
	return r.cur.control, r.cur.ref, nil
}

// CurrentObject returns the exact stored bytes of the current Control and
// its ref, for a consumer that verifies the object itself (the boot gate).
// It writes nothing.
func (r *Registry) CurrentObject(ctx context.Context) ([]byte, em.ObjectRef, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.ready(); err != nil {
		return nil, em.ObjectRef{}, err
	}
	b, err := r.cfg.Host.ReadObject(ctx, r.cur.ref)
	return b, r.cur.ref, err
}

// Object returns the stored bytes of one object the current Control
// references (a grant or a revocation). It writes nothing.
func (r *Registry) Object(ctx context.Context, ref em.ObjectRef) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.ready(); err != nil {
		return nil, err
	}
	return r.cfg.Host.ReadObject(ctx, ref)
}

func (r *Registry) ready() error {
	switch {
	case r.blocked != nil:
		return r.blocked
	case r.stale || r.pending != nil:
		return ErrPending
	}
	return nil
}

// Reconcile re-verifies both stores and completes exactly the identical
// pending publish by replacing CURRENT with the record the frontier names.
// It never selects a lower frontier and cannot clear lost continuity.
func (r *Registry) Reconcile(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.reload(ctx); err != nil {
		return err
	}
	if r.pending == nil {
		return nil
	}
	ptr, err := em.EncodePointer(r.pending.ref)
	if err != nil {
		return err
	}
	if err := r.cfg.Host.ReplacePointer(ctx, CurrentName, ptr); err != nil {
		r.stale = true
		return err
	}
	if err := r.reload(ctx); err != nil {
		return err
	}
	return r.ready()
}

// reload replaces the in-memory state with the verified stores.
func (r *Registry) reload(ctx context.Context) error {
	if r.blocked != nil {
		return r.blocked
	}
	v, pending, err := r.load(ctx)
	if errors.Is(err, ErrContinuity) {
		r.blocked = err
		return err
	}
	if err != nil {
		r.stale = true
		return err
	}
	r.stale, r.pending = false, nil
	if pending {
		r.pending = &v
		return nil
	}
	r.cur = v
	return nil
}

// CAS publishes p.Next if p.Expected is exactly the current record and every
// transition rule holds. The identical retry of an acknowledged or
// reconciled publish returns the same ref. A failure part way leaves the
// registry pending until Reconcile.
func (r *Registry) CAS(ctx context.Context, p Proposal) (em.ObjectRef, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.ready(); err != nil {
		return em.ObjectRef{}, err
	}
	if r.cfg.Signer == nil {
		return em.ObjectRef{}, errors.New("registry: read-only without the frontier signer")
	}
	b, ref, err := encodeControl(p.Next, r.cfg.Minor)
	if err != nil {
		return em.ObjectRef{}, err
	}
	if ref == r.cur.ref && p.Next.Previous != nil && *p.Next.Previous == p.Expected {
		return ref, nil
	}
	if p.Expected != r.cur.ref {
		return em.ObjectRef{}, fmt.Errorf("%w: expected revision is not current %d", ErrConflict, r.cur.control.Revision)
	}
	res, err := newResolver(r.cfg.Host, p.Objects)
	if err != nil {
		return em.ObjectRef{}, err
	}
	if err := r.checkNext(ctx, p, res); err != nil {
		return em.ObjectRef{}, err
	}
	v, err := r.publish(ctx, &r.cur, p.Next, b, ref, p.Guard, res.extra)
	if err != nil {
		r.stale = true
		return em.ObjectRef{}, err
	}
	r.cur = v
	return ref, nil
}

func encodeControl(c em.Control, minor uint16) ([]byte, em.ObjectRef, error) {
	b, err := em.EncodeControlObject(c, minor)
	if err != nil {
		return nil, em.ObjectRef{}, fmt.Errorf("%w: %w", ErrTransition, err)
	}
	ref, err := ObjectRefOf(b)
	return b, ref, err
}

// publish writes the referenced objects and the record, then the signed
// frontier and FRONTIER, then CURRENT, each durable before the next (l.666-672).
func (r *Registry) publish(ctx context.Context, prev *view, c em.Control, b []byte, ref em.ObjectRef, g Guard, extra map[em.ObjectRef][]byte) (view, error) {
	for oref, ob := range extra {
		if err := r.cfg.Host.CreateObject(ctx, oref, ob); err != nil {
			return view{}, err
		}
	}
	if err := r.cfg.Host.CreateObject(ctx, ref, b); err != nil {
		return view{}, err
	}
	f, fb, fref, err := r.signFrontier(prev, c, ref, g)
	if err != nil {
		return view{}, err
	}
	if err := r.cfg.Audit.CreateObject(ctx, fref, fb); err != nil {
		return view{}, err
	}
	if err := r.replace(ctx, r.cfg.Audit, FrontierName, fref); err != nil {
		return view{}, err
	}
	if err := r.replace(ctx, r.cfg.Host, CurrentName, ref); err != nil {
		return view{}, err
	}
	return view{control: c, ref: ref, frontier: f, frontierRef: fref}, nil
}

func (r *Registry) replace(ctx context.Context, s Store, name string, target em.ObjectRef) error {
	ptr, err := em.EncodePointer(target)
	if err != nil {
		return err
	}
	return s.ReplacePointer(ctx, name, ptr)
}
