package logicalview

import (
	"cmp"
	"context"
	"io"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// PublishedSuffix contains ordinary single-volume writes from just after
// the checkpoint through an independently verified publication frontier.
// The verifier must authenticate each transition under the same gate.
type PublishedSuffix struct {
	Through record.SelectedRef
	Claims  []Claim
}

// RangedReplay supplies the original checkpoint's retired claim reader
// and a last check of its continued installation. Neither gets the store.
type RangedReplay struct {
	Cut     record.SelectedRef
	Retired func(context.Context, func(Claim) error) error
	Suffix  PublishedSuffix
	Confirm func(context.Context, []Claim) error
}

// RestorePublished restores one settled ranged checkpoint, then checks
// and replays its complete suffix before exposing any of it. An error
// discards only this private reconstruction. All original claims, decisions
// and durable obligations remain with the caller.
func RestorePublished(ctx context.Context, c Config, r io.Reader, proof []byte, replay RangedReplay) (*Store, error) {
	if replay.Retired == nil || replay.Confirm == nil || len(c.Authority.Volumes) != 1 || c.Limits.Ledger == 0 {
		return nil, fsapi.Invalid
	}
	s, err := Restore(ctx, c, r, proof)
	if err != nil {
		return nil, err
	}
	// A partial replay may have staged or selected a claim. This store has
	// never escaped and cannot have any observers. Do not use Close, which
	// must keep uncertain state in a live store.
	if err := s.rebuild(ctx, replay); err != nil {
		releaseArenas(s.arena)
		releaseArenas(s.recovery)
		return nil, err
	}
	return s, nil
}

func (s *Store) rebuild(ctx context.Context, r RangedReplay) error {
	if len(s.versions) != 1 || s.pending != nil || s.pinCount != 0 || len(s.handles) != 0 || len(s.claims) != 0 || s.selected != s.visible || !sameCut(s.selected.cut, &r.Cut) {
		return fsapi.Stale
	}
	end := r.Suffix.Through.Slot
	if end.Authority != s.hash || end.Sequencer != s.config.Authority.Sequencer || end.Serial < r.Cut.Slot.Serial || end.Serial-r.Cut.Slot.Serial != uint64(len(r.Suffix.Claims)) {
		return fsapi.Stale
	}
	if len(r.Suffix.Claims) > s.config.Limits.Claims || len(r.Suffix.Claims) >= s.config.Limits.Versions {
		return ErrFull
	}
	if err := r.Retired(ctx, func(c Claim) error {
		if c.Stage.Slot.Authority != s.hash {
			return nil
		}
		return s.CheckRetired(c)
	}); err != nil {
		return err
	}
	volume := s.config.Authority.Volumes[0].Volume
	if err := s.ForgetReceipts(volume, s.selected.images[volume].Image.Position.Sequence); err != nil {
		return err
	}
	for _, claim := range r.Suffix.Claims {
		if err := s.replayPublished(ctx, claim); err != nil {
			return err
		}
	}
	if !sameCut(s.visible.cut, &r.Suffix.Through) {
		return fsapi.Stale
	}
	// Check the evidence the store actually retained. A verifier may
	// have reused the caller's input while opening the baseline.
	claims := s.Claims()
	slices.SortFunc(claims, func(a, b Claim) int { return cmp.Compare(a.Stage.Slot.Serial, b.Stage.Slot.Serial) })
	if err := r.Confirm(ctx, claims); err != nil {
		return err
	}
	return ctx.Err()
}

func (s *Store) replayPublished(ctx context.Context, c Claim) error {
	if !sameCut(c.Stage.Previous, s.visible.cut) || len(c.Stage.Operations) != 1 || c.Stage.Operations[0].ID != c.Stage.Claim {
		return fsapi.Stale
	}
	if c.Evidence == nil || c.Evidence.Selected.Slot != c.Stage.Slot || c.Evidence.Digest != c.Digest {
		return fsapi.Stale
	}
	digest, err := s.Stage(ctx, c.Stage)
	if err != nil {
		return err
	}
	if digest != c.Digest {
		return fsapi.Stale
	}
	if err := evidenceSize(*c.Evidence, s.config.Limits); err != nil {
		return err
	}
	e := cloneEvidence(*c.Evidence)
	if err := s.Select(ctx, e); err != nil {
		return err
	}
	return s.Publish(ctx, e)
}
