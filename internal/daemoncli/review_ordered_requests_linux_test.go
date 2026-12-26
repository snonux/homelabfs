//go:build linux

package daemoncli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Inspect the configuration passed to normalnode.Start. Ordinary ordered
// formation and the fixture differ only in the private request option.
func TestReview9d5OrderedRequestsWiring(t *testing.T) {
	c := newServeCluster(t).configs[0]
	reviewFirstConfig(&c)
	reg, err := cluster.Load(t.Context(), cluster.JSONFile{Path: c.AllOriginCluster})
	if err != nil {
		t.Fatal(err)
	}
	for _, enabled := range []bool{false, true} {
		o := reviewFirstOptions(t)
		if o.orderedRequests {
			t.Fatal("requests enabled by default")
		}
		o.orderedRequests = enabled
		if err := o.checkStart(c); err != nil {
			t.Fatal(err)
		}
		roles, err := serveRoles(nil)
		if err != nil {
			t.Fatal(err)
		}
		srv := &replicationServe{opts: o, roles: roles, registry: reg}
		r := srv.replication(c)
		base, ok := roles.Committed.(normalnode.EmptyBaseline)
		if !ok || !r.OrderedReplica || r.Client != nil || r.PlanSnapshotRequests || base.Shared != enabled ||
			roles.ExactRequests != enabled || (r.Carrier.Planner != nil) != enabled {
			t.Fatalf("unexpected ordered wiring with requests=%t", enabled)
		}
		if enabled {
			reviewOrderedPlanner(t, r.Carrier.Planner, roles.PermissionView)
		}
	}
}

func reviewOrderedPlanner(t *testing.T, planner normalnode.Planner, view record.UUID) {
	t.Helper()
	v := uuidN(7)
	var q record.Request
	q.Origin.Volume = v
	link := record.Symlink{Name: "edge", Object: record.ObjectID{Home: v, Allocation: uuidN(27)}, Text: []byte("target")}
	doc := record.InternalRequest{Version: 1, NamespaceVolume: v, View: view, Intent: record.Intent{Kind: 3, Arguments: link}}
	q.Document = record.RequestDocument{Class: 2, Internal: &doc}
	plan := func() (normalnode.Planning, error) {
		return planner(t.Context(), record.NormalControl{Payload: q})
	}
	p, err := plan()
	if err != nil || p.Allocation != link.Object || p.Command.Mount != v || p.Command.Operation != fsapi.SymlinkOp {
		t.Fatalf("class 2 symlink: %+v %v", p, err)
	}
	q.Document.Class = 1
	if _, err := plan(); !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("class 1: %v", err)
	}
	q.Document.Class = 2
	doc.View[0] ^= 1
	if _, err := plan(); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("other view: %v", err)
	}
	doc.View = view
	doc.NamespaceVolume, q.Origin.Volume = uuidN(8), uuidN(8)
	if _, err := plan(); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("another volume in both fields: %v", err)
	}
}

// Inspect the actual class 2 grants enclosed in C's journal. Both names
// must have reached a commit and a successful result for that exact slot.
func reviewOrderedGrants(t *testing.T, scan recovery.Scan, old record.Launch, view record.UUID) {
	t.Helper()
	if scan.Inspection.Torn != nil || len(scan.Frames) != 6 {
		t.Fatalf("expected two complete operations, got %+v", scan.Inspection)
	}
	for i, name := range []string{"one", "two"} {
		part := scan.Frames[3*i : 3*i+3]
		fragment, ok := part[0].Record.Payload.(record.OriginFragment)
		if !ok {
			t.Fatal("missing fragment")
		}
		frame, err := record.DecodeNormal(fragment.GrantBytes)
		if err != nil {
			t.Fatal(err)
		}
		g, ok := frame.Payload.(record.NormalGrant)
		doc := g.Document.Internal
		if !ok || g.Origin != scan.Stream || g.OriginLaunch != old || g.Slot.Serial != uint64(i+1) ||
			g.Document.Class != 2 || doc == nil || doc.View != view || doc.NamespaceVolume != scan.Stream.Volume {
			t.Fatalf("wrong grant for %s", name)
		}
		create, ok := doc.Intent.Arguments.(record.Create)
		if !ok || create.Name != name || create.Object.Allocation != uuidN(byte(140+i)) || g.Mutation.Intent.Arguments != create {
			t.Fatalf("different create for %s", name)
		}
		ref, err := record.NormalReference(fragment.GrantBytes)
		choice, chosen := part[1].Record.Payload.(record.OriginChoice)
		result, done := part[2].Record.Payload.(record.NormalResult)
		if err != nil || !chosen || !done || choice.Choice != 1 || choice.Grant != ref || choice.Slot != g.Slot ||
			result.Grant != ref || result.Selected.Slot != g.Slot || result.Value.Code != uint16(fsapi.OK) {
			t.Fatalf("incomplete or different outcome for %s: %v", name, err)
		}
	}
}

func TestReview9d5OrderedRequestsHeldJournal(t *testing.T) {
	s, o, a, stream := orderedPublishedOrigin(t)
	r := s.serves[0].node.Replication()
	old, ok := r.Authorizer().Expected(stream.Origin)
	if !ok || o.orderedRequests || !o.restart {
		t.Fatal("missing pin or non-default request path on successor")
	}
	control := s.configs[2].ControlDir
	disk, err := vfs.NewOS(t.Context(), filepath.Join(control, "normal-journal"))
	if err != nil {
		t.Fatal(err)
	}
	before, err := recovery.ScanStream(t.Context(), disk, stream, o.journals)
	if err := errors.Join(err, disk.Close()); err != nil {
		t.Fatal(err)
	}
	reviewOrderedGrants(t, before, old, s.serves[0].roles.PermissionView)
	s.startOne(2, o)
	srv := s.serves[2]
	st, known := srv.node.Readiness().Status(a.Closure)
	if !known || st.Hold != recovery.Waiting || !st.RecoveryReady || st.Readiness().ServingReady ||
		srv.node.Replication().Ready() == nil || srv.node.Client() != nil || srv.roles.ExactRequests {
		t.Fatalf("successor not held: %+v", st)
	}
	pin, known := r.Authorizer().Expected(stream.Origin)
	if _, live := r.SessionWith(stream.Origin); !known || pin != old || live {
		t.Fatal("A changed its pin or opened the ordinary session")
	}
	after, err := recovery.ScanStream(t.Context(), srv.journal, stream, o.journals)
	if err != nil || after.Inspection.Torn != nil || !slices.EqualFunc(before.Frames, after.Frames,
		func(x, y recovery.Frame) bool { return x.Ref == y.Ref }) {
		t.Fatal("old published stream changed", err)
	}
	reviewOrderedIntent(t, control, old.Incarnation, srv.node.Identity().Incarnation, a.Closure)
}

func reviewOrderedIntent(t *testing.T, control string, old, next, closure record.UUID) {
	t.Helper()
	files, err := os.ReadDir(control)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, f := range files {
		if strings.HasPrefix(f.Name(), "restart-install-plan-v1-") {
			t.Fatal("nonempty journal reached an installation plan")
		}
		if !strings.HasPrefix(f.Name(), "restart-reconciling-v1-") {
			continue
		}
		n++
		raw, err := os.ReadFile(filepath.Join(control, f.Name()))
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]string
		if err := json.Unmarshal(raw, &fields); err != nil || fields["reports"] != "1" || fields["closure"] != closure.String() ||
			fields["previous"] != old.String() || fields["successor"] != next.String() || fields["phase"] != recovery.Reconciling.String() {
			t.Fatalf("unexpected report intent %v: %v", fields, err)
		}
	}
	if n != 1 || old == next {
		t.Fatalf("wanted one report intent under a new launch, got %d", n)
	}
}
