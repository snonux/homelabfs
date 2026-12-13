package emergency

import (
	"bytes"
	"fmt"
	"reflect"
	"sort"
)

func sortUUIDs(s []UUID) {
	sort.Slice(s, func(i, j int) bool { return bytes.Compare(s[i][:], s[j][:]) < 0 })
}

// checkAuthorities validates fence_predecessors and successors. Every
// fence predecessor selects its own scope closure volume, sorted uniquely.
// A tag-2 successor holds only proposed values and earlier refs (l.368-375):
// it names this Plan's cluster/run/transition/generation/designated, a
// scope closure, the Plan members, a proposed launch of the designated node
// and, as predecessors, exactly its closure subset of fence_predecessors. A
// successor naming any other (for example a later) authority is invalid.
func (p Plan) checkAuthorities(minor uint16) error {
	closure := p.Scope.Volumes()
	if len(p.FencePredecessors) > MaxArray {
		return fmt.Errorf("%w: %d fence predecessors", ErrBound, len(p.FencePredecessors))
	}
	byVolume := make(map[UUID]PredecessorAuthority, len(p.FencePredecessors))
	for i, f := range p.FencePredecessors {
		if err := checkPredecessors([]PredecessorAuthority{f}, []UUID{f.Volume}, minor); err != nil {
			return err
		}
		if !closure[f.Volume] {
			return fmt.Errorf("%w: fence predecessor of non-closure volume %x", ErrValue, f.Volume)
		}
		if i > 0 && bytes.Compare(p.FencePredecessors[i-1].Volume[:], f.Volume[:]) >= 0 {
			return fmt.Errorf("%w: fence predecessors not sorted uniquely by volume", ErrUnsorted)
		}
		byVolume[f.Volume] = f
	}
	if err := CheckSuccessorSet(p.Successors, minor); err != nil {
		return err
	}
	for _, d := range p.Successors {
		if !closure[d.Volume()] {
			return fmt.Errorf("%w: successor of non-closure volume %x", ErrValue, d.Volume())
		}
		if d.Tag == AuthorityEmergency {
			if err := p.checkEmergencySuccessor(d.Emergency, byVolume); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p Plan) checkEmergencySuccessor(s EmergencySuccessor, fence map[UUID]PredecessorAuthority) error {
	if s.Cluster != p.Cluster || s.Run != p.Run || s.Transition != p.Transition ||
		s.Generation != p.Generation || s.Designated != p.Designated {
		return fmt.Errorf("%w: successor %x does not name this plan", ErrValue, s.Volume)
	}
	if !reflect.DeepEqual(s.Members, p.Members) {
		return fmt.Errorf("%w: successor members differ from the plan", ErrValue)
	}
	found := false
	for _, k := range p.Scope.Closures {
		found = found || reflect.DeepEqual(k, s.Closure)
	}
	if !found {
		return fmt.Errorf("%w: successor closure is not a scope closure", ErrValue)
	}
	want := NodeLaunch{Node: s.Designated, Incarnation: s.Incarnation, Launch: s.Launch}
	launched := false
	for _, l := range p.ProposedLaunches {
		launched = launched || l == want
	}
	if !launched {
		return fmt.Errorf("%w: successor launch is not a proposed launch", ErrValue)
	}
	for i, v := range s.Closure.Volumes {
		f, ok := fence[v]
		if !ok || !reflect.DeepEqual(f, s.Predecessors[i]) {
			return fmt.Errorf("%w: successor predecessor %x is not the plan's fence predecessor", ErrValue, v)
		}
	}
	return nil
}

// checkLoss: loss=1 iff action=2; loss=0 has no excluded cut; loss=1 needs
// unknown_outcomes=1 (l.405-408).
func (p Plan) checkLoss() error {
	if p.Loss > 1 || p.UnknownOutcomes > 1 {
		return fmt.Errorf("%w: loss %d unknown_outcomes %d", ErrValue, p.Loss, p.UnknownOutcomes)
	}
	if (p.Loss == 1) != (p.Action == ActionActivateWithLoss) {
		return fmt.Errorf("%w: loss %d with action %d", ErrValue, p.Loss, p.Action)
	}
	if p.Loss == 0 && (len(p.Excluded) != 0 || len(p.Exclusions) != 0) {
		return fmt.Errorf("%w: excluded cut without loss", ErrValue)
	}
	if p.Loss == 1 && p.UnknownOutcomes != 1 {
		return fmt.Errorf("%w: loss without unknown_outcomes", ErrValue)
	}
	return nil
}

// PreviewObservation is the D9 preview predicate (generator plan_admissible,
// generalised to every action): a valid observation; every unavailable
// volume's closure known (closureOf maps volume to closure; an unknown
// closure counts as held); no hold on a scope closure or on the closure of
// an unavailable volume; mode 1 for actions 1 and 2 (the mode rule for the
// other actions is G5, task EM11); and a source-2 read only with the
// explicit approval acknowledgement and a clean storage survey.
func PreviewObservation(o PolicyObservation, action Action, scope Scope, closureOf map[UUID]UUID, acknowledged, surveyClean bool) error {
	if err := o.validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrPreview, err)
	}
	if err := checkHoldsAndMode(o, action, scope); err != nil {
		return err
	}
	for _, v := range scope.Unavailable {
		c, ok := closureOf[v]
		if !ok {
			return fmt.Errorf("%w: unavailable volume %x has no known closure", ErrPreview, v)
		}
		for _, h := range o.LossHolds {
			if h.Closure == c {
				return fmt.Errorf("%w: loss_hold on closure %x of unavailable volume", ErrPreview, c)
			}
		}
	}
	if o.Source == ObservationLocal && (!acknowledged || !surveyClean) {
		return fmt.Errorf("%w: local read without acknowledgement and clean survey", ErrPreview)
	}
	return nil
}

// Preview validates a 2.1 Plan and applies PreviewObservation to it.
func (p Plan) Preview(closureOf map[UUID]UUID, acknowledged, surveyClean bool) error {
	if err := p.Validate(Minor21); err != nil {
		return err
	}
	return PreviewObservation(p.Observed, p.Action, p.Scope, closureOf, acknowledged, surveyClean)
}

// EncodePlan validates p for the minor and returns its payload.
func EncodePlan(p Plan, minor uint16) ([]byte, error) {
	if err := p.Validate(minor); err != nil {
		return nil, err
	}
	w := &cwriter{}
	w.uuid(p.Cluster)
	w.uuid(p.Run)
	w.uuid(p.Transition)
	w.u8(uint8(p.Action))
	w.objectRef(p.ExpectedControl)
	w.uuid(p.Generation)
	w.uuid(p.Designated)
	w.scope(p.Scope)
	if minor == Minor20 {
		w.u32(uint32(len(p.Predecessors)))
		for _, h := range p.Predecessors {
			w.history(h)
		}
		w.uuids(p.Members)
	} else {
		w.u32(uint32(len(p.Predecessors3)))
		for _, h := range p.Predecessors3 {
			w.history3(h)
		}
		w.uuids(p.Members)
		w.uuids(p.Origins)
	}
	p.encodeMiddle(w, minor)
	p.encodeTail(w, minor)
	return w.b, w.err
}

func (p Plan) encodeMiddle(w *cwriter, minor uint16) {
	w.launches(p.OldLaunches)
	w.viewDomains(p.OldDomains)
	w.raw(p.PolicySHA256[:])
	w.raw(p.EnrollmentSHA256[:])
	w.raw(p.VerifierSHA256[:])
	w.launches(p.ProposedLaunches)
	w.predecessors(p.FencePredecessors)
	w.u32(uint32(len(p.Successors)))
	for _, d := range p.Successors {
		b, err := d.Encode(minor)
		if err != nil {
			w.fail(err)
			return
		}
		w.raw(b)
	}
}

func (p Plan) encodeTail(w *cwriter, minor uint16) {
	if minor == Minor20 {
		w.positions(p.Selected)
		w.u8(p.Loss)
		w.positions(p.Excluded)
	} else {
		w.cuts(p.SelectedCuts)
		w.u8(p.Loss)
		w.u32(uint32(len(p.Exclusions)))
		for _, e := range p.Exclusions {
			w.exclusion(e)
		}
	}
	w.u8(p.UnknownOutcomes)
	w.optionalNodeLaunch(p.Peer)
	w.coordination(p.Coordination, minor)
	if minor == Minor21 {
		w.observation(p.Observed)
	}
	w.budget(p.Budget)
	w.files(p.Preservation)
	w.u64(p.RequiredFeatures)
}

// DecodePlan decodes and validates exactly one Plan payload of the minor.
func DecodePlan(payload []byte, minor uint16) (Plan, error) {
	if err := checkMinor(minor); err != nil {
		return Plan{}, err
	}
	r := &reader{b: payload}
	p := Plan{Cluster: r.uuid(), Run: r.uuid(), Transition: r.uuid(), Action: Action(r.u8())}
	p.ExpectedControl = r.objectRef()
	p.Generation, p.Designated = r.uuid(), r.uuid()
	p.Scope = r.scope()
	if minor == Minor20 {
		p.Predecessors = r.histories()
		p.Members = r.uuids(MembersPerAuthority)
	} else {
		p.Predecessors3 = r.histories3()
		p.Members = r.uuids(MembersPerAuthority)
		p.Origins = r.uuids(MaxOrigins)
	}
	p.OldLaunches = r.launches(MaxArray)
	p.OldDomains = r.viewDomains()
	p.PolicySHA256, p.EnrollmentSHA256, p.VerifierSHA256 = r.hash(), r.hash(), r.hash()
	p.ProposedLaunches = r.launches(MaxArray)
	p.FencePredecessors = r.predecessorSet(minor)
	p.Successors = r.successors(minor)
	p.decodeTail(r, minor)
	return finishDecode(r, p, Plan.Validate, minor)
}

func (p *Plan) decodeTail(r *reader, minor uint16) {
	if minor == Minor20 {
		p.Selected = r.positions(MaxArray)
		p.Loss = r.u8()
		p.Excluded = r.positions(MaxArray)
	} else {
		p.SelectedCuts = r.cuts()
		p.Loss = r.u8()
		p.Exclusions = r.exclusions()
	}
	p.UnknownOutcomes = r.u8()
	p.Peer = r.optionalNodeLaunch()
	p.Coordination = r.coordination(minor)
	if minor == Minor21 {
		p.Observed = r.observation()
	}
	p.Budget = r.budget()
	p.Preservation = r.files()
	p.RequiredFeatures = r.u64()
}

// predecessorSet reads an array<PredecessorAuthority> of up to 4096 entries.
func (r *reader) predecessorSet(minor uint16) []PredecessorAuthority {
	n := r.count(MaxArray, uuidLen+minAuthorityRef)
	if n == 0 {
		return nil
	}
	out := make([]PredecessorAuthority, n)
	for i := range out {
		out[i] = PredecessorAuthority{Volume: r.uuid(), Authority: r.authorityRef(minor)}
	}
	return out
}

// successors reads array<SuccessorDescriptor>. Plan.Validate later checks
// each element with the EM03 descriptor rules.
func (r *reader) successors(minor uint16) []SuccessorDescriptor {
	n := r.count(MaxArray, 1+uuidLen+ObjectRefLength)
	if n == 0 {
		return nil
	}
	out := make([]SuccessorDescriptor, n)
	for i := range out {
		out[i] = r.successor(minor)
	}
	return out
}

// successor decodes one descriptor in place: the tag selects the body,
// read with the same reader helpers the EM03 codec uses.
func (r *reader) successor(minor uint16) SuccessorDescriptor {
	d := SuccessorDescriptor{Tag: r.u8()}
	if r.err == nil {
		r.err = checkAuthorityTag(d.Tag, minor)
	}
	if r.err != nil {
		return SuccessorDescriptor{}
	}
	switch d.Tag {
	case AuthorityNormalV1:
		d.NormalV1 = r.normalAuthorityV1()
	case AuthorityEmergency:
		s := EmergencySuccessor{Volume: r.uuid(), Cluster: r.uuid(), Run: r.uuid(), Generation: r.uuid()}
		s.Transition, s.Designated, s.Incarnation, s.Launch = r.uuid(), r.uuid(), r.uuid(), r.uuid()
		s.Closure, s.Histories, s.Members, s.Predecessors = r.closureCoreTail(minor)
		d.Emergency = s
	default:
		d.VolumeID, d.Normal3 = r.uuid(), r.normalObjectRef()
	}
	return d
}

// EncodePlanObject returns the complete kind-2 object of the minor.
func EncodePlanObject(p Plan, minor uint16) ([]byte, error) {
	return encodeTypedObject(KindPlan, p, minor, EncodePlan)
}

// DecodePlanObject decodes a complete kind-2 object of the minor.
func DecodePlanObject(b []byte, minor uint16) (Plan, error) {
	return decodeTypedObject(b, KindPlan, minor, DecodePlan)
}
