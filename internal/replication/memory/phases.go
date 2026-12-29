package memory

import (
	"bytes"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Choice is ORIGIN_COMMIT (or a durable DECLINE) as M receives it: O's exact
// OriginChoice frame and O's durable-prefix assertion. M checks the assertion
// structurally only; the caller's session must have authenticated it.
type Choice struct {
	Grant   record.NormalRef
	Choice  []byte
	Durable record.Durable
}

// Result is RESULT_PROTECTED as M receives it: O's exact NormalResult frame,
// A's SlotSelection certificate it names, and O's durable assertion, which M
// checks structurally only (the caller's session authenticates it).
type Result struct {
	Grant             record.NormalRef
	Result, Selection []byte
	Durable           record.Durable
}

// Choose validates and retains O's durable choice and returns COMMIT_ACCEPT.
// A DECLINE is retained the same way so A can later resolve NO_EFFECT.
func (r *Recipient) Choose(in Choice) (Acceptance, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	h, err := r.lookup(in.Grant)
	if err != nil {
		return Acceptance{}, err
	}
	if h.phase >= ChoiceAccepted {
		return repeat(h, 1, h.choice, in.Choice)
	}
	ref, outcome, err := checkChoice(r.adopted, h, in.Choice)
	if err != nil {
		return Acceptance{}, err
	}
	if err := checkDurable(in.Durable, h.grant.Origin, ref); err != nil {
		return Acceptance{}, err
	}
	owned := uint64(len(in.Choice))
	a, lease, err := r.emit(h, ChoiceAccepted, owned, 0, record.MemoryAcceptance{Target: ref, DurableThrough: in.Durable.Through})
	if err != nil {
		return Acceptance{}, err
	}
	h.choiceRef, h.choice, h.outcome = ref, bytes.Clone(in.Choice), outcome
	return h.record(ChoiceAccepted, a, lease, owned), nil
}

func checkChoice(a *record.Adoption, h *holding, raw []byte) (record.NormalRef, uint8, error) {
	rec, ref, err := decode(raw)
	if err != nil {
		return ref, 0, err
	}
	c, ok := rec.Payload.(record.OriginChoice)
	g := h.grant
	if !ok || !a.Chooses(g.Slot, g.OriginLaunch, rec.Creator, c.Choice) || rec.Stream != g.Origin || rec.Operation != g.Operation || c.Grant != h.grantRef || c.Slot != g.Slot {
		return ref, 0, fmt.Errorf("%w: choice grant/origin binding", ErrInvalid)
	}
	if !slices.Contains(c.Fragment, h.fragmentRef) || ref.Sequence <= h.fragmentRef.Sequence {
		return ref, 0, fmt.Errorf("%w: choice does not follow the retained fragment", ErrInvalid)
	}
	prepared := h.accepted[0].Ref
	if (c.Choice == 1 && (c.Prepared == nil || *c.Prepared != prepared)) || (c.Choice == 2 && c.Prepared != nil) {
		return ref, 0, fmt.Errorf("%w: choice prepared-acceptance binding", ErrInvalid)
	}
	return ref, c.Choice, nil
}

// Result validates A's selection and O's result against the retained choice
// and returns RESULT_ACCEPT. The selected slot becomes M's predecessor, which
// opens the next reservation.
func (r *Recipient) Result(in Result) (Acceptance, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	h, err := r.lookup(in.Grant)
	if err != nil {
		return Acceptance{}, err
	}
	if h.phase == ResultAccepted {
		return repeat(h, 2, h.result, in.Result)
	}
	if h.phase != ChoiceAccepted {
		return Acceptance{}, ErrState
	}
	selected, err := r.checkSelection(h, in.Selection)
	if err != nil {
		return Acceptance{}, err
	}
	resultRef, err := checkResult(r.adopted, h, selected, in.Result)
	if err != nil {
		return Acceptance{}, err
	}
	if err := checkDurable(in.Durable, h.grant.Origin, resultRef); err != nil {
		return Acceptance{}, err
	}
	owned := uint64(len(in.Result) + len(in.Selection))
	a, lease, err := r.emit(h, ResultAccepted, owned, 0, record.MemoryAcceptance{Target: resultRef, DurableThrough: in.Durable.Through})
	if err != nil {
		return Acceptance{}, err
	}
	h.result, h.selection, h.resultRef, h.selected = bytes.Clone(in.Result), bytes.Clone(in.Selection), resultRef, selected
	out := h.record(ResultAccepted, a, lease, owned)
	r.last, r.pending = &record.SelectedRef{Slot: h.grant.Slot, Certificate: selected}, nil
	if r.cfg.OneOrder != nil {
		r.cfg.OneOrder.Protected(h.grantRef, selected)
	}
	return out, nil
}

// checkSelection requires A's certificate to resolve this exact slot from the
// retained choice and this M's own CHOICE acceptance.
func (r *Recipient) checkSelection(h *holding, raw []byte) (record.NormalRef, error) {
	rec, ref, err := decode(raw)
	if err != nil {
		return ref, err
	}
	s, ok := rec.Payload.(record.SlotSelection)
	g := h.grant
	if !ok || rec.Creator != r.cfg.Authority.Sequencer || !sameHistory(rec.Stream, g.Origin) || rec.Operation != g.Operation || s.Grant != h.grantRef || s.Slot != g.Slot {
		return ref, fmt.Errorf("%w: selection grant/sequencer binding", ErrInvalid)
	}
	samePredecessor := (s.Predecessor == nil) == (g.Predecessor == nil) && (s.Predecessor == nil || *s.Predecessor == *g.Predecessor)
	if !samePredecessor || s.Outcome != h.outcome || s.Choice != h.choiceRef || s.Acceptance != h.accepted[1].Ref || !slices.Contains(s.Volumes, g.Origin.Volume) {
		return ref, fmt.Errorf("%w: selection choice/acceptance binding", ErrInvalid)
	}
	return ref, nil
}

// checkResult requires O's result to bind the selection and the exact output
// the grant fixed for that outcome.
func checkResult(a *record.Adoption, h *holding, selected record.NormalRef, raw []byte) (record.NormalRef, error) {
	rec, ref, err := decode(raw)
	if err != nil {
		return ref, err
	}
	p, ok := rec.Payload.(record.NormalResult)
	g := h.grant
	want := g.Result
	if h.outcome == 2 {
		want = g.NoEffectResult
	}
	if !ok || !a.Ends(g.Slot, g.OriginLaunch, rec.Creator) || rec.Stream != g.Origin || rec.Operation != g.Operation || p.Grant != h.grantRef ||
		p.Selected != (record.SelectedRef{Slot: g.Slot, Certificate: selected}) || !sameResult(p.Value, want) || ref.Sequence <= h.choiceRef.Sequence {
		return ref, fmt.Errorf("%w: result selection/value binding", ErrInvalid)
	}
	return ref, nil
}

func (r *Recipient) lookup(grant record.NormalRef) (*holding, error) {
	if _, ok := r.transferred[grant]; ok {
		return nil, ErrTransferred
	}
	h := r.held[grant]
	if h == nil {
		return nil, ErrState
	}
	return h, nil
}

// repeat returns the original receipt for identical bytes; anything else for
// an accepted phase is equivocation and is refused.
func repeat(h *holding, index int, held, got []byte) (Acceptance, error) {
	if !bytes.Equal(held, got) {
		return Acceptance{}, ErrConflict
	}
	a := h.accepted[index]
	return Acceptance{a.Ref, bytes.Clone(a.Frame)}, nil
}
