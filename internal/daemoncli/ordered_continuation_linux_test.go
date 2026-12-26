//go:build linux

package daemoncli

import (
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

// Call A's gated read server on the actual C binding. The two original
// names must resolve at the exact pre-restart cut, then at the new cut.
func checkSuccessorLookup(t *testing.T, e *evidenceCluster, old record.Launch, floor record.SelectedRef, serial uint64, root fsapi.ObjectID, names ...string) {
	t.Helper()
	a := e.serves[0]
	r := a.node.Replication()
	id := e.serves[2].node.Identity()
	current := record.Launch{Node: id.Node, Incarnation: id.Incarnation}
	if current.Node != old.Node || current == old {
		t.Fatal("wrong C successor")
	}
	for i, name := range names {
		q := record.ReadRequest{Kind: 1, Read: uuidN(byte(165 + i)), Volume: root.Home, View: a.roles.PermissionView, Object: root, Name: &name, AtLeast: &floor}
		req := record.NormalControl{Header: record.ControlHeader{Authority: floor.Slot.Authority, Closure: e.auth.Closure, Sender: current, Receiver: e.auth.Sequencer}, Payload: q}
		e.await("successor READY", func() bool {
			session, ok := r.SessionWith(id.Node)
			req.Header.Session = session
			return ok && r.Admit(req.Header) == nil
		})
		reply, err := r.Reads().Serve(t.Context(), req)
		got, ok := reply.Payload.(record.ReadReply)
		want := fsapi.ObjectID{Home: root.Home, Allocation: uuidN(byte(140 + i))}
		if err != nil || !ok || got.Code != 0 || got.Cut.Slot.Serial != serial || got.Object == nil || *got.Object != want || serial == floor.Slot.Serial && got.Cut != floor {
			t.Fatalf("lookup %q at %d: %+v %v", name, serial, got, err)
		}
		req.Header.Sender = old
		if _, err := r.Reads().Serve(t.Context(), req); err == nil {
			t.Fatal("predecessor used successor binding")
		}
	}
}

func TestOrderedPublishedContinuation(t *testing.T) {
	s, o, a, stream := orderedPublishedOrigin(t)
	o.orderedPublished = true
	s.startOne(2, o)
	s.await("C rejoined", s.allReady)
	srv := s.serves[2]
	scan, err := recovery.ScanStream(t.Context(), srv.journal, stream, o.journals)
	if err != nil || len(scan.Frames) != 7 {
		t.Fatalf("C frames %d: %v", len(scan.Frames), err)
	}
	last := scan.Frames[5]
	second := last.Record.Payload.(record.NormalResult).Selected
	if second.Slot.Serial != 2 {
		t.Fatal("previous cut")
	}
	b, _, err := s.serves[0].roles.Committed.(normalnode.EmptyBaseline).BaselineFor(t.Context(), a)
	if err != nil {
		t.Fatal(err)
	}
	root := b.Image.Root
	e := &evidenceCluster{snapshotCluster: &snapshotCluster{serveCluster: s, auth: a}, patience: 20 * time.Second}
	checkSuccessorLookup(t, e, last.Ref.Creator, second, 2, root, "one", "two")
	obj := fsapi.ObjectID{Home: root.Home, Allocation: uuidN(142)}
	create := record.Create{Parent: root, Name: "three", Object: obj, Exclusive: true, RequestedMode: 0600}
	_, st := sendDeliveredIntent(t, e, 2, record.Intent{Kind: 1, Arguments: create})
	if st.State != origin.Replied || st.NoEffect || st.Grant == nil {
		t.Fatalf("C third publication: %+v", st)
	}
	checkSuccessorLookup(t, e, last.Ref.Creator, second, 3, root, "one", "two", "three")
	after, err := recovery.ScanStream(t.Context(), srv.journal, stream, o.journals)
	if err != nil || after.Prefix() != scan.Prefix() || e.streamOf(2) == stream {
		t.Fatalf("old stream after publication: %v", err)
	}
}
