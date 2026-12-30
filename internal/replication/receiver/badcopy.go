package receiver

import (
	"context"
	"fmt"
	"path"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// A copy that does not open since its files are damaged, when a resync comes whose checkpoint
// covers its stream (docs/spec/Checkpoints.md E5, "A damaged copy"). The checkpoint replaces what
// the copy had up to the cut, so the install moves the copy aside whole and begins an empty one
// with a RESYNC anchor.
//
// Frames above the cut that this node confirmed are lost with it. That is never hidden: the note
// of the loss is durable since the copy did not open (noteDamaged), and the new copy is LOST
// until its origin has sent those very frames again (lost.go).

// replaceable refuses to set the copy c aside, which did not open for the reason damage, unless
// each of these holds:
//   - r mends, and all that this node confirmed is known;
//   - its files do not read, twice, and not because of a limit or a cut last write, which a
//     later open can still take;
//   - the note of the loss is durable;
//   - this node confirmed no other frame at the cut than the checkpoint names.
func (r *Receiver) replaceable(ctx context.Context, c *copyState, cut record.SourceCut, damage error) error {
	if ctx.Err() != nil || !r.cfg.Mends || r.cfg.EarlierUnknown || c.src != nil || c.movedTo != "" || !r.noted[c.stream] || r.spared(ctx, c, damage) {
		return damage
	}
	for _, word := range slices.Concat(c.words(), c.closure) {
		if word.Sequence == cut.Through && word != *cut.Last {
			return fmt.Errorf("receiver: this node confirmed another frame %d of origin %s than the checkpoint names: %w", cut.Through, cut.Stream.Origin, damage)
		}
	}
	return nil
}

// evidenceRoot is where segment.QuarantineOriginSuffix puts what it sets aside, in the tree of the
// copies. No code reads a copy there.
const evidenceRoot = replicaRoot + "/divergent-evidence"

// maxAside bounds how many damaged copies of one stream are kept. Then a person must look.
const maxAside = 16

// setCopyAside moves the directory of c into evidenceRoot and opens an empty copy in its place. A
// power cut leaves the old copy, or an empty one that is LOST; the install begins again either way.
// mkdirAll syncs each new directory above the new place before the move.
func (r *Receiver) setCopyAside(ctx context.Context, c *copyState) error {
	from := replicaDirectory(c.stream)
	to := evidenceRoot + "/" + streamSuffix(c.stream)
	if err := mkdirAll(ctx, r.cfg.Backend, path.Dir(to)); err != nil {
		return err
	}
	for n := 2; ; n++ {
		taken, err := exists(ctx, r.cfg.Backend, to)
		if err != nil {
			return err
		}
		if !taken {
			break
		}
		if n > maxAside {
			return fmt.Errorf("receiver: %d damaged copies of origin %s were set aside already: %w", maxAside, c.stream.Origin, c.err)
		}
		to = fmt.Sprintf("%s/%s.%d", evidenceRoot, streamSuffix(c.stream), n)
	}
	if err := r.cfg.Backend.Rename(ctx, from, to); err != nil {
		return err
	}
	c.reset()
	c.movedTo = path.Dir(to) // load syncs both directories, also if a sync fails now and it is called again
	_, err := r.load(ctx, c.stream)
	return err
}

// beginAgain makes the directory of the copy c, whose damaged files were moved aside. They are durable
// at their new place before that.
func (r *Receiver) beginAgain(ctx context.Context, c *copyState) error {
	if err := r.cfg.Backend.SyncDir(ctx, c.movedTo); err != nil {
		return err
	}
	if err := mkdirAll(ctx, r.cfg.Backend, replicaDirectory(c.stream)); err != nil {
		return err
	}
	c.movedTo = ""
	return nil
}
