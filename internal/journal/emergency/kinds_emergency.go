package emergency

import (
	"reflect"
	"strconv"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Bodies of the emergency kinds 128-133 (Emergency-format.md l.188-196).
// Vectors name emergency streams only (D4) and are prefix positions sorted
// uniquely by volume, at most 64.

// ECommit (128) selects a new emergency candidate: an exact mode-E kind-2
// MUTATION of the same history and a verified kind-3 Selection.
type ECommit struct {
	Mutation     RecordRef
	Dependencies []Position
	Selected     ObjectRef
}

// EDecision (129) uses DECISION's provisional-result rules. ID is
// T(DecisionID), each Prepare is T(PrepareRef) and Result is a provisional
// T(TerminalResult).
type EDecision struct {
	ID       TValue
	Digest   [32]byte
	Begin    RecordRef
	Outcome  uint8
	Prepares []TValue
	Result   TValue
	Selected ObjectRef
}

// EProtect (130) asserts actual durable local publication of Target and the
// listed prefixes, dependencies and objects.
type EProtect struct {
	Target       RecordRef
	Prefix       []Position
	Dependencies []RecordRef
	Objects      []ObjectRef
	Predecessor  *RecordRef
}

// EImport (131) retains an independently verified old normal outcome.
type EImport struct {
	Original     RecordRef
	Selection    ObjectRef
	Dependencies []RecordRef
}

// ECheckpoint (132) records an emergency checkpoint object.
type ECheckpoint struct {
	Checkpoint   ObjectRef
	Dependencies []RecordRef
	Predecessor  *RecordRef
}

// ModeInstall (133) installs NORMAL_REQUIRED with the exit's successor
// authority vector (D7 for 2.1).
type ModeInstall struct {
	Mode            uint8
	Exit            ObjectRef
	AuthorityVector []AuthorityRef
	Dependencies    []RecordRef
}

// NormalRequired is MODE_INSTALL's only body mode.
const NormalRequired uint8 = 1

// Outcomes of a DECISION / E_DECISION.
const (
	OutcomeCommit uint8 = 1
	OutcomeAbort  uint8 = 2
)

var (
	typeDecisionID = reflect.TypeFor[record.DecisionID]()
	typePrepareRef = reflect.TypeFor[record.PrepareRef]()
)

func emergencyKind(body any) uint16 {
	switch body.(type) {
	case ECommit:
		return RecordECommit
	case EDecision:
		return RecordEDecision
	case EProtect:
		return RecordEProtect
	case EImport:
		return RecordEImport
	case ECheckpoint:
		return RecordECheckpoint
	case ModeInstall:
		return RecordModeInstall
	}
	return 0
}

func encodeEmergencyBody(kind, minor uint16, body any) ([]byte, error) {
	if emergencyKind(body) != kind {
		return nil, errorf(ErrValue, "body %T for record kind %d", body, kind)
	}
	w := &writer{}
	var err error
	switch b := body.(type) {
	case ECommit:
		err = w.recordRefs(minor, b.Mutation)
		w.positions(b.Dependencies)
		w.objectRef(b.Selected)
	case EDecision:
		err = w.eDecision(minor, b)
	case EProtect:
		err = w.recordRefs(minor, b.Target)
		w.positions(b.Prefix)
		err = firstErr(err, w.recordRefSet(minor, b.Dependencies))
		w.objectRefs(b.Objects)
		err = firstErr(err, w.optionalRecordRef(minor, b.Predecessor))
	case EImport:
		err = w.recordRefs(minor, b.Original)
		w.objectRef(b.Selection)
		err = firstErr(err, w.recordRefSet(minor, b.Dependencies))
	case ECheckpoint:
		w.objectRef(b.Checkpoint)
		err = firstErr(w.recordRefSet(minor, b.Dependencies), w.optionalRecordRef(minor, b.Predecessor))
	case ModeInstall:
		w.u8(b.Mode)
		w.objectRef(b.Exit)
		w.u32(uint32(len(b.AuthorityVector)))
		for _, a := range b.AuthorityVector {
			err = firstErr(err, w.recordRefsAuthority(minor, a))
		}
		err = firstErr(err, w.recordRefSet(minor, b.Dependencies))
	}
	return w.b, err
}

func firstErr(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

func (w *writer) recordRefs(minor uint16, refs ...RecordRef) error {
	for _, r := range refs {
		b, err := r.Encode(minor)
		if err != nil {
			return err
		}
		w.raw(b)
	}
	return nil
}

func (w *writer) recordRefsAuthority(minor uint16, a AuthorityRef) error {
	b, err := a.Encode(minor)
	w.raw(b)
	return err
}

func (w *writer) recordRefSet(minor uint16, refs []RecordRef) error {
	w.u32(uint32(len(refs)))
	return w.recordRefs(minor, refs...)
}

func (w *writer) optionalRecordRef(minor uint16, r *RecordRef) error {
	if r == nil {
		w.u8(0)
		return nil
	}
	w.u8(1)
	return w.recordRefs(minor, *r)
}

func (w *writer) objectRefs(refs []ObjectRef) {
	w.u32(uint32(len(refs)))
	for _, r := range refs {
		w.objectRef(r)
	}
}

func (w *writer) eDecision(minor uint16, b EDecision) error {
	id, err := encodeT(b.ID, minor, "ID")
	if err != nil {
		return err
	}
	w.raw(id)
	w.raw(b.Digest[:])
	if err := w.recordRefs(minor, b.Begin); err != nil {
		return err
	}
	w.u8(b.Outcome)
	w.u32(uint32(len(b.Prepares)))
	for i, p := range b.Prepares {
		pb, err := encodeT(p, minor, indexPath("Prepares", i))
		if err != nil {
			return err
		}
		w.raw(pb)
	}
	result, err := encodeT(b.Result, minor, "Result")
	if err != nil {
		return err
	}
	w.raw(result)
	w.objectRef(b.Selected)
	return nil
}

func indexPath(name string, i int) string {
	return name + "[" + strconv.Itoa(i) + "]"
}

// decodeEmergencyBody decodes kinds 128-133 and checks their local rules.
func decodeEmergencyBody(r *reader, ctx *frameContext) (any, error) {
	minor := ctx.header.Minor
	var body any
	switch ctx.header.Kind {
	case RecordECommit:
		body = ECommit{Mutation: r.recordRef(minor), Dependencies: r.vector(), Selected: r.objectRef()}
	case RecordEDecision:
		body = r.eDecision(ctx)
	case RecordEProtect:
		body = EProtect{Target: r.recordRef(minor), Prefix: r.vector(), Dependencies: r.recordRefSet(minor),
			Objects: r.objectRefSet(), Predecessor: r.optionalRecordRef(minor)}
	case RecordEImport:
		body = EImport{Original: r.recordRef(minor), Selection: r.objectRef(), Dependencies: r.recordRefSet(minor)}
	case RecordECheckpoint:
		body = ECheckpoint{Checkpoint: r.objectRef(), Dependencies: r.recordRefSet(minor), Predecessor: r.optionalRecordRef(minor)}
	default:
		body = ModeInstall{Mode: r.u8(), Exit: r.objectRef(), AuthorityVector: r.authorityVector(minor), Dependencies: r.recordRefSet(minor)}
	}
	if r.err != nil {
		return nil, r.err
	}
	return body, checkEmergencyBody(ctx, body)
}

// vector reads an emergency Vector: prefix positions sorted by volume.
func (r *reader) vector() []Position {
	set := r.positions(MaxClosureVolumes)
	if r.err != nil {
		return nil
	}
	keys := make([][]byte, len(set))
	for i, p := range set {
		if err := p.validate(true); err != nil {
			r.err = err
			return nil
		}
		keys[i] = append([]byte(nil), p.Volume[:]...)
	}
	full := make([][]byte, len(set))
	for i, p := range set {
		w := &writer{}
		w.position(p)
		full[i] = w.b
	}
	r.err = checkSet(keys, full)
	return set
}

func (r *reader) recordRefSet(minor uint16) []RecordRef {
	n := r.count(MaxArray, 101)
	out := make([]RecordRef, 0, n)
	for i := 0; i < n && r.err == nil; i++ {
		out = append(out, r.recordRef(minor))
	}
	if r.err == nil {
		r.err = CheckRecordRefSet(out, minor)
	}
	return out
}

func (r *reader) objectRefSet() []ObjectRef {
	n := r.count(MaxArray, ObjectRefLength)
	out := make([]ObjectRef, 0, n)
	for i := 0; i < n && r.err == nil; i++ {
		out = append(out, r.objectRef())
	}
	if r.err == nil {
		r.err = CheckObjectRefSet(out)
	}
	return out
}

func (r *reader) optionalRecordRef(minor uint16) *RecordRef {
	switch r.u8() {
	case 0:
		return nil
	case 1:
		ref := r.recordRef(minor)
		return &ref
	}
	if r.err == nil {
		r.err = errorf(ErrValue, "optional presence byte")
	}
	return nil
}

// authorityVector reads authorities sorted uniquely by volume.
func (r *reader) authorityVector(minor uint16) []AuthorityRef {
	n := r.count(MaxClosureVolumes, minAuthorityRef)
	out := make([]AuthorityRef, 0, n)
	for i := 0; i < n && r.err == nil; i++ {
		a := r.authorityRef(minor)
		if r.err == nil {
			r.err = a.Validate(minor)
		}
		if r.err == nil && i > 0 {
			prev, cur := out[i-1].Volume(), a.Volume()
			if string(prev[:]) >= string(cur[:]) {
				r.err = errorf(ErrUnsorted, "authority vector entry %d", i)
			}
		}
		out = append(out, a)
	}
	return out
}

func (r *reader) eDecision(ctx *frameContext) EDecision {
	minor := ctx.header.Minor
	var e EDecision
	e.ID = decodeT(r, typeDecisionID, minor, ctx, "ID", false)
	e.Digest = r.hash()
	e.Begin = r.recordRef(minor)
	e.Outcome = r.u8()
	n := r.count(MaxClosureVolumes, tMinimum(typePrepareRef))
	var participants [][]byte
	for i := 0; i < n && r.err == nil; i++ {
		p := decodeT(r, typePrepareRef, minor, ctx, indexPath("Prepares", i), false)
		e.Prepares = append(e.Prepares, p)
		if r.err == nil {
			id := p.Value.(record.PrepareRef).Participant
			participants = append(participants, id[:])
		}
	}
	if r.err == nil {
		r.err = checkSet(participants, participants)
	}
	e.Result = decodeT(r, typeResult, minor, ctx, "Result", true)
	e.Selected = r.objectRef()
	return e
}

// checkEmergencyBody applies the codec-local rules of l.198-252: typed
// object kinds, candidate/proof tags and the coordinator identity of an
// E_DECISION. Graph rules (targets, sync order, cycles) are in graph.go.
func checkEmergencyBody(ctx *frameContext, body any) error {
	switch b := body.(type) {
	case ECommit:
		if b.Mutation.Protection != ProtectionEmergency || b.Mutation.Encoding != EncodingV2 || !ownerRef(b.Mutation) {
			return errorf(ErrModeConfusion, "E_COMMIT mutation is not an emergency owner frame")
		}
		return b.Selected.Expect(KindSelection)
	case EDecision:
		return checkEDecision(ctx, b)
	case EProtect:
		if b.Target.Encoding != EncodingV2 || b.Target.Protection != ProtectionEmergency || !ownerRef(b.Target) {
			return errorf(ErrModeConfusion, "E_PROTECT target is not an emergency owner frame")
		}
		if err := CheckObjectRefSet(b.Objects); err != nil {
			return err
		}
		return checkPredecessor(b.Predecessor)
	case EImport:
		if b.Original.Protection != ProtectionNormal {
			return errorf(ErrModeConfusion, "E_IMPORT original is not a NORMAL record")
		}
		return b.Selection.Expect(KindSelection)
	case ECheckpoint:
		if err := b.Checkpoint.Expect(KindCheckpoint); err != nil {
			return err
		}
		return checkPredecessor(b.Predecessor)
	case ModeInstall:
		if b.Mode != NormalRequired {
			return errorf(ErrValue, "MODE_INSTALL mode %d", b.Mode)
		}
		return b.Exit.Expect(KindExitPrepare)
	}
	return nil
}

func checkPredecessor(p *RecordRef) error {
	if p != nil && (p.Encoding != EncodingV2 || p.Protection != ProtectionEmergency) {
		return errorf(ErrModeConfusion, "predecessor is not an emergency frame")
	}
	return nil
}

func checkEDecision(ctx *frameContext, b EDecision) error {
	h := ctx.header
	id := b.ID.Value.(record.DecisionID)
	if UUID(id.Coordinator) != h.Volume || UUID(id.Generation) != h.Generation || UUID(id.Configuration) != h.Configuration || id.Epoch != h.Epoch {
		return invariant("E_DECISION identity differs from its coordinator history")
	}
	result := b.Result.Value.(record.TerminalResult)
	if !(b.Outcome == OutcomeCommit && result.Status == 1 || b.Outcome == OutcomeAbort && result.Status == 2) {
		return invariant("E_DECISION outcome")
	}
	if b.Begin.Encoding != EncodingV2 || b.Begin.Protection != ProtectionEmergency {
		return errorf(ErrModeConfusion, "E_DECISION begin is not an emergency frame")
	}
	return b.Selected.Expect(KindSelection)
}
