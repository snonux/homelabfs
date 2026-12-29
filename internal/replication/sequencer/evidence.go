package sequencer

import (
	"bytes"
	"context"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// Choose resolves the outstanding grant from O's durable choice and M's
// retained COMMIT_ACCEPT. It builds the selection certificate, has the
// Verifier check `valid grant + O durable COMMIT/fragment + M retained
// COMMIT_ACCEPT` (or NO_EFFECT from a durable DECLINE), installs it in A's
// ledger and sends SELECTED. Failed or missing evidence leaves the slot
// granted; nothing else can resolve it.
//
// The logical view's Select needs the protected result bytes, which O creates
// only after SELECTED, so the view selects and publishes together in Protect.
func (m *Machine) Choose(ctx context.Context, c Choice) error {
	s, err := m.current(c.Grant)
	if err != nil {
		return err
	}
	if s.phase > granted {
		if c.Choice == s.choice.Choice && c.Acceptance == s.choice.Acceptance {
			return nil
		}
		return reject(fsapi.Stale, "slot already selected from another choice")
	}
	outcome, err := m.choiceOutcome(s, c.Choice)
	if err != nil {
		return err
	}
	raw, ref, err := m.selectionFrame(s, c, outcome)
	if err != nil {
		return err
	}
	if err := m.config.Frames.Retain(ref, raw); err != nil {
		return fmt.Errorf("%s: retain certificate: %w", errPrefix, err)
	}
	e := logicalview.Evidence{NoEffect: outcome == choiceDecline, Digest: s.digest, Selected: record.SelectedRef{Slot: s.stage.Slot, Certificate: ref},
		Sources: slices.Clone(c.Sources), Acceptances: []record.NormalRef{c.Acceptance}, Proof: raw}
	check := logicalview.Check{Phase: logicalview.Selection, Authority: m.config.Authority, Stage: s.stage, Evidence: e}
	if err := m.config.Verifier.Check(ctx, check); err != nil {
		m.config.Frames.Forget(ref)
		return fmt.Errorf("%s: selection evidence: %w", errPrefix, err)
	}
	if err := m.install(ctx, ref, raw); err != nil {
		return err
	}
	s.phase, s.choice, s.selRaw, s.evidence = selected, c, raw, e
	if s.silent {
		return nil
	}
	if err := m.config.Network.Selected(ctx, s.request.Launch, raw); err != nil {
		return fmt.Errorf("%s: send selected: %w", errPrefix, err)
	}
	return nil
}

// choiceOutcome decodes O's exact retained choice frame for this grant. The
// outcome (COMMIT or DECLINE) is taken only from that frame.
func (m *Machine) choiceOutcome(s *outstanding, ref record.NormalRef) (uint8, error) {
	raw, ok := m.config.Frames.Frame(ref)
	if !ok {
		return 0, reject(fsapi.Unavailable, "choice bytes not retained")
	}
	if got, err := record.NormalReference(raw); err != nil || got != ref {
		return 0, reject(fsapi.Invalid, "choice bytes differ from reference")
	}
	r, err := record.DecodeNormal(raw)
	if err != nil {
		return 0, reject(fsapi.Invalid, "choice bytes do not decode")
	}
	choice, ok := r.Payload.(record.OriginChoice)
	if !ok || choice.Grant != s.grant || choice.Slot != s.stage.Slot || !s.adopted.Chooses(s.stage.Slot, s.stage.OriginLaunch, ref.Creator, choice.Choice) {
		return 0, reject(fsapi.Invalid, "choice not made by the origin for the outstanding grant")
	}
	return choice.Choice, nil
}

// Protect completes the selected slot from O's synced result and M's
// RESULT_ACCEPT: the view selects and publishes the slot as one generation,
// A sends PUBLISHED and only then opens the next grant. A failed gate keeps
// the slot selected; it never becomes NO_EFFECT.
func (m *Machine) Protect(ctx context.Context, p Protected) error {
	if m.slot == nil {
		return reject(fsapi.Stale, "no outstanding slot")
	}
	s := m.slot
	if s.phase == finished {
		if bytes.Equal(p.Result, s.evidence.Result) {
			return m.announce(ctx)
		}
		return reject(fsapi.Stale, "slot already published with another result")
	}
	if s.phase != selected {
		return reject(fsapi.Stale, "slot not selected")
	}
	result, err := record.NormalReference(p.Result)
	if err != nil {
		return reject(fsapi.Invalid, "result bytes do not decode")
	}
	e := s.evidence
	e.Result = bytes.Clone(p.Result)
	e.Sources = slices.Clone(p.Sources)
	e.Acceptances = []record.NormalRef{s.choice.Acceptance, p.ResultAccept}
	// Retain first: a failing store then leaves the slot selected and
	// retryable instead of published without A's copy of the result.
	if err := m.config.Frames.Retain(result, p.Result); err != nil {
		return fmt.Errorf("%s: retain result: %w", errPrefix, err)
	}
	if err := m.config.View.Select(ctx, e); err != nil {
		return fmt.Errorf("%s: view select: %w", errPrefix, err)
	}
	if err := m.config.View.Publish(ctx, e); err != nil {
		return fmt.Errorf("%s: view publish: %w", errPrefix, err)
	}
	s.evidence = e
	m.cover(e.Sources)
	// Generation is the visible view generation. This machine publishes one
	// generation per slot, so it equals the published slot's serial, counted from
	// the base of the authority.
	s.published = record.Published{Grant: s.grant, Selected: e.Selected, Result: result, Visible: e.Selected, Generation: m.Base() + e.Selected.Slot.Serial}
	m.advanceHead(e.Selected)
	s.phase = finished
	return m.announce(ctx)
}

// announce sends PUBLISHED and then releases the closure's serial lease.
func (m *Machine) announce(ctx context.Context) error {
	s := m.slot
	if err := m.config.Network.Published(ctx, s.request.Launch, s.published); err != nil {
		return fmt.Errorf("%s: send published: %w", errPrefix, err)
	}
	if err := s.lease.Release(); err != nil {
		return fmt.Errorf("%s: release serial lease: %w", errPrefix, err)
	}
	m.slot = nil
	return nil
}

// Resend repeats the exact message of the current phase, for example after a
// reconnect. It never changes the slot.
func (m *Machine) Resend(ctx context.Context) error {
	s := m.slot
	if s == nil {
		if m.barrier != nil {
			return m.resendBarrier(ctx)
		}
		return nil
	}
	switch s.phase {
	case granted:
		return m.config.Network.Grant(ctx, s.request.Launch, s.grantRaw)
	case selected:
		return m.config.Network.Selected(ctx, s.request.Launch, s.selRaw)
	case finished:
		return m.announce(ctx)
	}
	return nil
}

// current returns the outstanding slot when grant names its installed grant.
func (m *Machine) current(grant record.NormalRef) (*outstanding, error) {
	s := m.slot
	if s == nil || s.phase < granted {
		return nil, reject(fsapi.Stale, "no outstanding grant")
	}
	if s.grant != grant {
		return nil, reject(fsapi.Stale, "evidence names another grant")
	}
	return s, nil
}
