package recovery

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// ReportIntent binds the ordered set of report frames to one attempt.
// Digest hashes their concatenated fixed-size SHA-256 references, including
// groups already sealed on an earlier submission of this same plan.
type ReportIntent struct {
	Attempt, Closure             record.UUID
	Authority, Exclusion, Digest record.Hash
	Attestation                  []byte
	Count                        int
}

func (m *Machine) prepareReports(ctx context.Context) ([]record.Launch, error) {
	save := m.cfg.SaveReportIntent
	if save == nil {
		if err := m.intent(ctx, Reconciling); err != nil {
			return nil, err
		}
	}
	if m.reports == nil {
		if err := m.buildReports(); err != nil {
			return nil, err
		}
	}
	olds := m.olds()
	if save == nil {
		return olds, nil
	}
	p, err := m.reportPlan(olds)
	if err != nil {
		return nil, err
	}
	if err := save(ctx, p); err != nil {
		return nil, fmt.Errorf("recovery: persist RECONCILING intent: %w", err)
	}
	return olds, nil
}

func (m *Machine) reportPlan(olds []record.Launch) (ReportIntent, error) {
	p := ReportIntent{Attempt: m.cfg.Attempt, Closure: m.cfg.Closure, Authority: m.hash,
		Exclusion: m.exclusion, Attestation: slices.Clone(m.attestation)}
	h := sha256.New()
	for _, old := range olds {
		for _, r := range m.reports[old] {
			if sha256.Sum256(r.Raw) != r.Ref.SHA256 {
				return ReportIntent{}, errors.New("recovery: report bytes changed")
			}
			h.Write(r.Ref.SHA256[:])
			p.Count++
		}
	}
	if p.Count == 0 {
		return ReportIntent{}, errors.New("recovery: empty submission plan")
	}
	copy(p.Digest[:], h.Sum(nil))
	return p, nil
}

// The sequencer gets a private copy even without a durable intent.
// The machine needs the original reports to verify this reply and
// to retry later submissions.
func (m *Machine) submission(old record.Launch) Submission {
	s := Submission{Old: old, Successor: m.cfg.Successor, Attempt: m.cfg.Attempt,
		Exclusion: m.exclusion, Attestation: m.attestation, Reports: m.reports[old]}
	s.Attestation = slices.Clone(s.Attestation)
	s.Reports = slices.Clone(s.Reports)
	for i := range s.Reports {
		r := &s.Reports[i]
		r.Raw = slices.Clone(r.Raw)
		r.Prior = slices.Clone(r.Prior)
		for i, raw := range r.Prior {
			r.Prior[i] = slices.Clone(raw)
		}
		r.Payload.Fragments = slices.Clone(r.Payload.Fragments)
		r.Payload.Choices = slices.Clone(r.Payload.Choices)
		r.Payload.Results = slices.Clone(r.Payload.Results)
		if r.Payload.Last != nil {
			last := *r.Payload.Last
			r.Payload.Last = &last
		}
		if r.Payload.Torn != nil {
			torn := *r.Payload.Torn
			r.Payload.Torn = &torn
		}
		frames := make(map[record.NormalRef][]byte, len(r.Frames))
		for ref, raw := range r.Frames {
			frames[ref] = slices.Clone(raw)
		}
		r.Frames = frames
	}
	return s
}
