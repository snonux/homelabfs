package gate

import (
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/transport"
)

// Mode is the installed authorization mode. The zero value denies all.
type Mode uint8

const (
	// DenyAll refuses every stream frame: no policy, an invalid policy, or
	// the etcd mirror in emergency while the registry is not.
	DenyAll Mode = iota
	// NormalMode delegates every frame to the inner normal Authorizer.
	NormalMode
	// EmergencyMode admits only current recovery-only grant transfers.
	EmergencyMode
)

func (m Mode) String() string {
	switch m {
	case DenyAll:
		return "DENY_ALL"
	case NormalMode:
		return "NORMAL"
	case EmergencyMode:
		return "EMERGENCY"
	}
	return fmt.Sprintf("Mode(%d)", uint8(m))
}

// Config is the local transport identity, the other cluster members whose
// sessions Install closes, and the inner normal-mode Authorizer (nil denies
// normal mode too).
type Config struct {
	Local  cluster.Identity
	Peers  []fsapi.UUID
	Normal transport.Authorizer
}

func (c Config) validate() error {
	if !c.Local.Cluster.Valid() || !c.Local.Node.Valid() || !c.Local.Incarnation.Valid() {
		return errors.New("gate: invalid local identity")
	}
	seen := make(map[fsapi.UUID]bool, len(c.Peers))
	for _, p := range c.Peers {
		if !p.Valid() || p == c.Local.Node || seen[p] {
			return errors.New("gate: invalid, local or duplicate peer")
		}
		seen[p] = true
	}
	return nil
}

// Policy is one install: the exact current kind-4 Control bytes, the grant
// (kind 6) and revocation (kind 9) objects it cites, and the linearizably
// read etcd emergency mirror (nil when unknown).
type Policy struct {
	Minor   uint16
	Control []byte
	Objects map[em.ObjectRef][]byte
	Mirror  *coord.Policy
}

// Closer closes transport sessions; *transport.Endpoint implements it.
// ExpectIncarnation closes the peer's sessions and pins the incarnation its
// next handshake must present; a later pin replaces it, and a registry
// install keeps it. Revoke closes the peer's sessions and denies its sockets
// until the next registry install; Install uses it only when a pin fails.
type Closer interface {
	Revoke(peer fsapi.UUID)
	ExpectIncarnation(peer, incarnation fsapi.UUID) error
}

// BarredIncarnation is the reserved incarnation a barred peer is pinned to,
// so its handshakes fail until a grant (or the exit workflow) pins its real
// incarnation. Pinning, not Revoke, keeps a later grant admissible: the
// endpoint lifts a Revoke only on a newer registry install. Real launch
// incarnations are random UUIDs and never equal this value.
var BarredIncarnation = fsapi.UUID{'h', 'f', 's', '-', 'g', 'a', 't', 'e', '-', 'b', 'a', 'r', 'r', 'e', 'd', '!'}

// Authorizer is the emergency transport.Authorizer. It is safe for
// concurrent use; Check never blocks on Install.
type Authorizer struct {
	cfg     Config
	install sync.Mutex // serializes Install and its session closing
	state   atomic.Pointer[compiled]
}

var _ transport.Authorizer = (*Authorizer)(nil)

// New returns an Authorizer that denies everything until Install.
func New(cfg Config) (*Authorizer, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	cfg.Peers = slices.Clone(cfg.Peers)
	a := &Authorizer{cfg: cfg}
	a.state.Store(&compiled{})
	return a, nil
}

// Mode reports the installed mode.
func (a *Authorizer) Mode() Mode { return a.state.Load().mode }

// Barred tells why this node takes no part in normal work now, or nil in normal mode: for what
// comes with no frame that Check sees. It never waits.
func (a *Authorizer) Barred() error {
	switch mode := a.Mode(); mode {
	case NormalMode:
		return nil
	case EmergencyMode:
		return fmt.Errorf("%w: the gate is in mode %s: %w", ErrDenied, mode, ErrInEmergency)
	default:
		return fmt.Errorf("%w: the gate is in mode %s", ErrDenied, mode)
	}
}

// Install replaces the policy and then closes established sessions. A
// policy that does not compile installs DenyAll and bars every peer. A
// Control older than the installed one is refused and changes nothing.
// Repeat Install after every registry install on the endpoint: a registry
// install clears the endpoint's revocations (the fallback below), though
// not its incarnation pins.
func (a *Authorizer) Install(p Policy, closer Closer) error {
	if closer == nil {
		return errors.New("gate: install needs a session closer")
	}
	a.install.Lock()
	defer a.install.Unlock()
	prev := a.state.Load()
	next, err := compile(p, a.cfg.Local)
	if err == nil {
		err = prev.successor(next)
	}
	if errors.Is(err, ErrRollback) {
		return err
	}
	if err != nil {
		// Deny all, keeping the installed high-water mark for rollback checks.
		next = &compiled{registry: prev.registry, revision: prev.revision, control: prev.control}
	}
	a.state.Store(next)
	return errors.Join(err, a.closeSessions(prev, next, closer))
}

// closeSessions pins every peer without a right under next to
// BarredIncarnation and the one peer a grant pairs with to its granted (or
// the designated) incarnation, closing their sessions. An unchanged pairing
// keeps its sessions; Check rechecks every frame against next. A first
// normal install or a normal refresh closes nothing; leaving emergency bars
// every peer, and the exit workflow pins their reconciled incarnations. A
// failed pin falls back to Revoke and is reported.
func (a *Authorizer) closeSessions(prev, next *compiled, closer Closer) error {
	if next.mode == NormalMode && prev.mode != EmergencyMode {
		return nil
	}
	var errs []error
	for _, peer := range a.cfg.Peers {
		inc, ok := next.paired(a.cfg.Local, peer)
		if !ok {
			inc = BarredIncarnation
		} else if old, was := prev.paired(a.cfg.Local, peer); was && old == inc {
			continue
		}
		if err := closer.ExpectIncarnation(peer, inc); err != nil {
			closer.Revoke(peer)
			errs = append(errs, fmt.Errorf("gate: pin %v: %w", peer, err))
		}
	}
	return errors.Join(errs...)
}

// Check authorizes one stream frame for the authenticated peer.
func (a *Authorizer) Check(peer cluster.Identity, f transport.Frame, d transport.Direction) error {
	c := a.state.Load()
	if peer.Cluster != a.cfg.Local.Cluster {
		return fmt.Errorf("%w: peer of another cluster", ErrDenied)
	}
	switch c.mode {
	case NormalMode:
		if a.cfg.Normal == nil {
			return fmt.Errorf("%w: no normal authorizer", ErrDenied)
		}
		return a.cfg.Normal.Check(peer, f, d)
	case EmergencyMode:
		return c.checkRecovery(a.cfg.Local, peer, f, d)
	}
	return fmt.Errorf("%w: no valid policy", ErrDenied)
}
