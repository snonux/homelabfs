package recovery

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// reconcile builds every report once, submits them to A grouped by old
// launch (newest first), and verifies each returned seal. Every stream has at
// least one report (BuildReports), so every attempt submits at least one old
// launch.
func (m *Machine) reconcile(ctx context.Context) error {
	olds, err := m.prepareReports(ctx)
	if err != nil {
		return err
	}
	for _, old := range olds {
		if m.isSealed(old) {
			continue
		}
		reply, err := m.cfg.Sequencer.Reconcile(ctx, m.submission(old))
		if err != nil {
			return err
		}
		if reply.Hold != Running {
			m.hold(reply.Hold, reply.Reason)
			return nil
		}
		if !reply.Durable {
			m.hold(Waiting, "seal")
			return nil
		}
		s, reason := m.checkSeal(reply.Seal, old)
		if reason == "" {
			reason = m.collectResend(reply.Resend)
		}
		if reason != "" {
			m.hold(Quarantined, reason)
			return nil
		}
		m.seals = append(m.seals, s)
	}
	m.advance(Installing)
	return nil
}

func (m *Machine) buildReports() error {
	// A failing stream must not leave the preceding streams eligible
	// for submission when Step retries this phase.
	all := map[record.Launch][]Report{}
	in := ReportInput{Authority: m.hash, Successor: m.cfg.Successor, Previous: m.cfg.Previous, Attempt: m.cfg.Attempt, Exclusion: m.exclusion, Observed: m.cfg.Observed()}
	for _, s := range m.scans {
		reports, err := BuildReports(s, in)
		if err != nil {
			return err
		}
		for _, r := range reports {
			old := r.Payload.Old
			if m.cfg.PriorOrder != nil && m.cfg.PriorOrder[old] == 0 {
				return fmt.Errorf("recovery: report for unknown launch %v", old)
			}
			all[old] = append(all[old], r)
		}
	}
	m.reports = all
	return nil
}

// olds puts the newest launch first so A seals its current expectation
// before earlier launches. Without verified launch history, legacy simulations
// use the first report position, which only orders reports within one stream.
func (m *Machine) olds() []record.Launch {
	if order := m.cfg.PriorOrder; order != nil {
		out := make([]record.Launch, 0, len(m.reports))
		for l := range m.reports {
			out = append(out, l)
		}
		slices.SortFunc(out, func(a, b record.Launch) int { return cmp.Compare(order[b], order[a]) })
		return out
	}
	first := map[record.Launch]uint64{}
	for l, reports := range m.reports {
		for _, r := range reports {
			if seq, ok := first[l]; !ok || r.Ref.Sequence < seq {
				first[l] = r.Ref.Sequence
			}
		}
	}
	out := make([]record.Launch, 0, len(first))
	for l := range first {
		out = append(out, l)
	}
	slices.SortFunc(out, func(a, b record.Launch) int { return cmp.Or(cmp.Compare(first[a], first[b]), compareLaunch(a, b)) })
	return out
}

func (m *Machine) isSealed(old record.Launch) bool {
	for _, s := range m.seals {
		if s.payload.Old == old {
			return true
		}
	}
	return false
}

// checkSeal verifies A's seal frame: creator A, this old launch, successor,
// attempt, authority and exclusion, exactly our reports, our torn evidence,
// and unresolved grants that this node staged (it must DECLINE them).
func (m *Machine) checkSeal(raw []byte, old record.Launch) (sealed, string) {
	rec, err := record.DecodeNormal(raw)
	if err != nil {
		return sealed{}, "seal-bytes"
	}
	p, ok := rec.Payload.(record.LifetimeSeal)
	switch {
	case !ok || rec.Creator != m.authority.Sequencer:
		return sealed{}, "seal-creator"
	// Discovery verified the canonical authority. Its first member
	// has the lowest volume UUID and holds A's seal (G-10).
	case len(m.authority.Volumes) == 0 || rec.Stream.Volume != m.authority.Volumes[0].Volume || !inventoryVolume(m.authority, rec.Stream):
		return sealed{}, "seal-stream"
	case p.Old != old || p.Successor != m.cfg.Successor || p.Attempt != m.cfg.Attempt || rec.Operation != m.cfg.Attempt || p.Authority != m.hash || p.Exclusion != m.exclusion:
		return sealed{}, "seal-identity"
	}
	var want []record.NormalRef
	var torn []record.TornTail
	for _, r := range m.reports[old] {
		want = append(want, r.Ref)
		if r.Payload.Torn != nil {
			torn = append(torn, *r.Payload.Torn)
		}
	}
	if !slices.Equal(p.Reports, sortedRefs(want)) {
		return sealed{}, "seal-reports"
	}
	slices.SortFunc(torn, compareTorn)
	if !slices.Equal(p.Torn, torn) {
		return sealed{}, "seal-torn"
	}
	for _, g := range p.Unresolved {
		if _, ok := m.fragment(g); !ok {
			return sealed{}, "seal-unresolved"
		}
	}
	return sealed{raw: slices.Clone(raw), payload: p}, ""
}

func (m *Machine) collectResend(refs []record.NormalRef) string {
	for _, ref := range refs {
		f, ok := m.frame(ref)
		if !ok {
			return "resend-unknown"
		}
		m.resend = append(m.resend, f)
	}
	return ""
}

func (m *Machine) fragment(grant record.NormalRef) (Frame, bool) {
	for _, s := range m.scans {
		if f, ok := s.fragmentFor(grant); ok {
			return f, true
		}
	}
	return Frame{}, false
}

func (m *Machine) frame(ref record.NormalRef) (Frame, bool) {
	for _, s := range m.scans {
		for _, f := range s.Frames {
			if f.Ref == ref {
				return f, true
			}
		}
	}
	return Frame{}, false
}

// install releases sealed torn tails, appends the identical report bytes,
// then a DECLINE for every sealed unresolved grant, registers the fresh
// frontend domain and serves. Every step is idempotent, so a failed step is
// retried by the next Step.
func (m *Machine) install(ctx context.Context) error {
	if err := m.intent(ctx, Installing); err != nil {
		return err
	}
	declines, err := m.declines()
	if err != nil {
		return err
	}
	var coverage []record.SourceCoverage
	for _, s := range m.scans {
		last, err := m.continueStream(ctx, s, declines[s.Stream])
		if err != nil {
			return err
		}
		if last != nil {
			coverage = append(coverage, Coverage(m.cfg.Successor, *last))
		}
	}
	if err := m.cfg.Frontend.Register(ctx, m.cfg.Successor); err != nil {
		return err
	}
	m.coverage = coverage
	m.advance(Serving)
	return nil
}

// continueStream releases the stream's sealed torn tail, appends its reports
// in sequence order and then its DECLINEs, and returns the last ref.
func (m *Machine) continueStream(ctx context.Context, s Scan, declines [][]byte) (*record.NormalRef, error) {
	if t := s.Inspection.Torn; t != nil {
		if !m.tornSealed(*t) {
			return nil, fmt.Errorf("recovery: torn tail of %v not sealed", s.Stream)
		}
		if err := m.cfg.Disk.Release(ctx, s.Stream, *t); err != nil {
			return nil, err
		}
	}
	var frames [][]byte
	for _, r := range m.streamReports(s.Stream) {
		frames = append(frames, r.Raw)
	}
	last := s.Inspection.Last
	for _, raw := range append(frames, declines...) {
		ref, err := m.cfg.Disk.Append(ctx, s.Stream, raw)
		if err != nil {
			return nil, err
		}
		last = &ref
	}
	return last, nil
}

func (m *Machine) tornSealed(t record.TornTail) bool {
	for _, s := range m.seals {
		if slices.Contains(s.payload.Torn, t) {
			return true
		}
	}
	return false
}

func (m *Machine) streamReports(stream record.OriginStream) []Report {
	var out []Report
	for _, reports := range m.reports {
		for _, r := range reports {
			if r.Stream == stream {
				out = append(out, r)
			}
		}
	}
	slices.SortFunc(out, func(a, b Report) int { return compareRef(a.Ref, b.Ref) })
	return out
}

// declines builds the successor's DECLINE frames once per attempt, after the
// stream's reports, so a retry appends identical bytes.
func (m *Machine) declines() (map[record.OriginStream][][]byte, error) {
	if m.declined != nil {
		return m.declined, nil
	}
	out := map[record.OriginStream][][]byte{}
	next := map[record.OriginStream]uint64{}
	for _, s := range m.scans {
		next[s.Stream] = s.next() + uint64(len(m.streamReports(s.Stream)))
	}
	when := m.cfg.Observed()
	for _, s := range m.seals {
		for _, g := range s.payload.Unresolved {
			f, ok := m.fragment(g)
			if !ok { // checkSeal refuses this; never decline a grant we did not stage
				return nil, fmt.Errorf("recovery: sealed unresolved grant %v has no local fragment", g)
			}
			raw, err := declineFrame(f, g, next[f.Ref.Stream], m.cfg.Successor, when)
			if err != nil {
				return nil, err
			}
			out[f.Ref.Stream] = append(out[f.Ref.Stream], raw)
			next[f.Ref.Stream]++
		}
	}
	m.declined = out
	return out, nil
}

func declineFrame(fragment Frame, grant record.NormalRef, sequence uint64, successor record.Launch, when record.Time) ([]byte, error) {
	p, ok := fragment.Record.Payload.(record.OriginFragment)
	if !ok {
		return nil, fmt.Errorf("recovery: frame %v is not an origin fragment", fragment.Ref)
	}
	g, err := record.DecodeNormal(p.GrantBytes)
	if err != nil {
		return nil, err
	}
	payload, ok := g.Payload.(record.NormalGrant)
	if !ok {
		return nil, fmt.Errorf("recovery: fragment does not hold a grant")
	}
	c := record.OriginChoice{Grant: grant, Slot: payload.Slot, Choice: choiceDecline, Fragment: []record.NormalRef{fragment.Ref}}
	return record.EncodeNormal(record.NormalRecord{Stream: fragment.Ref.Stream, Sequence: sequence, Operation: payload.Operation, Creator: successor, Observed: when, Payload: c})
}
