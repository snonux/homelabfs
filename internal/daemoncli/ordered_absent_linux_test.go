//go:build linux

package daemoncli

import (
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// B keeps its old binding but has no part in C's publications. Losing
// B's session must still stop A's own origin for the entire restart.
func TestOrderedSuccessorWithoutPartner(t *testing.T) {
	s, o, a, stream := orderedPublishedOrigin(t)
	r := s.serves[0].node.Replication()
	s.await("owner previously ready", func() bool { return r.OwnerOriginReady() == nil })
	s.stopOne(1)
	s.await("B disconnected", func() bool { _, up := r.SessionWith(a.OwnerPartner.Node); return !up })
	check := func() {
		t.Helper()
		b, ok := r.Authorizer().Expected(a.OwnerPartner.Node)
		if !ok || b != a.OwnerPartner || r.Ready() != nil || r.OwnerOriginReady() == nil {
			t.Fatalf("B binding %+v, A %v owner %v", b, r.Ready(), r.OwnerOriginReady())
		}
	}
	check()
	ch := make(chan record.NormalControl, 2)
	o.orderedPublished, o.orderedReadReplies = true, ch
	s.startOne(2, o)
	c := s.serves[2].node
	st, ok := c.Readiness().Status(a.Closure)
	if !ok || st.Phase != recovery.Serving || !st.Readiness().ServingReady {
		t.Fatalf("C %+v: %s", st, s.logs[2].String())
	}
	s.await("C session ready without B", func() bool { return c.Replication().Ready() == nil })
	check()
	e := &evidenceCluster{snapshotCluster: &snapshotCluster{serveCluster: s, auth: a}, patience: 20 * time.Second}
	scan, err := recovery.ScanStream(t.Context(), s.serves[2].journal, stream, o.journals)
	if err != nil || len(scan.Frames) != 7 {
		t.Fatalf("C frames %d: %v", len(scan.Frames), err)
	}
	last := scan.Frames[5]
	floor := last.Record.Payload.(record.NormalResult).Selected
	readOverOrderedSession(t, e, ch, last.Ref.Creator, floor, floor, nil)
	file := fsapi.ObjectID{Home: stream.Volume, Allocation: uuidN(141)}
	data := []byte("C with A")
	orderedMutation(t, e, record.Intent{Kind: 8, Arguments: record.Write{Object: file, Data: data}})
	cut := orderedWriteCut(t, e, o, e.streamOf(2), 3, 3)
	readOverOrderedSession(t, e, ch, last.Ref.Creator, floor, cut, data)
	check()
}
