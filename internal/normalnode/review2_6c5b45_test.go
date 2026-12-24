package normalnode

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/retention"
)

// Second look at 6c5b, conditions 4 and 5. TestCatchUpAdminReplyFits builds the largest reply
// without refused_copies. A reply over the bound is an error, so the status would say nothing
// at all, just when copies are lost.
func TestReview2R45LargestReplyWithRefusedCopies(t *testing.T) {
	long := errors.New(strings.Repeat("x", 4096))
	o := DeliveryObservation{Passes: math.MaxUint64, CutPasses: math.MaxUint64, Stopped: long}
	var streams []StreamRetention
	for n := range byte(100) {
		s := record.OriginStream{Origin: id(n + 1), Journal: id(n + 1)}
		o.Lag = append(o.Lag, delivery.Lag{Replica: record.Launch{Node: id(2), Incarnation: id(3)}, Stream: s, OwedTail: math.MaxUint64, Through: math.MaxUint64, Received: math.MaxUint64,
			FirstHole: math.MaxUint64, FramesBehind: math.MaxUint64, BytesBehind: math.MaxInt64, State: delivery.StateUnavailable, Causes: []delivery.Cause{delivery.CauseCheckpointBlocked}})
		r := StreamRetention{Stream: s, RetentionObservation: RetentionObservation{Passes: math.MaxUint64, Trims: math.MaxInt, Through: math.MaxUint64, Err: long,
			Undischarged: []record.Launch{{Node: id(2)}, {Node: id(3)}}}}
		for range 9 {
			r.Blocked = append(r.Blocked, retention.Reason{Category: retention.CategoryTransaction, Detail: long.Error()})
		}
		streams = append(streams, r)
	}
	lag := boundedLag(o)
	x := cutText(long.Error())
	lag.Retention = &admin.Retention{Refused: []string{noLeaseHolder, x, x, x}, CheckpointsBlocked: math.MaxInt}
	lag.Retention.Streams, lag.Retention.Omitted = boundedStreams(streams)
	lag.Ledger = &admin.Ledger{State: x, IDs: math.MaxInt, Objects: math.MaxInt, Limit: math.MaxInt}
	lag.Retirement = largestRetirement(t, long)
	size := func() int {
		raw, err := json.Marshal(admin.Response{Version: 1, ReplicationLag: &lag})
		if err != nil {
			t.Fatal(err)
		}
		return len(raw) + 1
	}
	before := size()
	for range adminRefusedCopies {
		lag.Copies = append(lag.Copies, admin.RefusedCopy{StreamOrigin: id(1).String(), StreamJournal: id(2).String(), Reason: x, Through: math.MaxUint64 - 1,
			Confirmed: math.MaxUint64, CutFrame: true, Needs: lossNeeds(math.MaxUint64-1, math.MaxUint64)})
	}
	lag.CopiesOmitted = math.MaxInt
	t.Log(fmt.Sprintf("%d bytes without the refused copies, %d with them, the bound is %d", before, size(), 16<<10))
	if size() > 16<<10 {
		t.Error("the largest reply does not fit any more")
	}
}
