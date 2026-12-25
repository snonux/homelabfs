package normalnode

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/retention"
)

// Review of ad5 T1, with the refused copies of 9d5: replication-lag with everything at its
// largest, the etcd watch and the refused copies together. A reply over the bound is an error,
// so the status then says nothing at all.
func TestReviewAd5T1LargestReply(t *testing.T) {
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
	entry, err := json.Marshal(lag.Entries[0])
	if err != nil {
		t.Fatal(err)
	}
	bare := size()
	at := time.Now().UTC().Format(time.RFC3339)
	lag.Etcd = &admin.EtcdWatch{State: "UNREADABLE", Since: at, Checked: at, Authority: "ALLOCATION", AuthoritySince: at, AuthorityRead: at, Named: strings.Repeat("x", 64), Epoch: math.MaxUint64}
	watch := size()
	for range adminRefusedCopies {
		lag.Copies = append(lag.Copies, admin.RefusedCopy{StreamOrigin: id(1).String(), StreamJournal: id(2).String(), Reason: x, Through: math.MaxUint64 - 1,
			Confirmed: math.MaxUint64, CutFrame: true, Needs: lossNeeds(math.MaxUint64-1, math.MaxUint64)})
	}
	lag.CopiesOmitted = math.MaxInt
	t.Logf("%d lag entries of %d bytes: %d bytes without either, %d with the watch, %d with both; the bound is %d", len(lag.Entries), len(entry), bare, watch, size(), 16<<10)
	all := len(lag.Entries) + lag.Omitted
	FitLag(&lag)
	if n := size(); n > 16<<10 || !lag.Fits() {
		t.Errorf("the largest reply does not fit: %d bytes", n)
	}
	if lag.Etcd == nil || len(lag.Copies) == 0 || len(lag.Entries) == 0 || len(lag.Entries)+lag.Omitted != all {
		t.Errorf("the reply lost more than it says: %d copies, %d entries, %d omitted of %d", len(lag.Copies), len(lag.Entries), lag.Omitted, all)
	}
}
