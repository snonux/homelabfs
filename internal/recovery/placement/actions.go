package placement

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/transport"
)

// Step codes of the placement and admit profiles.
const (
	codeD1 uint16 = 17
	codeD2 uint16 = 18
	codeD5 uint16 = 21
	codeI1 uint16 = 97
	codeI2 uint16 = 98
	codeI3 uint16 = 99
	codeI4 uint16 = 100
	codeI5 uint16 = 101
	codeI6 uint16 = 102
	codeI7 uint16 = 103
	codeI8 uint16 = 104
	codeP1 uint16 = 107
	codeP2 uint16 = 108
	codeV1 uint16 = 113
)

// WAITING reasons of the profile.
const (
	ReasonCatchup    = "catch-up"
	ReasonQuiesce    = "quiesce"
	ReasonOrigin     = "origin-close"
	ReasonReadiness  = "readiness"
	ReasonVoided     = "readiness-voided"
	ReasonPromise    = "promise"
	ReasonManifest   = "manifest"
	ReasonInstall    = "install"
	ReasonActivation = "activation"
	ReasonServe      = "serve"
	ReasonPolicy     = "policy-changed"
	reasonSuccessor  = "successor-authority"
)

// Coordination is the RC10 closure reservation and activation;
// *coord.Client implements it.
type Coordination interface {
	GetPolicy(ctx context.Context) (coord.Snapshot, error)
	GetAttempt(ctx context.Context, attempt record.UUID) (coord.AttemptRecord, error)
	GetReservation(ctx context.Context, volume record.UUID) (coord.ReservationRecord, error)
	GetActivation(ctx context.Context, volume record.UUID) (coord.ActivationRecord, error)
	GetGrant(ctx context.Context, volume record.UUID) (coord.Allocation, error)
	Reserve(ctx context.Context, req coord.ReserveRequest) (coord.AttemptRecord, error)
	Activate(ctx context.Context, req coord.ActivateRequest) (coord.ActivatedClosure, error)
}

// Config binds the actions of one attempt. View returns the current
// observed state; Authority resolves a retained authority object by hash
// (the predecessor stays resolvable after I4). Reserve is the capacity
// reserve a move requires of D.
type Config struct {
	Log            transition.Recorded
	Plan           Plan
	Controller     record.Launch
	PolicyRevision int64
	Coord          Coordination
	Nodes          Nodes
	View           func(context.Context) (View, error)
	Authority      func(context.Context, record.Hash) (record.NormalAuthority, error)
	Reserve        uint64
}

// Actions implements the Discoverer and Installer of a PLACEMENT or ADMIT
// attempt.
type Actions struct{ cfg Config }

var (
	_ transition.Discoverer  = (*Actions)(nil)
	_ transition.Installer   = (*Actions)(nil)
	_ transition.IntentGuard = (*Actions)(nil)
)

// New validates the configuration.
func New(cfg Config) (*Actions, error) {
	if cfg.Log == nil || cfg.Coord == nil || cfg.Nodes == nil || cfg.View == nil || cfg.Authority == nil || !cfg.Controller.Node.Valid() || cfg.PolicyRevision <= 0 {
		return nil, errors.New("placement: incomplete configuration")
	}
	if err := cfg.Plan.shape(); err != nil {
		return nil, err
	}
	if cfg.Plan.Profile == record.PlacementMove && cfg.Reserve == 0 {
		return nil, errors.New("placement: a move needs a capacity reserve")
	}
	return &Actions{cfg: cfg}, nil
}

// Controller returns the transition controller configuration of the
// attempt: these actions for DISCOVERED, INSTALLING and SERVING, and a
// refusing action for the phases the profile never runs.
func (a *Actions) Controller(log *transition.Log, clock transport.Clock, b transition.Backoff) transition.Config {
	return transition.Config{Log: log, Discoverer: a, Closer: unused{}, Surveyor: unused{}, Selector: unused{}, Materializer: unused{},
		Installer: a, Clock: clock, Backoff: b}
}

// unused is the action of CLOSING, SURVEYING, SELECTING and MATERIALIZING:
// nothing closes, no origin reports and A and B stay.
type unused struct{}

var errUnused = errors.New("placement: step outside the placement profile")

func (unused) Participants(context.Context, transition.Request) ([]record.UUID, error) {
	return nil, errUnused
}
func (unused) Perform(context.Context, transition.Request) (transition.Outcome, error) {
	return transition.Outcome{}, errUnused
}
func (unused) Verify(context.Context, transition.Request, []transition.Evidence) (bool, error) {
	return false, errUnused
}

// PastQuiesce reports the point of no return of an attempt log (Takeover, part
// 17): the INTENT of I6, whose answer can be late or lost while A has stopped
// granting. A re-install is past it from its first record on, for the attempt
// that it supersedes was: A's gate may be shut already.
func PastQuiesce(log transition.Recorded) bool {
	return len(Superseded(log)) != 0 || slices.ContainsFunc(log.Records(), func(r transition.Record) bool {
		return r.Type == transition.TypeIntent && r.Step == codeI6
	})
}

// Superseded returns the attempt that a re-install took over from in its
// record store, and nothing for an attempt of any other kind.
func Superseded(log transition.Recorded) []record.UUID {
	for _, r := range log.Records() {
		if r.Header != nil && r.Header.Trigger == transition.TriggerPlacement {
			return slices.Clone(r.Header.Supersedes)
		}
	}
	return nil
}

// Ended reports a terminal controller record.
func Ended(log transition.Recorded) bool {
	recs := log.Records()
	t := recs[len(recs)-1].Type
	return t == transition.TypeFinished || t == transition.TypeSuperseded
}

func (a *Actions) attempt() record.UUID { return a.cfg.Plan.Attempt }

func (a *Actions) move() bool { return a.cfg.Plan.Profile == record.PlacementMove }

func (a *Actions) pred(ctx context.Context) (record.NormalAuthority, error) {
	return a.cfg.Authority(ctx, a.cfg.Plan.Authority)
}

func (a *Actions) key(code uint16, node record.UUID) transition.Key {
	return transition.Key{Attempt: a.attempt(), Code: code, Instance: node}
}

// required is the nodes I8 and I3 need: A, B and D (a re-install has no D).
func (a *Actions) required(pred record.NormalAuthority) []record.UUID {
	out := []record.UUID{pred.Sequencer.Node, pred.OwnerPartner.Node}
	if a.cfg.Plan.Profile != record.PlacementReinstall {
		out = append(out, a.cfg.Plan.Target)
	}
	return out
}

// Participants returns a per-participant step's required instances.
func (a *Actions) Participants(ctx context.Context, r transition.Request) ([]record.UUID, error) {
	pred, err := a.pred(ctx)
	if err != nil {
		return nil, err
	}
	switch r.Step.Code {
	case codeP1, codeP2:
		if a.move() {
			return []record.UUID{a.cfg.Plan.Target}, nil
		}
		return nil, nil
	case codeI6, codeI5:
		return []record.UUID{pred.Sequencer.Node}, nil
	case codeI7:
		q, err := a.quiesced(ctx, pred)
		if err != nil || q.Head == nil {
			return nil, err
		}
		return []record.UUID{*q.Head}, nil
	case codeI8, codeI3:
		return a.required(pred), nil
	case codeI2, codeV1:
		return []record.UUID{pred.Sequencer.Node, pred.OwnerPartner.Node}, nil
	}
	return nil, fmt.Errorf("placement: %s has no participants", r.Step.ID)
}

// Perform runs one step. After D2 every step first reads the closure
// reservation: an attempt that lost it to a superseding attempt ends. From I6
// to I4 a changed policy then needs a person.
func (a *Actions) Perform(ctx context.Context, r transition.Request) (transition.Outcome, error) {
	pred, err := a.pred(ctx)
	if err != nil {
		return transition.Outcome{}, err
	}
	switch r.Step.Code {
	case codeD1:
		return a.discover(ctx, pred, false)
	case codeD2:
		return a.reserve(ctx, pred)
	}
	if lost, err := a.lost(ctx, pred); err != nil || lost {
		return transition.Outcome{Superseded: lost}, err
	}
	if untilActivation(r.Step.Code) {
		if hold, err := a.policyHold(ctx, pred); err != nil || stopped(hold) {
			return hold, err
		}
	}
	switch {
	case r.Step.Code == codeD5:
		return a.discover(ctx, pred, true)
	case r.Step.Code == codeI1:
		return a.successorStep(ctx, pred)
	case r.Step.Code == codeI4:
		return a.activate(ctx, pred)
	case r.Step.Code == codeI7 && r.Instance == nil:
		ev, err := a.quiesceEvidence(ctx, pred)
		return transition.Outcome{Evidence: ev}, err
	case r.Instance == nil:
		return transition.Outcome{}, fmt.Errorf("placement: %s without instance", r.Step.ID)
	}
	return a.participant(ctx, r, pred)
}

// lost reports that the closure reservation names another attempt.
func (a *Actions) lost(ctx context.Context, pred record.NormalAuthority) (bool, error) {
	res, err := a.cfg.Coord.GetReservation(ctx, members(pred)[0])
	if errors.Is(err, coord.ErrNotFound) {
		return false, nil
	}
	return err == nil && res.Reservation.Attempt != a.attempt(), err
}

// activated reports that the activation names this attempt (I4 committed).
func (a *Actions) activated(ctx context.Context, pred record.NormalAuthority) (coord.ActivationRecord, bool, error) {
	act, err := a.cfg.Coord.GetActivation(ctx, members(pred)[0])
	if errors.Is(err, coord.ErrNotFound) {
		return act, false, nil
	}
	return act, err == nil && act.Activation.Attempt == a.attempt(), err
}

// untilActivation reports the steps from the INTENT of I6 to I4.
func untilActivation(code uint16) bool {
	switch code {
	case codeI6, codeI7, codeP2, codeI8, codeI1, codeI2, codeI3, codeI4:
		return true
	}
	return false
}

// policyChanged reports that I4 did not commit and never can: it commits
// under the policy revision of the reservation only, and that one is over. The
// policy is read before the activation, so an I4 that committed just before
// the change is seen.
func (a *Actions) policyChanged(ctx context.Context, pred record.NormalAuthority) (bool, error) {
	rec, err := a.cfg.Coord.GetAttempt(ctx, a.attempt())
	if err != nil {
		return false, err
	}
	policy, err := a.cfg.Coord.GetPolicy(ctx)
	if err != nil || policy.Revision == rec.Attempt.PolicyRevision {
		return false, err
	}
	_, done, err := a.activated(ctx, pred)
	return err == nil && !done, err
}

// policyHold is NEEDS_OPERATOR(policy-changed) of an attempt that can no
// longer end by itself: only a re-install (or a takeover) goes on from here. An
// attempt that was superseded since the last look ends instead: the hold of a
// controller stays until a reload.
func (a *Actions) policyHold(ctx context.Context, pred record.NormalAuthority) (transition.Outcome, error) {
	changed, err := a.policyChanged(ctx, pred)
	if err != nil || !changed {
		return transition.Outcome{}, err
	}
	if lost, err := a.lost(ctx, pred); err != nil || lost {
		return transition.Outcome{Superseded: lost}, err
	}
	return transition.Outcome{Hold: transition.NeedsOperator, Reason: ReasonPolicy}, nil
}

// stopped reports an outcome that is not the way on to the step's evidence.
func stopped(o transition.Outcome) bool { return o.Superseded || o.Hold != transition.Running }

// refused is the outcome of a plan that no longer passes at D1, D2 or D5. A
// move or an admission has touched no gate and ends. A re-install may have
// found A's gate shut, so it ends only when another attempt took over; else it
// stays the live attempt, which waits or which a next re-install names.
func (a *Actions) refused(ctx context.Context, pred record.NormalAuthority, reason string) (transition.Outcome, error) {
	if a.cfg.Plan.Profile != record.PlacementReinstall {
		return transition.Outcome{Superseded: true}, nil
	}
	v, err := a.cfg.View(ctx)
	if err != nil {
		return transition.Outcome{}, err
	}
	// The attempts whose place a re-install of this store took: the plan's, and
	// those it took over from.
	before := slices.Concat(a.cfg.Plan.Supersedes, v.Superseded)
	res, err := a.cfg.Coord.GetReservation(ctx, members(pred)[0])
	if err != nil && !errors.Is(err, coord.ErrNotFound) {
		return transition.Outcome{}, err
	}
	if x := res.Reservation.Attempt; err == nil && x != a.attempt() && !slices.Contains(before, x) {
		return transition.Outcome{Superseded: true}, nil
	}
	switch reason {
	case ReasonRegistry, ReasonPolicy:
		return transition.Outcome{Hold: transition.NeedsOperator, Reason: ReasonPolicy}, nil
	case ReasonPair, ReasonEmergency, ReasonNoSlot:
		return transition.Outcome{Hold: transition.Waiting, Reason: reason}, nil
	}
	// The activated authority is another one. If an attempt from before
	// activated it after all, nobody is left for its V1.
	act, err := a.cfg.Coord.GetActivation(ctx, members(pred)[0])
	if err != nil && !errors.Is(err, coord.ErrNotFound) {
		return transition.Outcome{}, err
	}
	if err == nil && slices.Contains(before, act.Activation.Attempt) {
		return transition.Outcome{Hold: transition.NeedsOperator, Reason: reason}, nil
	}
	return transition.Outcome{Superseded: true}, nil
}

// discover is D1 and D5: the plan preconditions against the current view, and
// at D5 (reserved) the policy of the reservation. A refusal ends the attempt,
// but for a re-install (refused); after its own I4 the check is moot.
func (a *Actions) discover(ctx context.Context, pred record.NormalAuthority, reserved bool) (transition.Outcome, error) {
	if _, done, err := a.activated(ctx, pred); err != nil {
		return transition.Outcome{}, err
	} else if !done {
		v, err := a.cfg.View(ctx)
		if err != nil {
			return transition.Outcome{}, err
		}
		var no *Refusal
		if err := check(a.cfg.Plan, v, true); errors.As(err, &no) {
			return a.refused(ctx, pred, no.Reason)
		} else if err != nil {
			return transition.Outcome{}, err
		}
		if reserved {
			if changed, err := a.policyChanged(ctx, pred); err != nil {
				return transition.Outcome{}, err
			} else if changed {
				return a.refused(ctx, pred, ReasonPolicy)
			}
		}
	}
	return transition.Outcome{Evidence: authorityEvidence(a.cfg.Plan.Authority), Members: members(pred)}, nil
}

func authorityEvidence(h record.Hash) []transition.Evidence {
	return []transition.Evidence{{Class: transition.ClassAuthority, Digest: h}}
}

// reserve is D2: a linearizable read of transitions/<attempt> first, so a
// resend never reserves twice. A plan that loses the reservation race, or
// meets an unfinished attempt it may not supersede, ends without a write. So
// does one whose policy revision is over, but for a re-install (refused).
func (a *Actions) reserve(ctx context.Context, pred record.NormalAuthority) (transition.Outcome, error) {
	rec, err := a.cfg.Coord.GetAttempt(ctx, a.attempt())
	if errors.Is(err, coord.ErrNotFound) {
		req, ok, rerr := a.reserveRequest(ctx, pred)
		if rerr != nil || !ok {
			return transition.Outcome{Superseded: rerr == nil}, rerr
		}
		if rec, err = a.cfg.Coord.Reserve(ctx, req); errors.Is(err, coord.ErrRediscover) {
			if a.cfg.Plan.Profile == record.PlacementReinstall {
				// Perhaps a late reservation of an attempt from before: the
				// next try reads again and tells it from a takeover.
				return transition.Outcome{}, err
			}
			return transition.Outcome{Superseded: true}, nil
		} else if err != nil {
			// Unknown outcome: the read decides. The policy is read first: a
			// reservation that is not there after its policy changed never comes.
			policy, perr := a.cfg.Coord.GetPolicy(ctx)
			rec, err = a.cfg.Coord.GetAttempt(ctx, a.attempt())
			if errors.Is(err, coord.ErrNotFound) && perr == nil && policy.Revision != a.cfg.PolicyRevision {
				return a.refused(ctx, pred, ReasonPolicy)
			}
			if err != nil {
				return transition.Outcome{}, err
			}
		}
	}
	if err != nil {
		return transition.Outcome{}, err
	}
	if rec.Attempt.Trigger != a.cfg.Plan.coordTrigger() || !slices.Equal(rec.Attempt.Members, members(pred)) {
		return transition.Outcome{}, fmt.Errorf("placement: attempt %s is reserved with another trigger or closure", a.attempt())
	}
	return transition.Outcome{Evidence: attemptEvidence(rec)}, nil
}

// reserveRequest names every member's grant revision and supersedes exactly
// the attempts that still reserve a member. Such an attempt must be named by
// the plan (a re-install), known ended or superseded, or the one that activated
// the authority of the plan; otherwise ok is false. An attempt that activated
// another authority is a takeover that may still owe its V1.
func (a *Actions) reserveRequest(ctx context.Context, pred record.NormalAuthority) (coord.ReserveRequest, bool, error) {
	v, err := a.cfg.View(ctx)
	if err != nil {
		return coord.ReserveRequest{}, false, err
	}
	p := a.cfg.Plan
	req := coord.ReserveRequest{Attempt: p.Attempt, Controller: coord.Launch{Node: a.cfg.Controller.Node, Incarnation: a.cfg.Controller.Incarnation},
		Trigger: p.coordTrigger(), Predecessors: []string{hexHash(p.Authority)}, PolicyRevision: a.cfg.PolicyRevision}
	for _, m := range members(pred) {
		grant, err := a.cfg.Coord.GetGrant(ctx, m)
		if err != nil && !errors.Is(err, coord.ErrNotFound) {
			return req, false, err
		}
		req.Members = append(req.Members, coord.MemberRevision{Volume: m, Revision: grant.Revision})
		res, err := a.cfg.Coord.GetReservation(ctx, m)
		if errors.Is(err, coord.ErrNotFound) {
			continue
		}
		if err != nil {
			return req, false, err
		}
		x := res.Reservation.Attempt
		act, aerr := a.cfg.Coord.GetActivation(ctx, m)
		if aerr != nil && !errors.Is(aerr, coord.ErrNotFound) {
			return req, false, aerr
		}
		if !slices.Contains(p.Supersedes, x) && !slices.Contains(v.Ended, x) && !slices.Contains(v.Superseded, x) && (aerr != nil || act.Activation.Attempt != x || act.Activation.Authority != hexHash(p.Authority)) {
			return req, false, nil
		}
		req.Supersedes = append(req.Supersedes, x)
	}
	req.Supersedes = sortedSet(req.Supersedes)
	return req, true, nil
}

func attemptEvidence(rec coord.AttemptRecord) []transition.Evidence {
	return etcdEvidence(reservationDigest(rec), "transitions/"+rec.Attempt.Attempt.String(), rec.Revision)
}

// reservationDigest is the SHA-256 of the exact etcd attempt value (its
// canonical JSON).
func reservationDigest(rec coord.AttemptRecord) record.Hash {
	b, err := json.Marshal(rec.Attempt)
	if err != nil {
		return record.Hash{}
	}
	return sha256.Sum256(b)
}

func etcdEvidence(digest record.Hash, key string, revision int64) []transition.Evidence {
	return []transition.Evidence{{Class: transition.ClassEtcd, Digest: digest, Locator: binary.BigEndian.AppendUint64([]byte(key), uint64(revision))}}
}

// reserved returns the attempt record and every member's reserved history.
func (a *Actions) reserved(ctx context.Context) (coord.AttemptRecord, []Reserved, error) {
	rec, err := a.cfg.Coord.GetAttempt(ctx, a.attempt())
	if err != nil {
		return rec, nil, err
	}
	out := make([]Reserved, 0, len(rec.Attempt.Reserved))
	for _, m := range rec.Attempt.Reserved {
		out = append(out, Reserved{Volume: m.Volume, Epoch: m.History.Epoch, Configuration: m.History.Configuration})
	}
	return rec, out, nil
}

// successor rebuilds the I1 authority and its hash.
func (a *Actions) successor(ctx context.Context, pred record.NormalAuthority) (record.NormalAuthority, record.Hash, error) {
	_, res, err := a.reserved(ctx)
	if err != nil {
		return record.NormalAuthority{}, record.Hash{}, err
	}
	s, err := Successor(pred, a.cfg.Plan, res)
	if err != nil {
		return s, record.Hash{}, err
	}
	h, err := record.NormalAuthorityHash(s)
	return s, h, err
}

func (a *Actions) successorStep(ctx context.Context, pred record.NormalAuthority) (transition.Outcome, error) {
	if hold, err := a.voided(ctx); err != nil || hold.Hold != transition.Running {
		return hold, err
	}
	_, h, err := a.successor(ctx, pred)
	if errors.Is(err, coord.ErrNotFound) || errors.Is(err, context.Canceled) {
		return transition.Outcome{}, err
	}
	if err != nil {
		return transition.Outcome{Hold: transition.NeedsOperator, Reason: reasonSuccessor}, nil
	}
	return transition.Outcome{Evidence: authorityEvidence(h)}, nil
}

// activate is I4, the commit point: one activation transaction for every
// member with the pair unchanged. A linearizable read of the activation
// decides an unknown outcome. A policy that changed since the last look is no
// wait: nothing would ever end it.
func (a *Actions) activate(ctx context.Context, pred record.NormalAuthority) (transition.Outcome, error) {
	act, done, err := a.activated(ctx, pred)
	if err != nil {
		return transition.Outcome{}, err
	}
	if !done {
		if hold, err := a.voided(ctx); err != nil || hold.Hold != transition.Running {
			return hold, err
		}
		req, err := a.activation(ctx, pred)
		if err != nil {
			return transition.Outcome{}, err
		}
		_, aerr := a.cfg.Coord.Activate(ctx, req)
		if act, done, err = a.activated(ctx, pred); err != nil {
			return transition.Outcome{}, err
		}
		if !done {
			if lost, lerr := a.lost(ctx, pred); lerr == nil && lost {
				return transition.Outcome{Superseded: true}, nil
			}
			if hold, err := a.policyHold(ctx, pred); err != nil || stopped(hold) {
				return hold, err
			}
			if aerr != nil && !errors.Is(aerr, coord.ErrConflict) {
				return transition.Outcome{}, aerr
			}
			return transition.Outcome{Hold: transition.Waiting, Reason: ReasonActivation}, nil
		}
	}
	return transition.Outcome{Evidence: activationEvidence(act)}, nil
}

func activationEvidence(act coord.ActivationRecord) []transition.Evidence {
	b, err := json.Marshal(act.Activation)
	if err != nil {
		return nil
	}
	return etcdEvidence(sha256.Sum256(b), "activations/"+act.Activation.Volume.String(), act.Revision)
}

// activation builds the I4 request from the recorded I2 manifest at A.
func (a *Actions) activation(ctx context.Context, pred record.NormalAuthority) (coord.ActivateRequest, error) {
	_, h, err := a.successor(ctx, pred)
	if err != nil {
		return coord.ActivateRequest{}, err
	}
	m, ok, err := a.cfg.Nodes.Answer(ctx, a.key(codeI2, pred.Sequencer.Node), pred.Sequencer.Node)
	if err != nil || !ok || m.Ref == nil {
		return coord.ActivateRequest{}, fmt.Errorf("%w: I2 at A (%v)", transition.ErrPlan, err)
	}
	req := coord.ActivateRequest{Attempt: a.attempt(), Authority: hexHash(h), Manifest: hexHash(m.Ref.SHA256),
		Sequencer: coord.Launch{Node: pred.Sequencer.Node, Incarnation: pred.Sequencer.Incarnation},
		Partner:   coord.Launch{Node: pred.OwnerPartner.Node, Incarnation: pred.OwnerPartner.Incarnation}}
	for _, v := range members(pred) {
		cur, err := a.cfg.Coord.GetActivation(ctx, v)
		if err != nil && !errors.Is(err, coord.ErrNotFound) {
			return req, err
		}
		req.Activations = append(req.Activations, coord.MemberRevision{Volume: v, Revision: cur.Revision})
	}
	return req, nil
}

// Verify re-checks recorded evidence without effect: D1, D5 and I1 against
// the rebuilt value, D2 and I4 against a linearizable read, the participant
// steps against the persisted answer of their key.
func (a *Actions) Verify(ctx context.Context, r transition.Request, ev []transition.Evidence) (bool, error) {
	pred, err := a.pred(ctx)
	if err != nil {
		return false, err
	}
	var want []transition.Evidence
	switch {
	case r.Step.Code == codeD1 || r.Step.Code == codeD5:
		want = authorityEvidence(a.cfg.Plan.Authority)
	case r.Step.Code == codeD2:
		rec, err := a.cfg.Coord.GetAttempt(ctx, a.attempt())
		if err != nil {
			return false, ignoreNotFound(err)
		}
		want = attemptEvidence(rec)
	case r.Step.Code == codeI1:
		_, h, err := a.successor(ctx, pred)
		if err != nil {
			return false, ignoreNotFound(err)
		}
		want = authorityEvidence(h)
	case r.Step.Code == codeI4:
		act, done, err := a.activated(ctx, pred)
		if err != nil {
			return false, err
		}
		if !done {
			// A later attempt that superseded this one after its I4 has
			// overwritten the activation: the recorded COMPLETE stands, and
			// the next step ends the attempt as superseded (Perform, lost).
			// Without a superseding reservation the evidence is missing.
			return a.lost(ctx, pred)
		}
		want = activationEvidence(act)
	case r.Step.Code == codeI7 && r.Instance == nil:
		if want, err = a.quiesceEvidence(ctx, pred); err != nil {
			return false, nil
		}
	case r.Instance != nil:
		ans, ok, err := a.cfg.Nodes.Answer(ctx, a.key(r.Step.Code, *r.Instance), *r.Instance)
		if err != nil || !ok {
			return false, err
		}
		if want, err = evidenceOf(r.Step.Code, ans); err != nil {
			return false, nil
		}
	}
	return want != nil && sameEvidence(transition.SortEvidence(want), ev), nil
}

func ignoreNotFound(err error) error {
	if errors.Is(err, coord.ErrNotFound) {
		return nil
	}
	return err
}

func sameEvidence(a, b []transition.Evidence) bool {
	return slices.EqualFunc(a, b, func(x, y transition.Evidence) bool {
		return x.Class == y.Class && x.Digest == y.Digest && bytes.Equal(x.Locator, y.Locator)
	})
}
