//go:build linux

package daemoncli

import (
	"bytes"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

func orderedPartnerMutation(t *testing.T, e *evidenceCluster, intent record.Intent) {
	t.Helper()
	_, st := sendDeliveredIntent(t, e, 1, intent)
	if st.State != origin.Replied || st.NoEffect || st.Grant == nil {
		t.Fatalf("B operation %d: %+v", intent.Kind, st)
	}
}

func orderedPartnerCut(t *testing.T, e *evidenceCluster, o serveOptions) record.SelectedRef {
	t.Helper()
	scan, err := recovery.ScanStream(t.Context(), e.serves[1].journal, e.streamOf(1), o.journals)
	if err != nil || len(scan.Frames) != 6 {
		t.Fatalf("B frames %d: %v", len(scan.Frames), err)
	}
	result, ok := scan.Frames[5].Record.Payload.(record.NormalResult)
	if !ok || result.Selected.Slot.Serial != 3 || result.Value.Code != uint16(fsapi.OK) {
		t.Fatalf("B result %+v", result)
	}
	return result.Selected
}

// B created the file and overwrote part of C's write. After restarting,
// C must see B's later selection even with its own earlier minimum.
func TestOrderedPartnerPublications(t *testing.T) {
	s, m, o, a := coordinatedMembers(t, true)
	e := &evidenceCluster{snapshotCluster: &snapshotCluster{serveCluster: s, auth: a}, patience: 20 * time.Second}
	b, _, err := s.serves[0].roles.Committed.(normalnode.EmptyBaseline).BaselineFor(t.Context(), a)
	if err != nil {
		t.Fatal(err)
	}
	file := fsapi.ObjectID{Home: b.Image.Root.Home, Allocation: uuidN(141)}
	create := record.Create{Parent: b.Image.Root, Name: "shared", Object: file, Exclusive: true, RequestedMode: 0600}
	orderedPartnerMutation(t, e, record.Intent{Kind: 1, Arguments: create})
	data := bytes.Repeat([]byte{0, 4, 0, 7}, 1250)
	orderedMutation(t, e, record.Intent{Kind: 8, Arguments: record.Write{Object: file, Data: bytes.Clone(data)}})
	floor := orderedWriteCut(t, e, o, e.streamOf(2), 3, 2)
	orderedPartnerMutation(t, e, record.Intent{Kind: 8, Arguments: record.Write{Object: file, Offset: 4095, Data: []byte("shared")}})
	copy(data[4095:], "shared")
	cut := orderedPartnerCut(t, e, o)
	id := s.serves[2].node.Identity()
	old := record.Launch{Node: id.Node, Incarnation: id.Incarnation}
	_, o, _, _ = stopOrderedOrigin(t, e, m, o)
	ch := make(chan record.NormalControl, 2)
	o.orderedPublished, o.orderedReadReplies = true, ch
	s.startOne(2, o)
	st, ok := s.serves[2].node.Readiness().Status(a.Closure)
	if !ok || st.Phase != recovery.Serving || !st.Readiness().ServingReady {
		t.Fatalf("C %+v: %s, A: %s", st, s.logs[2].String(), s.logs[0].String())
	}
	s.await("C back with B still bound", s.allReady)
	readOverOrderedSession(t, e, ch, old, floor, cut, data)
	orderedMutation(t, e, record.Intent{Kind: 8, Arguments: record.Write{Object: file, Offset: 1, Data: []byte("after")}})
	copy(data[1:], "after")
	next := orderedWriteCut(t, e, o, e.streamOf(2), 3, 4)
	readOverOrderedSession(t, e, ch, old, floor, next, data)
	r := s.serves[0].node.Replication()
	if got, known := r.Authorizer().Expected(a.OwnerPartner.Node); !known || got != a.OwnerPartner || r.OwnerOriginReady() != nil {
		t.Fatalf("B changed after C rejoined: %+v", got)
	}
}
