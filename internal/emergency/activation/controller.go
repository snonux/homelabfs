package activation

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// Phase is the controller phase of l.271-278. Each is one registry phase:
// PLANNED is INTENT (plan checked, intent durable, mirror pending), and the
// others carry their own names.
type Phase uint8

const (
	PhaseNone Phase = iota
	PhasePlanned
	PhaseExcluding
	PhaseSelecting
	PhaseLocalDurable
	PhaseActivating
	PhaseEmergencyActive
)

var phaseNames = [...]string{"NONE", "PLANNED", "EXCLUDING", "SELECTING", "LOCAL_DURABLE", "ACTIVATING", "EMERGENCY_ACTIVE"}

func (p Phase) String() string {
	if int(p) < len(phaseNames) {
		return phaseNames[p]
	}
	return fmt.Sprintf("Phase(%d)", p)
}

// PhaseOf maps a registry phase to the controller phase; any phase outside
// activation is PhaseNone.
func PhaseOf(p em.Phase) Phase {
	if p >= em.PhaseIntent && p <= em.PhaseEmergencyActive {
		return Phase(p)
	}
	return PhaseNone
}

// Guards reads the broker launch-guard state every CAS binds.
type Guards interface {
	Guard(ctx context.Context) (registry.Guard, error)
}

// Mirror installs the coordination emergency policy for the plan by its own
// compare-and-swap (G5). It is idempotent: an installed mirror of this
// attempt is success.
type Mirror interface {
	InstallMirror(ctx context.Context, plan em.Plan, planRef em.ObjectRef) error
}

// Exclusion returns the broker's LaunchEvidence object (kind 8) for one
// proposed launch of the plan. It only collects evidence; an error (hung
// stop, lost management, no proof) leaves the attempt waiting.
type Exclusion interface {
	Evidence(ctx context.Context, plan em.Plan, planRef em.ObjectRef, launch em.NodeLaunch) ([]byte, error)
}

// Survey returns the verified all-origin survey of one scope closure. The
// caller verifies every frame; selection only orders verified evidence.
type Survey interface {
	Survey(ctx context.Context, plan em.Plan, closure em.ClosureKey) (selection.Input, error)
}

// Imports is the selected graph of one closure on the designated node: the
// Selection object (kind 3) and its E_IMPORT bodies in slot order.
type Imports struct {
	Transition, Closure em.UUID
	Selection           []byte
	Records             []em.EImport
}

// LocalDurable syncs one closure's selected graph on the designated node.
// It is durable when it returns and idempotent for identical imports.
type LocalDurable interface {
	SyncImports(ctx context.Context, im Imports) error
}

// Activator replays the selected graphs behind closed gates and publishes
// the activation vector (ACTIVATING). It is idempotent per transition.
type Activator interface {
	Activate(ctx context.Context, transition em.UUID, selections []em.ObjectRef) error
}

// Config is one controller. Objects is the registry's host store, read to
// resume an attempt from its record. A nil Verifier is the refusing
// production default (D11).
type Config struct {
	Registry   *registry.Registry
	Objects    registry.Store
	RegistryID em.UUID
	Verifier   em.LaunchEvidenceVerifier
	Guards     Guards
	Mirror     Mirror
	Exclusion  Exclusion
	Survey     Survey
	Local      LocalDurable
	Activator  Activator
	Steps      StepStore
	Now        func() em.Time
}

// Controller drives activation attempts. It holds no attempt state of its
// own: every call reads the registry.
type Controller struct {
	cfg Config
}

// New checks the configuration.
func New(cfg Config) (*Controller, error) {
	switch {
	case cfg.Registry == nil || cfg.Objects == nil || cfg.Steps == nil || cfg.Now == nil:
		return nil, fmt.Errorf("%w: registry, objects, steps and clock are required", ErrConfig)
	case cfg.Guards == nil || cfg.Mirror == nil || cfg.Exclusion == nil || cfg.Survey == nil:
		return nil, fmt.Errorf("%w: guards, mirror, exclusion and survey are required", ErrConfig)
	case cfg.Local == nil || cfg.Activator == nil:
		return nil, fmt.Errorf("%w: local store and activator are required", ErrConfig)
	case cfg.RegistryID.IsZero():
		return nil, fmt.Errorf("%w: registry identity", ErrConfig)
	}
	if cfg.Verifier == nil {
		cfg.Verifier = em.DefaultLaunchEvidenceVerifier()
	}
	return &Controller{cfg: cfg}, nil
}

// current returns the verified current record, completing a pending
// publish first (the identical publish only; registry.Reconcile).
func (c *Controller) current(ctx context.Context) (em.Control, em.ObjectRef, error) {
	ctl, ref, err := c.cfg.Registry.Current()
	if errors.Is(err, registry.ErrPending) {
		if err := c.cfg.Registry.Reconcile(ctx); err != nil {
			return em.Control{}, em.ObjectRef{}, err
		}
		ctl, ref, err = c.cfg.Registry.Current()
	}
	return ctl, ref, err
}

// Status reports the controller phase of transition.
func (c *Controller) Status(ctx context.Context, transition em.UUID) (Phase, error) {
	ctl, _, err := c.current(ctx)
	if err != nil {
		return PhaseNone, err
	}
	if ctl.Transition != transition || ctl.Plan == nil {
		return PhaseNone, fmt.Errorf("%w: %x", ErrUnknownTransition, transition[:4])
	}
	if ctl.Phase == em.PhaseGated {
		return PhaseNone, ErrGated
	}
	return PhaseOf(ctl.Phase), nil
}

func (c *Controller) guard(ctx context.Context) (registry.Guard, error) {
	g, err := c.cfg.Guards.Guard(ctx)
	if err != nil {
		return registry.Guard{}, fmt.Errorf("%w: %w", ErrGuard, err)
	}
	if g.Revision == 0 {
		return registry.Guard{}, fmt.Errorf("%w: revision 0", ErrGuard)
	}
	return g, nil
}
