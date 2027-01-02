package normalnode

// L1 to M4 for an authority with transactions (r15 slice 7c; docs/spec/Transactions/16-the-takeover-of-a-daemon.md, items 1 and 6).
// The asks, the digests and the controller are those of takeover_choice.go. Only what makes the choice is another: the one reader
// that knows both kinds of writes, from the evidence that this node makes of the survey (run_pair_evidence.go).

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/recovery/resolved"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/vfs"
)

// evidenceFile is the file beside the seals of an attempt that has what its successor begins from. It is there and not in the store
// of takeovers because an attempt can end without a successor, and that store takes only authorities of one line.
const evidenceFile = "successor.evidence"

// maxEvidence bounds that file: the frames of this survey, what both disks say of them, and what the authority before began from. A node has
// all of it in memory. The plan counts it as work of a report before anything is closed (planRuns.more). There a frame has 1 KiB beside its
// bytes, and here two statements of 295 bytes and as much for each acceptance that only a memory had: so what the plan lets through has
// room, with a margin above the most that it does.
const maxEvidence = record.MaxReportWork + 2*record.ReportWorkMargin

var errOtherEvidence = errors.New("normalnode: the evidence of this attempt on this disk is not the one that both nodes agreed on")

// errStoreUnread is no end: the disk can come back.
var errStoreUnread = errors.New("normalnode: what the authority began from cannot be read here")

// withRuns is whether the authority says that its nodes run transactions. A node with the other setting ends the attempt.
func (r *nodeReport) withRuns() (bool, error) {
	on, _ := r.authority.Runs()
	have := r.roles != nil && r.roles.cfg.runs != nil
	switch {
	case on && !have:
		return true, endsHere("transactions", errors.New("the authority has transactions, and this node is not set for them"))
	case !on && have:
		return true, endsHere("transactions", errors.New("this node is set for transactions, and the authority does not say so"))
	}
	return on, nil
}

// makesWithRuns is makesOf for them.
func (r *nodeReport) makesWithRuns(ctx context.Context, b bothDisks, q record.ReportChoice) (m madeChoice, err error) {
	if err = resolved.CheckSuccessor(r.authority, q.Successor, r.promise, [2]record.Launch{b.sets[0].Reporter(), b.sets[1].Reporter()}, r.spare); err != nil {
		return m, choiceEnds("successor-authority", err)
	}
	e, err := r.evidenceFor(ctx, b, q.Successor)
	if err != nil {
		return m, r.endOfRuns(ctx, err)
	}
	m.taken = e
	if m.evidence, err = keepstore.EncodeTakeover(e); err != nil {
		return m, endsHere("evidence-invalid", err)
	}
	if len(m.evidence) > maxEvidence {
		return m, choiceEnds("evidence-too-large", fmt.Errorf("it has %d bytes", len(m.evidence)))
	}
	start, err := r.roles.recoverRuns(ctx, r.journals.limits, q.Successor, runEvidence{Predecessors: e.Predecessors, Takeovers: givenTakeover{e}, Starts: r.roles.cfg.runs.ownStarts(), Keep: keepsNothing})
	if err != nil {
		return m, r.endOfRuns(ctx, err)
	}
	in, cut := start.history.LastDecided()
	// The history rests on few certificates, where they stand for a choice. The recovery names the highest one that is on the disks.
	said, err := survey.InputOf(b.Attempt(r.authority, r.promise), b.Reports)
	if err != nil {
		return m, err
	}
	in.Selections = said.Selections
	s := resolved.Survey{Old: r.authority, Next: q.Successor, Promise: r.promise, Both: b.Both, Sets: resolved.SortedSets(b.Both, b.sets[0], b.sets[1]), Input: in,
		Within: e.Equivalents[len(e.Equivalents)-1].Frames} // all of them are of the two journals of this survey
	if s.Grants, err = grantsIn(e); err != nil {
		return m, r.endOfRuns(ctx, err)
	}
	recovery, payload, err := s.Recovery(cut)
	switch {
	case errors.Is(err, resolved.ErrTooLarge):
		return m, choiceEnds("recovery-too-large", err)
	case errors.Is(err, resolved.ErrLacks):
		return m, endsHere("recovery-lacks-frames", err)
	case err != nil:
		return m, endsHere("recovery-invalid", err)
	}
	m.recovery = recovery
	m.says.Through, m.says.Recovery, m.says.Ledger = in.Frontier.Through, sha256.Sum256(payload), sha256.Sum256(m.evidence)
	if m.says.Cut, err = resolved.CutDigest(in, cut); err != nil {
		return m, err
	}
	if start.hash, err = record.NormalAuthorityHash(q.Successor); err != nil {
		return m, err
	}
	m.start = start
	m.says.History, err = start.digest()
	return m, err
}

// evidenceFor is pairEvidence behind what r's authority itself began from.
func (r *nodeReport) evidenceFor(ctx context.Context, b bothDisks, next record.NormalAuthority) (none origintxn.Takeover, err error) {
	if beginsLineage(r.authority) {
		if takeover.First(r.authority) && r.settings.empty == nil {
			return none, endsHere("no-base", errors.New("only the lost sequencer knew the root of its empty volume"))
		}
		_, _, baseline, err := r.roles.captured(ctx, r.authority)
		if err != nil {
			return none, err
		}
		return pairEvidence(r.authority, next, b.Both, nil, baseline)
	}
	hash, err := record.NormalAuthorityHash(r.authority)
	if err != nil {
		return none, err
	}
	kept := r.roles.cfg.runs.takeovers
	if kept == nil {
		return none, endsHere("no-base", errors.New("this node keeps nothing of what an authority with transactions began from"))
	}
	before, ok, err := kept.Load(ctx, hash)
	switch {
	case err != nil:
		return none, fmt.Errorf("%w: %w", errStoreUnread, err)
	case !ok:
		return none, endsHere("no-base", fmt.Errorf("this node has nothing of what authority %x began from", hash[:6]))
	}
	return pairEvidence(r.authority, next, b.Both, &before, record.Hash{})
}

// endOfRuns is err as an end of the attempt, where no repeat over the same survey gives anything else.
func (r *nodeReport) endOfRuns(ctx context.Context, err error) error {
	switch {
	case ctx.Err() != nil || errors.As(err, new(*choiceEnd)) || errors.Is(err, errStoreUnread):
		return err
	case errors.Is(err, errNoKept) || errors.Is(err, origintxn.ErrOwnUndecided):
		return choiceEnds("own-writes", err)
	case errors.Is(err, origintxn.ErrContradiction):
		return &choiceEnd{name: "contradiction:transactions", damaged: true, error: err}
	case errors.Is(err, origintxn.ErrWaiting) || errors.Is(err, fsapi.Unavailable):
		return choiceEnds("not-selected:transactions", err)
	case errors.Is(err, fsapi.Unsupported):
		return choiceEnds("transactions-not-built", err)
	}
	return endsHere("no-view", err)
}

// keepsEvidence makes the evidence of m durable beside the seals of the attempt, before the recovery that rests on it is written.
func (r *nodeReport) keepsEvidence(ctx context.Context, m madeChoice) error {
	if m.evidence == nil {
		return nil
	}
	if err := r.seals.durable(ctx); err != nil {
		return err
	}
	name := r.seals.evidence()
	sum := sha256.Sum256(m.evidence)                                                                                                   // its end: a node that starts again has no other word about it
	return vfs.PublishFile(ctx, r.seals.root, name+".tmp", name, append(m.evidence[:len(m.evidence):len(m.evidence)], sum[:]...), nil) // a repeat writes the same bytes: the sync can have failed
}

// holdsEvidence is whether they are there.
func (r *nodeReport) holdsEvidence(ctx context.Context, m madeChoice) error {
	if m.evidence == nil {
		return nil
	}
	_, err := r.seals.evidenceOf(ctx, m.says.Ledger)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errOtherEvidence) || errors.Is(err, survey.ErrTooLarge) {
		return endsHere("no-evidence", err)
	}
	return err
}

func (s reportSeals) evidence() string { return s.dir() + "/" + evidenceFile }

// evidenceOf reads the evidence with this digest.
func (s reportSeals) evidenceOf(ctx context.Context, digest record.Hash) (none origintxn.Takeover, err error) {
	t, has, err := s.readEvidence(ctx)
	if errors.Is(err, errEvidenceDamaged) || err == nil && has != digest {
		return none, errors.Join(errOtherEvidence, err)
	}
	return t, err
}

// readEvidence reads it and gives its digest.
func (s reportSeals) readEvidence(ctx context.Context) (t origintxn.Takeover, has record.Hash, err error) {
	raw, err := s.read(ctx, s.evidence(), maxEvidence+sha256.Size)
	if err != nil {
		return t, has, err
	}
	at := max(0, len(raw)-sha256.Size)
	if has = sha256.Sum256(raw[:at]); !bytes.Equal(has[:], raw[at:]) {
		return t, has, fmt.Errorf("%w: %s", errEvidenceDamaged, s.evidence())
	}
	t, err = keepstore.DecodeTakeover(raw[:at])
	return t, has, err
}

// givenTakeover hands in one evidence and keeps nothing.
type givenTakeover struct{ t origintxn.Takeover }

func (g givenTakeover) Load(_ context.Context, a record.Hash) (origintxn.Takeover, bool, error) {
	hash, err := record.NormalAuthorityHash(g.t.Successor)
	return g.t, hash == a, err
}

func (givenTakeover) Keep(context.Context, origintxn.Takeover) error { return nil }

func keepsNothing(context.Context, []origintxn.Equivalent) error { return nil }

// runsViewName begins what runStart.digest is made of.
const runsViewName = "HOMELABFS-RUNS-VIEW/2\x00"

// digest names what a successor with transactions serves first: the history, the files after it, the
// operations of which these have no receipt, and where its serials go on.
func (s *runStart) digest() (out record.Hash, err error) {
	h := sha256.New()
	h.Write([]byte(runsViewName))
	baseline := s.history.Baseline()
	h.Write(baseline[:])
	if err := binary.Write(h, binary.BigEndian, s.base); err != nil {
		return out, err
	}
	for _, image := range s.history.Images() {
		files, err := baselineHash(image, s.limits)
		if err != nil {
			return out, err
		}
		h.Write(files[:])
	}
	for _, id := range s.history.Used() {
		h.Write(id[:])
	}
	h.Sum(out[:0])
	return out, nil
}

// evidenceGrants has the grants that are in the evidence, also those within a fragment.
type evidenceGrants map[record.NormalRef][]byte

func (g evidenceGrants) Grant(ref record.NormalRef) ([]byte, bool) {
	raw, ok := g[ref]
	return raw, ok
}

func grantsIn(e origintxn.Takeover) (evidenceGrants, error) {
	out := evidenceGrants{}
	add := func(raw []byte) error {
		f, err := record.DecodeNormal(raw)
		if err != nil {
			return err
		}
		if p, ok := f.Payload.(record.OriginFragment); ok {
			raw = p.GrantBytes
		} else if _, grant := phaseSlot(f.Payload); !grant {
			if _, ordinary := f.Payload.(record.NormalGrant); !ordinary {
				return nil
			}
		}
		ref, err := record.NormalReference(raw)
		out[ref] = raw
		return err
	}
	for _, j := range e.Journals {
		for _, raw := range j.Frames {
			if err := add(raw); err != nil {
				return nil, err
			}
		}
	}
	for _, x := range e.Equivalents {
		for _, raw := range x.Frames {
			if err := add(raw); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}
