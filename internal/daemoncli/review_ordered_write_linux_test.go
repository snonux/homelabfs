//go:build linux

package daemoncli

import (
	"bytes"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

// The successor has neither a planner nor a handle from its predecessor.
// Check the first sparse write against both journals and A's committed view.
func TestReviewOrderedWriteSuccessor(t *testing.T) {
	s, o, a, old := orderedPublishedOrigin(t)
	o.orderedPublished = true
	s.startOne(2, o)
	s.await("C admitted", s.allReady)
	e := &evidenceCluster{snapshotCluster: &snapshotCluster{serveCluster: s, auth: a}, patience: 20 * time.Second}
	for i, srv := range s.serves {
		if srv.node.Client() != nil || (srv.roles.OrderedRequestSpace != nil) != (i != 2) {
			t.Fatalf("unexpected client or ordered planner on %d", i)
		}
	}
	scan, err := recovery.ScanStream(t.Context(), s.serves[2].journal, old, o.journals)
	if err != nil || len(scan.Frames) != 7 || old == e.streamOf(2) {
		t.Fatalf("missing prior report or new stream: %v", err)
	}
	prior := scan.Frames[5].Record.Payload.(record.NormalResult).Selected
	file := fsapi.ObjectID{Home: old.Volume, Allocation: uuidN(140)}
	data := []byte{1, 0, 3, 0, 5}
	write := record.Write{Object: file, Offset: 29, Data: bytes.Clone(data)}
	op, st := sendDeliveredIntent(t, e, 2, record.Intent{Kind: 8, Arguments: write})
	if st.State != origin.Replied || st.NoEffect || st.Grant == nil {
		t.Fatalf("sparse write failed: %+v", st)
	}
	cut := reviewSuccessorSelection(t, e, prior, op, *st.Grant)
	reviewOrderedWriteGrant(t, e, *st.Grant, file, data)
	orderedReadBytes(t, e, file, cut, append(make([]byte, 29), data...))
}

func reviewOrderedWriteGrant(t *testing.T, e *evidenceCluster, ref record.NormalRef, file fsapi.ObjectID, data []byte) {
	t.Helper()
	c := e.serves[2]
	scan, err := recovery.ScanStream(t.Context(), c.journal, e.streamOf(2), c.opts.journals)
	if err != nil || len(scan.Frames) != 3 {
		t.Fatalf("C journal: %v", err)
	}
	fragment := scan.Frames[0].Record.Payload.(record.OriginFragment)
	got, err := record.NormalReference(fragment.GrantBytes)
	if err != nil || got != ref {
		t.Fatalf("wrong grant in C's fragment: %v", err)
	}
	f, err := record.DecodeNormal(fragment.GrantBytes)
	if err != nil {
		t.Fatal(err)
	}
	g := f.Payload.(record.NormalGrant)
	if g.Document.Class != 2 || g.Document.Internal == nil || g.Result.AcceptedBytes != uint64(len(data)) {
		t.Fatal("wanted a class 2 grant accepting exactly the payload length")
	}
	for _, intent := range []record.Intent{g.Document.Internal.Intent, g.Mutation.Intent} {
		w, ok := intent.Arguments.(record.Write)
		if !ok || intent.Kind != 8 || w.Object != file || w.Offset != 29 || !bytes.Equal(w.Data, data) {
			t.Fatal("request and mutation must both carry the original write")
		}
	}
}
