package receiver

import (
	"context"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// A copy whose last frame a kill or a power cut stopped within its write opens again
// (task 9d5, finding U1; docs/design/Core-client-release.md, "A copy whose last frame was
// cut off"). segment.OpenCutCopy decides and does it; this file says what r confirmed.

// SetAside is the beginning of a frame that a cut write left at the end of a copy. It was
// moved, unchanged, to Path when the copy was opened.
type SetAside struct {
	record.TornTail
	Path string
}

// SetAside lists what this Open moved out of the copies.
func (r *Receiver) SetAside() []SetAside {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.aside)
}

// openCopy opens the copy of c's stream. The latest checkpoint is r's durable word on it:
// an origin lets a frame go only on a checkpoint, never on a reply, which a restart of
// either side forgets. If r cannot know its latest one, the open repairs nothing.
func (r *Receiver) openCopy(ctx context.Context, c *copyState) (*segment.OriginSource, error) {
	if r.cfg.EarlierUnknown {
		return segment.OpenRollingOriginSource(ctx, r.copies, c.stream, r.cfg.CopyLimits)
	}
	var confirmed *record.NormalRef
	if c.ck != nil && c.ck.through > 0 {
		confirmed = &c.ck.last
	}
	src, cut, err := segment.OpenCutCopy(ctx, r.copies, c.stream, r.cfg.CopyLimits, confirmed)
	if cut != nil {
		r.aside = append(r.aside, SetAside{*cut, r.copies.rewrite(segment.TornEvidencePath(*cut))})
	}
	return src, err
}
