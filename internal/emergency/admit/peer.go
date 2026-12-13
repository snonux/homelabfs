package admit

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/emergency/gate"
	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/rejoin"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// Operation is something a node may be asked to do under a grant.
type Operation uint8

const (
	// OpReceive receives verified checkpoints and journals into staging.
	OpReceive Operation = iota + 1
	// OpReport reports and preserves old evidence and transfer progress.
	OpReport
	// OpServeRead serves a workload read.
	OpServeRead
	// OpOriginate originates a mutation or sends old suffixes as commits.
	OpOriginate
	// OpAckNormal acknowledges normal client work.
	OpAckNormal
	// OpVote votes normal authority.
	OpVote
	// OpAdvertiseReady advertises serving readiness.
	OpAdvertiseReady
	// OpJoinOldEtcd activates old etcd membership.
	OpJoinOldEtcd
)

// PeerConfig is the admitted member's enrolled identity and this launch.
type PeerConfig struct {
	Self    em.NodeLaunch
	Cluster em.UUID
	Members []em.UUID
	Minor   uint16
}

// Evidence is what the peer loaded before any network acceptance: the exact
// current Control, the grants and revocations it cites, the node's durable
// witness and the broker guard for this launch (see gate.BootEvidence).
type Evidence struct {
	Control    []byte
	ControlErr error
	Objects    map[em.ObjectRef][]byte
	Witness    gate.Witness
	Guard      registry.Guard
	GuardErr   error
}

// Baseline is the private gated staging of the paired clean baseline: the
// RC21 receiver, which *receiver.Receiver implements. StageResync stages
// and never installs.
type Baseline interface {
	Volume() record.UUID
	StageResync(ctx context.Context, rs receiver.Resync) (receiver.Phase, error)
}

// Peer is one recovery-only session of the admitted launch. Its state is
// RAM only: a restart opens a new Peer, which revalidates the grant and
// classifies again. It is for use by one goroutine.
type Peer struct {
	cfg         PeerConfig
	grant       em.Grant
	witness     gate.Witness
	classified  bool
	quarantined error
	closed      error
}

// OpenPeer opens the session only if the boot gate bars this node as a
// non-designated member of an active emergency and grant is the current
// recovery-only grant of exactly this launch.
func OpenPeer(cfg PeerConfig, ev Evidence, grant em.UUID) (*Peer, error) {
	p := &Peer{cfg: cfg}
	g, w, err := p.validate(ev, grant)
	if err != nil {
		return nil, err
	}
	p.grant, p.witness = g, w
	return p, nil
}

func (p *Peer) validate(ev Evidence, grant em.UUID) (em.Grant, gate.Witness, error) {
	d := gate.Decide(gate.BootEvidence{Self: p.cfg.Self, Cluster: p.cfg.Cluster, Members: p.cfg.Members, Minor: p.cfg.Minor,
		Control: ev.Control, ControlErr: ev.ControlErr, Witness: ev.Witness, Guard: ev.Guard, GuardErr: ev.GuardErr})
	if d.Outcome == gate.Refuse {
		return em.Grant{}, gate.Witness{}, fmt.Errorf("%w: boot gate refuses: %w", ErrFence, d.Err)
	}
	if d.Outcome != gate.Barred {
		return em.Grant{}, gate.Witness{}, fmt.Errorf("%w: boot gate %v", ErrFence, d.Outcome)
	}
	c, err := em.DecodeControlObject(ev.Control, p.cfg.Minor)
	if err != nil {
		return em.Grant{}, gate.Witness{}, fmt.Errorf("%w: %w", ErrEvidence, err)
	}
	set, err := loadGrants(c, p.cfg.Minor, func(r em.ObjectRef) ([]byte, error) {
		b, ok := ev.Objects[r]
		if !ok {
			return nil, errors.New("cited object missing")
		}
		return b, nil
	})
	if err != nil {
		return em.Grant{}, gate.Witness{}, err
	}
	g, err := checkGrant(c, set, grant, p.cfg.Self)
	return g, d.Witness, err
}

// Grant returns the validated grant.
func (p *Peer) Grant() em.Grant { return p.grant }

// Witness is the control state this session validated against; the caller
// persists it before acting (gate.Decision.Witness).
func (p *Peer) Witness() gate.Witness { return p.witness }

// Serving is always false: a recovery grant is not a serving role.
func (p *Peer) Serving() bool { return false }

// Ready is always false: the peer never advertises readiness.
func (p *Peer) Ready() bool { return false }

// Refresh revalidates the session against newly loaded evidence, never
// below the witness of the last validation. On any failure the session
// refuses everything until a later Refresh succeeds; staged bytes stay.
func (p *Peer) Refresh(ev Evidence) error {
	if ev.Witness == (gate.Witness{}) {
		ev.Witness = p.witness
	}
	_, w, err := p.validate(ev, p.grant.Grant)
	if err != nil {
		p.closed = err
		return err
	}
	p.witness, p.closed = w, nil
	return nil
}

// Authorize permits only recovery receive and report. Receiving also needs
// an unquarantined session.
func (p *Peer) Authorize(op Operation) error {
	if p.closed != nil {
		return p.closed
	}
	switch op {
	case OpReport:
		return nil
	case OpReceive:
		return p.quarantined
	}
	return fmt.Errorf("%w: operation %d", ErrRecoveryOnly, op)
}

// Reclassify must run before anything is staged. plans are the
// rejoin.Classify results of every old local stream against the selected
// history. Any CONFLICT quarantines: nothing is moved or staged. Otherwise
// preserve moves each divergent suffix aside unchanged (for a real disk,
// segment.QuarantineOriginSuffix); an error leaves the session unclassified
// and a retry starts over, which is safe because preservation is idempotent.
func (p *Peer) Reclassify(ctx context.Context, plans []rejoin.Plan, preserve rejoin.Preserver) error {
	if p.closed != nil {
		return p.closed
	}
	for _, pl := range plans {
		if pl.Quarantined() {
			p.quarantined = fmt.Errorf("%w: stream of origin %x", ErrQuarantined, pl.Stream.Origin[:4])
			return p.quarantined
		}
	}
	for _, pl := range plans {
		if pl.From == 0 {
			continue
		}
		if preserve == nil {
			return fmt.Errorf("%w: a divergent suffix needs a preserver", ErrState)
		}
		if err := preserve(ctx, pl); err != nil {
			return err
		}
	}
	p.classified = true
	return nil
}

// staging reports whether the session may stage now.
func (p *Peer) staging() error {
	switch {
	case p.closed != nil:
		return p.closed
	case p.quarantined != nil:
		return p.quarantined
	case !p.classified:
		return fmt.Errorf("%w: old suffixes are not classified yet", ErrState)
	}
	return nil
}

// StageBaseline advances the private gated staging of the baseline for a
// volume of the grant scope. Only missing verified parts are fetched, so an
// interrupted copy resumes from durable coverage. A backend that reports
// installed state is refused with ErrPublished.
func (p *Peer) StageBaseline(ctx context.Context, b Baseline, rs receiver.Resync) (receiver.Phase, error) {
	if err := p.staging(); err != nil {
		return 0, err
	}
	if v := em.UUID(b.Volume()); !p.grant.Scope.Volumes()[v] {
		return 0, fmt.Errorf("%w: volume %x", ErrScope, v[:4])
	}
	ph, err := b.StageResync(ctx, rs)
	if ph > receiver.PhaseStaged {
		return ph, errors.Join(fmt.Errorf("%w: phase %v", ErrPublished, ph), err)
	}
	return ph, err
}
