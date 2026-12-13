package emergency

import (
	"errors"
	"fmt"
	"reflect"
)

// ErrPreview refuses a Plan at preview under D9 (loss_hold, policy mode or
// an unacknowledged local read).
var ErrPreview = errors.New("emergency: plan refused at preview")

// Plan required_features per minor: 1 in 2.0, 3 in 2.1 (D1).
const (
	PlanFeatures20 uint64 = 1
	PlanFeatures21 uint64 = 3
	// MaxOrigins caps Plan.origins (D9).
	MaxOrigins = 4096
)

// Plan is object kind 2: the 2.0 field list (l.396) and the 2.1 list of D9.
// Fields marked 2.0 or 2.1 exist only in that minor and must be empty in
// the other. Decoding is not admission: the referenced control, approval
// and evidence are resolved and checked by their consumers.
type Plan struct {
	Cluster, Run, Transition UUID
	Action                   Action
	ExpectedControl          ObjectRef // kind 4
	Generation, Designated   UUID
	Scope                    Scope
	Predecessors             []History  // 2.0
	Predecessors3            []History3 // 2.1
	Members                  []UUID
	Origins                  []UUID // 2.1
	OldLaunches              []NodeLaunch
	OldDomains               []ViewDomain
	PolicySHA256             [32]byte
	EnrollmentSHA256         [32]byte
	VerifierSHA256           [32]byte
	ProposedLaunches         []NodeLaunch
	FencePredecessors        []PredecessorAuthority
	Successors               []SuccessorDescriptor
	Selected                 []Position // 2.0
	SelectedCuts             []Cut      // 2.1
	Loss                     uint8
	Excluded                 []Position  // 2.0
	Exclusions               []Exclusion // 2.1
	UnknownOutcomes          uint8
	Peer                     *NodeLaunch
	Coordination             Coordination
	Observed                 PolicyObservation // 2.1
	Budget                   Budget
	Preservation             []File
	RequiredFeatures         uint64
}

// Validate enforces every rule of the Plan that needs no other object.
func (p Plan) Validate(minor uint16) error {
	if err := checkMinor(minor); err != nil {
		return err
	}
	if err := p.checkHeader(minor); err != nil {
		return err
	}
	if err := p.checkMinorFields(minor); err != nil {
		return err
	}
	if err := p.checkLaunches(); err != nil {
		return err
	}
	if err := p.checkAuthorities(minor); err != nil {
		return err
	}
	if err := p.checkLoss(); err != nil {
		return err
	}
	if err := p.Coordination.validate(minor); err != nil {
		return err
	}
	if err := p.Budget.Validate(); err != nil {
		return err
	}
	if err := p.Budget.CheckScope(p.Scope); err != nil {
		return err
	}
	return CheckFileSet(p.Preservation)
}

func (p Plan) checkHeader(minor uint16) error {
	if err := requireUUIDs(namedUUID{"cluster", p.Cluster}, namedUUID{"run", p.Run},
		namedUUID{"transition", p.Transition}, namedUUID{"generation", p.Generation},
		namedUUID{"designated", p.Designated}); err != nil {
		return err
	}
	if !p.Action.Known() {
		return fmt.Errorf("%w: action %d", ErrValue, p.Action)
	}
	if err := p.ExpectedControl.Expect(KindControl); err != nil {
		return err
	}
	if err := p.Scope.Validate(); err != nil {
		return err
	}
	if len(p.Members) != MembersPerAuthority {
		return fmt.Errorf("%w: %d members, want %d", ErrBound, len(p.Members), MembersPerAuthority)
	}
	if err := checkUUIDSet("member", p.Members, MembersPerAuthority); err != nil {
		return err
	}
	if !containsUUID(p.Members, p.Designated) {
		return fmt.Errorf("%w: designated %x is not a member", ErrValue, p.Designated)
	}
	want := PlanFeatures20
	if minor == Minor21 {
		want = PlanFeatures21
	}
	if p.RequiredFeatures != want {
		return fmt.Errorf("%w: required_features %d in 2.%d", ErrVersion, p.RequiredFeatures, minor)
	}
	return nil
}

// checkMinorFields validates the fields whose type differs by minor and
// requires the other minor's fields to be empty.
func (p Plan) checkMinorFields(minor uint16) error {
	if minor == Minor20 {
		if p.Predecessors3 != nil || p.Origins != nil || p.SelectedCuts != nil || p.Exclusions != nil ||
			!reflect.DeepEqual(p.Observed, PolicyObservation{}) {
			return fmt.Errorf("%w: 2.1 plan field in 2.0", ErrValue)
		}
		if err := p.checkHistories20(); err != nil {
			return err
		}
		if err := p.checkSelected(p.Selected, nil); err != nil {
			return err
		}
		return checkPositionSet(p.Excluded, MaxArray, true)
	}
	if p.Predecessors != nil || p.Selected != nil || p.Excluded != nil {
		return fmt.Errorf("%w: 2.0 plan field in 2.1", ErrValue)
	}
	if err := p.checkHistories21(); err != nil {
		return err
	}
	if err := p.checkSelected(nil, p.SelectedCuts); err != nil {
		return err
	}
	if err := checkExclusionSet(p.Exclusions); err != nil {
		return err
	}
	if err := checkUUIDSet("origin", p.Origins, MaxOrigins); err != nil {
		return err
	}
	for _, m := range p.Members {
		if !containsUUID(p.Origins, m) {
			return fmt.Errorf("%w: origins omit member %x", ErrValue, m)
		}
	}
	return p.checkObservation()
}

// closureVolumes lists every scope closure volume in sorted order.
func (p Plan) closureVolumes() []UUID {
	var out []UUID
	for _, k := range p.Scope.Closures {
		out = append(out, k.Volumes...)
	}
	sortUUIDs(out)
	return out
}

// checkHistories20 requires exactly one predecessor history per scope
// closure volume, sorted by volume (decided 2026-12-13 under the owner's
// delegation; the owner may override).
func (p Plan) checkHistories20() error {
	vols := p.closureVolumes()
	if len(p.Predecessors) != len(vols) {
		return fmt.Errorf("%w: %d histories for %d closure volumes", ErrValue, len(p.Predecessors), len(vols))
	}
	for i, h := range p.Predecessors {
		if err := h.validate(); err != nil {
			return err
		}
		if h.Volume != vols[i] {
			return fmt.Errorf("%w: history %d is not closure volume %x", ErrValue, i, vols[i])
		}
	}
	return nil
}

func (p Plan) checkHistories21() error {
	vols := p.closureVolumes()
	if len(p.Predecessors3) != len(vols) {
		return fmt.Errorf("%w: %d histories for %d closure volumes", ErrValue, len(p.Predecessors3), len(vols))
	}
	for i, h := range p.Predecessors3 {
		if err := h.validate(); err != nil {
			return err
		}
		if h.Volume != vols[i] {
			return fmt.Errorf("%w: history %d is not closure volume %x", ErrValue, i, vols[i])
		}
	}
	return nil
}

// checkSelected: selected cuts are a sorted set of scope closure volumes.
func (p Plan) checkSelected(positions []Position, cuts []Cut) error {
	closure := p.Scope.Volumes()
	if err := checkPositionSet(positions, MaxArray, false); err != nil {
		return err
	}
	for _, s := range positions {
		if !closure[s.Volume] {
			return fmt.Errorf("%w: selected cut of non-closure volume %x", ErrValue, s.Volume)
		}
	}
	if err := checkCutSet(cuts, UUID{}); err != nil {
		return err
	}
	for _, c := range cuts {
		v := c.Position.Volume
		if c.Tag == CutNormal3 {
			v = UUID(c.Selected.Certificate.Stream.Volume)
		}
		if !closure[v] {
			return fmt.Errorf("%w: selected cut of non-closure volume %x", ErrValue, v)
		}
	}
	return nil
}

// checkObservation applies the D9 rules that need no outside fact: a valid
// observation, no hold on a scope closure, and mode 1 for actions 1 and 2.
// Holds on the closure of an unavailable volume and the source-2 conditions
// need the inventory and survey (PreviewObservation).
func (p Plan) checkObservation() error {
	if err := p.Observed.validate(); err != nil {
		return err
	}
	return checkHoldsAndMode(p.Observed, p.Action, p.Scope)
}

func checkHoldsAndMode(o PolicyObservation, action Action, scope Scope) error {
	for _, h := range o.LossHolds {
		for _, k := range scope.Closures {
			if h.Closure == k.Closure {
				return fmt.Errorf("%w: loss_hold on scope closure %x", ErrPreview, h.Closure)
			}
		}
	}
	if (action == ActionActivate || action == ActionActivateWithLoss) && o.Mode != PolicyModeNormal {
		return fmt.Errorf("%w: activation under policy mode %d", ErrPreview, o.Mode)
	}
	return nil
}

// checkLaunches: launch vectors sorted by node; one old domain per old
// launch; proposed launches of members; the peer a member other than the
// designated node.
func (p Plan) checkLaunches() error {
	if err := checkLaunchSet("old launch", p.OldLaunches, MaxArray); err != nil {
		return err
	}
	if err := checkViewDomains(p.OldDomains); err != nil {
		return err
	}
	if len(p.OldDomains) != len(p.OldLaunches) {
		return fmt.Errorf("%w: %d domains for %d old launches", ErrValue, len(p.OldDomains), len(p.OldLaunches))
	}
	for i, d := range p.OldDomains {
		if d.Launch != p.OldLaunches[i] {
			return fmt.Errorf("%w: old domain %d does not cover old launch", ErrValue, i)
		}
	}
	if err := checkLaunchSet("proposed launch", p.ProposedLaunches, MaxArray); err != nil {
		return err
	}
	for _, l := range p.ProposedLaunches {
		if !containsUUID(p.Members, l.Node) {
			return fmt.Errorf("%w: proposed launch of non-member %x", ErrValue, l.Node)
		}
	}
	if p.Peer == nil {
		return nil
	}
	if err := p.Peer.Validate(); err != nil {
		return err
	}
	if !containsUUID(p.Members, p.Peer.Node) || p.Peer.Node == p.Designated {
		return fmt.Errorf("%w: peer %x is not a non-designated member", ErrValue, p.Peer.Node)
	}
	return nil
}
