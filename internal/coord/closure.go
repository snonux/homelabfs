package coord

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// Closure reservation (Coordination.md "Closure reservation (RC02 addendum)").
// A reservation or activation authorizes starting or continuing a crash
// transition only; it is never serving authority and every Takeover gate
// still applies.

const (
	// MaxClosureMembers keeps reserve and activate within etcd's default 128
	// operations per transaction branch.
	MaxClosureMembers  = 32
	maxAttemptBytes    = 128 << 10
	maxClosureKeyBytes = 8 << 10
	// An activation of a rollback names every authority which it ended, as its attempt does.
	maxActivationBytes = 128 << 10
)

var (
	// ErrRediscover means an existing reservation is not covered by this
	// attempt (a larger or unknown closure) or Supersedes names a stale
	// attempt. Nothing was written; the controller must rediscover.
	ErrRediscover = errors.New("closure reservation requires rediscovery")
	// ErrClosureTooLarge maps to NEEDS_OPERATOR(closure-too-large).
	ErrClosureTooLarge = errors.New("closure exceeds 32 member volumes")
)

// Trigger records why a crash transition attempt started.
type Trigger uint8

const (
	// TriggerSequencer starts from WAITING(sequencer-transition).
	TriggerSequencer Trigger = 1
	// TriggerPartner starts from WAITING(partner-transition); it reserves
	// like any trigger (RC02b: D2 as written, no grant written).
	TriggerPartner Trigger = 2
	// TriggerCold starts from a cold all-node start without a continuous A.
	TriggerCold Trigger = 3
	// TriggerReplace starts from a lost owner partner beside a sequencer that lives and stays (transition.TriggerReplace). A build from
	// before it cannot read an attempt that has it.
	TriggerReplace Trigger = 7
	// TriggerThird starts from a lost node without a role beside a sequencer and a partner that live and stay (transition.TriggerThird). The
	// same holds for a build from before it.
	TriggerThird Trigger = 8
)

// Launch names one daemon incarnation on one node.
type Launch struct{ Node, Incarnation fsapi.UUID }

// MemberRevision pairs a member volume with an exact store revision
// (zero means the key must be absent).
type MemberRevision struct {
	Volume   fsapi.UUID
	Revision int64
}

// MemberReservation is one member's expected predecessor grant revision and
// reserved successor history.
type MemberReservation struct {
	Volume        fsapi.UUID
	ExpectedGrant int64
	History       cluster.History
}

// Attempt is the immutable transitions/<attempt> record.
type Attempt struct {
	Format           uint64
	Cluster, Attempt fsapi.UUID
	Controller       Launch
	Trigger          Trigger
	Members          []fsapi.UUID
	Predecessors     []string
	Supersedes       []fsapi.UUID
	PolicyRevision   int64
	Reserved         []MemberReservation
}

// Reservation is the reservations/<volume> value (also stored, byte for
// byte, under the member's configurations/<uuid>).
type Reservation struct {
	Format                   uint64
	Cluster, Volume, Attempt fsapi.UUID
	Members                  []fsapi.UUID
	History                  cluster.History
}

// Activation is the activations/<volume> value (G-06 pointer (b)).
type Activation struct {
	Format                   uint64
	Cluster, Volume, Attempt fsapi.UUID
	Authority, Manifest      string
	Sequencer, Partner       Launch
	Lineage                  []string
}

// AttemptRecord, ReservationRecord and ActivationRecord carry the key's
// exact modification revision.
type AttemptRecord struct {
	Attempt  Attempt
	Revision int64
}

// ReservationRecord is a reservation and its modification revision.
type ReservationRecord struct {
	Reservation Reservation
	Revision    int64
}

// ActivationRecord is an activation and its modification revision.
type ActivationRecord struct {
	Activation Activation
	Revision   int64
}

// ReserveRequest reserves a whole discovered closure (step D2). Members are
// ascending with each predecessor grant revision; Supersedes must name
// exactly the attempts that currently reserve any member.
type ReserveRequest struct {
	Attempt        fsapi.UUID
	Controller     Launch
	Trigger        Trigger
	Members        []MemberRevision
	Predecessors   []string
	Supersedes     []fsapi.UUID
	PolicyRevision int64
}

// ActivateRequest activates a reserved closure (step I4). Activations gives,
// per member in ascending order, the activations/<volume> revision the
// controller read (zero if absent). The lineage is the attempt's Predecessors.
type ActivateRequest struct {
	Attempt             fsapi.UUID
	Authority, Manifest string
	Sequencer, Partner  Launch
	Activations         []MemberRevision
	Copies              []fsapi.UUID // the nodes with a copy by that authority, if they can be others than the members of the policy
}

// ActivatedClosure is the result of one activation transaction.
type ActivatedClosure struct {
	Revision    int64
	Grants      []Allocation
	Activations []Activation
}

// ClosureAllocator serializes crash transitions over whole closures.
type ClosureAllocator interface {
	Reserve(context.Context, ReserveRequest) (AttemptRecord, error)
	Activate(context.Context, ActivateRequest) (ActivatedClosure, error)
}

var _ ClosureAllocator = (*Client)(nil)

// AttemptKey and ReservationKey are the names under which the evidence of D2 is found again.
func AttemptKey(cluster, attempt fsapi.UUID) string {
	return keyPrefix(cluster) + "transitions/" + attempt.String()
}

// ReservationKey: see AttemptKey.
func ReservationKey(cluster, volume fsapi.UUID) string {
	return keyPrefix(cluster) + "reservations/" + volume.String()
}

// ActivationKey is the name under which the evidence of I4 is found again.
func ActivationKey(cluster, volume fsapi.UUID) string {
	return keyPrefix(cluster) + "activations/" + volume.String()
}

func (c *Client) attemptKey(a fsapi.UUID) string { return c.prefix + "transitions/" + a.String() }
func (c *Client) reservationKey(v fsapi.UUID) string {
	return c.prefix + "reservations/" + v.String()
}
func (c *Client) activationKey(v fsapi.UUID) string {
	return c.prefix + "activations/" + v.String()
}
func (c *Client) configurationKey(id fsapi.UUID) string {
	return c.prefix + "configurations/" + id.String()
}

// GetAttempt reads transitions/<attempt>; it exists exactly when reserve committed.
func (c *Client) GetAttempt(ctx context.Context, attempt fsapi.UUID) (AttemptRecord, error) {
	if err := c.check(); err != nil {
		return AttemptRecord{}, err
	}
	if !attempt.Valid() {
		return AttemptRecord{}, ErrDenied
	}
	v, err := c.store.get(ctx, c.attemptKey(attempt))
	if err != nil {
		return AttemptRecord{}, err
	}
	return c.attempt(v, attempt)
}

func (c *Client) attempt(v value, attempt fsapi.UUID) (AttemptRecord, error) {
	var a Attempt
	if err := decodeBounded(v, maxAttemptBytes, &a); err != nil {
		return AttemptRecord{}, err
	}
	if a.Cluster != c.cluster || a.Attempt != attempt || a.validate() != nil {
		return AttemptRecord{}, fmt.Errorf("invalid stored closure attempt")
	}
	return AttemptRecord{Attempt: a, Revision: v.revision}, nil
}

// GetReservation reads the attempt currently reserving a volume.
func (c *Client) GetReservation(ctx context.Context, volume fsapi.UUID) (ReservationRecord, error) {
	if err := c.check(); err != nil {
		return ReservationRecord{}, err
	}
	if !volume.Valid() {
		return ReservationRecord{}, ErrDenied
	}
	v, err := c.store.get(ctx, c.reservationKey(volume))
	if err != nil {
		return ReservationRecord{}, err
	}
	return c.reservation(v, volume)
}

func (c *Client) reservation(v value, volume fsapi.UUID) (ReservationRecord, error) {
	var r Reservation
	if err := decodeBounded(v, maxClosureKeyBytes, &r); err != nil {
		return ReservationRecord{}, err
	}
	if r.Format != 1 || r.Cluster != c.cluster || r.Volume != volume || !r.Attempt.Valid() || !validHistory(r.History) || validVolumes(r.Members) != nil || !slices.Contains(r.Members, volume) {
		return ReservationRecord{}, fmt.Errorf("invalid stored closure reservation")
	}
	return ReservationRecord{Reservation: r, Revision: v.revision}, nil
}

// GetActivation reads the activated closure authority for a volume. A daemon
// reads it once in STARTING as a hint, never per operation.
func (c *Client) GetActivation(ctx context.Context, volume fsapi.UUID) (ActivationRecord, error) {
	if err := c.check(); err != nil {
		return ActivationRecord{}, err
	}
	if !volume.Valid() {
		return ActivationRecord{}, ErrDenied
	}
	v, err := c.store.get(ctx, c.activationKey(volume))
	if err != nil {
		return ActivationRecord{}, err
	}
	return c.activation(v, volume)
}

func (c *Client) activation(v value, volume fsapi.UUID) (ActivationRecord, error) {
	var a Activation
	if err := decodeBounded(v, maxActivationBytes, &a); err != nil {
		return ActivationRecord{}, err
	}
	if !a.ValidFor(c.cluster, volume) {
		return ActivationRecord{}, fmt.Errorf("invalid stored closure activation")
	}
	return ActivationRecord{Activation: a, Revision: v.revision}, nil
}

// ValidFor checks a stored activation's shape and binding to its key.
// Only its reader knows the revision. The activation is never authority.
func (a Activation) ValidFor(cluster, volume fsapi.UUID) bool {
	return a.Format == 1 && a.Cluster == cluster && cluster.Valid() && a.Volume == volume && volume.Valid() &&
		a.Attempt.Valid() && a.validateRoles() == nil && validHashes(a.Lineage, maxLineage) == nil
}

// Reserve atomically reserves every member of a closure against its exact
// predecessor grant and reservation revisions. It writes no grant. A lost
// reply is an unknown outcome: read GetAttempt before deciding anything.
func (c *Client) Reserve(ctx context.Context, req ReserveRequest) (AttemptRecord, error) {
	if err := c.check(); err != nil {
		return AttemptRecord{}, err
	}
	if c.capability != Controller {
		return AttemptRecord{}, ErrDenied
	}
	if err := req.validate(); err != nil {
		return AttemptRecord{}, err
	}
	snapshot, err := c.GetPolicy(ctx)
	if err != nil {
		return AttemptRecord{}, err
	}
	for _, m := range req.Members {
		if err := snapshot.Policy.held(m.Volume); err != nil {
			return AttemptRecord{}, err
		}
	}
	if snapshot.Revision != req.PolicyRevision {
		return AttemptRecord{}, ErrConflict
	}
	current, err := c.currentReservations(ctx, req)
	if err != nil {
		return AttemptRecord{}, err
	}
	attempt, err := c.buildAttempt(ctx, req, snapshot.Policy, current)
	if err != nil {
		return AttemptRecord{}, err
	}
	checks, updates, err := c.reserveTxn(snapshot.Revision, attempt, current)
	if err != nil {
		return AttemptRecord{}, err
	}
	revision, err := c.store.commit(ctx, checks, updates)
	if err != nil {
		return AttemptRecord{}, err
	}
	return AttemptRecord{Attempt: attempt, Revision: revision}, nil
}

func (t Trigger) valid() bool { return t >= TriggerSequencer && t <= TriggerThird }

func (req ReserveRequest) validate() error {
	if len(req.Members) > MaxClosureMembers {
		return ErrClosureTooLarge
	}
	if !req.Trigger.valid() || req.Trigger == TriggerRollback {
		return fmt.Errorf("invalid closure trigger")
	}
	if !req.Attempt.Valid() || !req.Controller.Node.Valid() || !req.Controller.Incarnation.Valid() || req.PolicyRevision <= 0 {
		return ErrDenied
	}
	volumes := make([]fsapi.UUID, 0, len(req.Members))
	for _, m := range req.Members {
		if m.Revision < 0 {
			return ErrDenied
		}
		volumes = append(volumes, m.Volume)
	}
	if err := validVolumes(volumes); err != nil {
		return err
	}
	if err := validHashes(req.Predecessors, MaxClosureMembers); err != nil {
		return err
	}
	if len(req.Supersedes) > MaxClosureMembers || !strictlyAscending(req.Supersedes) || slices.Contains(req.Supersedes, req.Attempt) {
		return fmt.Errorf("invalid closure supersedes list")
	}
	return nil
}

// currentReservations reads every member's reservation and enforces the
// supersession rule against what was read. The reserve transaction then
// compares exactly these revisions, so the check is against current state.
func (c *Client) currentReservations(ctx context.Context, req ReserveRequest) (map[fsapi.UUID]ReservationRecord, error) {
	current := make(map[fsapi.UUID]ReservationRecord, len(req.Members))
	used := make(map[fsapi.UUID]bool)
	for _, m := range req.Members {
		r, err := c.GetReservation(ctx, m.Volume)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if r.Reservation.Attempt == req.Attempt {
			// A retry of an attempt whose reserve already committed (lost
			// reply): reconcile with GetAttempt, do not rediscover.
			return nil, fmt.Errorf("%w: attempt %s already reserves volume %s", ErrConflict, req.Attempt, m.Volume)
		}
		if err := c.checkSuperseded(ctx, req, r.Reservation); err != nil {
			return nil, err
		}
		current[m.Volume] = r
		used[r.Reservation.Attempt] = true
	}
	for _, x := range req.Supersedes {
		if !used[x] {
			return nil, fmt.Errorf("%w: supersedes names attempt %s that reserves no member", ErrRediscover, x)
		}
	}
	return current, nil
}

func (c *Client) checkSuperseded(ctx context.Context, req ReserveRequest, r Reservation) error {
	if !slices.Contains(req.Supersedes, r.Attempt) {
		return fmt.Errorf("%w: volume %s is reserved by attempt %s", ErrRediscover, r.Volume, r.Attempt)
	}
	x, err := c.GetAttempt(ctx, r.Attempt)
	if err != nil {
		return fmt.Errorf("read reserving attempt: %w", err)
	}
	if !slices.Equal(x.Attempt.Members, r.Members) || !slices.ContainsFunc(x.Attempt.Reserved, func(m MemberReservation) bool { return m.Volume == r.Volume && m.History == r.History }) {
		return fmt.Errorf("reservation of %s disagrees with attempt %s", r.Volume, r.Attempt)
	}
	for _, v := range x.Attempt.Members {
		if !slices.ContainsFunc(req.Members, func(m MemberRevision) bool { return m.Volume == v }) {
			return fmt.Errorf("%w: attempt %s reserves volume %s outside this closure", ErrRediscover, r.Attempt, v)
		}
	}
	return nil
}

// buildAttempt computes the successor histories under Takeover.md P1a: each
// member keeps its recovery generation and gets a fresh configuration, and
// every member gets the same common counters E = 1 + max(Epoch) and
// T = 1 + max(CoordinatorTerm) over the whole closure (policy floors, current
// grants and every superseded reservation).
func (c *Client) buildAttempt(ctx context.Context, req ReserveRequest, p Policy, current map[fsapi.UUID]ReservationRecord) (Attempt, error) {
	if p.Mode != Normal {
		return Attempt{}, ErrDenied
	}
	registry, err := cluster.New(p.Registry)
	if err != nil {
		return Attempt{}, err
	}
	a := Attempt{Format: 1, Cluster: c.cluster, Attempt: req.Attempt, Controller: req.Controller, Trigger: req.Trigger, Predecessors: slices.Clone(req.Predecessors), Supersedes: slices.Clone(req.Supersedes), PolicyRevision: req.PolicyRevision}
	var epoch, term uint64
	for _, m := range req.Members {
		volume, ok := registry.Volume(m.Volume)
		if !ok {
			return Attempt{}, ErrDenied
		}
		var floors []cluster.History
		if r, ok := current[m.Volume]; ok {
			floors = append(floors, r.Reservation.History)
		}
		// Each member's own floor plus one; the maximum over all members is
		// then exactly the common counter pair.
		history, err := c.nextHistory(ctx, m.Volume, m.Revision, volume.History, floors...)
		if err != nil {
			return Attempt{}, err
		}
		epoch, term = max(epoch, history.Epoch), max(term, history.CoordinatorTerm)
		a.Members = append(a.Members, m.Volume)
		a.Reserved = append(a.Reserved, MemberReservation{Volume: m.Volume, ExpectedGrant: m.Revision, History: history})
	}
	fresh := make(map[fsapi.UUID]bool)
	for i := range a.Reserved {
		h := &a.Reserved[i].History
		h.Epoch, h.CoordinatorTerm = epoch, term
		if h.Configuration, err = c.freshConfiguration(p, fresh); err != nil {
			return Attempt{}, err
		}
	}
	return a, nil
}

func (c *Client) freshConfiguration(p Policy, used map[fsapi.UUID]bool) (fsapi.UUID, error) {
	generator := c.newConfiguration
	if generator == nil {
		generator = randomConfiguration
	}
	id, err := generator()
	if err != nil {
		return id, fmt.Errorf("configuration UUID: %w", err)
	}
	if !id.Valid() || used[id] {
		return id, fmt.Errorf("invalid or repeated configuration UUID")
	}
	for _, installed := range p.Registry.Volumes {
		if installed.History.Configuration == id {
			return id, fmt.Errorf("configuration UUID collides with installed history")
		}
	}
	used[id] = true
	return id, nil
}

func (c *Client) reserveTxn(policyRevision int64, a Attempt, current map[fsapi.UUID]ReservationRecord) ([]condition, []update, error) {
	data, err := encodeBounded(a, maxAttemptBytes)
	if err != nil {
		return nil, nil, err
	}
	checks := []condition{{c.prefix + "policy", policyRevision}, {c.attemptKey(a.Attempt), 0}}
	updates := make([]update, 0, 2*len(a.Reserved)+1)
	for _, m := range a.Reserved {
		r := Reservation{Format: 1, Cluster: c.cluster, Volume: m.Volume, Attempt: a.Attempt, Members: slices.Clone(a.Members), History: m.History}
		value, err := encodeBounded(r, maxClosureKeyBytes)
		if err != nil {
			return nil, nil, err
		}
		configuration := c.configurationKey(m.History.Configuration)
		checks = append(checks,
			condition{c.grantKey(m.Volume), m.ExpectedGrant},
			condition{c.reservationKey(m.Volume), current[m.Volume].Revision},
			condition{configuration, 0})
		updates = append(updates, update{configuration, value}, update{c.reservationKey(m.Volume), value})
	}
	return checks, append(updates, update{c.attemptKey(a.Attempt), data}), nil
}

// Activate atomically writes every member's successor grant (owner = the
// sequencer) and activations/<volume>. A superseded attempt can never
// activate. A lost reply is an unknown outcome: read GetActivation.
func (c *Client) Activate(ctx context.Context, req ActivateRequest) (ActivatedClosure, error) {
	if err := c.check(); err != nil {
		return ActivatedClosure{}, err
	}
	if c.capability != Controller || !req.Attempt.Valid() {
		return ActivatedClosure{}, ErrDenied
	}
	act := Activation{Format: 1, Cluster: c.cluster, Attempt: req.Attempt, Authority: req.Authority, Manifest: req.Manifest, Sequencer: req.Sequencer, Partner: req.Partner}
	if err := act.validateRoles(); err != nil {
		return ActivatedClosure{}, err
	}
	record, err := c.GetAttempt(ctx, req.Attempt)
	if err != nil {
		return ActivatedClosure{}, err
	}
	snapshot, err := c.GetPolicy(ctx)
	if err != nil {
		return ActivatedClosure{}, err
	}
	if err := snapshot.Policy.held(record.Attempt.Members...); err != nil {
		return ActivatedClosure{}, err
	}
	if snapshot.Revision != record.Attempt.PolicyRevision {
		return ActivatedClosure{}, ErrConflict
	}
	act.Lineage = slices.Clone(record.Attempt.Predecessors)
	out, checks, updates, err := c.activateTxn(snapshot, record, req, act)
	if err != nil {
		return ActivatedClosure{}, err
	}
	if out.Revision, err = c.store.commit(ctx, checks, updates); err != nil {
		return ActivatedClosure{}, err
	}
	for i := range out.Grants {
		out.Grants[i].Revision = out.Revision
	}
	return out, nil
}

func (c *Client) activateTxn(s Snapshot, record AttemptRecord, req ActivateRequest, act Activation) (ActivatedClosure, []condition, []update, error) {
	a := record.Attempt
	if len(req.Activations) != len(a.Members) {
		return ActivatedClosure{}, nil, nil, fmt.Errorf("activation revisions must cover every member")
	}
	var out ActivatedClosure
	checks := []condition{{c.prefix + "policy", s.Revision}}
	var updates []update
	for i, m := range a.Reserved {
		expected := req.Activations[i]
		if expected.Volume != m.Volume || expected.Revision < 0 {
			return ActivatedClosure{}, nil, nil, fmt.Errorf("activation revisions must match members")
		}
		if err := s.Policy.activates(m.Volume, req); err != nil {
			return ActivatedClosure{}, nil, nil, err
		}
		g := Grant{Format: 1, Cluster: c.cluster, Volume: m.Volume, Owner: req.Sequencer.Node, Incarnation: req.Sequencer.Incarnation, History: m.History, PolicyRevision: a.PolicyRevision}
		member := act
		member.Volume = m.Volume
		grant, err := encode(g)
		if err != nil {
			return ActivatedClosure{}, nil, nil, err
		}
		value, err := encodeBounded(member, maxClosureKeyBytes)
		if err != nil {
			return ActivatedClosure{}, nil, nil, err
		}
		checks = append(checks,
			condition{c.reservationKey(m.Volume), record.Revision},
			condition{c.grantKey(m.Volume), m.ExpectedGrant},
			condition{c.activationKey(m.Volume), expected.Revision})
		updates = append(updates, update{c.grantKey(m.Volume), grant}, update{c.activationKey(m.Volume), value})
		out.Grants = append(out.Grants, Allocation{Grant: g})
		out.Activations = append(out.Activations, member)
	}
	return out, checks, updates, nil
}

func (a Attempt) validate() error {
	if a.Format != 1 || !a.Attempt.Valid() || !a.Controller.Node.Valid() || !a.Controller.Incarnation.Valid() || !a.Trigger.valid() || a.PolicyRevision <= 0 {
		return fmt.Errorf("invalid closure attempt header")
	}
	if err := validVolumes(a.Members); err != nil {
		return err
	}
	most := MaxClosureMembers
	if a.Trigger == TriggerRollback {
		most = maxLineage // an older one of up to 32 has to stay readable
	}
	if err := validHashes(a.Predecessors, most); err != nil {
		return err
	}
	if len(a.Supersedes) > MaxClosureMembers || !strictlyAscending(a.Supersedes) || len(a.Reserved) != len(a.Members) {
		return fmt.Errorf("invalid closure attempt body")
	}
	for i, r := range a.Reserved {
		if r.Volume != a.Members[i] || r.ExpectedGrant < 0 || !validHistory(r.History) {
			return fmt.Errorf("invalid closure attempt reservation")
		}
	}
	return nil
}

func (a Activation) validateRoles() error {
	if !validHash(a.Authority) || !validHash(a.Manifest) {
		return fmt.Errorf("activation hashes must be lowercase hex SHA-256")
	}
	for _, l := range []Launch{a.Sequencer, a.Partner} {
		if !l.Node.Valid() || !l.Incarnation.Valid() {
			return ErrDenied
		}
	}
	if a.Sequencer.Node == a.Partner.Node {
		return fmt.Errorf("sequencer and partner must be different nodes")
	}
	return nil
}

func validHistory(h cluster.History) bool {
	return h.Generation.Valid() && h.Configuration.Valid() && h.Epoch > 0 && h.CoordinatorTerm > 0
}

func validVolumes(volumes []fsapi.UUID) error {
	if len(volumes) > MaxClosureMembers {
		return ErrClosureTooLarge
	}
	if len(volumes) == 0 || !strictlyAscending(volumes) || volumes[0] == (fsapi.UUID{}) {
		return fmt.Errorf("closure members must be 1 to 32 ascending volume UUIDs")
	}
	return nil
}

func validHashes(hashes []string, most int) error {
	if len(hashes) == 0 || len(hashes) > most || !slices.IsSorted(hashes) {
		return fmt.Errorf("predecessor hashes must be 1 to %d ascending", most)
	}
	for i, h := range hashes {
		if !validHash(h) || (i > 0 && hashes[i-1] == h) {
			return fmt.Errorf("predecessor hashes must be unique lowercase hex SHA-256")
		}
	}
	return nil
}

func validHash(h string) bool {
	if len(h) != 64 {
		return false
	}
	for _, r := range h {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

func strictlyAscending(ids []fsapi.UUID) bool {
	for i := 1; i < len(ids); i++ {
		if slices.Compare(ids[i-1][:], ids[i][:]) >= 0 {
			return false
		}
	}
	return true
}

func encodeBounded(v any, limit int) ([]byte, error) {
	data, err := encode(v)
	if err == nil && len(data) > limit {
		err = fmt.Errorf("closure coordination value exceeds %d bytes", limit)
	}
	return data, err
}

func decodeBounded(v value, limit int, dest any) error {
	if v.revision <= 0 || len(v.bytes) > limit {
		return fmt.Errorf("invalid closure coordination value")
	}
	return decode(v.bytes, dest)
}
