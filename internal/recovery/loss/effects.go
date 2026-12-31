package loss

import (
	"context"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/evidence"
	"git.buetow.org/homelabfs/internal/recovery/fence"
)

// The machine's side effects are interfaces. Every one must be idempotent
// by transition: a crash may repeat any call whose completion was not yet
// recorded, and the retry must return the first call's result.

// Revisions is what L1 compares against the plan.
type Revisions struct {
	Registry, Policy uint64
}

// ReserveRequest is L2's one coordination transaction.
type ReserveRequest struct {
	Closure, Transition record.UUID
	PolicyRevision      uint64
	Predecessors        []record.Hash
}

// Reservation is L2's result: the closure reservation revision and digest,
// the fresh random recovery generation linked to the predecessors, and the
// newly allocated identity namespace.
type Reservation struct {
	Revision   uint64
	Digest     record.Hash
	Generation record.UUID
	Namespace  record.NormalNamespace
}

// Registry is the coordination registry side of accept-loss. Reserve
// compares the policy revision, requires a normal policy, puts
// loss_hold{closure, transition} into the policy (bumping its revision),
// reserves the closure, registers the transition, allocates the recovery
// generation and the next namespace serial, all in one transaction. A retry
// with the same transition returns the same reservation and allocates
// nothing. ReleaseHold removes the loss_hold by CAS at L7.
type Registry interface {
	Revisions(ctx context.Context, closure record.UUID) (Revisions, error)
	Reserve(ctx context.Context, r ReserveRequest) (Reservation, error)
	ReleaseHold(ctx context.Context, closure, transition record.UUID) error
}

// EmergencyState is one read of the emergency host-side registry: its
// revision and whether any closure member has an emergency intent,
// activation or exit.
type EmergencyState struct {
	Revision uint64
	Member   bool
}

// Emergency reads the emergency registry. An error is "cannot be read": the
// step waits.
type Emergency interface {
	Observe(ctx context.Context, closure record.UUID) (EmergencyState, error)
}

// Preserver moves one holder's old stream copy and control root into
// loss-preserved/<transition>/ on the same pool, syncs, and returns the
// SHA-256 of the file-hash manifest. Verify re-hashes the preserved tree.
// Nothing is deleted or rewritten.
type Preserver interface {
	Preserve(ctx context.Context, transition record.UUID, p Preserve) (record.Hash, error)
	Verify(ctx context.Context, transition record.UUID, p Preserve, manifest record.Hash) error
}

// Excluder re-verifies the positive exclusion of one former launch (the
// RC16 routes, fullrestart.Exclude over the current broker view).
type Excluder interface {
	Exclude(ctx context.Context, l record.Launch) evidence.Exclusion
}

// Materializer installs the baseline plus the selected cut into fresh
// private roots on the prospective A and B and returns both verified
// durable receipts (A first).
type Materializer interface {
	Materialize(ctx context.Context, p Plan, r Reservation) ([2]record.Hash, error)
}

// Recorder writes the new-generation stream's first OriginOpen and the
// kind-19 record on A, and a durable copy on B. Read returns what a holder
// durably holds (nil when nothing).
type Recorder interface {
	Write(ctx context.Context, holder record.Launch, open, loss []byte) error
	Read(ctx context.Context, holder record.Launch) (open, loss []byte, err error)
}

// Install is what L7 installs.
type Install struct {
	Authority  record.NormalAuthority
	Namespaces NamespaceSet
	Rejected   []record.LossSuffix
	Loss       []byte
}

// Installer installs the new authority, the namespace set and the rejection
// mapping, and verifies the cache barriers, before the loss_hold goes. Every
// installing node first retires each predecessor authority's volumes in its
// promise store with Install.Loss (promise.Store.Retire, Takeover.md P1d), so
// that no authority over them is admitted again at any epoch.
type Installer interface {
	Install(ctx context.Context, in Install) error
}

// Retirer is for a rollback only (docs/design/Rollback-in-the-daemon.md, L7).
// Every old directory retires each predecessor's volumes in its promise store
// with the kind-19 frame, before any new node has the authority. The nodes that
// install are new and hold no promise about the old generation.
type Retirer interface {
	Retire(ctx context.Context, loss []byte) error
}

// Lineage supplies what the plan does not carry: the predecessor
// authorities (their hashes must be the plan's), the successor authority of
// the new generation, the new A stream, and the transition promise for each
// predecessor (all of one transition and one set of counters, the RC09
// controller's derivation).
type Lineage interface {
	Predecessors() []record.NormalAuthority
	Successor(r Reservation) record.NormalAuthority
	Stream(r Reservation) record.OriginStream
	Promise(pred record.NormalAuthority, transition record.UUID, r Reservation) record.TransitionPromise
}

// Effects bundles every side effect of one machine.
type Effects struct {
	Registry    Registry
	Emergency   Emergency
	Preserver   Preserver
	Excluder    Excluder
	Fences      fence.CompletionLog
	Promises    map[record.UUID]fence.PromiseStore // prospective A and B node -> RC07 store; not used by a rollback
	Retirer     Retirer                            // of a rollback, which needs one
	Materialize Materializer
	Recorder    Recorder
	Installer   Installer
	Lineage     Lineage
	// Evidence returns the current report digest (L1 compares it).
	Evidence func(ctx context.Context) ([32]byte, error)
}
