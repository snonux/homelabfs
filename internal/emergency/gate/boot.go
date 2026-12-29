package gate

import (
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

var (
	// ErrIdentity means the local identity is invalid, not an enrolled member
	// or of another cluster.
	ErrIdentity = errors.New("gate: identity refused")
	// ErrControl means the current Control is missing, unreadable or corrupt.
	ErrControl = errors.New("gate: control unavailable")
	// ErrRollback means the Control or guard is older than a durable witness.
	ErrRollback = errors.New("gate: control or guard rolled back")
	// ErrLineage means the Control conflicts with the witnessed lineage.
	ErrLineage = errors.New("gate: conflicting control lineage")
	// ErrWitness means the local durable witness is malformed.
	ErrWitness = errors.New("gate: malformed witness")
	// ErrGuard means no current launch-guard evidence is available.
	ErrGuard = errors.New("gate: launch guard unavailable")
	// ErrLaunch means the designated node is not the authorized current launch.
	ErrLaunch = errors.New("gate: not the authorized current launch")
	// ErrDenied means the emergency Authorizer refuses a frame or session.
	ErrDenied = errors.New("gate: denied by emergency policy")
	// ErrInEmergency is of Barred: the gate has the policy of an emergency that is active. Without it the
	// gate has no policy that says what there is.
	ErrInEmergency = errors.New("an emergency is active")
)

// Outcome is the boot gate result. The zero value refuses.
type Outcome uint8

const (
	// Refuse blocks network acceptance, client APIs and mount publication.
	Refuse Outcome = iota
	// Normal means no emergency is active; normal startup checks still apply.
	Normal
	// RecoveringEmergency is the designated current launch: replay the
	// selected durable suffix behind gates; this is not ServingReady.
	RecoveringEmergency
	// Barred is every other member while an emergency is active, even with
	// old registry entries, valid transport keys or etcd grants.
	Barred
)

func (o Outcome) String() string {
	switch o {
	case Refuse:
		return "REFUSE"
	case Normal:
		return "NORMAL"
	case RecoveringEmergency:
		return "RECOVERING_EMERGENCY"
	case Barred:
		return "BARRED"
	}
	return fmt.Sprintf("Outcome(%d)", uint8(o))
}

// Witness is the highest emergency control state this node durably
// witnessed with its promises. The zero Witness means none yet.
type Witness struct {
	Registry      em.UUID
	Revision      uint64
	Control       em.ObjectRef // kind 4
	GuardRevision uint64
}

func (w Witness) validate() error {
	if w == (Witness{}) {
		return nil
	}
	if w.Registry.IsZero() || w.Revision == 0 || w.GuardRevision == 0 {
		return fmt.Errorf("%w: incomplete witness", ErrWitness)
	}
	if err := w.Control.Expect(em.KindControl); err != nil {
		return fmt.Errorf("%w: %w", ErrWitness, err)
	}
	return nil
}

// BootEvidence is everything loaded before network acceptance. Control is
// the exact current kind-4 object as the registry's CURRENT names it;
// ControlErr and GuardErr carry load failures (missing, continuity lost,
// pending reconciliation, unreadable broker), each of which refuses.
// Decide checks the guard only for presence and against the witness; it
// does not tie it to Self's launch or to the Control, so the caller must
// load the broker's current guard for this launch.
type BootEvidence struct {
	Self       em.NodeLaunch
	Cluster    em.UUID
	Members    []em.UUID // enrolled members; an old local copy is fine
	Minor      uint16
	Control    []byte
	ControlErr error
	Witness    Witness
	Guard      registry.Guard
	GuardErr   error
}

// Decision is the boot result. Witness is what the caller persists before
// acting on the outcome; it is zero on Refuse.
type Decision struct {
	Outcome                Outcome
	Err                    error
	Generation, Designated em.UUID
	Control                em.ObjectRef
	Witness                Witness
}

// Decide maps the loaded evidence to exactly one outcome. It reads nothing
// and writes nothing; it retains no reference to the evidence.
func Decide(e BootEvidence) Decision {
	if err := checkIdentity(e); err != nil {
		return refuse(err)
	}
	c, ref, err := loadControl(e)
	if err != nil {
		return refuse(err)
	}
	if c.Cluster != e.Cluster {
		return refuse(fmt.Errorf("%w: control of another cluster", ErrIdentity))
	}
	if err := checkWitness(e, c, ref); err != nil {
		return refuse(err)
	}
	d := Decision{Generation: c.Generation, Designated: c.Designated, Control: ref,
		Witness: Witness{Registry: c.Registry, Revision: c.Revision, Control: ref, GuardRevision: e.Guard.Revision}}
	switch {
	case !registry.Active(c.Phase):
		d.Outcome = Normal
	case e.Self.Node != c.Designated:
		d.Outcome = Barred
	case c.Current == nil || *c.Current != e.Self:
		return refuse(fmt.Errorf("%w: designated launch %v", ErrLaunch, c.Current))
	default:
		d.Outcome = RecoveringEmergency
	}
	return d
}

func refuse(err error) Decision { return Decision{Outcome: Refuse, Err: err} }

func checkIdentity(e BootEvidence) error {
	if err := e.Self.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrIdentity, err)
	}
	if e.Cluster.IsZero() || !slices.Contains(e.Members, e.Self.Node) {
		return fmt.Errorf("%w: not an enrolled member", ErrIdentity)
	}
	return nil
}

func loadControl(e BootEvidence) (em.Control, em.ObjectRef, error) {
	if e.ControlErr != nil {
		return em.Control{}, em.ObjectRef{}, fmt.Errorf("%w: %w", ErrControl, e.ControlErr)
	}
	if len(e.Control) == 0 {
		return em.Control{}, em.ObjectRef{}, fmt.Errorf("%w: missing", ErrControl)
	}
	ref, err := registry.ObjectRefOf(e.Control)
	if err != nil {
		return em.Control{}, em.ObjectRef{}, fmt.Errorf("%w: %w", ErrControl, err)
	}
	c, err := em.DecodeControlObject(e.Control, e.Minor)
	if err != nil {
		return em.Control{}, em.ObjectRef{}, fmt.Errorf("%w: %w", ErrControl, err)
	}
	return c, ref, nil
}

// checkWitness refuses a Control or guard below the durable witness and a
// different Control at the witnessed revision (Emergency.md: restoring an
// older control snapshot cannot lower promises).
func checkWitness(e BootEvidence, c em.Control, ref em.ObjectRef) error {
	w := e.Witness
	if err := w.validate(); err != nil {
		return err
	}
	if e.GuardErr != nil {
		return fmt.Errorf("%w: %w", ErrGuard, e.GuardErr)
	}
	if e.Guard.Revision == 0 {
		return fmt.Errorf("%w: missing", ErrGuard)
	}
	if w == (Witness{}) {
		return nil
	}
	switch {
	case w.Registry != c.Registry:
		return fmt.Errorf("%w: control of another registry", ErrLineage)
	case c.Revision < w.Revision:
		return fmt.Errorf("%w: control revision %d below witnessed %d", ErrRollback, c.Revision, w.Revision)
	case c.Revision == w.Revision && ref != w.Control:
		return fmt.Errorf("%w: revision %d names another record", ErrLineage, c.Revision)
	case e.Guard.Revision < w.GuardRevision:
		return fmt.Errorf("%w: guard revision %d below witnessed %d", ErrRollback, e.Guard.Revision, w.GuardRevision)
	}
	return nil
}
