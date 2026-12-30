package transition

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// run executes one step instance under the step rule: INTENT synced before
// the side effect, the identical request on every retry, COMPLETE only from
// checked and verified evidence.
func (c *Controller) run(ctx context.Context, st Step, instance *record.UUID) error {
	s := slot{code: st.Code}
	if instance != nil {
		s.instance = *instance
	}
	req := c.request(st, instance)
	act := c.action(st.Phase())
	if ends, err := c.intent(ctx, act, st, s, req); errors.Is(err, ErrBytes) {
		return c.holdSlot(ctx, s, Quarantined, "bytes:"+st.ID)
	} else if err != nil {
		return err
	} else if ends {
		return c.supersede(ctx)
	}
	out, err := act.Perform(ctx, req)
	if err != nil {
		return fmt.Errorf("transition: %s: %w", st.ID, err)
	}
	if err := c.failpoint(st, PointAfterEffect); err != nil {
		return err
	}
	if out.Superseded {
		// A higher promise or a lost race: this attempt ends.
		return c.supersede(ctx)
	}
	c.source, c.bytes = out.Source, out.BytesRemaining
	if out.Hold != Running {
		// A hold carries no Members (for example D1 WAITING(discovery)).
		return c.holdSlot(ctx, s, out.Hold, out.Reason)
	}
	if (st.ID == "D1" || st.ID == "D5") && !sameMembers(out.Members, c.header.Members) {
		// A different closure: a new attempt supersedes this one.
		return c.supersede(ctx)
	}
	ev := SortEvidence(out.Evidence)
	if err := checkEvidence(st, ev); err != nil {
		return err
	}
	ok, err := act.Verify(ctx, req, ev)
	if err != nil {
		return fmt.Errorf("transition: verify %s: %w", st.ID, err)
	}
	if !ok {
		return c.holdSlot(ctx, s, Waiting, "evidence:"+st.ID)
	}
	return c.complete(ctx, st, s, req, ev)
}

// intent syncs the slot's INTENT once, and at C3 once more for each new request, between its two failpoints, before
// any side effect. It is ErrBytes if what the step sends is not what the INTENT names. ends reports that the action's IntentGuard ended the
// attempt instead; then nothing was written.
func (c *Controller) intent(ctx context.Context, act Action, st Step, s slot, req Request) (ends bool, err error) {
	if err := c.failpoint(st, PointBeforeIntent); err != nil {
		return false, err
	}
	sent, err := storedBytes(ctx, act, req)
	if err != nil {
		return false, fmt.Errorf("transition: bytes of %s: %w", st.ID, err)
	}
	again := c.intents[s] && len(sent) == len(c.sent[s])
	if c.intents[s] && (!namesAll(sent, c.sent[s]) || !again && st.Code != codeC3) {
		return false, ErrBytes
	}
	if !again {
		if g, ok := act.(IntentGuard); ok && !c.intents[s] {
			if ends, err := g.BeforeIntent(ctx, req); err != nil {
				return false, fmt.Errorf("transition: before %s: %w", st.ID, err)
			} else if ends {
				return true, nil
			}
		}
		if err := c.cfg.Log.commit(ctx, Record{Type: TypeIntent, Step: st.Code, Instance: req.Instance, Evidence: sent}); err != nil {
			return false, err
		}
		c.intents[s], c.sent[s] = true, sent
	}
	return false, c.failpoint(st, PointAfterIntent)
}

// namesAll: every digest of was is in sent. Both have each once.
func namesAll(sent, was []Evidence) bool {
	return !slices.ContainsFunc(was, func(w Evidence) bool {
		return !slices.ContainsFunc(sent, func(e Evidence) bool { return e.Digest == w.Digest })
	})
}

// storedBytes are what the INTENT says of the bytes that the step sends, none for most steps.
func storedBytes(ctx context.Context, act Action, req Request) (out []Evidence, err error) {
	b, ok := act.(ByteSender)
	if !ok {
		return nil, nil
	}
	digests, err := b.StoredBytes(ctx, req)
	for _, d := range digests {
		out = append(out, Evidence{Class: ClassBytes, Digest: d})
	}
	return out, err
}

func (c *Controller) complete(ctx context.Context, st Step, s slot, req Request, ev []Evidence) error {
	if c.held[s] && !c.resumed[s] {
		if err := c.cfg.Log.commit(ctx, Record{Type: TypeResume, Step: st.Code, Instance: req.Instance}); err != nil {
			return err
		}
		c.resumed[s] = true
	}
	if err := c.cfg.Log.commit(ctx, Record{Type: TypeComplete, Step: st.Code, Instance: req.Instance, Evidence: ev}); err != nil {
		return err
	}
	c.completes[s] = ev
	c.hold, c.reason = Running, ""
	return c.failpoint(st, PointAfterComplete)
}

// holdSlot enters a hold. A HOLD record is written once per (slot, hold,
// reason); the current hold is always derived from the latest check.
func (c *Controller) holdSlot(ctx context.Context, s slot, h Hold, reason string) error {
	if h > Quarantined || !printable(reason) {
		return fmt.Errorf("transition: invalid hold %d %q", h, reason)
	}
	k := holdKey{s, h, reason}
	if !c.holds[k] {
		r := Record{Type: TypeHold, Step: s.code, Hold: h, Reason: reason}
		if s.instance != (record.UUID{}) {
			id := s.instance
			r.Instance = &id
		}
		if err := c.cfg.Log.commit(ctx, r); err != nil {
			return err
		}
		c.holds[k], c.held[s] = true, true
	}
	c.hold, c.reason = h, reason
	return nil
}

// verifyRecorded re-verifies the evidence of the oldest recorded COMPLETE.
// Recorded evidence that no longer verifies is QUARANTINED: the step cannot
// be redone and a missing digest is never completion.
func (c *Controller) verifyRecorded(ctx context.Context) error {
	s := c.reverify[0]
	st, i := stepIn(c.steps, s.code)
	var instance *record.UUID
	if s.instance != (record.UUID{}) {
		instance = &s.instance
	}
	c.cursor = max(c.cursor, i)
	ok, err := c.action(st.Phase()).Verify(ctx, c.request(st, instance), c.completes[s])
	if err != nil {
		return fmt.Errorf("transition: re-verify %s: %w", st.ID, err)
	}
	if !ok {
		return c.holdSlot(ctx, s, Quarantined, "evidence:"+st.ID)
	}
	c.reverify = c.reverify[1:]
	return nil
}

func checkEvidence(st Step, ev []Evidence) error {
	if err := validateEvidence(ev); err != nil {
		return fmt.Errorf("%w: %s: %v", ErrEvidence, st.ID, err)
	}
	if st.Classes == nil {
		return nil
	}
	for _, e := range ev {
		if !slices.ContainsFunc(st.Classes, func(g []uint8) bool { return slices.Contains(g, e.Class) }) {
			return fmt.Errorf("%w: %s: class %d", ErrEvidence, st.ID, e.Class)
		}
	}
	for _, g := range st.Classes {
		if !slices.ContainsFunc(ev, func(e Evidence) bool { return slices.Contains(g, e.Class) }) {
			return fmt.Errorf("%w: %s: no evidence of class %v", ErrEvidence, st.ID, g)
		}
	}
	return nil
}

func sameMembers(got, want []record.UUID) bool {
	g := slices.Clone(got)
	slices.SortFunc(g, func(a, b record.UUID) int { return bytes.Compare(a[:], b[:]) })
	return slices.Equal(slices.Compact(g), want)
}

// Run steps until FINISHED, SUPERSEDED, an operator hold, a failpoint, an
// action defect, or Backoff.Retries waits without progress. WAITING and
// action errors back off on the configured clock.
func (c *Controller) Run(ctx context.Context) (Status, error) {
	retries, delay := 0, c.cfg.Backoff.Initial
	for {
		s, err := c.Step(ctx)
		var fp failpointError
		switch {
		case errors.As(err, &fp), errors.Is(err, ErrEvidence), ctx.Err() != nil:
			return s, err
		case c.Result() != Active || s.OperatorNeeded:
			return s, err
		case err == nil && s.Transition.Hold == "":
			retries, delay = 0, c.cfg.Backoff.Initial
			continue
		}
		if retries >= c.cfg.Backoff.Retries {
			return s, err
		}
		retries++
		if werr := c.wait(ctx, delay); werr != nil {
			return s, werr
		}
		delay = min(2*delay, c.cfg.Backoff.Max)
	}
}

func (c *Controller) wait(ctx context.Context, d time.Duration) error {
	t := c.cfg.Clock.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C():
		return nil
	}
}
