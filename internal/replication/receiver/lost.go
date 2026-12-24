package receiver

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// A copy that lost confirmed frames and gets them back (task 9d5, slice 6c5b, conditions 4 and
// 5 of docs/design/Core-client-release.md, "Before 6e").
//
// It is LOST until each frame that r's checkpoints name last is there with its hash. It takes
// frames meanwhile and confirms them with a lower checkpoint, which tells the origin where to
// begin, but nobody may rest on it (usable). If its last write was cut off, the cut frame stays
// in place until the origin has sent that frame again.

// confirms notes that r once confirmed the copy up to info's frame. The highest one counts,
// whichever launch wrote it: a lower checkpoint after a loss takes nothing back. Two different
// frames of the highest number both count. The copy has at most one of them, so it is lost,
// whichever journal was read first.
func (c *copyState) confirms(info *checkpointInfo) {
	switch {
	case info.through == 0 || len(c.highest) > 0 && info.through < c.highest[0].Sequence:
	case len(c.highest) == 0 || info.through > c.highest[0].Sequence:
		c.highest = []record.NormalRef{info.last}
	case !slices.Contains(c.highest, info.last):
		c.highest = append(c.highest, info.last)
	}
}

// words are the last frames that r's checkpoints name: the latest one, and those of the
// highest number.
func (c *copyState) words() (out []record.NormalRef) {
	if c.ck != nil && c.ck.through > 0 {
		out = append(out, c.ck.last)
	}
	for _, ref := range c.highest {
		if !slices.Contains(out, ref) {
			out = append(out, ref)
		}
	}
	return out
}

// lacks sets the frames that the open copy must get back before anybody may rest on it: each
// confirmed one that it does not have. One at or below base is covered by a resync. A read
// that fails counts as "not there", which refuses the copy; looksAgain ends that.
func (c *copyState) lacks(ctx context.Context, base uint64) {
	words := c.words()
	for _, ref := range c.closure {
		if !slices.Contains(words, ref) {
			words = append(words, ref)
		}
	}
	c.missing = nil
	for _, ref := range words {
		if ref.Sequence <= base {
			continue
		}
		if _, err := c.src.Read(ctx, ref); err != nil {
			c.missing = append(c.missing, ref)
		}
	}
	if len(c.missing) > 0 {
		c.state = StateLost
	}
}

// confirmed is the last frame that a lost copy must get back. If it has all of them and is
// lost for the rest of this launch, that is what the launch confirmed.
func (c *copyState) confirmed() (last uint64) {
	if len(c.missing) == 0 {
		return c.checkpointThrough()
	}
	for _, ref := range c.missing {
		last = max(last, ref.Sequence)
	}
	return last
}

// isAnother reports whether r confirmed another frame than ref for this place, which the copy
// lost. Then either the origin or r's checkpoint is wrong, and nobody here can tell which.
func (c *copyState) isAnother(ref record.NormalRef) bool {
	return slices.ContainsFunc(c.missing, func(m record.NormalRef) bool { return m.Sequence == ref.Sequence && m != ref })
}

// cameBack notes that the copy has ref now, and ends the loss with the last missing frame.
// Not in the launch that confirmed what is lost: it asserts nothing about the copy any more.
func (c *copyState) cameBack(ref record.NormalRef) {
	if len(c.missing) == 0 {
		return
	}
	c.missing = slices.DeleteFunc(c.missing, func(m record.NormalRef) bool { return m == ref })
	if len(c.missing) > 0 || c.lostLaunch || c.state != StateLost {
		return
	}
	c.state = StateOK
	if c.holeAt != 0 { // only after looksAgain: a frame that came was the next one
		c.state = StateHole
	}
}

// looksAgain reads each missing frame again whose number the copy has reached. None of them came
// since the copy was opened, because cameBack notes those. So either that one read failed then,
// or the copy has another frame there. Without this one failed read would last until the next
// start: the copy goes past the frame, so its origin never sends it as the next one.
func (c *copyState) looksAgain(ctx context.Context) {
	if c.src == nil || c.err != nil || c.gated {
		return
	}
	for _, ref := range slices.Clone(c.missing) {
		if ref.Sequence > c.through {
			continue
		}
		if _, err := c.src.Read(ctx, ref); err != nil {
			continue
		}
		if c.lostLaunch && c.ck.last == ref { // this launch never lost what it confirmed
			c.lostLaunch, c.pending = false, true
		}
		c.cameBack(ref)
	}
}

// openHeld opens a copy whose cut last frame may not be set aside only because r confirmed it
// or a later one. The copy ends before it and is LOST. refused is what the open said; it stays
// the answer for a cut seal, and for whatever else goes wrong.
func (r *Receiver) openHeld(ctx context.Context, c *copyState, refused error) (*segment.OriginSource, error) {
	if !errors.Is(refused, segment.ErrCutConfirmed) {
		return nil, refused
	}
	src, torn, err := segment.OpenHeldCopy(ctx, r.copies, c.stream, r.cfg.CopyLimits)
	if err != nil {
		return nil, refused
	}
	c.held = &torn
	return src, nil
}

// releaseHeld sets the held cut frame aside: frame is the whole one, sent by its origin. The
// copy is open for it then. A frame that does not begin with the held bytes changes nothing
// and is an ErrOtherFrame. Any other failure ends the copy until the next Open, which finds the
// cut bytes in one of the two places.
func (r *Receiver) releaseHeld(ctx context.Context, c *copyState, frame []byte) error {
	src, cut, err := segment.ReleaseHeldFrame(ctx, r.copies, r.cfg.CopyLimits, *c.held, frame)
	if errors.Is(err, segment.ErrOtherFrame) {
		return err
	}
	if err != nil {
		c.state, c.err = StateFailed, fmt.Errorf("receiver: the cut frame %d is not set aside: %w", c.held.Sequence, err)
		return c.err
	}
	cut.Path = r.copies.rewrite(cut.Path)
	r.aside = append(r.aside, SetAside{*cut})
	c.src, c.held = src, nil
	return nil
}
