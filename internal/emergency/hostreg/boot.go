package hostreg

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/emergency/gate"
	"git.buetow.org/homelabfs/internal/emergency/registry"
	"git.buetow.org/homelabfs/internal/fsapi"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/transport"
)

// GuardReader reads the broker's current launch-guard state for one
// launch. An error means no current guard evidence: the boot refuses.
type GuardReader interface {
	Guard(ctx context.Context, self em.NodeLaunch) (registry.Guard, error)
}

var (
	// ErrBootRefused wraps every refusal of the boot gate.
	ErrBootRefused = errors.New("emergency boot gate refused")
	// ErrNoLaunchID: the launch ID is not configured, or is not a nonzero
	// lowercase UUID. Nothing else is ever taken as the launch ID.
	ErrNoLaunchID = errors.New("no launch id configured")
	// ErrNoGuardSource: the process has no launch-guard source.
	ErrNoGuardSource = errors.New("hostreg: no launch-guard source in this process")
)

// Boot is one boot decision that was not a refusal. Its witness is already
// durable.
type Boot struct {
	Outcome  gate.Outcome
	Decision gate.Decision
	self     cluster.Identity
	peers    []fsapi.UUID
	policy   gate.Policy
	auth     *gate.Authorizer
}

// Boot runs the emergency boot gate for this launch before any listener
// exists (Emergency-format rule 5). It loads the enrolled members from the
// binding, the persisted witness, the exact current Control bytes and the
// guard, calls gate.Decide and, unless that refuses, makes the decision's
// witness durable before returning. Every failure is a refusal: no launch
// ID, no witness (plan Q7), an unreadable, pending or rolled-back Control,
// no guard, a failed witness write. A refusal writes nothing.
func (in *Installed) Boot(ctx context.Context, self cluster.Identity, launchID string, guard GuardReader, uid uint32) (*Boot, error) {
	refuse := func(err error) (*Boot, error) { return nil, fmt.Errorf("%w: %w", ErrBootRefused, err) }
	launch, err := parseUUID(launchID)
	if err != nil {
		return refuse(ErrNoLaunchID)
	}
	e := gate.BootEvidence{Self: em.NodeLaunch{Node: em.UUID(self.Node), Incarnation: em.UUID(self.Incarnation), Launch: launch},
		Cluster: em.UUID(self.Cluster), Minor: in.Binding.Minor}
	var peers []fsapi.UUID
	for _, m := range in.Binding.Members {
		id, err := parseUUID(m)
		if err != nil {
			return refuse(err)
		}
		e.Members = append(e.Members, id)
		if fsapi.UUID(id) != self.Node {
			peers = append(peers, fsapi.UUID(id))
		}
	}
	if e.Witness, err = ReadWitness(in.Binding.Witness, uid); err != nil {
		return refuse(err)
	}
	var ref em.ObjectRef
	e.Control, ref, e.ControlErr = in.Registry.CurrentObject(ctx)
	if guard == nil {
		e.GuardErr = ErrNoGuardSource
	} else {
		e.Guard, e.GuardErr = guard.Guard(ctx, e.Self)
	}
	d := gate.Decide(e)
	if d.Outcome == gate.Refuse {
		return refuse(d.Err)
	}
	policy := gate.Policy{Minor: in.Binding.Minor, Control: e.Control, Objects: map[em.ObjectRef][]byte{}}
	c, err := em.DecodeControlObject(e.Control, in.Binding.Minor)
	if err != nil || d.Control != ref {
		return refuse(fmt.Errorf("%w: control changed under the decision", gate.ErrControl))
	}
	for _, list := range [][]em.ObjectRef{c.Grants, c.Revocations} {
		for _, r := range list {
			if policy.Objects[r], err = in.Registry.Object(ctx, r); err != nil {
				return refuse(err)
			}
		}
	}
	// The witness is durable before anything acts on the outcome.
	if d.Witness != e.Witness {
		if err := WriteWitness(in.Binding.Witness, d.Witness); err != nil {
			return refuse(fmt.Errorf("witness not persisted: %w", err))
		}
	}
	return &Boot{Outcome: d.Outcome, Decision: d, self: self, peers: peers, policy: policy}, nil
}

// Active reports whether an emergency is active for this boot: BARRED or
// RECOVERING_EMERGENCY. No normal authority may be installed then.
func (b *Boot) Active() bool { return b.Outcome != gate.Normal }

// Barred is that of this boot's gate, which bars also while it does not exist yet.
func (b *Boot) Barred() error {
	if b.auth == nil {
		return fmt.Errorf("%w: the boot gate has no policy", gate.ErrDenied)
	}
	return b.auth.Barred()
}

// bootAuthorizer is the endpoint Authorizer of a gated boot: the gate
// decides every frame, and a normal session is negotiated only in normal
// mode (transport.Negotiator; the gate itself has no normal capability).
type bootAuthorizer struct {
	gate   *gate.Authorizer
	normal transport.Negotiator
}

func (a bootAuthorizer) Check(peer cluster.Identity, f transport.Frame, d transport.Direction) error {
	return a.gate.Check(peer, f, d)
}

func (a bootAuthorizer) Advertise() ([]byte, error) { return a.normal.Advertise() }

func (a bootAuthorizer) Negotiate(peer cluster.Identity, session fsapi.UUID, descriptor []byte) error {
	if mode := a.gate.Mode(); mode != gate.NormalMode {
		return fmt.Errorf("%w: no normal session in mode %s", gate.ErrDenied, mode)
	}
	return a.normal.Negotiate(peer, session, descriptor)
}

// Authorizer wraps the lifetime's normal Authorizer in the emergency gate.
// Until Install it denies everything.
func (b *Boot) Authorizer(normal transport.Authorizer) (transport.Authorizer, error) {
	n, ok := normal.(transport.Negotiator)
	if !ok {
		return nil, errors.New("hostreg: the boot gate needs a normal Authorizer that negotiates")
	}
	auth, err := gate.New(gate.Config{Local: b.self, Peers: b.peers, Normal: normal})
	if err != nil {
		return nil, err
	}
	b.auth = auth
	return bootAuthorizer{gate: auth, normal: n}, nil
}

// Install installs the decided Control as the gate's policy. With an
// active emergency every enrolled peer is pinned out at sessions (the
// endpoint), except the one a current recovery-only grant pairs.
func (b *Boot) Install(sessions gate.Closer) error {
	if b.auth == nil {
		return errors.New("hostreg: boot gate installed before its authorizer")
	}
	return b.auth.Install(b.policy, sessions)
}
