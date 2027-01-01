package origintxn

import (
	"bytes"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// A recovery that begins at a checkpoint (r15 slice 5e;
// docs/spec/Transactions/11-start-at-a-checkpoint.md). It reads no journal, copy or disk of
// the checkpoint's authority and of those before it.

// Start is a checkpoint with a record.MixedStart that an earlier Recover proved with
// RecoverInput.Checkpoint, over the sealed journals. Digest is the checkpoint's digest as
// the caller wrote it down durably after that proof. It is all that vouches for what lies
// below: take it from no store that the checkpoint itself comes from.
//
// The history behind it is still held against it: the first later authority names the
// history that it began from in each of its grants. If no later authority granted
// anything, nothing but Digest speaks for the checkpoint.
//
// Recover does not see the images of a checkpoint. If images are to be started from, the
// proof is that of fsservice.RecoverTransactions with the images offered, not Recover alone
// and so not the VerifyMixed of a transfer.
//
// A start inside an authority (version 3) is not proven by a Recover. It comes from
// Recovered.StartInside, after a RecoverPrefix over the caller's own durable journals.
type Start struct {
	Checkpoint record.MixedClosureCheckpoint
	Digest     record.Hash
}

// alive reports whether node left a trace under one of the skipped authorities that has the
// fence, see lineage.fencedBefore.
func (s *Start) alive(skipped []record.NormalAuthority, fence record.Hash, node record.UUID) bool {
	if s == nil {
		return false
	}
	return slices.ContainsFunc(skipped, func(a record.NormalAuthority) bool {
		if !slices.Contains(a.FenceLineage, fence) {
			return false
		}
		hash, err := record.NormalAuthorityHash(a)
		i := slices.IndexFunc(s.Checkpoint.Mixed.Start.Alive, func(x record.MixedAlive) bool { return x.Authority == hash })
		return err != nil || i < 0 || slices.Contains(s.Checkpoint.Mixed.Start.Alive[i].Nodes, node)
	})
}

// traces lists the nodes that are alive under c, also one that c did not admit: whatever
// alive looks at names a candidate here.
func (c *lineage) traces() record.MixedAlive {
	nodes := append(slices.Clone(c.authority.Admitted), c.authority.Sequencer.Node, c.authority.OwnerPartner.Node)
	if c.from != nil {
		nodes = append(nodes, c.from.alive...)
	}
	for _, s := range c.streams {
		nodes = append(nodes, s.Origin)
	}
	for _, g := range c.grants {
		nodes = append(nodes, g.header.OriginLaunch.Node)
	}
	for _, g := range c.ledger {
		nodes = append(nodes, g.header.OriginLaunch.Node)
	}
	for _, d := range c.disks {
		nodes = append(nodes, d.Node)
		for _, e := range d.Ends {
			nodes = append(nodes, e.Stream.Origin)
		}
		for _, s := range d.Statements {
			nodes = append(nodes, s.Stream.Origin)
		}
	}
	slices.SortFunc(nodes, func(a, b record.UUID) int { return bytes.Compare(a[:], b[:]) })
	nodes = slices.DeleteFunc(slices.Compact(nodes), func(n record.UUID) bool { return !c.alive(n) })
	return record.MixedAlive{Authority: c.hash, Nodes: nodes}
}

// StartFacts is CheckpointFacts for a checkpoint that a later recovery can start at. images
// are the digests of the images that it then starts from, one for each volume. It is
// refused where a start would lose something: an open transaction, whose plan no
// checkpoint carries, and an authority of which nobody had the ledger. After RecoverPrefix it is a
// start inside the authority that still runs (version 3), which a recovery reads behind the place.
// Its Alive has of that authority only the nodes that the prefix shows.
func (r *Recovered) StartFacts(place record.SelectedRef, images []record.MixedImage) (record.MixedChain, error) {
	if r.prefix && place != r.place.Cut {
		return record.MixedChain{}, fmt.Errorf("%w: a start at slot %d from a prefix up to slot %d", ErrContradiction, place.Slot.Serial, r.place.Cut.Slot.Serial)
	}
	if len(r.unledgered) > 0 {
		return record.MixedChain{}, fmt.Errorf("%w: a start over an authority of which nobody has the ledger", ErrUnsupported)
	}
	m := r.facts(place)
	if len(m.Open) > 0 {
		return record.MixedChain{}, fmt.Errorf("%w: a start with an open transaction", ErrUnsupported)
	}
	m.Version, m.Answers, m.Identities = 2, nil, r.used()
	if r.prefix {
		m.Version, m.Inside = 3, &record.MixedInside{Baseline: r.inside.Baseline, Opened: slices.Clone(r.inside.Opened)}
	}
	m.Start = &record.MixedStart{Generation: r.generation, Alive: slices.Clone(r.alive), Images: slices.Clone(images)}
	for _, t := range r.transactions {
		if r.retired(t.ID.Request) {
			continue
		}
		e, err := r.evidence(t)
		if err != nil {
			return record.MixedChain{}, err
		}
		m.Answers = append(m.Answers, record.MixedAnswer{ID: t.ID, Outcome: *t.Outcome})
		m.Start.Evidence = append(m.Start.Evidence, e)
	}
	if r.below != nil {
		m.Identities = append(m.Identities, r.below.Identities...)
	}
	slices.SortFunc(m.Identities, func(a, b record.MixedIdentity) int {
		if c := bytes.Compare(a.Operation[:], b.Operation[:]); c != 0 {
			return c
		}
		if c := bytes.Compare(a.Origin.Node[:], b.Origin.Node[:]); c != 0 {
			return c
		}
		return bytes.Compare(a.Origin.Incarnation[:], b.Origin.Incarnation[:])
	})
	m.Identities = slices.Compact(m.Identities) // facts names the answered ones of below too
	if r.rows {
		m.Identities = record.HighestOfRows(m.Identities)
	}
	var err error
	if m.Start.Operations, err = record.OperationsOf(m.Identities); err != nil {
		return record.MixedChain{}, fmt.Errorf("%w: a start: %v", ErrUnsupported, err)
	}
	return m, nil
}

// used are the operations that nobody may use again: those of the transactions and of the writes
// that took effect. A transaction that was refused or aborted is not among them: the view of the sequencer has no
// entry for it, and a successor whose ledger took them could be full where that one is not. A declined write leaves no entry in the ledger of a successor (part 9 of the
// transactions, slice 3b), so a client that asks again there gets a grant for the same operation,
// and a start that named it would refuse every checkpoint behind it for good.
//
// With rows a declined write below one that took effect may not be asked for again either, and nobody does: the node asked for
// the later one when it had given up the first. Transactions are not named then. Nobody but A's service gives their
// phases an ID, and what keeps a request from coming twice is its session.
func (r *Recovered) used() (out []record.MixedIdentity) {
	for _, t := range r.transactions {
		if !r.rows && t.Outcome != nil && t.Outcome.Outcome == record.TxnCommitted {
			out = append(out, record.MixedIdentity{Operation: t.Operation, Origin: t.Origin})
		}
	}
	for _, w := range slices.Concat(r.own, r.others) {
		if w.Commit {
			out = append(out, record.MixedIdentity{Operation: w.Operation, Origin: w.Origin})
		}
	}
	return out
}

// retired reports whether a floor or the end of its session covers the request.
func (r *Recovered) retired(id record.RequestID) bool {
	i := slices.IndexFunc(r.sessions, func(s recoveredSession) bool { return s.id == id.Session })
	return i >= 0 && (r.sessions[i].closed != nil || id.Number <= r.sessions[i].floor())
}

// retiredBelow is retired for the sessions as the Start has them. Without a Start the
// history has the request itself, and its result refuses another claim.
func (r *Recovered) retiredBelow(id record.RequestID) bool {
	return r.below != nil && slices.ContainsFunc(r.below.Sessions, func(s record.MixedSession) bool {
		if s.Principal != id.Session.Principal || s.Anchor != id.Session.Anchor || s.Nonce != id.Session.Nonce {
			return false
		}
		return s.Closed != nil || len(s.Floors) > 0 && id.Number <= s.Floors[len(s.Floors)-1].Floor
	})
}

func (r *Recovered) evidence(t *RecoveredTransaction) (record.MixedEvidence, error) {
	e := record.MixedEvidence{Claim: t.claim, Result: r.frames[t.Result]}
	g, err := decodeGrant(e.Result)
	if err != nil {
		return e, err
	}
	p, ok := g.rec.Payload.(record.TxnResult)
	if !ok {
		return e, fmt.Errorf("%w: a result of kind %d", ErrContradiction, g.ref.Kind)
	}
	if p.Complete == nil {
		return e, nil
	}
	e.Complete = r.frames[*p.Complete]
	if g, err = decodeGrant(e.Complete); err != nil {
		return e, err
	}
	c, ok := g.rec.Payload.(record.TxnComplete)
	if !ok {
		return e, fmt.Errorf("%w: a complete of kind %d", ErrContradiction, g.ref.Kind)
	}
	e.Decision = r.frames[c.Decision]
	return e, nil
}

// wanted is what the checkpoint must say of the history so far. The digests of its images
// are not checked here: whoever has the images does that (fsservice.RecoverTransactions).
func (r *Recovered) wanted(cp record.MixedClosureCheckpoint) (record.MixedChain, error) {
	if s := cp.Mixed.Start; s != nil {
		return r.StartFacts(cp.Manifest.Cut, s.Images)
	}
	if r.below != nil {
		return record.MixedChain{}, fmt.Errorf("%w: a checkpoint without a start, over a history that begins at one", ErrUnsupported)
	}
	return r.facts(cp.Manifest.Cut), nil
}

// begin fills r with what the start says, and returns the evidence of what comes behind it.
// Frames and disks of the authorities up to the start may be there still. Of such a frame only
// the reference is read, to tell where it belongs: one without a reference is refused.
func (r *Recovered) begin(in RecoverInput) (RecoverInput, error) {
	cp, m := in.Start.Checkpoint, in.Start.Checkpoint.Mixed
	if m.Version != 2 && m.Version != 3 || m.Start == nil || (m.Inside != nil) != (m.Version == 3) {
		return in, fmt.Errorf("%w: a checkpoint that no recovery can start at", ErrUnsupported)
	}
	if !m.HasOperations() {
		return in, fmt.Errorf("%w: the start's table of operations is not there", ErrWaiting)
	}
	if d, err := record.MixedClosureCheckpointDigest(cp); err != nil || d != in.Start.Digest {
		return in, fmt.Errorf("%w: the start is not the checkpoint that was proven", ErrContradiction)
	}
	if m.Inside != nil && (cp.Manifest.IssuedThrough != cp.Manifest.Cut.Slot.Serial || len(cp.Manifest.Unresolved) > 0) {
		return in, fmt.Errorf("%w: a start inside an authority whose sources take in a slot behind it", ErrContradiction)
	}
	at, err := r.upTo(in)
	if err != nil {
		return in, err
	}
	if in.Checkpoint != nil && slices.Contains(r.predecessors, in.Checkpoint.Manifest.Authority) {
		return in, fmt.Errorf("%w: a checkpoint at or below the start", ErrUnsupported)
	}
	r.start, r.rows = in.Start, in.Predecessors[at].NamesObjects()
	r.below, r.baseline, r.generation, r.affinity = &m, m.History, m.Start.Generation, slices.Clone(m.Affinity)
	r.highest, r.alive = slices.Clone(m.Highest), slices.Clone(m.Start.Alive)
	if m.Inside != nil { // the authority is read on, and says all this again
		in.inside, r.baseline = insideOf(cp), m.Inside.Baseline
		r.predecessors = r.predecessors[:at]
		r.highest = slices.DeleteFunc(r.highest, func(s record.AuthoritySerial) bool { return s.Authority == cp.Manifest.Authority })
		r.alive = slices.DeleteFunc(r.alive, func(a record.MixedAlive) bool { return a.Authority == cp.Manifest.Authority })
		at--
	}
	for _, s := range m.Sessions {
		x := recoveredSession{id: sessionID(record.TxnSession{Principal: s.Principal, Anchor: s.Anchor, Nonce: s.Nonce}), operation: s.Operation, creds: s.Creds, closed: s.Closed}
		for _, f := range s.Floors {
			x.floors = append(x.floors, recoveredFloor{operation: f.Operation, previous: f.Previous, floor: f.Floor})
		}
		r.sessions = append(r.sessions, x)
	}
	for i, a := range m.Answers {
		t, err := r.answered(a, m.Start.Evidence[i])
		if err != nil {
			return in, fmt.Errorf("the start's answer of request %d: %w", a.ID.Request.Number, err)
		}
		r.transactions = append(r.transactions, t)
	}
	return r.behind(in, at)
}

// upTo finds the authority of the start among the predecessors and checks that the ones
// up to it are those that the start speaks of.
func (r *Recovered) upTo(in RecoverInput) (at int, err error) {
	cp := in.Start.Checkpoint
	at = -1
	for i, a := range in.Predecessors {
		next := in.Successor
		if i+1 < len(in.Predecessors) {
			next = in.Predecessors[i+1]
		}
		if last := i+1 == len(in.Predecessors); !last || !in.prefix { // the last of a prefix still runs
			if err := succeeds(a, next); err != nil {
				return 0, err
			}
		}
		hash, err := record.NormalAuthorityHash(a)
		if err != nil {
			return 0, err
		}
		r.predecessors = append(r.predecessors, hash)
		if hash == cp.Manifest.Authority {
			at = i
			break
		}
	}
	if at < 0 {
		return 0, fmt.Errorf("%w: a start at an authority that was never installed before", ErrContradiction)
	}
	same := slices.EqualFunc(r.predecessors, cp.Mixed.Start.Alive, func(h record.Hash, a record.MixedAlive) bool { return h == a.Authority })
	for _, s := range cp.Mixed.Highest {
		same = same && slices.Contains(r.predecessors, s.Authority)
	}
	if !same {
		return 0, fmt.Errorf("%w: the start speaks of other authorities than were installed", ErrContradiction)
	}
	return at, nil
}

// answered is a finished transaction from the exact frames that the start keeps of it.
func (r *Recovered) answered(a record.MixedAnswer, e record.MixedEvidence) (*RecoveredTransaction, error) {
	claim, err := decodeGrant(e.Claim)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrContradiction, err)
	}
	result, err := decodeGrant(e.Result)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrContradiction, err)
	}
	p, isClaim := claim.rec.Payload.(record.TxnClaim)
	o, isResult := result.rec.Payload.(record.TxnResult)
	if !isClaim || !isResult || p.ID != a.ID || o.ID != a.ID || (o.Complete == nil) != (len(e.Complete) == 0) || len(e.Complete) == 0 != (len(e.Decision) == 0) {
		return nil, fmt.Errorf("%w: frames of another request", ErrContradiction)
	}
	r.frames[result.ref] = e.Result
	if o.Complete != nil {
		complete, err := decodeGrant(e.Complete)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrContradiction, err)
		}
		c, ok := complete.rec.Payload.(record.TxnComplete)
		decision, err := record.NormalReference(e.Decision)
		if !ok || err != nil || complete.ref != *o.Complete || decision != c.Decision {
			return nil, fmt.Errorf("%w: frames of another outcome", ErrContradiction)
		}
		r.frames[complete.ref], r.frames[decision] = e.Complete, e.Decision
	}
	outcome := o.Outcome
	return &RecoveredTransaction{ID: a.ID, Original: p.Original, Creds: p.Credentials, Operation: claim.rec.Operation, Origin: claim.header.OriginLaunch,
		Action: selection.TxnKeep, Outcome: &outcome, Result: result.ref, claim: e.Claim, below: true}, nil
}

// Began is how many of RecoverInput.Predecessors the recovery did not read: those up to
// its Start, zero without one. One that the Start is inside of counts here, though what lies
// behind the place is read.
func (r *Recovered) Began() int {
	if r.below == nil {
		return 0
	}
	return len(r.below.Start.Alive)
}

// behind takes the evidence of the authorities up to index at out of in. What was kept of
// them is handed on as it came, not completed from a journal: a start releases nothing.
func (r *Recovered) behind(in RecoverInput, at int) (RecoverInput, error) {
	in.skipped, in.Predecessors, in.Baseline = in.Predecessors[:at+1], in.Predecessors[at+1:], r.baseline
	skipped := func(h record.Hash) bool { return slices.Contains(r.predecessors, h) }
	journals := make([]Journal, 0, len(in.Journals))
	for _, j := range in.Journals {
		kept := Journal{Node: j.Node}
		for _, raw := range j.Frames {
			ref, err := record.NormalReference(raw)
			if err != nil {
				return in, fmt.Errorf("%w: %v", ErrContradiction, err)
			}
			if !slices.ContainsFunc(in.skipped, func(a record.NormalAuthority) bool { return (&lineage{authority: a}).has(ref.Stream) }) {
				kept.Frames = append(kept.Frames, raw)
			}
		}
		if in.inside != nil {
			var err error
			in.inside.journals[j.Node] = kept.Frames
			if kept.Frames, err = in.inside.split(kept.Frames); err != nil {
				return in, err
			}
		}
		journals = append(journals, kept)
	}
	in.Journals = journals
	for _, x := range in.Equivalents {
		if skipped(x.Authority) {
			r.volatile = append(r.volatile, x)
		}
	}
	in.Equivalents = slices.DeleteFunc(slices.Clone(in.Equivalents), func(x Equivalent) bool { return skipped(x.Authority) })
	for i, x := range in.Equivalents {
		if in.inside == nil || x.EndsAt != nil || x.Authority != in.Start.Checkpoint.Manifest.Authority {
			continue
		}
		var err error
		in.Equivalents[i].came = x.Frames
		if in.Equivalents[i].Frames, err = in.inside.split(x.Frames); err != nil {
			return in, err
		}
	}
	in.Lost, in.LostPartners = slices.DeleteFunc(slices.Clone(in.Lost), skipped), slices.DeleteFunc(slices.Clone(in.LostPartners), skipped)
	in.LostThirds = slices.DeleteFunc(slices.Clone(in.LostThirds), skipped)
	in.Witnesses = slices.DeleteFunc(slices.Clone(in.Witnesses), func(w Witness) bool { return skipped(w.Authority) })
	return in, nil
}
