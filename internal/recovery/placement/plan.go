package placement

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// ErrRefused reports a refused plan. Nothing was reserved, allocated or
// installed.
var ErrRefused = errors.New("placement: plan refused")

// Refusal reasons.
const (
	ReasonShape         = "plan-shape"
	ReasonClosure       = "closure"
	ReasonAuthority     = "stale-authority"
	ReasonRegistry      = "stale-registry"
	ReasonEmergency     = "emergency-or-loss-hold"
	ReasonLive          = "live-attempt"
	ReasonReinstall     = "reinstall-target"
	ReasonVolume        = "volume-not-member"
	ReasonTargetPending = "target-pending"
	ReasonTargetNotInS  = "target-not-in-s"
	ReasonAdmitted      = "target-already-in-s"
	ReasonTargetDown    = "target-not-alive"
	ReasonLeavingNotInR = "leaving-not-in-r"
	ReasonLeavingPair   = "leaving-is-a-or-b"
	ReasonTargetInR     = "target-in-r"
	ReasonPair          = "pair-continuity"
	ReasonNotInR        = "not-in-r-of-every-member"
	ReasonNoSlot        = "volume-without-slot"
)

// Refusal is a refused plan or pair with its reason.
type Refusal struct{ Reason string }

func (r *Refusal) Error() string        { return "placement: plan refused: " + r.Reason }
func (r *Refusal) Is(target error) bool { return target == ErrRefused }

func refuse(reason string) error { return &Refusal{Reason: reason} }

// Plan is the operator plan of one attempt, bound to the observed installed
// authority hash and registry revision. Profile is record.PlacementMove,
// PlacementAdmit or PlacementReinstall. A move names Volume, Leaving (X) and
// Target (D); an admit names Target; a re-install names neither and
// supersedes exactly the stuck placement attempt.
type Plan struct {
	Attempt          record.UUID
	Profile          uint8
	Closure          record.UUID
	Volume           record.UUID
	Leaving, Target  record.UUID
	Authority        record.Hash
	RegistryRevision uint64
	Supersedes       []record.UUID
}

// FromAuthorization converts policy format 2's Placement allocation.
func FromAuthorization(a coord.PlacementAuthorization) (Plan, error) {
	raw, err := hex.DecodeString(a.Authority)
	if err != nil || len(raw) != len(record.Hash{}) {
		return Plan{}, refuse(ReasonShape)
	}
	p := Plan{Attempt: a.Attempt, Closure: a.Closure, Volume: a.Volume, Leaving: a.Leaving, Target: a.Target,
		RegistryRevision: a.RegistryRevision, Supersedes: slices.Clone(a.Supersedes)}
	copy(p.Authority[:], raw)
	switch {
	case a.Trigger == coord.TriggerAdmit:
		p.Profile = record.PlacementAdmit
	case a.Trigger == coord.TriggerPlacement && a.Target == (record.UUID{}):
		p.Profile = record.PlacementReinstall
	case a.Trigger == coord.TriggerPlacement:
		p.Profile = record.PlacementMove
	default:
		return Plan{}, refuse(ReasonShape)
	}
	return p, p.shape()
}

// Trigger is the attempt trigger of the plan's profile.
func (p Plan) Trigger() transition.Trigger {
	if p.Profile == record.PlacementAdmit {
		return transition.TriggerAdmit
	}
	return transition.TriggerPlacement
}

func (p Plan) coordTrigger() coord.Trigger {
	if p.Profile == record.PlacementAdmit {
		return coord.TriggerAdmit
	}
	return coord.TriggerPlacement
}

// shape checks which fields each profile names. A move without a leaving
// replica would grow R(V) and is refused here.
func (p Plan) shape() error {
	var zero record.UUID
	ok := p.Attempt.Valid() && p.Closure.Valid()
	switch p.Profile {
	case record.PlacementMove:
		ok = ok && p.Volume.Valid() && p.Leaving.Valid() && p.Target.Valid() && len(p.Supersedes) == 0
	case record.PlacementAdmit:
		ok = ok && p.Volume == zero && p.Leaving == zero && p.Target.Valid() && len(p.Supersedes) == 0
	case record.PlacementReinstall:
		ok = ok && p.Volume == zero && p.Leaving == zero && p.Target == zero && len(p.Supersedes) == 1 && p.Supersedes[0] != p.Attempt
	default:
		ok = false
	}
	if !ok {
		return refuse(ReasonShape)
	}
	return nil
}

// Live is one live controller attempt of the closure, as the controller
// node's record store knows it. Quiesced reports that it
// is past the point of no return (PastQuiesce).
type Live struct {
	Attempt  record.UUID
	Trigger  transition.Trigger
	Quiesced bool
}

// View is the observed state a plan is checked against. Authority is the
// activated authority of the closure (the one etcd's activation names, G-06),
// never one that I3 installed without activation. Admitted is the registry
// admission of static config v2, Alive the verified current launches,
// Emergency an emergency policy or loss_hold naming a member. Live lists the
// closure's live attempts and Ended the attempts known to hold a terminal
// controller record and those that an attempt of this record store names in its
// Supersedes: a re-install over a re-install that never reserved still meets
// the reservation of the attempt before. An attempt of another controller's
// store is never among the latter. Published lists the member volumes of which A has
// published a slot under Authority; one that is not known to have a slot is
// left out.
type View struct {
	Authority        record.NormalAuthority
	RegistryRevision uint64
	Admitted         []record.UUID
	Alive            []record.Launch
	Emergency        bool
	Live             []Live
	Ended            []record.UUID
	Published        []record.UUID
}

func (v View) alive(node record.UUID) (record.Launch, bool) {
	for _, l := range v.Alive {
		if l.Node == node {
			return l, true
		}
	}
	return record.Launch{}, false
}

// pairAlive reports that A and B run the launches the authority names.
func (v View) pairAlive() bool {
	return slices.Contains(v.Alive, v.Authority.Sequencer) && slices.Contains(v.Alive, v.Authority.OwnerPartner)
}

// published reports a published slot of every member volume.
func (v View) published() bool {
	return !slices.ContainsFunc(v.Authority.Volumes, func(m record.NormalVolume) bool { return !slices.Contains(v.Published, m.Volume) })
}

// Check is the plan refusal rule of "Step 2: placement move" and the F05
// paragraph. It is pure; a refusal names its reason.
func Check(p Plan, v View) error { return check(p, v, false) }

// check is Check; begun skips the live-attempt rules for an attempt that
// already exists (its store claim and reservation enforce them).
func check(p Plan, v View, begun bool) error {
	if err := p.shape(); err != nil {
		return err
	}
	hash, err := record.NormalAuthorityHash(v.Authority)
	switch {
	case p.Closure != v.Authority.Closure:
		return refuse(ReasonClosure)
	case err != nil || hash != p.Authority:
		return refuse(ReasonAuthority)
	case p.RegistryRevision != v.RegistryRevision:
		return refuse(ReasonRegistry)
	case v.Emergency:
		return refuse(ReasonEmergency)
	}
	if !begun {
		if err := checkLive(p, v); err != nil {
			return err
		}
	}
	switch p.Profile {
	case record.PlacementMove:
		if err := checkMove(p, v); err != nil {
			return err
		}
	case record.PlacementAdmit:
		if err := checkAdmit(p, v); err != nil {
			return err
		}
	}
	if !v.pairAlive() {
		return refuse(ReasonPair)
	}
	if !v.published() {
		return refuse(ReasonNoSlot)
	}
	return nil
}

// checkLive: no other attempt is live, except that a re-install names
// exactly the live PLACEMENT or ADMIT attempt past the INTENT of its I6. An
// attempt of any other trigger is never superseded by a re-install.
func checkLive(p Plan, v View) error {
	var others []Live
	for _, l := range v.Live {
		if l.Attempt != p.Attempt {
			others = append(others, l)
		}
	}
	if p.Profile != record.PlacementReinstall {
		if len(others) != 0 {
			return refuse(ReasonLive)
		}
		return nil
	}
	placing := len(others) == 1 && (others[0].Trigger == transition.TriggerPlacement || others[0].Trigger == transition.TriggerAdmit)
	if !placing || others[0].Attempt != p.Supersedes[0] || !others[0].Quiesced {
		return refuse(ReasonReinstall)
	}
	return nil
}

func checkMove(p Plan, v View) error {
	a := v.Authority
	i := slices.IndexFunc(a.Volumes, func(x record.NormalVolume) bool { return x.Volume == p.Volume })
	if i < 0 {
		return refuse(ReasonVolume)
	}
	if err := checkTarget(p, v, true); err != nil {
		return err
	}
	r := a.Volumes[i].Replicas
	switch {
	case !slices.Contains(r, p.Leaving):
		return refuse(ReasonLeavingNotInR)
	case p.Leaving == a.Sequencer.Node || p.Leaving == a.OwnerPartner.Node:
		return refuse(ReasonLeavingPair)
	case slices.Contains(r, p.Target):
		return refuse(ReasonTargetInR)
	}
	return nil
}

func checkAdmit(p Plan, v View) error {
	return checkTarget(p, v, false)
}

// checkTarget: D is registry-admitted and alive; a move needs it in S, an
// admit needs it outside S.
func checkTarget(p Plan, v View, inS bool) error {
	_, alive := v.alive(p.Target)
	switch {
	case !slices.Contains(v.Admitted, p.Target):
		return refuse(ReasonTargetPending)
	case inS && !slices.Contains(v.Authority.Admitted, p.Target):
		return refuse(ReasonTargetNotInS)
	case !inS && slices.Contains(v.Authority.Admitted, p.Target):
		return refuse(ReasonAdmitted)
	case !alive:
		return refuse(ReasonTargetDown)
	}
	return nil
}

// Begin checks the plan against the current view and only then creates the
// attempt in the controller's record store. A refused plan writes nothing; a
// member owned by a live attempt the plan does not supersede is refused too.
func Begin(ctx context.Context, store *transition.Store, cfg Config) (*transition.Log, error) {
	if store == nil || cfg.View == nil {
		return nil, errors.New("placement: incomplete configuration")
	}
	v, err := cfg.View(ctx)
	if err != nil {
		return nil, err
	}
	if err := Check(cfg.Plan, v); err != nil {
		return nil, err
	}
	h := transition.AttemptHeader{Trigger: cfg.Plan.Trigger(), Members: members(v.Authority), Predecessors: []record.Hash{cfg.Plan.Authority}, Supersedes: slices.Clone(cfg.Plan.Supersedes)}
	log, err := store.Create(ctx, cfg.Plan.Attempt, cfg.Controller, h)
	if errors.Is(err, transition.ErrOwned) {
		return nil, fmt.Errorf("%w (%v)", refuse(ReasonLive), err)
	}
	return log, err
}

// members is the closure's member volumes in ascending order.
func members(a record.NormalAuthority) []record.UUID {
	out := make([]record.UUID, 0, len(a.Volumes))
	for _, v := range a.Volumes {
		out = append(out, v.Volume)
	}
	slices.SortFunc(out, func(x, y record.UUID) int { return bytes.Compare(x[:], y[:]) })
	return out
}

func hexHash(h record.Hash) string { return hex.EncodeToString(h[:]) }
