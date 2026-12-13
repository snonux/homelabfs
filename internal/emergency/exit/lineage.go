package exit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// Floor is the highest earlier normal3 or emergency epoch of one volume;
// every successor epoch must be above it (D7).
type Floor struct {
	Volume em.UUID
	Epoch  uint64
}

// RebuildRequest asks for the new coordination lineage of one exit (step 4):
// bound to the plan's generation and predecessor lineage, with one closure
// reservation per scope closure under the exit's controller launch.
type RebuildRequest struct {
	Exit       em.UUID
	Plan       em.Plan
	Controller em.NodeLaunch
	Floors     []Floor
}

// History is one volume's reserved successor history in the new lineage.
type History struct {
	Volume, Configuration em.UUID
	Epoch, Term           uint64
}

// Rebuilt is the new lineage: the Coordination ExitPrepare binds, the
// policy revision successor authorities name as RegistryRevision, and one
// reserved history per scope volume, sorted by volume.
type Rebuilt struct {
	Coordination em.Coordination
	Revision     uint64
	Histories    []History
}

// ActivateRequest activates one closure's successor authority in the new
// lineage: the authority's canonical hash, its closure manifest digest and
// the pair.
type ActivateRequest struct {
	Exit                em.UUID
	Closure             em.ClosureKey
	Authority, Manifest [32]byte
	A, B                em.NodeLaunch
}

// Lineage is the dedicated coordination rebuilt from independent local
// roots. Rebuild and Activate are idempotent per exit; Check is a
// linearizable read without effect that the activation still matches.
type Lineage interface {
	Rebuild(ctx context.Context, r RebuildRequest) (Rebuilt, error)
	Activate(ctx context.Context, r ActivateRequest) error
	Check(ctx context.Context, r ActivateRequest) error
}

// MemLineageConfig binds a MemLineage: the fresh lineage UUID (never an
// old one) and the static cluster registry its normal policy installs.
type MemLineageConfig struct {
	Lineage  em.UUID
	Registry cluster.Config
}

// MemLineage is a Lineage on the coord memory backend: a new linearizable
// store that never contains old etcd members, revisions or quorum.
type MemLineage struct {
	mu      sync.Mutex
	cfg     MemLineageConfig
	mem     *coord.Memory
	op, ctl *coord.MemoryClient
}

var _ Lineage = (*MemLineage)(nil)

// NewMemLineage creates the empty new lineage.
func NewMemLineage(cfg MemLineageConfig) (*MemLineage, error) {
	if cfg.Lineage.IsZero() {
		return nil, errors.New("exit: lineage needs a UUID")
	}
	mem, err := coord.NewMemory(cfg.Registry.Cluster)
	if err != nil {
		return nil, err
	}
	op, err := mem.Connect(coord.Operator)
	if err != nil {
		return nil, err
	}
	ctl, err := mem.Connect(coord.Controller)
	if err != nil {
		return nil, err
	}
	return &MemLineage{cfg: cfg, mem: mem, op: op, ctl: ctl}, nil
}

// Memory is the underlying simulator, for fault injection.
func (l *MemLineage) Memory() *coord.Memory { return l.mem }

// Controller is a controller-capability client of the lineage.
func (l *MemLineage) Controller() *coord.Client { return l.ctl.Client }

// attemptID is the closure reservation attempt of one exit closure.
func attemptID(exit em.UUID, closure em.UUID) fsapi.UUID {
	h := sha256.Sum256(append(append([]byte("hfs-em16-attempt\x00"), exit[:]...), closure[:]...))
	var u fsapi.UUID
	copy(u[:], h[:])
	return u
}

// Rebuild implements Lineage: install the normal policy once, reserve each
// scope closure once, and report the reserved histories.
func (l *MemLineage) Rebuild(ctx context.Context, r RebuildRequest) (Rebuilt, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	old := r.Plan.Coordination
	if l.cfg.Lineage == old.Lineage || slices.Contains(old.Predecessors, l.cfg.Lineage) {
		return Rebuilt{}, fmt.Errorf("%w: rebuilt lineage reuses an old lineage", ErrSuccessor)
	}
	snap, err := l.policy(ctx, r)
	if err != nil {
		return Rebuilt{}, err
	}
	out := Rebuilt{Revision: uint64(snap.Revision)}
	for _, k := range r.Plan.Scope.Closures {
		a, err := l.reserve(ctx, r, k, snap.Revision)
		if err != nil {
			return Rebuilt{}, err
		}
		for _, m := range a.Reserved {
			out.Histories = append(out.Histories, History{Volume: em.UUID(m.Volume),
				Configuration: em.UUID(m.History.Configuration), Epoch: m.History.Epoch, Term: m.History.CoordinatorTerm})
		}
	}
	slices.SortFunc(out.Histories, func(a, b History) int { return compareUUID(a.Volume, b.Volume) })
	digest, err := json.Marshal(snap.Policy)
	if err != nil {
		return Rebuilt{}, err
	}
	out.Coordination = em.Coordination{Lineage: l.cfg.Lineage, Predecessors: []em.UUID{old.Lineage},
		ConfigurationSHA256: sha256.Sum256(digest)}
	return out, nil
}

// policy installs the normal policy whose volume histories carry the
// emergency generation and each volume's epoch floor, or reads it back.
func (l *MemLineage) policy(ctx context.Context, r RebuildRequest) (coord.Snapshot, error) {
	snap, err := l.op.GetPolicy(ctx)
	if err == nil {
		return snap, nil
	}
	if !errors.Is(err, coord.ErrNotFound) {
		return coord.Snapshot{}, err
	}
	reg := l.cfg.Registry
	reg.Volumes = slices.Clone(reg.Volumes)
	for i := range reg.Volumes {
		v := &reg.Volumes[i]
		floor := uint64(1)
		for _, f := range r.Floors {
			if f.Volume == em.UUID(v.ID) {
				floor = max(floor, f.Epoch)
			}
		}
		base := sha256.Sum256(append([]byte("hfs-em16-base\x00"), v.ID[:]...))
		v.History = cluster.History{Generation: fsapi.UUID(r.Plan.Generation), Epoch: floor, CoordinatorTerm: 1}
		copy(v.History.Configuration[:], base[:])
	}
	return l.op.PutPolicy(ctx, 0, coord.Policy{Format: 1, Registry: reg, Mode: coord.Normal})
}

// reserve reserves one closure, or reads back the reservation a lost reply
// already committed.
func (l *MemLineage) reserve(ctx context.Context, r RebuildRequest, k em.ClosureKey, rev int64) (coord.Attempt, error) {
	id := attemptID(r.Exit, k.Closure)
	if a, err := l.ctl.GetAttempt(ctx, id); err == nil {
		return a.Attempt, nil
	} else if !errors.Is(err, coord.ErrNotFound) {
		return coord.Attempt{}, err
	}
	req := coord.ReserveRequest{Attempt: id, Trigger: coord.TriggerCold, PolicyRevision: rev, Predecessors: predecessorHashes(r.Plan, k),
		Controller: coord.Launch{Node: fsapi.UUID(r.Controller.Node), Incarnation: fsapi.UUID(r.Controller.Incarnation)}}
	for _, v := range k.Volumes {
		req.Members = append(req.Members, coord.MemberRevision{Volume: fsapi.UUID(v)})
	}
	a, err := l.ctl.Reserve(ctx, req)
	return a.Attempt, err
}

// predecessorHashes is the closure's predecessor lineage as the closure
// reservation records it: the tag-3 fence predecessor authorities of its
// volumes, or the exit plan's predecessor record when it has none, as
// sorted lowercase hex.
func predecessorHashes(p em.Plan, k em.ClosureKey) []string {
	var out []string
	for _, f := range p.FencePredecessors {
		if f.Authority.Tag == em.AuthorityNormal3 && slices.Contains(k.Volumes, f.Volume) {
			out = append(out, hex.EncodeToString(f.Authority.Normal3.SHA256[:]))
		}
	}
	if len(out) == 0 {
		out = append(out, hex.EncodeToString(p.ExpectedControl.SHA256[:]))
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func (r ActivateRequest) activation() (fsapi.UUID, coord.Launch, coord.Launch, string) {
	launch := func(l em.NodeLaunch) coord.Launch {
		return coord.Launch{Node: fsapi.UUID(l.Node), Incarnation: fsapi.UUID(l.Incarnation)}
	}
	return attemptID(r.Exit, r.Closure.Closure), launch(r.A), launch(r.B), hex.EncodeToString(r.Authority[:])
}

// Activate implements Lineage: one activation transaction per closure; an
// activation of this attempt already present is success.
func (l *MemLineage) Activate(ctx context.Context, r ActivateRequest) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.check(ctx, r); err == nil {
		return nil
	} else if !errors.Is(err, coord.ErrNotFound) {
		return err
	}
	id, a, b, auth := r.activation()
	req := coord.ActivateRequest{Attempt: id, Authority: auth, Manifest: hex.EncodeToString(r.Manifest[:]), Sequencer: a, Partner: b}
	for _, v := range r.Closure.Volumes {
		req.Activations = append(req.Activations, coord.MemberRevision{Volume: fsapi.UUID(v)})
	}
	_, err := l.ctl.Activate(ctx, req)
	return err
}

// Check implements Lineage.
func (l *MemLineage) Check(ctx context.Context, r ActivateRequest) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.check(ctx, r)
}

func (l *MemLineage) check(ctx context.Context, r ActivateRequest) error {
	id, a, b, auth := r.activation()
	for _, v := range r.Closure.Volumes {
		got, err := l.ctl.GetActivation(ctx, fsapi.UUID(v))
		if err != nil {
			return err
		}
		x := got.Activation
		if x.Attempt != id || x.Sequencer != a || x.Partner != b || x.Authority != auth {
			return fmt.Errorf("%w: activation of volume %x is not this exit's", ErrGated, v[:4])
		}
	}
	return nil
}
