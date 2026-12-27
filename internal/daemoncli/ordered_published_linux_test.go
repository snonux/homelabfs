//go:build linux

package daemoncli

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

func TestOrderedPublishedRejoin(t *testing.T) {
	s, o, a, stream := orderedPublishedOrigin(t)
	r := s.serves[0].node.Replication()
	old, ok := r.Authorizer().Expected(stream.Origin)
	if !ok {
		t.Fatal("A forgot the predecessor")
	}
	o.orderedPublished = true
	s.startOne(2, o)
	srv := s.serves[2]
	st, known := srv.node.Readiness().Status(a.Closure)
	if !known || st.Phase != recovery.Serving || !st.Readiness().ServingReady {
		t.Fatalf("C %+v: %s; A: %s", st, s.logs[2].String(), s.logs[0].String())
	}
	s.await("published origin rejoined", s.allReady)
	next := srv.node.Identity()
	pin, ok := r.Authorizer().Expected(stream.Origin)
	if !ok || pin == old || pin.Incarnation != next.Incarnation || srv.node.Client() != nil {
		t.Fatalf("pin %+v", pin)
	}
	scan, err := recovery.ScanStream(t.Context(), srv.journal, stream, o.journals)
	if err != nil || len(scan.Frames) != 7 {
		t.Fatalf("C %d frames: %v", len(scan.Frames), err)
	}
	f := scan.Frames[6]
	p, ok := f.Record.Payload.(record.LifetimeReport)
	if !ok || p.Successor != pin || p.Old != old || p.VerifiedThrough != 6 || p.Last == nil || *p.Last != scan.Frames[5].Ref || len(p.Results) != 2 {
		t.Fatalf("C report %+v", p)
	}
	e := &evidenceCluster{snapshotCluster: &snapshotCluster{serveCluster: s, auth: a}}
	own, err := recovery.ScanStream(t.Context(), s.serves[0].journal, e.streamOf(0), o.journals)
	if err != nil || len(own.Frames) < 2 {
		t.Fatalf("A %d frames: %v", len(own.Frames), err)
	}
	seal, ok := own.Frames[len(own.Frames)-1].Record.Payload.(record.LifetimeSeal)
	if !ok || seal.State != 2 || seal.Old != old || seal.Successor != pin || seal.Attempt != p.Attempt ||
		seal.Exclusion != p.Exclusion || len(seal.Reports) != 1 || seal.Reports[0] != f.Ref || len(seal.Grants) != 2 || len(seal.Retained) != 6 {
		t.Fatalf("A seal %+v", seal)
	}
}
