package logicalview

import (
	"context"
	"fmt"
	"io"
	"math"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/storage"
)

// PublishedSuffix contains ordinary single-volume writes from just after
// the checkpoint through an independently verified publication frontier.
// The verifier must authenticate each transition under the same gate.
//
// Claims has the writes themselves. A node that keeps none of them sets Next
// instead, which builds the i-th one: the operations of a claim depend on
// the image before it, and Next gets a private copy of that image.
type PublishedSuffix struct {
	Through record.SelectedRef
	Claims  []Claim
	Next    func(ctx context.Context, i int, before storage.Image) (Claim, error)
}

func (p PublishedSuffix) length(cut record.OrderedSlot) (int, bool) {
	n := p.Through.Slot.Serial - cut.Serial
	if p.Through.Slot.Serial < cut.Serial || n > math.MaxInt32 || p.Next != nil && len(p.Claims) != 0 || p.Next == nil && n != uint64(len(p.Claims)) {
		return 0, false
	}
	return int(n), true
}

func (p PublishedSuffix) claim(ctx context.Context, i int, before storage.Image) (Claim, error) {
	if p.Next == nil {
		return p.Claims[i], nil
	}
	return p.Next(ctx, i, storage.CopyImage(before))
}

// RetiredClaims hands every claim up to a checkpoint's cut to visit, in the
// order of the slots from slot 1 on. Each call reads them again.
type RetiredClaims func(visit func(Claim) error) error

// CheckPublication checks one retained claim against its predecessor
// catalog. Both arguments are private copies.
type CheckPublication func(context.Context, storage.Image, Claim) error

// RangedReplay checks the retired ranges, each publication and finally
// the continued installation. No callback gets the store.
type RangedReplay struct {
	Cut     record.SelectedRef
	Retired func(context.Context, func(Claim) error) error
	Suffix  PublishedSuffix
	Check   CheckPublication
	Confirm func(context.Context) error
	// ToLookAt makes the view one of ReplayGenesis: it takes no further write, and its
	// claims are copies, which Close does not wait for.
	ToLookAt bool
}

// RestorePublished restores one settled ranged checkpoint, then checks
// and replays its complete suffix before exposing any of it. An error
// discards only this private reconstruction. All original claims, decisions
// and durable obligations remain with the caller.
func RestorePublished(ctx context.Context, c Config, r io.Reader, proof []byte, replay RangedReplay) (*Store, error) {
	if replay.Retired == nil || replay.Confirm == nil || replay.Check == nil || len(c.Authority.Volumes) != 1 || c.Limits.Ledger == 0 {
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
	s.replayed = replay.ToLookAt
	return s, nil
}

// GenesisReplay is RangedReplay without a checkpoint: Suffix are all writes
// from slot 1 on.
type GenesisReplay struct {
	Suffix  PublishedSuffix
	Check   CheckPublication
	Confirm func(context.Context) error
}

var errReplayed = fmt.Errorf("%w: a replayed view takes no write", fsapi.Unsupported)

// ReplayGenesis opens a view on the baseline of c and brings it through every
// write of the authority from the first slot on. As for RestorePublished an
// error discards only this private reconstruction.
//
// The view is one to look at. It takes no further write, and its claims are
// copies: whoever staged them still owes what they stand for. So Close gives
// back the whole reservation at any time without a reader.
func ReplayGenesis(ctx context.Context, c Config, r GenesisReplay) (*Store, error) {
	return replayGenesis(ctx, c, r, func() (*Store, error) { return New(ctx, c) })
}

// ReplaySuccessor is ReplayGenesis for an authority that came of a takeover: its first slot
// follows in, which Succeed opens. So c has no baseline, and proof is for the verifier.
func ReplaySuccessor(ctx context.Context, c Config, in Inherited, proof []byte, r GenesisReplay) (*Store, error) {
	return replayGenesis(ctx, c, r, func() (*Store, error) { return Succeed(ctx, c, in, proof) })
}

func replayGenesis(ctx context.Context, c Config, r GenesisReplay, open func() (*Store, error)) (*Store, error) {
	if r.Check == nil || r.Confirm == nil || len(c.Authority.Volumes) != 1 || len(c.Domains) != 0 {
		return nil, fsapi.Invalid
	}
	s, err := open()
	if err != nil {
		return nil, err
	}
	if err := s.replayAll(ctx, r); err != nil {
		releaseArenas(s.arena)
		releaseArenas(s.recovery)
		return nil, err
	}
	s.replayed = true
	return s, nil
}

func (s *Store) replayAll(ctx context.Context, r GenesisReplay) error {
	end := r.Suffix.Through.Slot
	count, ok := r.Suffix.length(record.OrderedSlot{})
	if !ok || count == 0 || end.Authority != s.hash || end.Sequencer != s.config.Authority.Sequencer {
		return fsapi.Stale
	}
	if count > s.config.Limits.Claims || count >= s.config.Limits.Versions {
		return ErrFull
	}
	return s.replaySuffix(ctx, r.Suffix, count, r.Check, r.Confirm)
}

func (s *Store) rebuild(ctx context.Context, r RangedReplay) error {
	if len(s.versions) != 1 || s.pending != nil || s.pinCount != 0 || len(s.handles) != 0 || len(s.claims) != 0 || s.selected != s.visible || !sameCut(s.selected.cut, &r.Cut) {
		return fsapi.Stale
	}
	end := r.Suffix.Through.Slot
	count, ok := r.Suffix.length(r.Cut.Slot)
	if !ok || end.Authority != s.hash || end.Sequencer != s.config.Authority.Sequencer {
		return fsapi.Stale
	}
	if count > s.config.Limits.Claims || count >= s.config.Limits.Versions {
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
	return s.replaySuffix(ctx, r.Suffix, count, r.Check, r.Confirm)
}

// replaySuffix brings the view through the count publications of p.
func (s *Store) replaySuffix(ctx context.Context, p PublishedSuffix, count int, check CheckPublication, confirm func(context.Context) error) error {
	volume := s.config.Authority.Volumes[0].Volume
	for i := range count {
		before := s.visible.images[volume].Image
		claim, err := p.claim(ctx, i, before)
		if err != nil {
			return err
		}
		if err := s.replayPublished(ctx, claim); err != nil {
			return err
		}
		// Inspect exactly what Select kept, even if a verifier reused
		// the input buffers. No intermediate image escapes this restore.
		if err := check(ctx, storage.CopyImage(before), cloneClaim(s.claims[claim.Stage.Claim])); err != nil {
			return err
		}
	}
	if !sameCut(s.visible.cut, &p.Through) {
		return fsapi.Stale
	}
	if err := confirm(ctx); err != nil {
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
