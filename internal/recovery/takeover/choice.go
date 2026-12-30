package takeover

// L1 to M4 (task ad5, T11; docs/spec/Takeover/19-the-successor.md, "The choice at both nodes"): each of the two nodes of the
// pair chooses from its own disk behind the digest of S5, and only if both say the same does each write its recovery. The
// controller has no frame and decides nothing.

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/resolved"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

const (
	codeL1 uint16 = 65
	codeL2 uint16 = 66
	codeM1 uint16 = 81
	codeM2 uint16 = 82
	codeM3 uint16 = 83
	codeM4 uint16 = 84
)

// installNotBuilt is why an attempt ends behind M4.
const installNotBuilt = "install-not-built"

// chosen is what this process knows of the choice. A later one asks again.
type chosen struct {
	from   *record.ReportChoice // with what both nodes agreed on
	at     map[record.UUID]record.NormalRef
	viewed map[record.UUID]bool
}

// chooser is the action of L1, L2 and M1 to M4.
type chooser struct{ discoverer }

var (
	_ transition.Selector     = chooser{}
	_ transition.Materializer = chooser{}
)

// Participants: M2 is the next sequencer, M3 the next partner, M4 both.
func (c chooser) Participants(ctx context.Context, r transition.Request) ([]record.UUID, error) {
	both, err := c.discoverer.Participants(ctx, r)
	if err != nil {
		return nil, err
	}
	switch r.Step.Code {
	case codeM2:
		return both[:1], nil
	case codeM3:
		return both[1:], nil
	}
	return both, nil
}

// Perform looks first whether the pair of D1 still lives and nothing else changed. That is all that M1 does.
func (c chooser) Perform(ctx context.Context, r transition.Request) (transition.Outcome, error) {
	a := c.a
	if out, ok, err := a.noEmergency(ctx); !ok || err != nil {
		return out, err
	}
	if out, err := a.recheck(ctx); err != nil || out.Hold != transition.Running || out.Superseded {
		return out, err
	}
	if r.Step.Code == codeL1 {
		a.choice = chosen{}
	}
	ev, err := a.chooses(ctx, r, record.ReportRecover)
	if err != nil {
		return a.surveyEnds(ctx, err)
	}
	return transition.Outcome{Evidence: ev}, nil
}

// Verify asks the nodes again, unless this process just had it from them. It writes nothing there.
func (c chooser) Verify(ctx context.Context, r transition.Request, ev []transition.Evidence) (bool, error) {
	now, err := c.a.chooses(ctx, r, record.ReportView)
	if err != nil {
		return verifyFails(err)
	}
	return slices.EqualFunc(transition.SortEvidence(now), transition.SortEvidence(ev), sameEvidence), nil
}

func verifyFails(err error) (bool, error) {
	if errors.As(err, new(*surveyEnd)) {
		return false, nil // the step rule names the step whose evidence is gone
	}
	return false, waitOf(err)
}

// chooses gives the evidence of one step. what is how M2 and M3 ask: to write the recovery, or only to look for it.
func (a *Attempt) chooses(ctx context.Context, r transition.Request, what uint8) ([]transition.Evidence, error) {
	if r.Step.Code == codeM1 {
		return transition.PairEvidence(transition.Pair{A: a.seen.pair[0], B: a.seen.pair[1]}), nil
	}
	if err := a.agrees(ctx); err != nil {
		return nil, err
	}
	q := a.choice.from
	switch r.Step.Code {
	case codeL1:
		return a.choiceEvidence("frontier", q.Agreed.Through)
	case codeL2:
		next, err := record.NormalAuthorityHash(q.Successor)
		if err != nil {
			return nil, err
		}
		return a.choiceEvidence("cut", q.Agreed.Through, next, q.Agreed.Cut, q.Agreed.Recovery, q.Agreed.History, q.Agreed.Ledger)
	case codeM2, codeM3:
		it, _ := a.pairAt(*r.Instance)
		ref, ok := a.choice.at[it.Node]
		if !ok {
			var err error
			if ref, err = a.recoveryAt(ctx, what, it); err != nil {
				return nil, err
			}
		}
		return transition.ReceiptEvidence(transition.Receipt{Holder: it, Durable: []record.NormalRef{ref}, Recovery: &ref}), nil
	case codeM4:
		it, _ := a.pairAt(*r.Instance)
		if !a.choice.viewed[it.Node] {
			if _, err := a.recoveryAt(ctx, record.ReportView, it); err != nil {
				return nil, err
			}
			a.choice.viewed[it.Node] = true
		}
		return transition.ViewEvidence(it, nextview.DigestOf(q.Agreed.History, q.Agreed.Ledger)), nil
	}
	return nil, errNotBuilt
}

// choiceName begins what the evidence of L1 and L2 is a digest of.
const choiceName = "HOMELABFS-CHOICE/1\x00"

// choiceEvidence is one digest of what both nodes said, bound to the survey that it is of.
func (a *Attempt) choiceEvidence(what string, through uint64, says ...record.Hash) ([]transition.Evidence, error) {
	q, to := a.choice.from, a.seen.pair[0]
	h := sha256.New()
	err := binary.Write(h, binary.BigEndian, slices.Concat([]byte(choiceName+what+"\x00"), q.Survey[:]))
	for _, v := range []any{q.Base, through, says} {
		err = errors.Join(err, binary.Write(h, binary.BigEndian, v))
	}
	return []transition.Evidence{{Class: transition.ClassAcknowledge, Digest: record.Hash(h.Sum(nil)), Locator: slices.Concat(to.Node[:], to.Incarnation[:])}}, err
}

// agrees is L1 and L2 at both nodes in one round: nothing is written, and both have to say the same.
func (a *Attempt) agrees(ctx context.Context) error {
	if a.choice.from != nil {
		return nil
	}
	q, err := a.choiceOf(ctx)
	if err != nil {
		return err
	}
	way, _, err := a.courier()
	if err != nil {
		return err
	}
	var says [2]record.ReportChosen
	for i, at := range a.seen.pair {
		if says[i], err = way.Choice(ctx, record.ReportSelect, at, q); err != nil {
			return err
		}
	}
	if err := differ(says[0], says[1]); err != nil {
		return err
	}
	q.Agreed = &says[0]
	a.choice = chosen{from: &q, at: map[record.UUID]record.NormalRef{}, viewed: map[record.UUID]bool{}}
	return nil
}

// choiceOf is what both nodes get. What S4 proved is not in it: each node has that beside its seals, and the digest of
// S5 has it too, so no second word can come.
func (a *Attempt) choiceOf(ctx context.Context) (q record.ReportChoice, err error) {
	for _, r := range a.log.Records() {
		for _, e := range r.Evidence {
			if r.Type == transition.TypeComplete && r.Step == codeS5 && e.Class == transition.ClassAcknowledge {
				q.Survey = e.Digest // the last one counts
			}
		}
	}
	_, p, err := a.courier()
	if err != nil || q.Survey == (record.Hash{}) || a.reserved == nil {
		return q, errors.Join(err, fmt.Errorf("takeover: L1 without the digest of S5 and a reservation (%t)", a.reserved != nil))
	}
	closed, err := a.excluded(ctx)
	if err != nil {
		return q, err
	}
	var fences []record.Hash
	for _, e := range closed {
		fences = append(fences, e.Digest)
	}
	configuration := record.UUID(a.reserved.Attempt.Reserved[0].History.Configuration)
	if q.Successor, err = resolved.Successor(a.seen.authority, p, configuration, a.seen.pair, fences); err != nil {
		err = person("successor-authority", err)
	}
	return q, err
}

// differ ends the attempt if the two nodes chose otherwise. From one survey that comes of two builds, or of a fault.
func differ(x, y record.ReportChosen) error {
	const why = "both nodes began with the same survey. Look whether they run the same build with the same keys, and give the command again"
	switch {
	case x.Through != y.Through || x.Cut != y.Cut:
		return person("cuts-differ", errors.New(why))
	case x.Recovery != y.Recovery:
		return person("recoveries-differ", errors.New(why))
	case x.History != y.History:
		return &surveyEnd{participant.AskQuarantined, "view-mismatch", errors.New(why)}
	case x.Ledger != y.Ledger:
		return person("ledgers-differ", errors.New("the files are the same, and one node knows more IDs. To take both is not built. "+why))
	}
	return nil
}

// recoveryAt asks one node to write its recovery, or to show it and build its view again. The node compares all that both
// agreed on before.
func (a *Attempt) recoveryAt(ctx context.Context, what uint8, at record.Launch) (ref record.NormalRef, err error) {
	had, ok := a.choice.at[at.Node]
	way, _, err := a.courier()
	if err != nil {
		return ref, err
	}
	says, err := way.Choice(ctx, what, at, *a.choice.from)
	if err != nil {
		return ref, err
	}
	if ref = *says.At; ok && ref != had {
		return ref, person("recovery-differs:"+at.Node.String(), fmt.Errorf("frame %d of its journal, and it was frame %d", ref.Sequence, had.Sequence))
	}
	a.choice.at[at.Node] = ref
	return ref, nil
}

// viewed: M4 is done at both nodes.
func (a *Attempt) viewed() bool {
	done := map[record.UUID]bool{}
	for _, r := range a.log.Records() {
		if r.Type == transition.TypeComplete && r.Step == codeM4 && r.Instance != nil {
			done[*r.Instance] = true
		}
	}
	return len(done) == len(a.pair)
}

// Choice is one of the three asks at one node: ReportSelect, or ReportRecover or ReportView with what both agreed on.
// Whatever else than that the node says is an end by its name.
func (c Courier) Choice(ctx context.Context, what uint8, at record.Launch, q record.ReportChoice) (says record.ReportChosen, err error) {
	if q.Look, err = c.NewID(); err != nil {
		return says, err
	}
	raw, err := record.EncodeReportChoice(q)
	if err != nil {
		return says, err
	}
	left, err := c.push(ctx, at, record.ReportAsk{What: what}, raw)
	if err = asks(at.Node, at, err); WaitReason(err) != "" && WaitReason(err) != noAnswerOf+at.Node.String() {
		return says, &passing{"choice:" + at.Node.String(), err}
	}
	if err != nil {
		return says, err
	}
	invalid := func(why error) error { return person("choice-invalid:"+at.Node.String(), why) }
	if says, err = record.DecodeReportChosen(left); err != nil {
		return says, invalid(err)
	}
	if says.Ends != "" {
		end := &surveyEnd{participant.AskNeedsOperator, reasonText(says.Ends), errors.New(says.Why)}
		if says.Damaged {
			end.action = participant.AskQuarantined
		}
		return says, end
	}
	if (says.At == nil) != (q.Agreed == nil) || says.At != nil && (says.At.Creator != at || says.At.Stream.Origin != at.Node) {
		return says, invalid(errors.New("it does not say where this launch has its recovery"))
	}
	if had := says; q.Agreed != nil {
		if had.At = nil; had != *q.Agreed {
			return says, invalid(errors.New("it did something else than what both agreed on"))
		}
	}
	return says, nil
}
