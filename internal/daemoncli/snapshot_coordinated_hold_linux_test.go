//go:build linux

package daemoncli

import (
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

func checkHeldDenial(t *testing.T, op record.UUID, status origin.Status) {
	t.Helper()
	const busy = 6 // REQUEST_REPLY BUSY
	if status.Denied == nil || status.Denied.Operation != op || status.Denied.State != busy || status.Denied.Code != 0 ||
		status.Grant != nil || status.Result != nil || status.Withdrawn {
		t.Fatalf("wanted final BUSY for %v, got %+v", op, status)
	}
}

func writesDuringHold(t *testing.T, e *evidenceCluster, file fsapi.ObjectID, set *evidenceSet) {
	t.Helper()
	ops := make(map[int]record.UUID)
	for _, i := range []int{1, 2} {
		write := record.Write{Object: file, Offset: 4095, Data: []byte{byte(i), 1}}
		op, st := sendDeliveredIntent(t, e, i, record.Intent{Kind: 8, Arguments: write})
		checkHeldDenial(t, op, st)
		ops[i] = op
	}
	e.awaitPhase(set.id, "HELD")
	for _, entry := range e.allow.Entries {
		if _, err := e.ack(set.id, entry); err != nil {
			t.Fatal(err)
		}
	}
	if st := e.awaitPhase(set.id, "RELEASED"); st.Outcome == nil || *st.Outcome != "CAPTURED" || !st.Pinned {
		t.Fatalf("capture %+v", st)
	}
	e.awaitAdmission(0)
	for i, op := range ops {
		o, err := e.serves[i].node.Replication().Origin()
		if err != nil {
			t.Fatal(err)
		}
		st, ok := o.Status(op)
		if !ok {
			t.Fatalf("node %d forgot a denial", i)
		}
		checkHeldDenial(t, op, st)
	}
}

// B and C both submit while the snapshot is held. Neither operation
// may consume a slot or enter either image after the gate reopens.
func TestCoordinatedHoldDeniesWrites(t *testing.T) {
	e, reader := coordinatedCapture(t)
	b, _, err := e.serves[0].roles.Committed.(normalnode.EmptyBaseline).BaselineFor(t.Context(), e.auth)
	if err != nil {
		t.Fatal(err)
	}
	file := fsapi.ObjectID{Home: b.Image.Root.Home, Allocation: uuidN(137)}
	create := record.Create{Parent: b.Image.Root, Name: "staged", Object: file, Exclusive: true, RequestedMode: 0600}
	captureMutation(t, e, 1, record.Intent{Kind: 1, Arguments: create})
	data := []byte("before")
	captureMutation(t, e, 2, record.Intent{Kind: 8, Arguments: record.Write{Object: file, Data: data}})
	for _, i := range []int{1, 2} {
		deliveredEnd(t, e, i)
	}
	set := e.set(0x74)
	e.hold(set.id, e.auth)
	writesDuringHold(t, e, file, set)
	first, raw, err := closurestore.ReadCurrent(t.Context(), e.serves[0].journal, e.auth.Cluster, e.auth.Closure)
	if err != nil || first.Cut.Slot.Serial != 2 || first.Predecessor != nil {
		t.Fatalf("held cut %+v: %v", first.Cut, err)
	}
	digest, err := record.ClosureCheckpointDigest(first)
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range []int{0, 1} {
		if cut := set.records(i).cut.Checkpoint; cut == nil || *cut != digest {
			t.Fatalf("holder %d recorded a different cut", i)
		}
	}
	captureMutation(t, e, 2, record.Intent{Kind: 8, Arguments: record.Write{Object: file, Offset: 6, Data: []byte("!")}})
	second, later := captureDelivered(t, e, 0x75)
	if second.Cut.Slot.Serial != 3 || second.Predecessor == nil || *second.Predecessor != digest {
		t.Fatalf("after release %+v", second.Cut)
	}
	checkCaptureBytes(t, first, raw, file, data)
	checkCaptureBytes(t, second, later, file, []byte("before!"))
	checkOrderedFloors(t, e.serveCluster, reader)
}
