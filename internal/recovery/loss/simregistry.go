package loss

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Simulation-only registries. internal/coord has the loss_hold and the serial of a rollback (rollback.go), and not those of accept-loss with its
// reservations of several closures, so that L2 transaction runs against
// MemRegistry until W2 adds them to coord (decided 2026-12-12 under the
// owner's delegation; the owner may override).

// ErrCAS is a failed compare in the simulated registry.
var ErrCAS = errors.New("loss: registry compare failed")

// MemRegistry is the simulated coordination registry: per-closure
// reservation revisions, one policy revision, the loss_hold set, the
// cluster-wide namespace serial and the transitions' reservations.
type MemRegistry struct {
	mu           sync.Mutex
	id           record.UUID
	seed         string
	revisions    map[record.UUID]uint64
	policy       uint64
	emergency    bool
	holds        map[record.UUID]record.UUID
	reservations map[record.UUID]Reservation
	serial       uint64
	// Generations and Serials count allocations: a resumed transition must
	// never allocate twice.
	Generations, Serials int
}

// NewMemRegistry starts a registry with policy revision policy.
func NewMemRegistry(id record.UUID, seed string, policy uint64) *MemRegistry {
	return &MemRegistry{id: id, seed: seed, policy: policy, revisions: map[record.UUID]uint64{},
		holds: map[record.UUID]record.UUID{}, reservations: map[record.UUID]Reservation{}}
}

// SetRevision sets a closure's reservation revision.
func (r *MemRegistry) SetRevision(closure record.UUID, rev uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.revisions[closure] = rev
}

// Bump advances a closure's reservation revision (another writer).
func (r *MemRegistry) Bump(closure record.UUID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.revisions[closure]++
}

// RestoreSerial models an etcd snapshot restore that rolls the namespace
// serial counter back to n.
func (r *MemRegistry) RestoreSerial(n uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.serial = n
}

// Hold returns the transition a closure's loss_hold names.
func (r *MemRegistry) Hold(closure record.UUID) (record.UUID, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	t, ok := r.holds[closure]
	return t, ok
}

// Revisions implements Registry.
func (r *MemRegistry) Revisions(_ context.Context, closure record.UUID) (Revisions, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return Revisions{Registry: r.revisions[closure], Policy: r.policy}, nil
}

// Reserve implements Registry: idempotent by transition.
func (r *MemRegistry) Reserve(_ context.Context, q ReserveRequest) (Reservation, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if res, ok := r.reservations[q.Transition]; ok {
		return res, nil
	}
	if q.PolicyRevision != r.policy || r.emergency {
		return Reservation{}, fmt.Errorf("%w: policy revision %d, want %d", ErrCAS, q.PolicyRevision, r.policy)
	}
	r.policy++
	r.holds[q.Closure] = q.Transition
	r.revisions[q.Closure]++
	r.serial++
	r.Generations++
	r.Serials++
	gen := r.uuid(fmt.Sprintf("generation/%d", r.Generations))
	res := Reservation{Revision: r.revisions[q.Closure], Generation: gen,
		Namespace: record.NormalNamespace{Registry: r.id, Generation: gen, Serial: r.serial}}
	res.Digest = sha256.Sum256(fmt.Appendf(nil, "reservation/%s/%s/%d/%s/%d", q.Closure, q.Transition, res.Revision, gen, r.serial))
	r.reservations[q.Transition] = res
	return res, nil
}

// ReleaseHold implements Registry: removes the transition's own hold.
func (r *MemRegistry) ReleaseHold(_ context.Context, closure, transition record.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if t, ok := r.holds[closure]; ok && t == transition {
		delete(r.holds, closure)
		r.policy++
		return nil
	}
	if _, ok := r.reservations[transition]; ok {
		return nil // already released by an earlier attempt of this step
	}
	return fmt.Errorf("%w: no loss_hold for %s", ErrCAS, transition)
}

func (r *MemRegistry) uuid(label string) record.UUID {
	h := sha256.Sum256([]byte(r.seed + "/" + label))
	var id record.UUID
	copy(id[:], h[:16])
	id[0] |= 1
	return id
}

// MemEmergency is the simulated emergency host-side registry.
type MemEmergency struct {
	mu         sync.Mutex
	revision   uint64
	member     bool
	unreadable bool
}

// Register records an emergency intent for a closure member.
func (e *MemEmergency) Register() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.revision++
	e.member = true
}

// End ends the emergency workflow (the member state clears).
func (e *MemEmergency) End() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.revision++
	e.member = false
}

// SetUnreadable makes Observe fail.
func (e *MemEmergency) SetUnreadable(v bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.unreadable = v
}

// Observe implements Emergency.
func (e *MemEmergency) Observe(context.Context, record.UUID) (EmergencyState, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.unreadable {
		return EmergencyState{}, errors.New("loss: emergency registry unreadable")
	}
	return EmergencyState{Revision: e.revision, Member: e.member}, nil
}
