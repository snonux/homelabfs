package receiver

import (
	"context"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The note of a loss (task 9d5, way 1 and condition P3 of docs/design/Core-client-release.md,
// "How a loss ends"). A disk that lost confirmed frames of a journal can have lost later ones
// too, and once the confirmed ones are back nothing else would show that. So the note is
// durable before the copy takes the first frame again. It stays for good, one for each journal:
// journal-witness reads it, and that node's witness for the journal is never clean any more.

// lossNote is the file in lostRoot/<stream>. Its name is all that counts; the text is for people.
const lossNote = "lost"

// lostBehind returns the highest confirmed frame behind the end of c, 0 if there is none. A
// missing frame within the copy is no such loss: a read failed, or another frame is there.
func (c *copyState) lostBehind() (last uint64) {
	for _, ref := range c.missing {
		if ref.Sequence > c.through {
			last = max(last, ref.Sequence)
		}
	}
	return last
}

// noteLoss makes the note durable. Without it the copy may take no frame, so an error closes
// the copy until the next Open.
func (r *Receiver) noteLoss(ctx context.Context, c *copyState, confirmed uint64) error {
	err := r.writeLossNote(ctx, c, confirmed)
	if err != nil {
		c.state, c.err = StateFailed, fmt.Errorf("receiver: the loss of confirmed frames cannot be noted, so the copy takes none: %w", err)
		return c.err
	}
	return nil
}

func (r *Receiver) writeLossNote(ctx context.Context, c *copyState, confirmed uint64) error {
	dir := lostRoot + "/" + streamSuffix(c.stream)
	if err := mkdirAll(ctx, r.cfg.Backend, dir); err != nil {
		return err
	}
	names, err := listNames(ctx, r.cfg.Backend, dir)
	if err != nil {
		return err
	}
	if slices.Contains(names, lossNote) { // of an earlier loss, or of a start that died before the sync
		return r.cfg.Backend.SyncDir(ctx, dir)
	}
	text := fmt.Sprintf("The copy ended at frame %d, and this node had confirmed frame %d.\n", c.through, confirmed)
	return publish(ctx, r.cfg.Backend, dir, lossNote, []byte(text), nil)
}

// NoteLost is for a loss that only the caller can see: a closure checkpoint covers s up to the
// frame confirmed, and no receiver checkpoint names one so far. If the copy ends before it, the
// loss is noted. The caller lets no frame in before that.
func (r *Receiver) NoteLost(ctx context.Context, s record.OriginStream, confirmed uint64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.state(s)
	if c.err != nil || c.gated || c.through >= confirmed {
		return c.err
	}
	return r.noteLoss(ctx, c, confirmed)
}
