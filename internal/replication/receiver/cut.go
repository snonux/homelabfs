package receiver

import (
	"context"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// A copy whose last write, of a frame or of a seal, a kill or a power cut stopped opens again
// (task 9d5, finding U1; docs/design/Core-client-release.md, "A copy whose last frame was
// cut off"). segment.OpenCutCopy decides and does it; this file says what r confirmed.

// SetAside is what a cut write left at the end of a copy. It was moved, unchanged, to Path.
type SetAside struct{ segment.CutEnd }

// KeptAside says that Files ends of cut writes, which an earlier open of a copy of Stream
// set aside, lie in Directory. Nothing deletes them. With Err the directory could not be
// listed, and Files says nothing.
type KeptAside struct {
	Stream    record.OriginStream
	Directory string
	Files     int
	Err       error
}

// SetAside lists what r moved out of the copies: when it was opened, and since then each cut
// frame of a lost copy whose origin sent it again.
func (r *Receiver) SetAside() []SetAside {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.aside)
}

// KeptAside lists what earlier opens moved out of the copies. The process may have ended
// after a move and before anybody was told, and the next open finds a whole copy.
func (r *Receiver) KeptAside() []KeptAside {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.kept)
}

// openCopy opens the copy of c's stream and notes what lies beside it. That list is for a
// log line only, so an error of it is noted too and never costs a whole copy (X3).
func (r *Receiver) openCopy(ctx context.Context, c *copyState) (*segment.OriginSource, error) {
	src, cut, err := r.openCut(ctx, c)
	if err != nil {
		return nil, err
	}
	now := 0
	if cut != nil {
		cut.Path, now = r.copies.rewrite(cut.Path), 1
		r.aside = append(r.aside, SetAside{*cut})
	}
	dir := segment.TornEvidenceDirectory(c.stream)
	kept := KeptAside{Stream: c.stream, Directory: r.copies.rewrite(dir)}
	names, err := listNames(ctx, r.copies, dir)
	if err != nil {
		kept.Err = err
	} else {
		kept.Files = len(names) - now
	}
	if kept.Err != nil || kept.Files > 0 {
		r.kept = append(r.kept, kept)
	}
	return src, nil
}

// openCut opens the copy, without its cut end if it has one. The latest checkpoint is r's
// durable word on it: an origin lets a frame go only on a checkpoint, never on a reply,
// which a restart of either side forgets. If r cannot know its latest one, the open
// repairs nothing. A closure checkpoint of this node is another such word: it can rest on
// synced frames that no checkpoint of r names yet (Config.Covered). Both are asked, and only
// about a copy whose end looks cut off.
//
// If one of them has the cut frame or a later one, the copy lost confirmed frames. Then it
// opens without the cut frame, which stays in place (lost.go).
func (r *Receiver) openCut(ctx context.Context, c *copyState) (*segment.OriginSource, *segment.CutEnd, error) {
	if r.cfg.EarlierUnknown {
		src, err := segment.OpenRollingOriginSource(ctx, r.copies, c.stream, r.cfg.CopyLimits)
		return src, nil, err
	}
	c.closure, c.coveredAsked, c.coveredErr = nil, false, nil
	src, cut, err := segment.OpenCutCopy(ctx, r.copies, c.stream, r.cfg.CopyLimits, func(ctx context.Context) ([]record.NormalRef, error) {
		if r.cfg.Covered == nil {
			return c.words(), nil
		}
		covered, err := r.cfg.Covered(ctx, c.stream)
		if err == nil && covered != nil {
			c.closure = []record.NormalRef{*covered}
		}
		c.coveredAsked, c.coveredErr = true, err
		return append(c.words(), c.closure...), err
	})
	if err != nil {
		src, err = r.openHeld(ctx, c, err)
	}
	return src, cut, err
}
