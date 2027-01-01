package coord

// The etcd side of a rollback to a snapshot set (task or3, R4; docs/design/Rollback-in-the-daemon.md, L2 and L7;
// docs/spec/Coordination.md, "Rollback"). L2 and L7 are one transaction each. Both write the policy and what else only a
// controller writes, so the certificate has to be of a user with both roles, as for authority-register. No daemon has one.

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// TriggerRollback is that of the attempt which L2 writes. Reserve takes no such request, and no participant of a takeover
// answers for one.
const TriggerRollback Trigger = 6

// MaxEndedGenerations is how many recovery generations one rollback can end. L2 compares a key of each of them, two of each transition that it
// supersedes, and nine more, and etcd takes 128 of them in one transaction.
const MaxEndedGenerations = 48

// maxLineage is the most authorities that a stored attempt or activation names. They are no operations of the transaction, so only the size of the
// value bounds them: 67 bytes each. A takeover names one of each member, up to MaxClosureMembers. A build from before 2027-01-02 reads 32, and
// refuses an activation with more, so it starts no node behind such a rollback.
const maxLineage = 1600

// MaxRolledBack is how many authorities one rollback can end: it leaves one place in the lineage of the new one for what that begins with. The
// three disks of a volume have up to 1,537 together: 512 each beside the first one (normalnode.maxSuccessorsEver), if they have no other in common.
const MaxRolledBack = maxLineage - 1

var (
	// ErrLossHold means that a rollback has this closure, from its L2 to its L7. Nothing was written. It is an ErrConflict too:
	// a takeover that meets it has lost the race.
	ErrLossHold = fmt.Errorf("%w: a rollback has this closure (loss_hold)", ErrConflict)
	// ErrRollbackSuperseded means that another rollback took the hold over. This transition can never be committed.
	ErrRollbackSuperseded = errors.New("coordination: another rollback superseded this one")
	// ErrGenerationUsed means that etcd or the plan knows the recovery generation already. A rollback needs a new one.
	ErrGenerationUsed = errors.New("coordination: this recovery generation was used before")
	// ErrOtherGeneration means that PutPolicy was given a volume with another recovery generation than the stored policy has.
	ErrOtherGeneration = errors.New("coordination: only a rollback changes the recovery generation of a volume")
)

// LossHold is in the policy from L2 to L7 of a rollback. There is one at a time.
type LossHold struct {
	Closure, Transition fsapi.UUID
	Members             []fsapi.UUID
}

// Loss is the losses/<transition> value. L2 creates it together with the attempt of the same ID, and nothing changes it.
// The attempt has the new history, the predecessors, and the revisions of the policy and the grant that the plan saw.
type Loss struct {
	Format                       uint64
	Cluster, Closure, Transition fsapi.UUID
	Volume                       fsapi.UUID
	Plan                         string       // lowercase hex SHA-256 of the approved plan
	Ended                        []fsapi.UUID // the recovery generations before
	Serial                       uint64       // of the identity namespace
	Sequencer, Partner           Launch
	Activation, Reservation      int64 // the revisions that the plan saw; no reservation is 0
}

// RollbackRequest is what the plan and its terms say, with what the plan saw in etcd. The closure has one volume.
type RollbackRequest struct {
	Transition, Closure, Volume fsapi.UUID
	Plan                        string
	History                     cluster.History // of the volume under the new authority, term 1
	Sequencer, Partner          Launch
	Predecessors                []string     // hashes of the authorities that end; the active one is among them
	Supersedes                  []fsapi.UUID // earlier rollbacks that never came to their L7, and takeovers that never came to their Activate
	Ended                       []fsapi.UUID // each generation that etcd's policy, grant and reservation and the nodes' statements know
	Registry                    uint64       // registry revision of the new authority
	Serial                      uint64       // the highest one that the statements know

	PolicyRevision, GrantRevision, ActivationRevision int64
	ReservationRevision                               int64 // 0 for none
}

// RollbackCommit is what L7 adds. Lineage is that of the new authority: its predecessors and what it begins with.
type RollbackCommit struct {
	Transition fsapi.UUID
	Authority  string
	Lineage    []string
}

// RollbackState says how far a rollback is in etcd.
type RollbackState string

const (
	RollbackHeld       RollbackState = "HELD"       // behind L2: it has the hold
	RollbackCommitted  RollbackState = "COMMITTED"  // behind L7, whatever came later
	RollbackSuperseded RollbackState = "SUPERSEDED" // another one took the hold over
)

// Rollback is what etcd has of one transition. Revision is that of L2.
type Rollback struct {
	State     RollbackState
	Loss      Loss
	Attempt   Attempt
	Revision  int64
	Committed *ActivationRecord // what L7 wrote, nil before
}

// namespaceSerial is the loss-serial value. The serial is one for the whole cluster and never goes back.
type namespaceSerial struct {
	Format              uint64
	Cluster, Transition fsapi.UUID
	Serial              uint64
}

// usedGeneration is the generations/<generation> value. That the key is there is all that counts.
type usedGeneration struct {
	Format                          uint64
	Cluster, Generation, Transition fsapi.UUID
}

func (c *Client) lossKey(t fsapi.UUID) string       { return c.prefix + "losses/" + t.String() }
func (c *Client) committedKey(t fsapi.UUID) string  { return c.lossKey(t) + "/committed" }
func (c *Client) generationKey(g fsapi.UUID) string { return c.prefix + "generations/" + g.String() }
func (c *Client) serialKey() string                 { return c.prefix + "loss-serial" }

// held is ErrLossHold if a rollback has one of volumes. Whoever changes one of them asks, whatever revision of the policy he
// read before: with the new one he would pass the compare.
func (p Policy) held(volumes ...fsapi.UUID) error {
	if p.LossHold != nil && slices.ContainsFunc(volumes, func(v fsapi.UUID) bool { return slices.Contains(p.LossHold.Members, v) }) {
		return fmt.Errorf("%w: transition %s", ErrLossHold, p.LossHold.Transition)
	}
	return nil
}

// keepsGenerations refuses a policy file from before a rollback. Behind it no takeover could reserve, as the grant has the new generation.
func (p Policy) keepsGenerations(stored Policy) error {
	for _, v := range p.Registry.Volumes {
		for _, was := range stored.Registry.Volumes {
			if was.ID == v.ID && was.History.Generation != v.History.Generation {
				return fmt.Errorf("%w: volume %s has %s, and the new policy says %s", ErrOtherGeneration, v.ID, was.History.Generation, v.History.Generation)
			}
		}
	}
	return nil
}

func (h LossHold) validate(registry *cluster.Registry) error {
	if !h.Closure.Valid() || !h.Transition.Valid() || validVolumes(h.Members) != nil {
		return fmt.Errorf("invalid loss_hold")
	}
	for _, v := range h.Members {
		if _, ok := registry.Volume(v); !ok {
			return fmt.Errorf("loss_hold names an unknown volume")
		}
	}
	return nil
}

// GetRollback reads all that etcd has of one transition, at one revision. ErrNotFound: etcd has nothing of it. Either L2 was
// not made, or this etcd was restored from before it.
func (c *Client) GetRollback(ctx context.Context, transition fsapi.UUID) (Rollback, error) {
	if err := c.check(); err != nil {
		return Rollback{}, err
	}
	if !transition.Valid() {
		return Rollback{}, ErrDenied
	}
	r, _, err := c.lookRollback(ctx, transition)
	return r, err
}

func (c *Client) lookRollback(ctx context.Context, t fsapi.UUID) (Rollback, Snapshot, error) {
	v, err := c.store.read(ctx, false, c.prefix+"policy", c.lossKey(t), c.attemptKey(t), c.committedKey(t))
	if err != nil {
		return Rollback{}, Snapshot{}, err
	}
	if v[0].revision == 0 {
		return Rollback{}, Snapshot{}, fmt.Errorf("%w: etcd has no policy", ErrNotFound)
	}
	s, err := c.snapshot(v[0])
	if err != nil {
		return Rollback{}, Snapshot{}, err
	}
	r, err := c.rollback(s, t, v[1], v[2], v[3])
	return r, s, err
}

// rollback puts the records of t together. L2 writes the loss, the attempt and the hold at once, so one without the others is
// no state that this package makes, and nothing goes on from it.
func (c *Client) rollback(s Snapshot, t fsapi.UUID, loss, attempt, committed value) (Rollback, error) {
	holds := s.Policy.LossHold != nil && s.Policy.LossHold.Transition == t
	if loss.revision == 0 && attempt.revision == 0 && committed.revision == 0 && !holds {
		return Rollback{}, fmt.Errorf("%w: rollback %s", ErrNotFound, t)
	}
	l, a, err := c.lossRecords(t, loss, attempt)
	if err != nil {
		return Rollback{}, err
	}
	r := Rollback{State: RollbackSuperseded, Loss: l, Attempt: a, Revision: loss.revision}
	if holds {
		r.State = RollbackHeld
		if h := s.Policy.LossHold; s.Revision != loss.revision || h.Closure != l.Closure || !slices.Equal(h.Members, a.Members) {
			return Rollback{}, fmt.Errorf("the loss_hold is not the one that rollback %s wrote", t)
		}
	}
	if committed.revision != 0 {
		x, err := c.activation(committed, l.Volume)
		if err != nil {
			return Rollback{}, err
		}
		if holds || x.Activation.Attempt != t {
			return Rollback{}, fmt.Errorf("the commit of rollback %s does not fit to its other records", t)
		}
		r.State, r.Committed = RollbackCommitted, &x
	}
	return r, nil
}

func (c *Client) lossRecords(t fsapi.UUID, loss, attempt value) (l Loss, a Attempt, err error) {
	if loss.revision == 0 || loss.revision != attempt.revision {
		return l, a, fmt.Errorf("transition %s is no rollback, or its records are not of one write", t)
	}
	if err := decodeBounded(loss, maxClosureKeyBytes, &l); err != nil {
		return l, a, err
	}
	if err := decodeBounded(attempt, maxAttemptBytes, &a); err != nil {
		return l, a, err
	}
	if l.Cluster != c.cluster || l.Transition != t || a.Cluster != c.cluster || a.Attempt != t || a.validate() != nil || l.validate(a) != nil {
		return l, a, fmt.Errorf("invalid stored rollback %s", t)
	}
	return l, a, nil
}

func (l Loss) validate(a Attempt) error {
	if l.Format != 1 || !l.Closure.Valid() || !validHash(l.Plan) || l.Serial == 0 || l.Activation <= 0 || l.Reservation < 0 ||
		!validLaunch(l.Sequencer) || !validLaunch(l.Partner) || l.Sequencer.Node == l.Partner.Node ||
		len(l.Ended) == 0 || len(l.Ended) > MaxEndedGenerations || !strictlyAscending(l.Ended) || !l.Ended[0].Valid() ||
		a.Trigger != TriggerRollback || !slices.Equal(a.Members, []fsapi.UUID{l.Volume}) || a.Reserved[0].ExpectedGrant == 0 ||
		a.Reserved[0].History.CoordinatorTerm != 1 || slices.Contains(l.Ended, a.Reserved[0].History.Generation) || slices.Contains(a.Supersedes, l.Transition) {
		return fmt.Errorf("invalid rollback: a hash, a launch, a revision, the term, or the ended generations, which are 1 to %d, ascending and not the new one", MaxEndedGenerations)
	}
	return nil
}

func validLaunch(l Launch) bool { return l.Node.Valid() && l.Incarnation.Valid() }

// rollbackRecords are the attempt and the loss of req, still without a serial. The same request always makes the same ones. The
// controller of the attempt is no launch that ever runs, so nobody can ask a node for a step in its name.
func (c *Client) rollbackRecords(req RollbackRequest) (Loss, Attempt, error) {
	a := Attempt{Format: 1, Cluster: c.cluster, Attempt: req.Transition, Controller: Launch{req.Sequencer.Node, req.Transition}, Trigger: TriggerRollback,
		Members: []fsapi.UUID{req.Volume}, Predecessors: slices.Clone(req.Predecessors), Supersedes: slices.Clone(req.Supersedes), PolicyRevision: req.PolicyRevision,
		Reserved: []MemberReservation{{Volume: req.Volume, ExpectedGrant: req.GrantRevision, History: req.History}}}
	l := Loss{Format: 1, Cluster: c.cluster, Closure: req.Closure, Transition: req.Transition, Volume: req.Volume, Plan: req.Plan, Ended: slices.Clone(req.Ended), Serial: 1,
		Sequencer: req.Sequencer, Partner: req.Partner, Activation: req.ActivationRevision, Reservation: req.ReservationRevision}
	if len(a.Supersedes) == 0 {
		a.Supersedes = nil // as it is read back
	}
	if slices.Contains(req.Ended, req.History.Generation) {
		return l, a, fmt.Errorf("%w: %s", ErrGenerationUsed, req.History.Generation)
	}
	if len(req.Predecessors) > MaxRolledBack { // not in validate: what is stored has to stay readable, so that another rollback can supersede it
		return l, a, fmt.Errorf("the plan ends %d authorities, and L7 can commit a lineage with %d of them", len(req.Predecessors), MaxRolledBack)
	}
	return l, a, errors.Join(a.validate(), l.validate(a))
}

// BeginRollback is L2. It compares the policy, the grant, the activation and the reservation with what the plan saw, puts the
// hold into the policy and takes the reservation. It takes one from a rollback or a takeover that req names, and from a takeover
// that has ended; one of another takeover is an ErrRediscover. A named takeover that still runs somewhere can never activate behind
// that: its Activate compares the policy, the hold and the reservation. If it activated first, L2 meets another activation and is an
// ErrConflict. After an uncertain answer it looks again: the same request finds what it wrote, also when that was superseded or
// committed since. ErrUnavailable leaves the outcome open; call it again.
func (c *Client) BeginRollback(ctx context.Context, req RollbackRequest) (Rollback, error) {
	if err := c.check(); err != nil {
		return Rollback{}, err
	}
	if c.capability != Operator {
		return Rollback{}, ErrDenied
	}
	l, a, err := c.rollbackRecords(req)
	if err != nil {
		return Rollback{}, err
	}
	if found, err := c.begun(ctx, l, a); !errors.Is(err, ErrNotFound) {
		return found, err
	}
	checks, updates, err := c.beginTxn(ctx, req, &l, a)
	if err != nil {
		return Rollback{}, err
	}
	revision, err := c.store.commit(ctx, checks, updates)
	if err != nil {
		if found, look := c.begun(ctx, l, a); look == nil || errors.Is(look, ErrRollbackSuperseded) {
			return found, look
		}
		return Rollback{}, err
	}
	return Rollback{State: RollbackHeld, Loss: l, Attempt: a, Revision: revision}, nil
}

// CheckRollback is for the plan: it reads what BeginRollback reads, refuses what that would refuse now, and writes nothing. A user who may
// only read passes it, and is denied at L2.
func (c *Client) CheckRollback(ctx context.Context, req RollbackRequest) error {
	if err := c.check(); err != nil {
		return err
	}
	l, a, err := c.rollbackRecords(req)
	if err != nil {
		return err
	}
	switch _, err := c.GetRollback(ctx, req.Transition); {
	case err == nil:
		return fmt.Errorf("%w: etcd has transition %s already", ErrConflict, req.Transition)
	case !errors.Is(err, ErrNotFound):
		return err
	}
	_, _, err = c.beginTxn(ctx, req, &l, a)
	return err
}

// begun finds what an earlier call for the same records wrote. The serial is the only thing that etcd added.
func (c *Client) begun(ctx context.Context, l Loss, a Attempt) (Rollback, error) {
	r, err := c.GetRollback(ctx, l.Transition)
	if err != nil {
		return Rollback{}, err
	}
	l.Serial = r.Loss.Serial
	if !reflect.DeepEqual(r.Loss, l) || !reflect.DeepEqual(r.Attempt, a) {
		return Rollback{}, fmt.Errorf("%w: etcd has transition %s with another plan", ErrConflict, l.Transition)
	}
	if r.State == RollbackSuperseded {
		return r, ErrRollbackSuperseded
	}
	return r, nil
}

// beginTxn reads at one revision all that L2 depends on, refuses by name what can be told, and gives the transaction, which
// compares every key that was read.
func (c *Client) beginTxn(ctx context.Context, req RollbackRequest, l *Loss, a Attempt) ([]condition, []update, error) {
	history := req.History
	keys := []string{c.prefix + "policy", c.grantKey(req.Volume), c.activationKey(req.Volume), c.reservationKey(req.Volume), c.serialKey(),
		c.generationKey(history.Generation), c.configurationKey(history.Configuration)}
	ended := len(keys)
	for _, g := range req.Ended {
		keys = append(keys, c.generationKey(g))
	}
	earlier := len(keys)
	for _, x := range req.Supersedes {
		keys = append(keys, c.lossKey(x), c.attemptKey(x))
	}
	v, err := c.store.read(ctx, false, keys...)
	if err != nil {
		return nil, nil, err
	}
	if v[5].revision != 0 || v[6].revision != 0 {
		return nil, nil, fmt.Errorf("%w: %s, or its configuration %s", ErrGenerationUsed, history.Generation, history.Configuration)
	}
	s, known, reserved, err := c.asPlanned(req, v)
	if err != nil {
		return nil, nil, err
	}
	for i, x := range req.Supersedes {
		loss, attempt := v[earlier+2*i], v[earlier+2*i+1]
		if loss.revision == 0 && attempt.revision == 0 && x != reserved {
			continue // this etcd was restored from before it; the compare holds that it stays so
		}
		h, err := c.superseded(req, x, loss, attempt)
		if err != nil {
			return nil, nil, err
		}
		known = append(known, h...)
	}
	if err := s.Policy.takesRollback(req, known); err != nil {
		return nil, nil, err
	}
	if l.Serial, err = c.nextSerial(v[4], req.Serial); err != nil {
		return nil, nil, err
	}

	checks := []condition{{c.lossKey(req.Transition), 0}, {c.attemptKey(req.Transition), 0}}
	for i, key := range keys {
		checks = append(checks, condition{key, v[i].revision})
	}
	policy := s.Policy
	policy.LossHold = &LossHold{Closure: req.Closure, Transition: req.Transition, Members: a.Members}
	reservation := Reservation{Format: 1, Cluster: c.cluster, Volume: req.Volume, Attempt: req.Transition, Members: a.Members, History: history}
	var w writes
	w.add(c.prefix+"policy", policy, maxValueBytes)
	w.add(c.lossKey(req.Transition), *l, maxClosureKeyBytes)
	w.add(c.attemptKey(req.Transition), a, maxAttemptBytes)
	w.add(c.reservationKey(req.Volume), reservation, maxClosureKeyBytes)
	w.add(c.configurationKey(history.Configuration), reservation, maxClosureKeyBytes)
	w.add(c.serialKey(), namespaceSerial{1, c.cluster, req.Transition, l.Serial}, maxClosureKeyBytes)
	w.add(c.generationKey(history.Generation), usedGeneration{1, c.cluster, history.Generation, req.Transition}, maxClosureKeyBytes)
	for i, g := range req.Ended { // the policy and the grant forget them with L7
		if v[ended+i].revision == 0 {
			w.add(c.generationKey(g), usedGeneration{1, c.cluster, g, req.Transition}, maxClosureKeyBytes)
		}
	}
	return checks, w.updates, w.err
}

// superseded wants x to be an earlier rollback of this closure, or a takeover of its one volume, and gives what the takeover reserved. What a
// rollback reserved is known without that: the generation has a key, and the epoch is not above that of the reservation.
func (c *Client) superseded(req RollbackRequest, x fsapi.UUID, loss, attempt value) ([]cluster.History, error) {
	if loss.revision == 0 {
		a, err := c.attempt(attempt, x)
		switch {
		case err != nil:
			return nil, err
		case a.Attempt.Trigger == TriggerRollback:
			return nil, fmt.Errorf("rollback %s has an attempt and no loss", x)
		case !slices.Equal(a.Attempt.Members, []fsapi.UUID{req.Volume}): // its other volumes would stay reserved
			return nil, fmt.Errorf("%w: attempt %s is a takeover of other volumes too", ErrRediscover, x)
		}
		return []cluster.History{a.Attempt.Reserved[0].History}, nil
	}
	l, _, err := c.lossRecords(x, loss, attempt)
	if err != nil {
		return nil, err
	}
	if l.Closure != req.Closure || l.Volume != req.Volume {
		return nil, fmt.Errorf("%w: rollback %s is of another closure", ErrRediscover, x)
	}
	return nil, nil
}

// asPlanned holds the policy, the grant, the activation and the reservation, the first four of v, to the request. It gives the histories of the
// grant and the reservation, and the attempt that has the reservation.
func (c *Client) asPlanned(req RollbackRequest, v []value) (s Snapshot, known []cluster.History, reserved fsapi.UUID, err error) {
	if v[0].revision == 0 || v[1].revision == 0 || v[2].revision == 0 {
		return s, known, reserved, fmt.Errorf("%w: etcd names no policy, no grant or no authority for volume %s", ErrConflict, req.Volume)
	}
	if s, err = c.snapshot(v[0]); err != nil {
		return s, known, reserved, err
	}
	hold := s.Policy.LossHold
	if hold != nil && (!slices.Contains(req.Supersedes, hold.Transition) || hold.Closure != req.Closure || !slices.Equal(hold.Members, []fsapi.UUID{req.Volume})) {
		return s, known, reserved, fmt.Errorf("%w: transition %s, which is not superseded here", ErrLossHold, hold.Transition)
	}
	for i, want := range []int64{req.PolicyRevision, req.GrantRevision, req.ActivationRevision, req.ReservationRevision} {
		if v[i].revision != want {
			return s, known, reserved, fmt.Errorf("%w: the %s has revision %d, and the plan saw %d", ErrConflict, [...]string{"policy", "grant", "activation", "reservation"}[i], v[i].revision, want)
		}
	}
	grant, err := c.allocation(v[1], req.Volume)
	if err != nil {
		return s, known, reserved, err
	}
	active, err := c.activation(v[2], req.Volume)
	if err != nil {
		return s, known, reserved, err
	}
	if !slices.Contains(req.Predecessors, active.Activation.Authority) {
		return s, known, reserved, fmt.Errorf("%w: the plan does not end authority %s, which is active", ErrConflict, active.Activation.Authority)
	}
	known = []cluster.History{grant.Grant.History}
	if v[3].revision != 0 {
		r, err := c.reservation(v[3], req.Volume)
		if err != nil {
			return s, known, reserved, err
		}
		owner := active.Activation.Attempt // it made the active authority, so it has ended
		if hold != nil {
			owner = hold.Transition
		}
		reserved = r.Reservation.Attempt
		if reserved != owner && (hold != nil || !slices.Contains(req.Supersedes, reserved)) {
			return s, known, reserved, fmt.Errorf("%w: attempt %s has reserved volume %s, has not ended and is not superseded here", ErrRediscover, reserved, req.Volume)
		}
		known = append(known, r.Reservation.History)
	} else if hold != nil {
		return s, known, reserved, fmt.Errorf("rollback %s has the hold and no reservation", hold.Transition)
	}
	return s, known, reserved, nil
}

// takesRollback also makes sure that nothing of the policy can stop L7, which comes when the old disks are shut.
func (p Policy) takesRollback(req RollbackRequest, known []cluster.History) error {
	volume, err := p.candidate(Request{Volume: req.Volume, Owner: req.Sequencer.Node})
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(volume.Members, func(m cluster.Member) bool { return m.Node == req.Partner.Node }) {
		return fmt.Errorf("%w: the partner is no member of volume %s", ErrDenied, req.Volume)
	}
	if p.Registry.Revision != req.Registry {
		return fmt.Errorf("%w: registry revision %d, not %d", ErrOtherPolicy, p.Registry.Revision, req.Registry)
	}
	for _, v := range p.Registry.Volumes {
		if h := v.History; h.Generation == req.History.Generation || h.Configuration == req.History.Configuration {
			return fmt.Errorf("%w: volume %s has it, or its configuration", ErrGenerationUsed, v.ID)
		}
	}
	for _, h := range append(known, volume.History) {
		if h.Epoch >= req.History.Epoch {
			return fmt.Errorf("epoch %d is not above %d, which etcd knows", req.History.Epoch, h.Epoch)
		}
		if !slices.Contains(req.Ended, h.Generation) {
			return fmt.Errorf("the plan does not end recovery generation %s, which etcd knows", h.Generation)
		}
	}
	_, err = p.rolledBack(req.Volume, req.History)
	return err
}

// rolledBack is the policy of L7.
func (p Policy) rolledBack(volume fsapi.UUID, h cluster.History) (Policy, error) {
	p.LossHold, p.Registry.Volumes = nil, slices.Clone(p.Registry.Volumes)
	for i := range p.Registry.Volumes {
		if p.Registry.Volumes[i].ID == volume {
			p.Registry.Volumes[i].History = h
		}
	}
	return p, p.Validate()
}

// nextSerial is above what etcd and the statements know: an etcd that was restored can know less than the disks.
func (c *Client) nextSerial(v value, known uint64) (uint64, error) {
	if v.revision != 0 {
		var n namespaceSerial
		if err := decodeBounded(v, maxClosureKeyBytes, &n); err != nil {
			return 0, err
		}
		if n.Format != 1 || n.Cluster != c.cluster || !n.Transition.Valid() || n.Serial == 0 {
			return 0, fmt.Errorf("invalid stored namespace serial")
		}
		known = max(known, n.Serial)
	}
	if known+1 == 0 {
		return 0, fmt.Errorf("the namespace serials are used up")
	}
	return known + 1, nil
}

// CommitRollback is the commit of L7. It compares the hold and the records of L2, and the grant, the activation and the
// reservation as L2 left them. It writes the new grant and activation, and the policy with the new history and without the
// hold. The same call again finds what it wrote, also behind a later takeover. ErrNotFound: this etcd does not know the
// rollback. ErrUnavailable leaves the outcome open; call it again.
func (c *Client) CommitRollback(ctx context.Context, req RollbackCommit) (Rollback, error) {
	if err := c.check(); err != nil {
		return Rollback{}, err
	}
	if c.capability != Operator || !req.Transition.Valid() || !validHash(req.Authority) || slices.Contains(req.Lineage, req.Authority) {
		return Rollback{}, ErrDenied
	}
	if err := validHashes(req.Lineage, maxLineage); err != nil {
		return Rollback{}, err
	}
	r, s, err := c.lookRollback(ctx, req.Transition)
	if err != nil {
		return Rollback{}, err
	}
	if r.State != RollbackHeld {
		return r.committedAs(req)
	}
	for _, h := range r.Attempt.Predecessors {
		if !slices.Contains(req.Lineage, h) {
			return Rollback{}, fmt.Errorf("the lineage of the new authority does not have predecessor %s", h)
		}
	}
	reserved, x := r.Attempt.Reserved[0], r.activation(req)
	policy, err := s.Policy.rolledBack(r.Loss.Volume, reserved.History)
	if err != nil {
		return Rollback{}, err
	}
	var w writes
	w.add(c.prefix+"policy", policy, maxValueBytes)
	w.add(c.grantKey(r.Loss.Volume), Grant{Format: 1, Cluster: c.cluster, Volume: r.Loss.Volume, Owner: x.Sequencer.Node, Incarnation: x.Sequencer.Incarnation,
		History: reserved.History, PolicyRevision: s.Revision}, maxClosureKeyBytes)
	w.add(c.activationKey(r.Loss.Volume), x, maxActivationBytes)
	w.add(c.committedKey(req.Transition), x, maxActivationBytes)
	if w.err != nil {
		return Rollback{}, w.err
	}
	revision, err := c.store.commit(ctx, []condition{{c.prefix + "policy", r.Revision}, {c.lossKey(req.Transition), r.Revision}, {c.attemptKey(req.Transition), r.Revision},
		{c.committedKey(req.Transition), 0}, {c.reservationKey(r.Loss.Volume), r.Revision}, {c.grantKey(r.Loss.Volume), reserved.ExpectedGrant},
		{c.activationKey(r.Loss.Volume), r.Loss.Activation}}, w.updates)
	if err != nil {
		if again, _, look := c.lookRollback(ctx, req.Transition); look == nil && again.State != RollbackHeld {
			return again.committedAs(req)
		}
		return Rollback{}, err
	}
	r.State, r.Committed = RollbackCommitted, &ActivationRecord{Activation: x, Revision: revision}
	return r, nil
}

// activation is what L7 writes. There is no manifest of a takeover; the hash of the plan, which binds the terms, is in its place.
func (r Rollback) activation(req RollbackCommit) Activation {
	return Activation{Format: 1, Cluster: r.Loss.Cluster, Volume: r.Loss.Volume, Attempt: r.Loss.Transition, Authority: req.Authority, Manifest: r.Loss.Plan,
		Sequencer: r.Loss.Sequencer, Partner: r.Loss.Partner, Lineage: slices.Clone(req.Lineage)}
}

// committedAs is r if exactly req was committed.
func (r Rollback) committedAs(req RollbackCommit) (Rollback, error) {
	if r.State != RollbackCommitted {
		return Rollback{}, ErrRollbackSuperseded
	}
	if !reflect.DeepEqual(r.Committed.Activation, r.activation(req)) {
		return Rollback{}, fmt.Errorf("%w: rollback %s was committed with authority %s", ErrConflict, req.Transition, r.Committed.Activation.Authority)
	}
	return r, nil
}

// writes are the puts of one transaction, or the first value that is too large.
type writes struct {
	updates []update
	err     error
}

func (w *writes) add(key string, v any, limit int) {
	data, err := encodeBounded(v, limit)
	w.updates, w.err = append(w.updates, update{key, data}), errors.Join(w.err, err)
}
