package normalnode

import (
	"context"
	"errors"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// publishingView is A's committed view as its Machine sees it (task 6z4,
// R20 findings R20-1 and R20-2). Only Publish differs:
//
//   - R20-2: the cut is recorded in A's published history before the view
//     makes it visible. The read server answers from the visible cut, so a
//     reader that learns the cut from a READ_REPLY and names it as AtLeast
//     on its next read is never refused as naming an unpublished serial. A
//     manifest may name the recorded cut while the view still waits; a
//     reader naming it then is only held behind (ErrReadBehind).
//   - R20-1: the view refuses publication (BUSY) while a read observation is
//     open. Reads never take A's stream lock, so they drain: Publish retries
//     every publishPoll for up to publishDrain instead of failing the slot.
//     Anything else, or the deadline, fails as before.
//
// A publication that fails removes the record it added; a record that
// already existed (a resend) is kept. One that succeeds completes the entry, so
// that A can answer for the slot without its frames.
type publishingView struct {
	sequencer.View
	log *PublishedLog
}

// publishPoll and publishDrain bound the wait for open read observations.
const (
	publishPoll  = 50 * time.Microsecond
	publishDrain = 5 * time.Second
)

func (v publishingView) Publish(ctx context.Context, e logicalview.Evidence) error {
	added, err := v.log.record(e.Selected)
	if err != nil {
		return err
	}
	err = v.View.Publish(ctx, e)
	for deadline := time.Now().Add(publishDrain); errors.Is(err, fsapi.Busy) && time.Now().Before(deadline); {
		select {
		case <-ctx.Done():
			err = ctx.Err()
		case <-time.After(publishPoll):
			err = v.View.Publish(ctx, e)
		}
	}
	if err == nil {
		v.log.finished(e)
	} else if added {
		v.log.forget(e.Selected)
	}
	return err
}
