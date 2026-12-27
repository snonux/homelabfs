//go:build linux

package daemoncli

import (
	"fmt"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

func orderedPublishedOrigin(t *testing.T) (*serveCluster, serveOptions, record.NormalAuthority, record.OriginStream) {
	t.Helper()
	s, m, o, a := coordinatedMembers(t, true)
	e := &evidenceCluster{snapshotCluster: &snapshotCluster{serveCluster: s, auth: a}, patience: 20 * time.Second}
	for _, srv := range s.serves {
		if srv.node.Client() != nil {
			t.Fatal("ordered origin exposed a client")
		}
	}
	b, _, err := s.serves[2].roles.Committed.(normalnode.EmptyBaseline).BaselineFor(t.Context(), a)
	if err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"one", "two"} {
		obj := fsapi.ObjectID{Home: b.Image.Root.Home, Allocation: uuidN(byte(140 + i))}
		create := record.Create{Parent: b.Image.Root, Name: name, Object: obj, Exclusive: true, RequestedMode: 0600}
		_, st := sendDeliveredIntent(t, e, 2, record.Intent{Kind: 1, Arguments: create})
		if st.State != origin.Replied || st.NoEffect || st.Grant == nil {
			t.Fatalf("C create %s: %+v", name, st)
		}
	}
	return stopOrderedOrigin(t, e, m, o)
}

func stopOrderedOrigin(t *testing.T, e *evidenceCluster, m *coord.Memory, o serveOptions) (*serveCluster, serveOptions, record.NormalAuthority, record.OriginStream) {
	t.Helper()
	s := e.serveCluster
	stream := e.streamOf(2)
	old := s.serves[2].node.Identity()
	s.stopOne(2)
	s.published = true // only A retains published claims on shutdown
	r := s.serves[0].node.Replication()
	s.await("C drained", func() bool { _, ok := r.SessionWith(old.Node); return !ok })
	d := orderedConnection(t, m, coord.Daemon)
	o.grants, o.activations, o.restart = d, d, true
	o.replicaBoot = func() string { return fmt.Sprintf("%032x", 8) }
	return s, o, e.auth, stream
}

// The default ordered exchange still admits only the empty report. Check
// the two real publications reach the inventory refusal without a release.
func TestOrderedRequestsHold(t *testing.T) {
	s, o, a, stream := orderedPublishedOrigin(t)
	s.startOne(2, o)
	srv := s.serves[2]
	st, known := srv.node.Readiness().Status(a.Closure)
	if !known || st.Phase != recovery.Reconciling || st.Reason != "restart-inventory" || st.Readiness().ServingReady {
		t.Fatalf("nonempty status %+v: %s", st, s.logs[2].String())
	}
	scan, err := recovery.ScanStream(t.Context(), srv.journal, stream, o.journals)
	if err != nil || len(scan.Frames) != 6 || scan.Frames[5].Ref.Kind != record.NormalResultKind {
		t.Fatalf("C history changed: %d frames, %v", len(scan.Frames), err)
	}
}

func TestOrderedRequestsScope(t *testing.T) {
	c := newServeCluster(t).configs[0]
	restartKeys(&c)
	c.AllOriginPromises = true
	o := serveOptions{orderedRequests: true, activations: new(orderedPointer), grants: noGrants{}, restartPort: freePort(t), formationDir: freshFormationDir(t)}
	if err := o.checkStart(c); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []func(*serveOptions){
		func(o *serveOptions) { o.formationDir = "" },
		func(o *serveOptions) { o.activations = nil },
		func(o *serveOptions) { o.grants = nil },
		func(o *serveOptions) { o.restart = true },
		func(o *serveOptions) { o.restartPort = 0 },
	} {
		trial := o
		bad(&trial)
		if trial.checkStart(c) == nil {
			t.Fatal("ordered requests outside first formation")
		}
	}
}
