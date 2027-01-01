package restore

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/snapshot"
)

// Route is the restore route a validated set is classified into.
type Route uint8

// Restore routes (Backup-policy.md "Restore routes").
const (
	RouteRejoin   Route = iota + 1 // stale single replica: catch up under the current authority
	RouteRollback                  // whole closure: RESTORE_BASELINE into RC17 L1-L7
)

func (r Route) String() string {
	switch r {
	case RouteRejoin:
		return "rejoin"
	case RouteRollback:
		return "rollback"
	}
	return "unknown"
}

// Reason names why a restore was refused.
type Reason string

// Refusal reasons.
const (
	ReasonSeal         Reason = "seal"         // seal or set digest does not verify
	ReasonManifest     Reason = "manifest"     // manifest or allowlist bytes do not decode canonically
	ReasonForeign      Reason = "foreign"      // another run, cluster or closure
	ReasonBinding      Reason = "binding"      // manifest differs from the set's kind 24 records
	ReasonStorage      Reason = "storage"      // storage entry differs from the allowlist or its hold-ack
	ReasonInventory    Reason = "inventory"    // inventory chain broken or a component not RECEIVED_VERIFIED
	ReasonMissing      Reason = "missing"      // a component is missing, unknown or repeated
	ReasonGUID         Reason = "guid"         // received dataset or snapshot GUID differs
	ReasonPublication  Reason = "publication"  // a restored resource has publication enabled
	ReasonLiveTarget   Reason = "live-target"  // a target is (inside, or holds) a live directory
	ReasonLiveSibling  Reason = "live-sibling" // a restored node's daemon is running
	ReasonServing      Reason = "serving"      // whole-closure restore while a launch serves
	ReasonPartial      Reason = "partial"      // more than one node but not the whole closure
	ReasonCheckpoint   Reason = "checkpoint"   // closure checkpoint or its frames do not verify
	ReasonStream       Reason = "stream"       // an origin stream is not held through its cut
	ReasonCoordination Reason = "coordination" // coordination export differs from the manifest
	ReasonNodeState    Reason = "node-state"   // an allowlist node's daemon state is not given
)

// Refusal is a typed fail-closed verdict: nothing was offered or changed.
type Refusal struct {
	Reason Reason
	Detail string
}

func (r *Refusal) Error() string { return "restore: refused (" + string(r.Reason) + "): " + r.Detail }

func refuse(reason Reason, format string, args ...any) error {
	return &Refusal{Reason: reason, Detail: fmt.Sprintf(format, args...)}
}

// AsRefusal returns the refusal inside err.
func AsRefusal(err error) (*Refusal, bool) {
	var r *Refusal
	ok := errors.As(err, &r)
	return r, ok
}

// Component is one restored storage component: the allowlist node and
// dataset it restores, the new private target it was received into, the
// GUIDs as received, and whether publication is enabled on it (it must not
// be).
type Component struct {
	Node                      record.UUID
	Dataset                   string
	Target                    string
	DatasetGUID, SnapshotGUID uint64
	Publication               bool
}

// Node is one admitted node of the closure as it is now: whether its daemon
// runs (any serving or recovery launch) and its live directories.
type Node struct {
	ID      record.UUID
	Running bool
	Live    []string
}

// Input is everything one validation binds. Cut and Released are the set's
// kind 24 records, Acks its kind 25 records. Checkpoint is the HFSNOBJ
// object of the set's closure checkpoint and CheckpointInputs the facts at
// capture. A set of an authority with transactions has Mixed instead, the start
// that every node had at the cut, and of CheckpointInputs only the authority. Journals holds each restored node's journal target, read only.
// Nodes gives exactly one state per allowlist node; a node without one is
// refused, never read as stopped.
type Input struct {
	Run, Cluster, Closure record.UUID
	Allowlist             []byte
	Manifest, Seal        []byte
	Signer                ed25519.PublicKey
	Inventory             [][]byte
	CutRef, ReleasedRef   record.NormalRef
	Cut, Released         snapshot.Barrier
	Acks                  []snapshot.HoldAck
	Checkpoint            []byte
	CheckpointInputs      closure.Inputs
	Mixed                 *record.MixedClosureCheckpoint
	Coordination          []byte
	Components            []Component
	Journals              map[record.UUID]segment.Backend
	Nodes                 []Node
	Limits                segment.OriginLimits
}

// Result is an accepted restore: its route, the restored nodes, and the set
// facts a RESTORE_BASELINE offer or a catch-up needs. Nothing is published:
// the restored resources stay gated.
type Result struct {
	Route      Route
	Nodes      []record.UUID
	Set        record.UUID
	SetDigest  record.Hash
	Checkpoint record.Hash
	Cuts       []record.NormalCut
	Sources    []record.SourceCut
}

// Validate checks a restored set and classifies it. See the package
// documentation for the order of checks.
func Validate(ctx context.Context, in Input) (Result, error) {
	facts, err := verifySet(in)
	if err != nil {
		return Result{}, err
	}
	restored, err := verifyComponents(in, facts)
	if err != nil {
		return Result{}, err
	}
	route, nodes, err := classify(in, facts, restored)
	if err != nil {
		return Result{}, err
	}
	m, err := verifyHistory(ctx, in, nodes)
	if err != nil {
		return Result{}, err
	}
	if err := verifyCoordination(in, facts); err != nil {
		return Result{}, err
	}
	return Result{Route: route, Nodes: nodes, Set: in.Cut.Set, SetDigest: facts.digest, Checkpoint: *in.Cut.Checkpoint,
		Cuts: append([]record.NormalCut(nil), in.Cut.Cuts...), Sources: append([]record.SourceCut(nil), m.Sources...)}, nil
}
