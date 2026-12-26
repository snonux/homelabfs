//go:build linux

package daemoncli

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// A start under a snapshot waits its whole time and is refused. It removes nothing, for the only
// workspace there is that of LAST, and says all the same that the time ended a removal that had
// begun: makeRoom asks only whether the time is over, and after a whole wait it always is. Seen in
// held of docs/lab/results/20261226-old-workspaces-pair-r2, where the workspace was left as it was.
// When that is mended, the last condition here turns round.
func TestKnownGapFL5_ARefusalSpeaksOfARemovalThatNeverBegan(t *testing.T) {
	c := removingVolume(t)
	last := killedDaemon(t, c)
	noRoomFor(t, 1<<30, 50*time.Millisecond)
	now, limit := roomNow, roomLimit
	t.Cleanup(func() { roomNow, roomLimit = now, limit })
	var end time.Time
	var over <-chan struct{}
	roomLimit = func(ctx context.Context, until time.Time) (context.Context, context.CancelFunc) {
		limited, cancel := limit(ctx, until)
		end, over = until, limited.Done()
		return limited, cancel
	}
	// The daemon asks each 200 ms, so its limit is over before it sees that. Here that is certain.
	roomNow = func() time.Time {
		at := now()
		if over != nil && !at.Before(end) {
			<-over
		}
		return at
	}
	_, err := openLocalWith(t.Context(), c, nfsDefault)
	if !errors.Is(err, errStartRoom) || !strings.Contains(err.Error(), "With remove_old_workspaces 0 workspaces of earlier starts were removed") {
		t.Fatal(err)
	}
	wantWorkspaces(t, c, last)
	if !strings.Contains(err.Error(), "The time ended a removal that had begun") {
		t.Errorf("mended: turn this condition round, and take the gap out of REVIEW-fl5-pair.md: %v", err)
	}
}
