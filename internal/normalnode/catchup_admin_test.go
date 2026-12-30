package normalnode

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/retention"
	"git.buetow.org/homelabfs/internal/vfs"
)

func adminRefusals(t *testing.T, c *CatchUp) []string {
	t.Helper()
	lag, err := c.AdminReplicationLag(t.Context())
	if err != nil || lag.Retention == nil {
		t.Fatalf("lag: %+v %v", lag, err)
	}
	return lag.Retention.Refused
}

// largestRetirement is the status of an A that refuses the copies of a hundred earlier
// launches, and whose last pass failed as well.
func largestRetirement(t *testing.T, long error) *admin.Retirement {
	t.Helper()
	r := newRetireWorld(t, 9973, 3).nodes[roleA].r
	var copies []receiver.RefusedCopy
	for n := range byte(100) {
		copies = append(copies, receiver.RefusedCopy{Stream: record.OriginStream{Origin: id(n + 1)}, Err: long})
	}
	r.retired.through(math.MaxUint64, nil)
	r.retired.refused(long)
	r.retired.read = time.Now()
	out := r.adminRetirement(copies)
	if len(out.Refused) != adminRefusedCopies+1 || out.Omitted != 100-adminRefusedCopies {
		t.Fatalf("%d refused, %d omitted", len(out.Refused), out.Omitted)
	}
	return out
}

// The largest reply fits an admin frame, and what it leaves out is what needs
// no attention.
func TestCatchUpAdminReplyFits(t *testing.T) {
	long := errors.New(strings.Repeat("x", 4096))
	o := DeliveryObservation{Passes: math.MaxUint64, CutPasses: math.MaxUint64, Stopped: long}
	var streams []StreamRetention
	for n := range byte(100) {
		s := record.OriginStream{Origin: id(n + 1), Journal: id(n + 1)}
		l := delivery.Lag{Replica: record.Launch{Node: id(2), Incarnation: id(3)}, Stream: s, OwedTail: math.MaxUint64, Through: math.MaxUint64, Received: math.MaxUint64,
			FirstHole: math.MaxUint64, FramesBehind: math.MaxUint64, BytesBehind: math.MaxInt64, State: delivery.StateCurrent, Causes: []delivery.Cause{delivery.CauseCheckpointBlocked}}
		r := StreamRetention{Stream: s, RetentionObservation: RetentionObservation{Passes: math.MaxUint64, Trims: math.MaxInt, Through: math.MaxUint64,
			Undischarged: []record.Launch{{Node: id(2)}, {Node: id(3)}}}}
		if n >= 95 {
			l.State = delivery.StateUnavailable
			r.Err = long
			for range 9 {
				r.Blocked = append(r.Blocked, retention.Reason{Category: retention.CategoryTransaction, Detail: long.Error()})
			}
		}
		o.Lag, streams = append(o.Lag, l), append(streams, r)
	}
	lag := boundedLag(o)
	lag.Retention = &admin.Retention{Refused: []string{noLeaseHolder, cutText(long.Error()), cutText(long.Error()), cutText(long.Error())}, CheckpointsBlocked: math.MaxInt,
		Archive: adminArchiveRoom(t.Context(), func(context.Context) (vfs.Space, error) { return vfs.Space{}, long }, 0, time.Now())}
	lag.Retention.Archive.Free, lag.Retention.Archive.Total, lag.Retention.Archive.Limit = math.MaxUint64, math.MaxUint64, math.MaxUint64
	lag.AdmissionFull, lag.Retention.Archive.Refused = math.MaxUint64, cutText(long.Error())
	lag.Retention.Streams, lag.Retention.Omitted = boundedStreams(streams)
	lag.Ledger = &admin.Ledger{State: strings.Repeat("x", adminTextBytes), IDs: math.MaxInt, Objects: math.MaxInt, Limit: math.MaxInt}
	lag.Retirement = largestRetirement(t, long)
	at := time.Now().UTC().Format(time.RFC3339)
	lag.Etcd = &admin.EtcdWatch{State: "UNREADABLE", Since: at, Checked: at, Authority: "NOT_INSTALLED", AuthoritySince: at, AuthorityRead: at, Named: strings.Repeat("x", 64), Epoch: math.MaxUint64}
	raw, err := json.Marshal(admin.Response{Version: 1, ReplicationLag: &lag})
	if err != nil || len(raw)+1 > 16<<10 {
		t.Fatalf("a reply of %d bytes: %v", len(raw), err)
	}
	if lag.Omitted != 100-len(lag.Entries) || lag.Retention.Omitted != 100-len(lag.Retention.Streams) {
		t.Fatalf("omitted %d and %d", lag.Omitted, lag.Retention.Omitted)
	}
	for i := range 5 {
		if lag.Entries[i].State != "UNAVAILABLE" || lag.Retention.Streams[i].Error == "" {
			t.Fatalf("entry %d is not one that needs attention", i)
		}
	}
}

// Whatever the texts are and however long each list is, the reply fits, says how many elements
// each list lost, and keeps the first of the copies on which the node does not rest.
func TestAdminReplyFitsWithAnyContent(t *testing.T) {
	for name, text := range map[string]string{"control bytes": "\x01", "no UTF-8": "\xff", "markup": "<", "wide": "\u2028", "plain": "x"} {
		for _, n := range []int{0, 1, 3, 20, 100} {
			x := cutText(strings.Repeat(text, 4096))
			most := func() (out []string) {
				for range n {
					out = append(out, x)
				}
				return out
			}
			lag := admin.ReplicationLag{Stopped: x, Disconnected: most(), Ledger: &admin.Ledger{State: x}, Retention: &admin.Retention{Refused: most()},
				Retirement:   &admin.Retirement{State: x, CopiesRead: x, Refused: most(), LastPass: x, Kept: x},
				Transactions: largestTransactions(strings.Repeat(text, 4096)),
				NotInstalled: &admin.NotInstalled{Reason: HeldGeneration, Error: x, LastError: x, Needs: heldNeeds(HeldGeneration, "")},
				Takeover: &admin.Takeover{Restart: (&restartWait{id: record.TxnID{}}).Error(),
					Stopped: &admin.HeldAlso{Reason: HeldUnanswered, Error: x, Needs: needsOf(HeldUnanswered, "", "A", nil)}}}
			for range n {
				lag.NotInstalled.Also = append(lag.NotInstalled.Also, admin.HeldAlso{Reason: HeldUnanswered, Error: x, Needs: needsOf(HeldUnanswered, "", "A", nil)})
				lag.Takeover.Attempts = append(lag.Takeover.Attempts, admin.TakeoverAttempt{Attempt: x, Unreadable: x, EtcdError: x, Detail: x, Predecessors: []string{x, x, x, x, x}})
				lag.Entries = append(lag.Entries, admin.LagEntry{ReplicaNode: x, StreamOrigin: x, StreamJournal: x, State: x, Causes: []string{x}})
				lag.Retention.Streams = append(lag.Retention.Streams, admin.RetentionStream{StreamOrigin: x, Blocked: []string{x, x}, Undischarged: []string{x, x}, Error: x})
				lag.Copies = append(lag.Copies, admin.RefusedCopy{StreamOrigin: x, StreamJournal: x, Reason: x, Needs: x})
			}
			FitLag(&lag)
			if !lag.Fits() {
				t.Fatalf("%s, %d of each: it does not fit", name, n)
			}
			for list, has := range map[string]int{"entries": len(lag.Entries) + lag.Omitted, "copies": len(lag.Copies) + lag.CopiesOmitted, "disconnected": len(lag.Disconnected) + lag.DisconnectedOmitted,
				"streams": len(lag.Retention.Streams) + lag.Retention.Omitted, "refused": len(lag.Retention.Refused) + lag.Retention.RefusedOmitted, "retirement": len(lag.Retirement.Refused) + lag.Retirement.Omitted,
				"also": len(lag.NotInstalled.Also) + lag.NotInstalled.AlsoOmitted, "attempts": len(lag.Takeover.Attempts) + lag.Takeover.AttemptsOmitted} {
				if has != n {
					t.Errorf("%s, %d of each: %s accounts for %d", name, n, list, has)
				}
			}
			if name == "plain" && n > 0 && len(lag.Copies) == 0 {
				t.Errorf("%d of each: no copy is named", n)
			}
		}
	}
}
