package exit

import (
	"context"
	"errors"

	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Guards reads the broker launch-guard state every CAS binds.
type Guards interface {
	Guard(ctx context.Context) (registry.Guard, error)
}

// Reserver holds step 1's closure reservation and deny-default policy for
// the reopening closures in the current coordination. It is idempotent.
type Reserver interface {
	Reserve(ctx context.Context, exit em.UUID, scope em.Scope) error
}

// Freezer closes new mutation and transaction admissions on the survivor
// for the reopening closures, and bounds and resolves accepted work without
// inventing aborts. It is idempotent; an error (an unavailable decision)
// keeps the exit at EXIT_INTENT.
type Freezer interface {
	Freeze(ctx context.Context, exit em.UUID, scope em.Scope) error
}

// Capture is the final cut F of one closure: the cut vector (one position
// per closure volume), the closure's tag-2 authorities, the kind-10
// checkpoint object at F and the offline obligations it pins.
type Capture struct {
	Closure     em.ClosureKey
	Cut         []em.Position
	Authorities []em.AuthorityRef
	Checkpoint  []byte
	Obligations []em.Obligation
}

// Cutter captures F of one closure after the freeze. It must return the
// same capture on retry; the controller stores the first one.
type Cutter interface {
	Capture(ctx context.Context, exit em.UUID, plan em.Plan, closure em.ClosureKey) (Capture, error)
}

// HoldRequest asks one prospective launch to durably hold F of one closure:
// its checkpoint object and cut.
type HoldRequest struct {
	Exit       em.UUID
	To         em.NodeLaunch
	Closure    em.ClosureKey
	Cut        []em.Position
	Checkpoint []byte
}

// InstallRequest asks one pair node to install the successor authorities:
// the ExitPrepare object, the normal3 authority objects it names (HFSNOBJ
// bytes) with one transition promise each, and, at B, the MODE_INSTALL
// vector A wrote.
type InstallRequest struct {
	Exit        em.UUID
	To          em.NodeLaunch
	Prepare     []byte
	Authorities [][]byte
	Promises    []record.TransitionPromise
	ModeInstall []em.RecordRef
}

// InstallAnswer is the node's MODE_INSTALL vector and one new PairReceipt
// per closure checkpoint proving it durable.
type InstallAnswer struct {
	ModeInstall []em.RecordRef
	Receipts    []em.PairReceipt
}

// CommitRequest hands a pair node the published EXIT_COMMITTED record and
// its ExitCommitted object to persist before any gate opens.
type CommitRequest struct {
	Exit      em.UUID
	To        em.NodeLaunch
	Control   []byte
	Committed []byte
}

// Pair reaches the two prospective nodes. Every call is idempotent by
// (exit, launch) and refuses another incarnation of the node.
type Pair interface {
	Hold(ctx context.Context, r HoldRequest) (em.PairReceipt, error)
	Install(ctx context.Context, r InstallRequest) (InstallAnswer, error)
	Commit(ctx context.Context, r CommitRequest) error
	Release(ctx context.Context, to em.NodeLaunch, exit em.UUID) error
}

// Config binds the Controller.
type Config struct {
	Registry   *registry.Registry
	Objects    registry.Store // the registry host store
	RegistryID em.UUID
	Guards     Guards
	Reserver   Reserver
	Freezer    Freezer
	Cutter     Cutter
	Pair       Pair
	Lineage    Lineage
	Steps      StepStore
	Now        func() em.Time
}

func (c Config) validate() error {
	if c.Registry == nil || c.Objects == nil || c.RegistryID.IsZero() || c.Guards == nil || c.Reserver == nil ||
		c.Freezer == nil || c.Cutter == nil || c.Pair == nil || c.Lineage == nil || c.Steps == nil || c.Now == nil {
		return errors.New("exit: incomplete controller configuration")
	}
	return nil
}

// minor is the registry format of exit: 2.1, whose successors are normal3
// authorities (D7). A 2.0 exit installs v1 authorities and is not built.
const minor = em.Minor21

// Controller drives exit attempts on one registry host.
type Controller struct{ cfg Config }

// New validates the configuration.
func New(cfg Config) (*Controller, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &Controller{cfg: cfg}, nil
}
