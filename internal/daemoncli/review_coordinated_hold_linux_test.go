//go:build linux

package daemoncli

import (
	"context"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

// After the last ack the original submission still has its final answer.
// Resubmit it to the same origin without forgetting the operation.
func reviewHeldWrite(t *testing.T, e *evidenceCluster, node int, intent record.Intent) func() {
	t.Helper()
	o, err := e.serves[node].node.Replication().Origin()
	if err != nil {
		t.Fatal(err)
	}
	op, stream := uuidN(byte(230+node)), e.streamOf(node)
	session := fsapi.SessionID{Principal: fsapi.Principal{Realm: uuidN(233), Subject: "review"}, Anchor: stream.Volume, Nonce: op}
	doc := record.InternalRequest{Version: 1, NamespaceVolume: stream.Volume, View: e.serves[0].roles.PermissionView,
		ID: record.RequestID{Session: session, Number: 1}, Intent: intent}
	q := record.Request{Operation: op, Origin: stream, Document: record.RequestDocument{Class: 2, Internal: &doc}}
	want := record.RequestReply{Operation: op, State: 6}
	check := func(repeat bool) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), e.patience)
		defer cancel()
		st, err := o.Submit(ctx, q)
		if err == nil && !repeat {
			st, err = o.Wait(ctx, op)
		}
		if err != nil || st.Denied == nil || *st.Denied != want || st.Grant != nil || st.Result != nil || st.Withdrawn {
			t.Fatalf("node %d, repeat %v: wanted final BUSY, got %+v %v", node, repeat, st, err)
		}
	}
	check(false)
	return func() { check(true) }
}

func reviewOneMissingAck(t *testing.T, e *evidenceCluster, file fsapi.ObjectID, write record.Intent) {
	t.Helper()
	set := uuidN(0x78)
	e.hold(set, e.auth)
	entries := e.allow.Entries
	last := entries[len(entries)-1]
	for _, entry := range entries[:len(entries)-1] {
		if _, err := e.ack(set, entry); err != nil {
			t.Fatal(err)
		}
	}
	held := func() {
		t.Helper()
		st := e.awaitPhase(set, "HELD")
		holds := e.serves[0].node.Replication().SnapshotHolds()
		if !slices.Equal(holds, []string{"snapshot-barrier"}) || !st.Pinned || len(st.Waiting) != 1 ||
			st.Waiting[0].Node != last.Node || st.Waiting[0].Dataset != last.Dataset {
			t.Fatalf("want only the last ack missing: %+v, holds %v", st, holds)
		}
	}
	held()
	b := reviewHeldWrite(t, e, 1, write)
	c := reviewHeldWrite(t, e, 2, record.Intent{Kind: 8, Arguments: record.Write{Object: file, Offset: 9, Data: []byte("C")}})
	held()
	if _, err := e.ack(set, last); err != nil {
		t.Fatal(err)
	}
	if st := e.awaitPhase(set, "RELEASED"); st.Outcome == nil || *st.Outcome != "CAPTURED" || !st.Pinned {
		t.Fatalf("release %+v", st)
	}
	e.awaitAdmission(0)
	b()
	c()
}

func TestReviewCoordinatedHoldLastAck(t *testing.T) {
	e, _ := coordinatedCapture(t)
	base, _, err := e.serves[0].roles.Committed.(normalnode.EmptyBaseline).BaselineFor(t.Context(), e.auth)
	if err != nil {
		t.Fatal(err)
	}
	file := fsapi.ObjectID{Home: base.Image.Root.Home, Allocation: uuidN(234)}
	create := record.Create{Parent: base.Image.Root, Name: "staged", Object: file, Exclusive: true, RequestedMode: 0600}
	captureMutation(t, e, 2, record.Intent{Kind: 1, Arguments: create})
	captureMutation(t, e, 1, record.Intent{Kind: 8, Arguments: record.Write{Object: file, Data: []byte("old")}})
	deliveredEnd(t, e, 1)
	deliveredEnd(t, e, 2)
	write := record.Intent{Kind: 8, Arguments: record.Write{Object: file, Offset: 3, Data: []byte("B")}}
	reviewOneMissingAck(t, e, file, write)
	first, raw, err := closurestore.ReadCurrent(t.Context(), e.serves[0].journal, e.auth.Cluster, e.auth.Closure)
	if err != nil || first.Cut.Slot.Serial != 2 || first.IssuedThrough != 2 || len(first.Unresolved) != 0 {
		t.Fatalf("first cut %v, issued through %d: %v", first.Cut, first.IssuedThrough, err)
	}
	checkCaptureBytes(t, first, raw, file, []byte("old"))

	// The same write with a fresh identity must now reach B's next grant.
	_, st := sendDeliveredIntent(t, e, 1, write)
	if st.State != origin.Replied || st.Grant == nil || st.NoEffect {
		t.Fatalf("fresh write on B: %+v", st)
	}
	second, later := captureDelivered(t, e, 0x79)
	if second.Cut.Slot.Serial != 3 || second.IssuedThrough != 3 ||
		len(second.Unresolved) != 0 || len(second.Slots) != 1 || second.Slots[0].Grant != *st.Grant {
		t.Fatalf("unexpected grant after release: %+v, issued through %d", st, second.IssuedThrough)
	}
	checkCaptureBytes(t, second, later, file, []byte("oldB"))
}
