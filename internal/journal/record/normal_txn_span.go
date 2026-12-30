package record

import (
	"errors"
	"fmt"
)

// maxTxnSpan bounds the slots of one transaction, declined phases included.
const maxTxnSpan = 2048

// ErrTxnEvidence reports creator bytes or a RESULT_ACCEPT that the caller does
// not have. It is unknown evidence, never proof of absence.
var ErrTxnEvidence = errors.New("normal transaction evidence is missing")

// TxnFrames is A's retained chain. ResultAcceptance names the RESULT_ACCEPT of
// a grant; it is only a hint where to look, every byte is checked.
type TxnFrames interface {
	Frame(NormalRef) ([]byte, bool)
	ResultAcceptance(grant NormalRef) (NormalRef, bool)
}

// CommittedTxn is what the frames of one protected COMMITTED COMPLETE prove.
// Redo holds the protected prepare of every participant.
type CommittedTxn struct {
	ID         TxnID
	Complete   NormalRef
	Intent     Intent
	Redo       map[UUID]Redo
	Domains    []TxnDomain
	Generation uint64
	Source     ObjectID
	Before     SelectedRef // the claim's predecessor
}

// VerifyTxnCommitted checks that cut selects the protected COMPLETE of a
// COMMITTED transaction under the authority with this hash and sequencer. It
// needs no frame from before the transaction except its session, its affinity
// and what they and the claim name directly: a transaction holds the closure's
// order from its claim on, so its slots are one unbroken run, and every slot
// from the claim to cut must be its own. previous is the last visible cut (nil:
// none); the run must begin behind it.
//
// It applies the phase rules of VerifyTxnGraph to that run. It cannot see what
// only older history shows: whether previous is an ancestor of the claim (VerifyTxnUnseen proves that), an
// earlier claim of the same request, a floor or a CLOSED session before it, and
// the affinity copies on members other than the one the bind names. Those stay
// with A, which builds the chain, and with VerifyTxnGraph. Like every graph
// check it proves neither sync nor retention nor fencing.
func VerifyTxnCommitted(authority Hash, sequencer Launch, cut SelectedRef, previous *SelectedRef, frames TxnFrames) (CommittedTxn, error) {
	s := txnSpan{frames: frames, graph: map[NormalRef]NormalRecord{}, exchanged: map[NormalRef]bool{}, run: map[NormalRef]bool{}}
	if cut.Slot.Authority != authority || cut.Slot.Sequencer != sequencer {
		return CommittedTxn{}, failure("normal transaction cut is not under the installed authority")
	}
	if previous != nil && previous.Slot.Authority != authority {
		return CommittedTxn{}, failure("normal transaction visible cut is not under the installed authority")
	}
	completeRef, claimRef, err := s.walk(cut, previous)
	if err != nil {
		return CommittedTxn{}, err
	}
	if err := s.surroundings(claimRef); err != nil {
		return CommittedTxn{}, err
	}
	if err := s.verify(); err != nil {
		return CommittedTxn{}, err
	}
	out, err := s.committed(completeRef)
	out.Before = *s.graph[claimRef].Payload.(TxnClaim).Header.Predecessor // walk has found one
	return out, err
}

// txnSpan is the graph of one transaction's run of slots. Frames that are in
// graph but not in exchanged are only named by the run; no rule but the exact
// bytes holds for them.
type txnSpan struct {
	frames    TxnFrames
	graph     map[NormalRef]NormalRecord
	exchanged map[NormalRef]bool
	run       map[NormalRef]bool // the transaction's own grants
}

func (s *txnSpan) load(ref NormalRef) (NormalRecord, error) {
	if r, ok := s.graph[ref]; ok {
		return r, nil
	}
	data, ok := s.frames.Frame(ref)
	if !ok {
		return NormalRecord{}, fmt.Errorf("%w: no frame of kind %d", ErrTxnEvidence, ref.Kind)
	}
	got, err := NormalReference(data)
	if err != nil {
		return NormalRecord{}, err
	}
	if got != ref {
		return NormalRecord{}, failure("normal transaction creator bytes differ")
	}
	r, err := DecodeNormal(data)
	if err != nil {
		return NormalRecord{}, err
	}
	s.graph[ref] = r
	return r, nil
}

func loadTxn[T any](s *txnSpan, ref NormalRef) (T, error) {
	var none T
	r, err := s.load(ref)
	if err != nil {
		return none, err
	}
	p, ok := r.Payload.(T)
	if !ok {
		return none, failure(fmt.Sprintf("normal transaction ref holds %T, not %T", r.Payload, none))
	}
	return p, nil
}

// exchange loads the complete P1-P7 exchange of grant, from its RESULT_ACCEPT
// back, and returns the cut that selected it. The links are checked in verify.
func (s *txnSpan) exchange(grant NormalRef) (SelectedRef, SlotSelection, error) {
	fail := func(err error) (SelectedRef, SlotSelection, error) { return SelectedRef{}, SlotSelection{}, err }
	hint, ok := s.frames.ResultAcceptance(grant)
	if !ok {
		return fail(fmt.Errorf("%w: no RESULT_ACCEPT of a kind %d grant", ErrTxnEvidence, grant.Kind))
	}
	accept, err := loadTxn[MemoryAcceptance](s, hint)
	if err != nil {
		return fail(err)
	}
	if accept.Phase != 3 || accept.Grant != grant {
		return fail(failure("normal transaction phase is not protected by its own RESULT_ACCEPT"))
	}
	result, err := loadTxn[NormalResult](s, accept.Target)
	if err != nil {
		return fail(err)
	}
	selection, err := loadTxn[SlotSelection](s, result.Selected.Certificate)
	if err != nil {
		return fail(err)
	}
	choice, err := loadTxn[OriginChoice](s, selection.Choice)
	if err != nil {
		return fail(err)
	}
	g, err := s.load(grant)
	if err != nil {
		return fail(err)
	}
	header, ok := g.Payload.(txnPhase)
	if !ok {
		return fail(failure("normal transaction run holds a slot of another operation"))
	}
	// The codec binds the result only to the origin node; the launch that chose
	// must also have fixed it.
	if s.graph[accept.Target].Creator != header.txnHeader().OriginLaunch {
		return fail(failure("normal transaction result creator is not its origin launch"))
	}
	refs := append([]NormalRef{grant, hint, accept.Target, result.Selected.Certificate, selection.Choice, selection.Acceptance}, choice.Fragment...)
	if choice.Prepared != nil {
		refs = append(refs, *choice.Prepared)
	}
	for _, ref := range refs {
		if _, err := s.load(ref); err != nil {
			return fail(err)
		}
		s.exchanged[ref] = true
	}
	return result.Selected, selection, nil
}

// walk follows the predecessors from COMPLETE's cut back to the committed claim
// of the same request. Every slot on the way must be the transaction's own.
func (s *txnSpan) walk(cut SelectedRef, previous *SelectedRef) (complete, claim NormalRef, err error) {
	var id TxnID
	for range maxTxnSpan {
		selection, err := loadTxn[SlotSelection](s, cut.Certificate)
		if err != nil {
			return complete, claim, err
		}
		selected, _, err := s.exchange(selection.Grant)
		if err != nil {
			return complete, claim, err
		}
		if selected != cut {
			return complete, claim, failure("normal transaction result differs from its cut")
		}
		payload := s.graph[selection.Grant].Payload
		got, ok := txnIDOf(payload)
		if complete == (NormalRef{}) {
			c, is := payload.(TxnComplete)
			if !is || selection.Outcome != 1 {
				return complete, claim, failure("normal transaction cut does not select a COMPLETE")
			}
			if c.Outcome.Outcome != TxnCommitted {
				return complete, claim, failure("normal transaction is not COMMITTED")
			}
			complete, id = selection.Grant, c.ID
		}
		if !ok || got != id {
			return complete, claim, failure("normal transaction run holds a slot of another request")
		}
		s.run[selection.Grant] = true
		before := payload.(txnPhase).txnHeader().Predecessor
		if before == nil {
			return complete, claim, failure("normal transaction has no slot for its session")
		}
		if _, is := payload.(TxnClaim); is { // the bind rule requires a protected one
			if previous != nil && before.Slot.Serial <= previous.Slot.Serial && *before != *previous {
				return complete, claim, failure("normal transaction does not begin behind the visible cut")
			}
			return complete, selection.Grant, nil
		}
		cut = *before
	}
	return complete, claim, failure("normal transaction run is too long")
}

// surroundings loads the protected session and affinity from before the claim
// and every other frame the exchanges name.
func (s *txnSpan) surroundings(claim NormalRef) error {
	outside := map[NormalRef]bool{s.graph[claim].Payload.(TxnClaim).Session: true}
	for ref := range s.run {
		for _, dep := range normalDependencies(s.graph[ref].Payload) {
			switch {
			case dep.Kind == TxnAffinityKind:
				outside[dep] = true
			case txnKind(dep.Kind) && dep.Kind != TxnSessionKind && !s.run[dep]:
				return failure("normal transaction names a phase outside its run")
			}
		}
	}
	first := s.graph[claim].Payload.(TxnClaim).Header.Slot
	for ref := range outside {
		selected, selection, err := s.exchange(ref)
		if err != nil {
			return err
		}
		if selection.Outcome != 1 || selected.Slot.Authority != first.Authority || selected.Slot.Serial >= first.Serial {
			return failure("normal transaction session or affinity is not protected before the claim")
		}
	}
	for ref := range s.exchanged {
		for _, dep := range normalDependencies(s.graph[ref].Payload) {
			if _, err := s.load(dep); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *txnSpan) verify() error {
	for ref := range s.exchanged {
		r := s.graph[ref]
		if err := verifyNormalTypedReferences(r.Payload, s.graph, nil, nil); err != nil {
			return err
		}
		if err := verifyNormalLinks(ref, r, s.graph); err != nil {
			return err
		}
	}
	if err := verifyNormalUniqueness(s.graph); err != nil {
		return err
	}
	x := newTxnIndex(s.graph)
	for _, rule := range []func(txnIndex) error{
		verifyTxnOrder, verifyTxnIdentity, verifyTxnClaims, verifyTxnBindRoles, verifyTxnBegins, verifyTxnPrepares,
		verifyTxnDecisions, verifyTxnInstalls, verifyTxnBarriers, verifyTxnCompletes, verifyTxnRoles,
	} {
		if err := rule(x); err != nil {
			return err
		}
	}
	return nil
}

// committed reads the effect and compares the outcome's objects with it.
func (s *txnSpan) committed(ref NormalRef) (CommittedTxn, error) {
	x := txnIndex{graph: s.graph}
	c := payloadOf[TxnComplete](x, ref)
	d := payloadOf[TxnDecision](x, c.Decision)
	barrier := payloadOf[TxnViewBarrier](x, c.Barrier)
	bind := txnBindOfDecision(x, d)
	source, replaced := txnIntentObjects(bind.Intent)
	if source == nil || *c.Outcome.Source != *source || (c.Outcome.Replacement == nil) != (replaced == nil) || replaced != nil && *c.Outcome.Replacement != *replaced {
		return CommittedTxn{}, failure("normal transaction outcome names another object than its intent")
	}
	out := CommittedTxn{ID: c.ID, Complete: ref, Intent: bind.Intent, Redo: map[UUID]Redo{}, Domains: barrier.Domains, Generation: barrier.Generation, Source: *source}
	for _, p := range d.Prepares {
		out.Redo[p.Volume] = payloadOf[TxnPrepared](x, p.Prepared).Redo
	}
	return out, nil
}

// txnIntentObjects names the moved or linked object and the replaced one.
func txnIntentObjects(i Intent) (source, replaced *ObjectID) {
	switch a := i.Arguments.(type) {
	case Link:
		return &a.Source, nil
	case Rename:
		if a.Noop {
			return &a.Source, nil
		}
		return &a.Source, a.Replaced
	}
	return nil, nil
}
