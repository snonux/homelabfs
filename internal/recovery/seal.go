package recovery

import (
	"bytes"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// LedgerGrant is one grant A issued to the old launch, as A's continuous RAM
// ledger knows it. Origin is the origin stream the grant names (Ref is in
// A's own stream). Choice is the choice frame A received for it, from any
// launch of the node. Selected, ResultProtected and Published are A's own
// knowledge, so with a continuous A they are never Unknown.
type LedgerGrant struct {
	Ref                                  record.NormalRef
	Origin                               record.OriginStream
	Choice                               *record.NormalRef
	Selected, ResultProtected, Published Fact
}

// Ledger is A's view of one old launch of node O for one closure. Earlier are
// grants A issued to earlier launches of the same node, which this launch's
// frames may DECLINE (the R02 rule) or complete. Assertions are every
// durable-prefix assertion A holds from O, including clean ends.
type Ledger struct {
	Authority     record.NormalAuthority
	Old           record.Launch
	Continuous    bool
	IssuedThrough uint64
	Grants        []LedgerGrant
	Earlier       []record.NormalRef
	Retained      []record.NormalRef
	// RetainedFrames holds A's exact bytes, one per retained acceptance.
	// A count of durable frames cannot replace the target's identity.
	RetainedFrames map[record.NormalRef][]byte
	Assertions     []segment.DurableAssertion
	// Settled: no launch of the node before Old left anything open, no other node can hold a
	// frame of Old, and every grant is of kind 3 and durable at A. Only then may the
	// successor stage and DECLINE a grant that O's disk never had (Takeover part 2,
	// stage-then-DECLINE). Otherwise such a grant waits.
	Settled bool
	// Floor is where A's knowledge of the launch's stream starts, and where the report must
	// (Takeover part 20). nil: at its first frame.
	Floor *record.ReportFloor
}

// Submission is the successor's reports for one old launch, one per stream,
// with the exact exclusion attestation (HFSNEXA) whose hash they all name.
type Submission struct {
	Old         record.Launch
	Successor   record.Launch
	Attempt     record.UUID
	Exclusion   record.Hash
	Attestation []byte
	Reports     []Report
}

// Reconciliation is A's answer to one submission. With Hold Running, Seal is
// the payload A appends and syncs before installing the successor; Verdicts
// classifies every grant of the old launch; Resend lists the fragment and
// COMMIT frames of every pending grant, which the successor resends so M
// accepts again over the successor's session.
type Reconciliation struct {
	Hold     Hold
	Reason   string
	Seal     record.LifetimeSeal
	Verdicts map[record.NormalRef]Verdict
	Resend   []record.NormalRef
	Earlier  int // the published grants of launches before the old one
}

func stop(h Hold, reason string) Reconciliation { return Reconciliation{Hold: h, Reason: reason} }

// observed is what the reports prove about the old launch's grants.
type observed struct {
	streams  map[record.OriginStream]bool
	staged   map[record.NormalRef]record.NormalRef // grant -> fragment
	choices  map[record.NormalRef]record.NormalRef // grant -> choice frame
	decision map[record.NormalRef]uint8            // grant -> COMMIT/DECLINE
	torn     []record.TornTail
	reports  []record.NormalRef
}

// Reconcile checks the successor's reports against A's ledger and builds the
// LifetimeSeal. Any difference in grants, choices or bytes quarantines, with
// both versions left to the caller as evidence. A discontinuous A waits for
// er3. Every grant is classified; a held grant holds the whole seal.
func Reconcile(l Ledger, s Submission) Reconciliation {
	if !l.Continuous {
		return stop(Waiting, ReasonSequencer)
	}
	hash, err := record.NormalAuthorityHash(l.Authority)
	if err != nil || s.Old != l.Old || s.Successor.Node != l.Old.Node || s.Successor == l.Old {
		return stop(Quarantined, "report-identity")
	}
	if h, reason := checkAttestation(l, s); reason != "" {
		return stop(h, reason)
	}
	o, reason := observe(l, s, hash)
	if reason != "" {
		return stop(Quarantined, reason)
	}
	asserted, hold, reason := checkRetained(l, s, o, hash)
	if hold == Quarantined {
		return stop(hold, reason)
	}
	for _, t := range o.torn {
		if segment.ClassifyTornTail(t, asserted) == segment.TornQuarantine {
			return stop(Quarantined, "torn-asserted-durable")
		}
	}
	if reason := checkReportFloors(asserted, s.Reports); reason != "" {
		return stop(Quarantined, reason)
	}
	out := seal(l, s, hash, o)
	if hold == Waiting && out.Hold != Quarantined {
		return stop(hold, reason)
	}
	return out
}

// checkAttestation verifies the exclusion attestation: exact bytes for the
// submitted hash, this cluster and successor, and fact 4 at this very A (its
// exact launch confirmed revocation). A missing confirmation waits.
func checkAttestation(l Ledger, s Submission) (Hold, string) {
	a, err := segment.DecodeExclusionAttestation(s.Attestation)
	if err != nil {
		return Quarantined, "exclusion-attestation"
	}
	h, err := segment.ExclusionAttestationHash(a)
	if err != nil || h != s.Exclusion || a.Successor != s.Successor || a.Cluster != l.Authority.Cluster {
		return Quarantined, "exclusion-attestation"
	}
	if !slices.Contains(a.Revocations, l.Authority.Sequencer) {
		return Waiting, ReasonExclusion
	}
	return Running, ""
}

func seal(l Ledger, s Submission, hash record.Hash, o observed) Reconciliation {
	out := Reconciliation{Verdicts: map[record.NormalRef]Verdict{}}
	p := record.LifetimeSeal{Authority: hash, Old: l.Old, Successor: s.Successor, Attempt: s.Attempt, State: 1, IssuedThrough: l.IssuedThrough,
		Retained: sortedRefs(l.Retained), Reports: sortedRefs(o.reports), Torn: slices.SortedFunc(slices.Values(o.torn), compareTorn), Exclusion: s.Exclusion}
	for _, g := range l.Grants {
		if g.Choice != nil && (o.choices[g.Ref] != *g.Choice) {
			return stop(Quarantined, "choice-differs")
		}
		v := Classify(evidence(l, g, o))
		if v.Hold != Running {
			return stop(v.Hold, v.Reason)
		}
		out.Verdicts[g.Ref] = v
		p.Grants = append(p.Grants, g.Ref)
		switch v.Treatment {
		case TreatDecline, TreatStage:
			p.Unresolved = append(p.Unresolved, g.Ref)
		case TreatReaccept:
			out.Resend = append(out.Resend, o.staged[g.Ref], o.choices[g.Ref])
		}
	}
	p.Grants, p.Unresolved = sortedRefs(p.Grants), sortedRefs(p.Unresolved)
	if len(p.Grants)+len(p.Retained) > 0 {
		p.State = 2
	}
	out.Seal, out.Earlier = p, len(l.Earlier)
	return out
}

// evidence builds the slot evidence of one ledger grant. Staged and the
// choice are No only when the grant's origin stream was reported: the report
// covers its complete verified prefix. Otherwise they stay Unknown.
func evidence(l Ledger, g LedgerGrant, o observed) SlotEvidence {
	e := SlotEvidence{Sequencer: Yes, Settled: l.Settled, Selected: g.Selected, ResultProtected: g.ResultProtected, Published: g.Published}
	if !o.streams[g.Origin] {
		return e
	}
	e.Staged, e.Commit, e.Decline = No, No, No
	if _, ok := o.staged[g.Ref]; ok {
		e.Staged = Yes
	}
	switch o.decision[g.Ref] {
	case choiceCommit:
		e.Commit = Yes
	case choiceDecline:
		e.Decline = Yes
	}
	return e
}

// observe verifies every report and its frames and collects what they prove.
// It returns a quarantine reason on any mismatch.
func observe(l Ledger, s Submission, hash record.Hash) (observed, string) {
	if len(s.Reports) == 0 {
		return observed{}, "missing-report"
	}
	o := observed{streams: map[record.OriginStream]bool{}, staged: map[record.NormalRef]record.NormalRef{},
		choices: map[record.NormalRef]record.NormalRef{}, decision: map[record.NormalRef]uint8{}}
	grants := map[record.NormalRef]record.OriginStream{}
	for _, g := range l.Grants {
		grants[g.Ref] = g.Origin
	}
	for _, r := range s.Reports {
		if reason := checkReport(l, s, hash, r); reason != "" {
			return o, reason
		}
		if o.streams[r.Stream] {
			return o, "report-twice"
		}
		o.streams[r.Stream] = true
		o.reports = append(o.reports, r.Ref)
		if r.Payload.Torn != nil {
			o.torn = append(o.torn, *r.Payload.Torn)
		}
		if reason := o.frames(r, grants, l.Earlier); reason != "" {
			return o, reason
		}
	}
	return o, ""
}

func checkReport(l Ledger, s Submission, hash record.Hash, r Report) string {
	rec, err := record.DecodeNormal(r.Raw)
	ref, rerr := record.NormalReference(r.Raw)
	p, ok := rec.Payload.(record.LifetimeReport)
	switch {
	case err != nil || rerr != nil || !ok || ref != r.Ref || rec.Stream != r.Stream:
		return "report-bytes"
	case p.Old != l.Old || p.Successor != s.Successor || p.Attempt != s.Attempt || rec.Operation != s.Attempt || p.Authority != hash || p.Exclusion != s.Exclusion:
		return "report-identity"
	case r.Stream.Origin != l.Old.Node || rec.Creator != s.Successor || !inventoryVolume(l.Authority, r.Stream):
		return "report-stream"
	case !p.Floor.Equal(l.Floor) || !r.Payload.Floor.Equal(l.Floor):
		return "report-floor"
	}
	// observe uses the supplied payload to decide which frames to ask
	// for and which tail to seal. Require it to encode to this very
	// report, including absent fields and every listed reference.
	rec.Payload = r.Payload
	if raw, err := record.EncodeNormal(rec); err != nil || !bytes.Equal(raw, r.Raw) {
		return "report-bytes"
	}
	return ""
}

// frames verifies the listed frames' bytes and matches them to grants. A
// fragment or COMMIT must stage or choose a grant this launch was issued; a
// DECLINE or result may also complete an earlier launch's grant.
func (o *observed) frames(r Report, grants map[record.NormalRef]record.OriginStream, earlier []record.NormalRef) string {
	listed := slices.Concat(r.Payload.Fragments, r.Payload.Choices, r.Payload.Results)
	seen := map[uint64]record.NormalRef{}
	for _, ref := range listed {
		raw, ok := r.Frames[ref]
		if !ok {
			return "missing-frame"
		}
		rec, valid := r.checkedFrame(ref, raw, seen)
		if !valid {
			return "frame-bytes"
		}
		if reason := o.frame(ref, rec, grants, earlier); reason != "" {
			return reason
		}
	}
	for ref, raw := range r.Frames {
		if seen[ref.Sequence] == ref {
			continue
		}
		rec, valid := r.checkedFrame(ref, raw, seen)
		if valid && syncFrame(ref, rec, r.Payload) {
			continue
		}
		if !valid || !o.contextFrame(ref, rec, r.Payload) {
			return "frame-context"
		}
		if reason := o.frame(ref, rec, grants, earlier); reason != "" {
			return reason
		}
	}
	return ""
}

func (r Report) checkedFrame(ref record.NormalRef, raw []byte, seen map[uint64]record.NormalRef) (record.NormalRecord, bool) {
	if _, exists := seen[ref.Sequence]; exists || ref.Stream != r.Stream || ref.Sequence > r.Payload.VerifiedThrough ||
		ref.Sequence == r.Payload.VerifiedThrough && (r.Payload.Last == nil || *r.Payload.Last != ref) {
		return record.NormalRecord{}, false
	}
	seen[ref.Sequence] = ref
	got, err := record.NormalReference(raw)
	rec, derr := record.DecodeNormal(raw)
	return rec, err == nil && derr == nil && got == ref
}

// Only a subsequent launch can finish a listed fragment without its
// choice or result appearing in Old's lists. It cannot COMMIT for Old.
func (o *observed) contextFrame(ref record.NormalRef, rec record.NormalRecord, report record.LifetimeReport) bool {
	if ref.Creator == report.Old || ref.Creator == report.Successor {
		return false
	}
	var fragment record.NormalRef
	switch p := rec.Payload.(type) {
	case record.OriginChoice:
		fragment = o.staged[p.Grant]
		if p.Choice != choiceDecline || !slices.Equal(p.Fragment, []record.NormalRef{fragment}) {
			return false
		}
	case record.NormalResult:
		fragment = o.staged[p.Grant]
	default:
		return false
	}
	return fragment.Stream == ref.Stream && fragment.Creator == report.Old && fragment.Sequence < ref.Sequence
}

// A client's sync leaves a frame of Old that no list names. It decides
// nothing about a grant. Whoever builds on it checks its cut.
func syncFrame(ref record.NormalRef, rec record.NormalRecord, report record.LifetimeReport) bool {
	p, ok := rec.Payload.(record.NormalBarrier)
	if !ok || ref.Creator != report.Old || p.Origin != ref.Stream {
		return false
	}
	h, err := record.NormalAuthorityHash(p.Authority)
	return err == nil && h == report.Authority
}

func (o *observed) frame(ref record.NormalRef, rec record.NormalRecord, grants map[record.NormalRef]record.OriginStream, earlier []record.NormalRef) string {
	switch p := rec.Payload.(type) {
	case record.OriginFragment:
		g, err := record.NormalReference(p.GrantBytes)
		if err == nil && slices.Contains(earlier, g) {
			return "" // Old staged and declined it for the launch before it
		}
		if err != nil || grants[g] != ref.Stream {
			return "unknown-grant"
		}
		if _, ok := o.staged[g]; ok {
			return "fragment-twice"
		}
		o.staged[g] = ref
	case record.OriginChoice:
		own := grants[p.Grant] == ref.Stream
		fragment := o.staged[p.Grant]
		if own && (fragment.Sequence >= ref.Sequence || !slices.Equal(p.Fragment, []record.NormalRef{fragment})) {
			return "choice-fragment"
		}
		if !own && (p.Choice != choiceDecline || !slices.Contains(earlier, p.Grant)) {
			return "unknown-grant"
		}
		if prev, ok := o.choices[p.Grant]; ok && prev != ref {
			return "choice-twice"
		}
		o.choices[p.Grant], o.decision[p.Grant] = ref, p.Choice
	case record.NormalResult:
		if grants[p.Grant] != ref.Stream && !slices.Contains(earlier, p.Grant) {
			return "unknown-grant"
		}
	default:
		return "frame-kind"
	}
	return ""
}

// SealFrame encodes the seal as A's frame at the given position of A's own
// origin stream (the closure member with the lowest volume UUID).
func SealFrame(seal record.LifetimeSeal, stream record.OriginStream, sequence uint64, creator record.Launch, observed record.Time) ([]byte, record.NormalRef, error) {
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: sequence, Operation: seal.Attempt, Creator: creator, Observed: observed, Payload: seal})
	if err != nil {
		return nil, record.NormalRef{}, fmt.Errorf("recovery: seal frame: %w", err)
	}
	ref, err := record.NormalReference(raw)
	return raw, ref, err
}

func sortedRefs(refs []record.NormalRef) []record.NormalRef {
	return slices.SortedFunc(slices.Values(refs), compareRef)
}
