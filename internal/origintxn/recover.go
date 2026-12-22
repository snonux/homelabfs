package origintxn

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

var (
	// ErrWaiting: evidence is missing. Nothing may be decided or served.
	ErrWaiting = errors.New("origintxn: recovery evidence is missing")
	// ErrContradiction: evidence conflicts. The closure is quarantined.
	ErrContradiction = errors.New("origintxn: recovery evidence conflicts")
	// ErrUnsupported: the chain holds a record this engine cannot resume.
	ErrUnsupported = errors.New("origintxn: recovery of this record is not supported")
	// ErrSealed refuses a message of an authority whose history was surveyed.
	ErrSealed = errors.New("origintxn: the authority is sealed for recovery")
)

// Journal is one node's complete durable origin journal: its streams of every
// epoch, in stream order. The caller vouches for three things: the frames are
// synced, none is left out, and the node writes no more under any authority
// they name (Origin.Seal, or a fenced and ended launch).
type Journal struct {
	Node   record.UUID
	Frames [][]byte
}

// Equivalent replaces the journal of a node that cannot be read, for one
// authority: everything that node's memory holder retained (Memory.Seal). The
// slot rule makes it enough: A selects nothing that M has not accepted. The
// caller vouches that the node is positively excluded and that the holder kept
// everything since the authority was installed. Frames that exist in RAM only
// must be made durable before the successor serves; see Recovered.Volatile.
// A node excluded since before the authority was installed has an equivalent
// without frames: it stays admitted as an offline replica and chose nothing.
type Equivalent struct {
	Authority record.Hash
	Missing   record.UUID
	Frames    [][]byte
}

// RecoverInput is the evidence for one closure. Predecessors are all
// authorities ever installed for it since Baseline, oldest first, from the
// control root: missing journals cannot show that an authority existed, so a
// list taken from the journals would turn lost history into an empty one.
// Baseline is the hash the first of them was installed with.
type RecoverInput struct {
	Predecessors []record.NormalAuthority
	Successor    record.NormalAuthority
	Baseline     record.Hash
	Journals     []Journal
	Equivalents  []Equivalent
}

// RecoveredTransaction is one claimed transaction as every authority up to now
// left it. An open one has no Outcome yet: the successor continues it from the
// claim (TxnContinue), aborts it with Code (TxnAbort) or finishes its decision
// (TxnResume, Commit and Code). Plan is set once a bind fixed it, and holds
// every participant's redo when Commit.
type RecoveredTransaction struct {
	ID        record.TxnID
	Original  record.OriginalRequest
	Creds     record.Credentials
	Operation record.UUID
	Origin    record.Launch
	Action    selection.TxnAction
	Commit    bool
	Code      uint16
	Term      uint64
	Plan      Plan
	Outcome   *record.TxnOutcome
	Result    record.NormalRef

	bound bool
}

type recoveredSession struct {
	id        fsapi.SessionID
	operation record.UUID
	creds     record.Credentials
	floors    []recoveredFloor
	closed    *record.UUID // the tombstone's operation
}

// recoveredFloor is one TxnFloor. The successor issues each of them again.
type recoveredFloor struct {
	operation       record.UUID
	previous, floor uint64
}

func (s recoveredSession) floor() uint64 {
	if n := len(s.floors); n > 0 {
		return s.floors[n-1].floor
	}
	return 0
}

// Recovered is the closure's transaction history over all its authorities. It
// is evidence for exactly one successor.
type Recovered struct {
	successor    record.Hash
	predecessors []record.Hash
	baseline     record.Hash
	generation   uint64
	sessions     []recoveredSession
	affinity     []record.UUID // one operation per member, or none
	transactions []*RecoveredTransaction
	frames       map[record.NormalRef][]byte
	volatile     []Equivalent
}

// Transactions lists every claimed transaction in the closure's order.
func (r *Recovered) Transactions() []RecoveredTransaction {
	out := make([]RecoveredTransaction, 0, len(r.transactions))
	for _, t := range r.transactions {
		out = append(out, *t)
	}
	return out
}

// Visible lists the terminal COMMITTED transactions in the closure's order.
// Their effects over the first baseline are the successor's starting view. A
// COMMIT without a result is not among them: a reader may have seen it, so the
// successor must not serve before it has published it again.
func (r *Recovered) Visible() []RecoveredTransaction {
	return slices.DeleteFunc(r.Transactions(), func(t RecoveredTransaction) bool {
		return t.Outcome == nil || t.Outcome.Outcome != record.TxnCommitted
	})
}

// Operations lists the operations the successor issues again. It is their
// origin, so its Origin must own them.
func (r *Recovered) Operations() []record.UUID {
	out := slices.Clone(r.affinity)
	for _, s := range r.sessions {
		out = append(out, s.operation)
		for _, f := range s.floors {
			out = append(out, f.operation)
		}
		if s.closed != nil {
			out = append(out, *s.closed)
		}
	}
	for _, t := range r.transactions {
		if t.Outcome == nil {
			out = append(out, t.Operation)
		}
	}
	return out
}

// Sessions lists every session, CLOSED ones included.
func (r *Recovered) Sessions() []fsapi.SessionID {
	var out []fsapi.SessionID
	for _, s := range r.sessions {
		out = append(out, s.id)
	}
	return out
}

// Affine reports that the closure's affinity was complete, so that the
// successor protects it again itself.
func (r *Recovered) Affine() bool { return len(r.affinity) > 0 }

// Volatile lists the equivalents the history rests on.
func (r *Recovered) Volatile() []Equivalent { return slices.Clone(r.volatile) }

// lineage is one authority's chain as the evidence shows it.
type lineage struct {
	hash      record.Hash
	authority record.NormalAuthority
	grants    map[record.NormalRef]grant
	choices   []selection.Choice
	results   []selection.Result
	through   map[record.OriginStream]record.NormalRef
	cut       []selection.Slot
	verdicts  []selection.TxnVerdict
}

// Recover resolves every slot of every authority from the origins' durable
// journals and folds the authorities into one history. It reads all of them
// because a successor protects adopted records again one by one: after a crash
// in between, its chain alone shows a bound transaction without a decision
// where an older chain holds the durable COMMIT.
//
// A's grant ledger is not needed. Every selected slot has a durable choice
// that encloses its exact grant, and a grant names its predecessor, so with
// all admitted origins read the chosen slots are complete exactly when they
// have no gap. A later grant without a choice was never selected, and its
// sealed origin will never choose it.
func Recover(in RecoverInput) (*Recovered, error) {
	successor, err := record.NormalAuthorityHash(in.Successor)
	if err != nil {
		return nil, err
	}
	chains, err := readLineages(in)
	if err != nil {
		return nil, err
	}
	r := &Recovered{successor: successor, baseline: in.Baseline, frames: map[record.NormalRef][]byte{}}
	for _, e := range in.Equivalents {
		r.volatile = append(r.volatile, Equivalent{Authority: e.Authority, Missing: e.Missing, Frames: slices.Clone(e.Frames)})
	}
	for i, c := range chains {
		next := in.Successor
		if i+1 < len(chains) {
			next = chains[i+1].authority
		}
		if err := succeeds(c.authority, next); err != nil {
			return nil, err
		}
		if err := c.covered(in); err != nil {
			return nil, err
		}
		if err := c.resolve(r.baseline); err != nil {
			return nil, err
		}
		if err := r.fold(c); err != nil {
			return nil, err
		}
		r.baseline = c.digest(r.baseline)
		r.predecessors = append(r.predecessors, c.hash)
	}
	return r, r.close()
}

// readLineages sorts the evidence by authority, in the installed order. A frame
// of an authority the control root does not know is a contradiction.
func readLineages(in RecoverInput) ([]*lineage, error) {
	chains := map[record.Hash]*lineage{}
	var order []*lineage
	for _, a := range in.Predecessors {
		hash, err := record.NormalAuthorityHash(a)
		if err != nil {
			return nil, err
		}
		c := &lineage{hash: hash, authority: a, grants: map[record.NormalRef]grant{}, through: map[record.OriginStream]record.NormalRef{}}
		chains[hash], order = c, append(order, c)
	}
	places := map[record.OriginStream]map[uint64]record.NormalRef{}
	nodes := map[record.UUID]bool{}
	for _, j := range in.Journals {
		if nodes[j.Node] {
			return nil, fmt.Errorf("%w: two journals of one node", ErrContradiction)
		}
		nodes[j.Node] = true
		if err := readFrames(chains, places, j.Node, nil, j.Frames); err != nil {
			return nil, err
		}
	}
	for _, e := range in.Equivalents {
		if err := readFrames(chains, places, e.Missing, &e.Authority, e.Frames); err != nil {
			return nil, err
		}
	}
	return order, nil
}

// readFrames takes the fragments, choices and results of one node's journal.
// A memory holder also retains other origins' frames; only equivalents, which
// name their authority, may hold those, and they are skipped.
func readFrames(chains map[record.Hash]*lineage, places map[record.OriginStream]map[uint64]record.NormalRef, node record.UUID, only *record.Hash, frames [][]byte) error {
	byGrant := map[record.NormalRef]*lineage{}
	fragments := map[record.NormalRef]record.NormalRef{}
	var later []decoded
	for _, raw := range frames {
		d, err := decode(raw)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrContradiction, err)
		}
		if d.ref.Stream.Origin != node {
			if only != nil {
				continue
			}
			return fmt.Errorf("%w: a frame of another origin in a journal", ErrContradiction)
		}
		at := places[d.ref.Stream]
		if at == nil {
			at = map[uint64]record.NormalRef{}
			places[d.ref.Stream] = at
		}
		if old, ok := at[d.ref.Sequence]; ok && old != d.ref {
			return fmt.Errorf("%w: two frames at one journal position", ErrContradiction)
		}
		at[d.ref.Sequence] = d.ref
		f, ok := d.rec.Payload.(record.OriginFragment)
		if !ok {
			later = append(later, d)
			continue
		}
		g, err := decodeGrant(f.GrantBytes)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrContradiction, err)
		}
		if g.header.Origin != d.ref.Stream || g.header.OriginLaunch != d.ref.Creator || g.rec.Operation != d.rec.Operation {
			return fmt.Errorf("%w: a fragment encloses another origin's grant", ErrContradiction)
		}
		hash := g.header.Slot.Authority
		if only != nil && *only != hash {
			continue
		}
		c := chains[hash]
		if c == nil {
			return fmt.Errorf("%w: a grant of an authority that was never installed before", ErrContradiction)
		}
		byGrant[g.ref], fragments[d.ref] = c, g.ref
		c.grants[g.ref] = g
		c.cover(d.ref)
	}
	for _, d := range later {
		if err := readDecision(byGrant, fragments, only != nil, d); err != nil {
			return err
		}
	}
	return nil
}

// readDecision takes one choice or result. Other kinds of the shared origin
// stream (kind 3 grants, barriers, reports) decide no transaction.
func readDecision(byGrant map[record.NormalRef]*lineage, fragments map[record.NormalRef]record.NormalRef, partial bool, d decoded) error {
	switch p := d.rec.Payload.(type) {
	case record.OriginChoice:
		c := byGrant[p.Grant]
		whole := c != nil && len(p.Fragment) > 0
		for _, f := range p.Fragment {
			whole = whole && fragments[f] == p.Grant
		}
		if !whole && partial {
			return nil // another authority's grant
		}
		if !whole {
			return fmt.Errorf("%w: a choice without the fragment of its grant", ErrWaiting)
		}
		if p.Slot != c.grants[p.Grant].header.Slot {
			return fmt.Errorf("%w: a choice for another slot", ErrContradiction)
		}
		c.choices = append(c.choices, selection.ChoiceOf(d.ref, p))
		c.cover(d.ref)
	case record.NormalResult:
		if c := byGrant[p.Grant]; c != nil {
			c.results = append(c.results, selection.ResultOf(d.ref, p))
		}
	}
	return nil
}

func (c *lineage) cover(ref record.NormalRef) {
	if ref.Sequence > c.through[ref.Stream].Sequence {
		c.through[ref.Stream] = ref
	}
}

// succeeds checks that b may follow a: the same closure, a later installation
// and a new epoch on every member, so that no stream position or slot of a can
// come back in b. The sequencer may stay the same launch (a new partner).
func succeeds(a, b record.NormalAuthority) error {
	valid := a.Cluster == b.Cluster && a.Registry == b.Registry && a.Closure == b.Closure && len(a.Volumes) == len(b.Volumes)
	if !valid {
		return fmt.Errorf("%w: the authorities are not of one closure", ErrContradiction)
	}
	valid = a.RegistryRevision < b.RegistryRevision && a.ManifestVersion <= b.ManifestVersion
	for i := range a.Volumes {
		valid = valid && a.Volumes[i].Volume == b.Volumes[i].Volume && a.Volumes[i].Epoch < b.Volumes[i].Epoch
	}
	if !valid {
		return fmt.Errorf("%w: an authority does not follow the one before it", ErrContradiction)
	}
	return nil
}

// covered requires the journal of every origin the authority admitted, or its
// equivalent. Without one, an unseen COMMIT choice is possible.
func (c *lineage) covered(in RecoverInput) error {
	for _, node := range c.authority.Admitted {
		has := slices.ContainsFunc(in.Journals, func(j Journal) bool { return j.Node == node }) ||
			slices.ContainsFunc(in.Equivalents, func(e Equivalent) bool { return e.Missing == node && e.Authority == c.hash })
		if !has {
			return fmt.Errorf("%w: no journal of the admitted origin %x", ErrWaiting, node[:4])
		}
	}
	return nil
}

// resolve selects the authority's cut and each transaction's verdict in it.
func (c *lineage) resolve(baseline record.Hash) error {
	in := selection.Input{Choices: c.choices, Results: c.results, Frontier: selection.Frontier{Basis: selection.FrontierSurvey}}
	last := map[record.Launch]uint64{}
	var phases []selection.TxnPhase
	for ref, g := range c.grants {
		// A choice is synced together with its fragment. A fragment alone is
		// a torn tail: that grant was never chosen.
		if !slices.ContainsFunc(c.choices, func(x selection.Choice) bool { return x.Grant == ref }) {
			continue
		}
		h := g.header
		if h.Baseline != baseline {
			return fmt.Errorf("%w: serial %d rests on another history than the one recovered before it", ErrContradiction, h.Slot.Serial)
		}
		switch g.rec.Payload.(type) {
		case record.TxnHome, record.TxnLifetime:
			return fmt.Errorf("%w: kind %d", ErrUnsupported, ref.Kind)
		case record.NormalGrant:
			return fmt.Errorf("%w: ordinary operation", ErrUnsupported)
		}
		sg, phase, _ := selection.PhaseOf(ref, g.rec)
		in.Grants, phases = append(in.Grants, sg), append(phases, phase)
		in.Frontier.Through = max(in.Frontier.Through, sg.Serial)
		last[sg.Origin] = max(last[sg.Origin], sg.Serial)
	}
	for l, serial := range last {
		in.Reports = append(in.Reports, selection.CloseReport{OriginCloseReport: record.OriginCloseReport{Origin: l, Reporter: l, State: 3, IssuedThrough: serial}})
	}
	for stream, ref := range c.through {
		in.Sources = append(in.Sources, record.SourceCoverage{Stream: stream, Holder: ref.Creator, Through: ref.Sequence, Last: ref})
	}
	d := selection.Select(in)
	if err := blocked(d.Blocks, d.Quarantined()); err != nil {
		return err
	}
	t := selection.SelectTransactions(selection.TxnInput{Cut: d.Cut, Phases: phases})
	if err := blocked(t.Blocks, t.Quarantined()); err != nil {
		return err
	}
	c.cut, c.verdicts = d.Cut, t.Transactions
	return nil
}

func blocked(blocks []selection.Block, quarantined bool) error {
	if len(blocks) == 0 {
		return nil
	}
	kind := ErrWaiting
	if quarantined {
		kind = ErrContradiction
	}
	return fmt.Errorf("%w: serial %d: %s: %s", kind, blocks[0].Serial, blocks[0].Reason, blocks[0].Detail)
}

// digest is the Baseline of the next authority's chain: this chain's baseline
// and every slot with its outcome. A later recovery computes it again, so
// evidence that was lost, rolled back or added since is found.
func (c *lineage) digest(baseline record.Hash) record.Hash {
	h := sha256.New()
	h.Write([]byte("homelabfs transaction lineage\x00"))
	h.Write(baseline[:])
	h.Write(c.hash[:])
	for _, slot := range c.cut {
		h.Write(binary.BigEndian.AppendUint64(nil, slot.Serial))
		h.Write(slot.Grant.SHA256[:])
		h.Write([]byte{byte(slot.Outcome)})
	}
	return record.Hash(h.Sum(nil))
}

// fold adds one later authority's cut to the history.
func (r *Recovered) fold(c *lineage) error {
	members := map[record.UUID]record.UUID{}
	for _, slot := range c.cut {
		g := c.grants[slot.Grant]
		switch p := g.rec.Payload.(type) {
		case record.TxnViewBarrier: // counted even if declined: never reused
			r.generation = max(r.generation, p.Generation)
		case record.TxnSession:
			if slot.Outcome == selection.OutcomeCommit {
				if err := r.addSession(p, g.rec.Operation); err != nil {
					return err
				}
			}
		case record.TxnFloor:
			if slot.Outcome != selection.OutcomeCommit {
				continue
			}
			open, ok := c.grants[p.Session].rec.Payload.(record.TxnSession)
			if !ok {
				return fmt.Errorf("%w: a floor without its session", ErrWaiting)
			}
			if err := r.addFloor(sessionID(open), p, g.rec.Operation); err != nil {
				return err
			}
		case record.TxnAffinity:
			if slot.Outcome == selection.OutcomeCommit {
				members[slot.Grant.Stream.Volume] = g.rec.Operation
			}
		}
	}
	if len(r.affinity) == 0 && len(members) == len(c.authority.Volumes) {
		for _, v := range c.authority.Volumes {
			r.affinity = append(r.affinity, members[v.Volume])
		}
	}
	for _, v := range c.verdicts {
		if v.Action == selection.TxnNone {
			continue
		}
		if err := r.transaction(c, v); err != nil {
			return fmt.Errorf("request %d: %w", v.ID.Request.Number, err)
		}
	}
	return nil
}

func sessionID(p record.TxnSession) fsapi.SessionID {
	return fsapi.SessionID{Principal: p.Principal, Anchor: p.Anchor, Nonce: p.Nonce}
}

// addSession folds an OPEN record or a tombstone. The successor repeats both
// with the same operation.
func (r *Recovered) addSession(p record.TxnSession, operation record.UUID) error {
	id := sessionID(p)
	i := slices.IndexFunc(r.sessions, func(s recoveredSession) bool { return s.id == id })
	if p.State == record.TxnSessionOpen {
		if i < 0 {
			r.sessions = append(r.sessions, recoveredSession{id: id, operation: operation, creds: p.Credentials})
		} else if r.sessions[i].operation != operation {
			return fmt.Errorf("%w: a session was opened twice", ErrContradiction)
		}
		return nil
	}
	if i < 0 || r.sessions[i].floor() != p.Floor || r.sessions[i].closed != nil && *r.sessions[i].closed != operation {
		return fmt.Errorf("%w: a CLOSED session that its floors do not lead to", ErrContradiction)
	}
	r.sessions[i].closed = &operation
	return nil
}

// addFloor folds one floor: the next one of its session, or the repeat of one
// that an earlier authority protected.
func (r *Recovered) addFloor(id fsapi.SessionID, p record.TxnFloor, operation record.UUID) error {
	i := slices.IndexFunc(r.sessions, func(s recoveredSession) bool { return s.id == id })
	if i < 0 {
		return fmt.Errorf("%w: a floor without its session", ErrContradiction)
	}
	s, f := &r.sessions[i], recoveredFloor{operation: operation, previous: p.PreviousFloor, floor: p.NewFloor}
	switch {
	case slices.Contains(s.floors, f):
	case s.closed == nil && f.previous == s.floor() && f.floor > f.previous:
		s.floors = append(s.floors, f)
	default:
		return fmt.Errorf("%w: floor %d does not follow floor %d", ErrContradiction, f.floor, s.floor())
	}
	return nil
}

// transaction folds one authority's verdict into the request's history. What
// an older authority decided stays; the same content may only appear again.
func (r *Recovered) transaction(c *lineage, v selection.TxnVerdict) error {
	claim := c.grants[*v.Claim]
	content := claim.rec.Payload.(record.TxnClaim)
	i := slices.IndexFunc(r.transactions, func(t *RecoveredTransaction) bool { return t.ID.Request == v.ID.Request })
	if i < 0 {
		// The reservation encloses a transaction, so nothing follows an open one.
		if n := len(r.transactions); n > 0 && r.transactions[n-1].Outcome == nil {
			return fmt.Errorf("%w: claimed behind an open transaction", ErrContradiction)
		}
		i = len(r.transactions)
		r.transactions = append(r.transactions, &RecoveredTransaction{ID: v.ID, Original: content.Original, Creds: content.Credentials, Operation: claim.rec.Operation, Origin: claim.header.OriginLaunch})
	}
	t := r.transactions[i]
	if t.ID != v.ID || t.Operation != claim.rec.Operation || !reflect.DeepEqual(t.Original, content.Original) || !reflect.DeepEqual(t.Creds, content.Credentials) {
		return fmt.Errorf("%w: another claim for the same identity", ErrContradiction)
	}
	if t.Outcome != nil {
		return fmt.Errorf("%w: phases after its result", ErrContradiction)
	}
	term := v.Term
	if v.Action == selection.TxnAbort {
		term-- // the term proposed for the abort, not one that exists
	}
	t.Term = max(t.Term, term)
	if err := t.bind(c, v); err != nil {
		return err
	}
	if v.Decision != nil {
		if err := t.decide(c, v); err != nil {
			return err
		}
	}
	switch {
	case v.Result != nil:
		return r.terminal(c, t, *v.Result)
	case t.Action == selection.TxnResume:
	case t.bound:
		t.Action, t.Code = selection.TxnAbort, uint16(fsapi.AuthorityUnavailable)
	default:
		t.Action = selection.TxnContinue
	}
	return nil
}

func (t *RecoveredTransaction) bind(c *lineage, v selection.TxnVerdict) error {
	for _, ref := range v.Retained {
		b, ok := c.grants[ref].rec.Payload.(record.TxnBind)
		if !ok {
			continue
		}
		plan := Plan{Participants: b.Participants, Intent: b.Intent, Authorizations: b.Authorizations}
		plan.Source, plan.Replacement = intentObjects(b.Intent)
		if t.bound {
			old := t.Plan
			old.Redo = nil
			if !reflect.DeepEqual(old, plan) {
				return fmt.Errorf("%w: another bind for the same identity", ErrContradiction)
			}
			continue
		}
		t.bound, t.Plan = true, plan
	}
	return nil
}

// intentObjects names the outcome's source and replaced object of an intent.
func intentObjects(i record.Intent) (record.ObjectID, *record.ObjectID) {
	switch a := i.Arguments.(type) {
	case record.Rename:
		if a.Noop || a.Replaced == nil {
			return a.Source, nil
		}
		replaced := *a.Replaced
		return a.Source, &replaced
	case record.Link:
		return a.Source, nil
	}
	return record.ObjectID{}, nil
}

func (t *RecoveredTransaction) decide(c *lineage, v selection.TxnVerdict) error {
	d := c.grants[*v.Decision].rec.Payload.(record.TxnDecision)
	commit := d.Outcome == record.TxnCommit
	redo := map[record.UUID]record.Redo{}
	if commit {
		for _, p := range d.Prepares {
			redo[p.Volume] = c.grants[p.Prepared].rec.Payload.(record.TxnPrepared).Redo
		}
	}
	if t.Action != selection.TxnResume {
		t.Action, t.Commit, t.Code = selection.TxnResume, commit, d.Code
		if commit {
			t.Plan.Redo = redo
		}
		return nil
	}
	same := t.Commit == commit && t.Code == d.Code && len(redo) == len(t.Plan.Redo)
	for volume, x := range redo {
		a, errA := record.TxnRedoDigest(x)
		b, errB := record.TxnRedoDigest(t.Plan.Redo[volume])
		same = same && errA == nil && errB == nil && a == b
	}
	if !same {
		return fmt.Errorf("%w: a later authority decided differently", ErrContradiction)
	}
	return nil
}

// terminal keeps the result and the frames its receipt is read from.
func (r *Recovered) terminal(c *lineage, t *RecoveredTransaction, ref record.NormalRef) error {
	result := c.grants[ref].rec.Payload.(record.TxnResult)
	outcome := result.Outcome
	if t.Action == selection.TxnResume && (outcome.Outcome == record.TxnCommitted) != t.Commit || t.Action == selection.TxnAbort && outcome.Outcome != record.TxnAborted {
		return fmt.Errorf("%w: the result reverses an older decision", ErrContradiction)
	}
	t.Action, t.Outcome, t.Result = selection.TxnKeep, &outcome, ref
	r.frames[ref] = c.grants[ref].raw
	if result.Complete != nil {
		complete := c.grants[*result.Complete]
		decision := complete.rec.Payload.(record.TxnComplete).Decision
		r.frames[complete.ref], r.frames[decision] = complete.raw, c.grants[decision].raw
	}
	return nil
}

// close checks what the engine relies on.
func (r *Recovered) close() error {
	for _, t := range r.transactions {
		if t.Commit && t.Plan.Source == (record.ObjectID{}) {
			return fmt.Errorf("%w: intent %d", ErrUnsupported, t.Plan.Intent.Kind)
		}
		if t.Outcome == nil && t.Term >= math.MaxUint64-1 {
			return fmt.Errorf("%w: coordinator terms are exhausted", ErrUnsupported)
		}
		i := slices.IndexFunc(r.sessions, func(s recoveredSession) bool { return s.id == t.ID.Request.Session })
		if i < 0 {
			return fmt.Errorf("%w: a claim without its session", ErrWaiting)
		}
		if t.Outcome == nil && (r.sessions[i].closed != nil || t.ID.Request.Number <= r.sessions[i].floor()) {
			return fmt.Errorf("%w: an open request that is retired", ErrContradiction)
		}
		if t.Outcome == nil && t.Action != selection.TxnContinue && len(r.affinity) == 0 {
			return fmt.Errorf("%w: a bound transaction without the closure's affinity", ErrWaiting)
		}
	}
	return nil
}
