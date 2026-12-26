package daemoncli

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

// The authority arrives after serveOptions.assemble. Publish A's exact
// volume and view to its carrier only once all three nodes are READY.
func internalRequestCluster(t *testing.T) *evidenceCluster {
	t.Helper()
	var installed atomic.Pointer[normalnode.Planner]
	e := deliveredWithPlanner(t, func(ctx context.Context, c record.NormalControl) (normalnode.Planning, error) {
		plan := installed.Load()
		if plan == nil {
			return normalnode.Planning{}, normalnode.ErrNotReady
		}
		p, err := (*plan)(ctx, c)
		// Alter a scalar and the contents of a slice on separate plans.
		// Both must differ from the original wire intent at the sequencer.
		if err == nil && p.Command.Operation == fsapi.Truncate && p.Command.Size == 4001 {
			p.Command.Size++
		}
		if err == nil && p.Command.Operation == fsapi.SymlinkOp && p.Command.Name == "changed-link" {
			p.Command.Data[0] ^= 1
		}
		return p, err
	})
	for i, s := range e.serves {
		if s.node.Client() != nil {
			t.Fatalf("client started at node %d", i)
		}
	}
	plan := normalnode.InternalPlanner(e.auth.Volumes[0].Volume, e.serves[0].roles.PermissionView)
	installed.Store(&plan)
	return e
}

// Send only the document. No command, allocation or credentials come from
// the fixture's table of plans.
func sendDeliveredIntent(t *testing.T, e *evidenceCluster, node int, intent record.Intent) (record.UUID, origin.Status) {
	t.Helper()
	o, err := e.serves[node].node.Replication().Origin()
	if err != nil {
		t.Fatal(err)
	}
	op, err := freshID()
	if err != nil {
		t.Fatal(err)
	}
	stream := e.streamOf(node)
	session := fsapi.SessionID{Principal: fsapi.Principal{Realm: uuidN(0x95), Subject: "test"}, Anchor: stream.Volume, Nonce: op}
	doc := record.InternalRequest{Version: 1, NamespaceVolume: stream.Volume, View: e.serves[0].roles.PermissionView,
		ID: record.RequestID{Session: session, Number: 1}, Intent: intent}
	q := record.Request{Operation: op, Origin: stream, Document: record.RequestDocument{Class: 2, Internal: &doc}}
	ctx, cancel := context.WithTimeout(t.Context(), e.patience)
	defer cancel()
	if _, err := o.Submit(ctx, q); err != nil {
		t.Fatal(err)
	}
	st, err := o.Wait(ctx, op)
	if err != nil {
		t.Fatalf("node %d: %v, A's carrier: %v", node, err, e.serves[0].node.Carrier().LastError())
	}
	return op, st
}

func requireChangedPlanDenied(t *testing.T, e *evidenceCluster, node int, intent record.Intent) {
	t.Helper()
	op, denied := sendDeliveredIntent(t, e, node, intent)
	if denied.Grant != nil || denied.Denied == nil || denied.Denied.Code != uint16(fsapi.Unavailable) {
		t.Fatalf("changed plan: %+v", denied)
	}
	e.await("observer saw the denial", func() bool {
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.replies[op].Code == uint16(fsapi.Unavailable)
	})
}

func TestDeliveredBarrierInternalRequests(t *testing.T) {
	e := internalRequestCluster(t)
	truncate := func(size uint64) record.Intent {
		return record.Intent{Kind: 9, Arguments: record.Truncate{Object: evidenceFile, Size: size}}
	}
	link := func(name, text string, id byte) record.Intent {
		object := fsapi.ObjectID{Home: e.auth.Volumes[0].Volume, Allocation: uuidN(id)}
		return record.Intent{Kind: 3, Arguments: record.Symlink{Parent: evidenceRoot, Name: name, Object: object, Text: []byte(text)}}
	}
	requireChangedPlanDenied(t, e, 1, truncate(4001))
	requireChangedPlanDenied(t, e, 2, link("changed-link", "unchanged request", 0xa3))
	for _, step := range []struct {
		node   int
		intent record.Intent
	}{
		{1, link("from-b", "B's bytes", 0xa1)}, {2, truncate(3000)},
		{2, link("from-c", "C's bytes", 0xa2)}, {1, truncate(101)},
	} {
		if _, st := sendDeliveredIntent(t, e, step.node, step.intent); st.State != origin.Replied || st.NoEffect {
			t.Fatalf("node %d, kind %d: %+v", step.node, step.intent.Kind, st)
		}
	}
	m, raw := captureDelivered(t, e, 0x6b)
	if m.Cut.Slot.Serial != 4 {
		t.Fatalf("wanted four grants, cut at %d", m.Cut.Slot.Serial)
	}
	e.set(0x6b).compareBaseline(m, raw, map[string]string{"from-b": "B's bytes", "from-c": "C's bytes"}, 101)
}

func TestDeliveredInternalPlannerScope(t *testing.T) {
	volume, view := evidenceFile.Home, uuidN(0x93)
	plan := normalnode.InternalPlanner(volume, view)
	good := func() record.Request {
		doc := record.InternalRequest{Version: 1, NamespaceVolume: volume, View: view,
			Intent: record.Intent{Kind: 9, Arguments: record.Truncate{Object: evidenceFile, Size: 17}}}
		return record.Request{Origin: record.OriginStream{Volume: volume}, Document: record.RequestDocument{Class: 2, Internal: &doc},
			Credentials: record.Credentials{UID: 3, GID: 4, Groups: []uint32{5, 6}}}
	}
	q := good()
	p, err := plan(t.Context(), record.NormalControl{Payload: q})
	q.Credentials.Groups[0]++
	if err != nil || p.Command.Mount != volume || p.Command.Operation != fsapi.Truncate || p.Command.Size != 17 ||
		p.Command.Object != evidenceFile || p.Cred.UID != 3 || p.Cred.GID != 4 || !slices.Equal(p.Cred.Groups, []uint32{5, 6}) {
		t.Fatalf("decoded plan: %+v %v", p, err)
	}
	for name, edit := range map[string]func(*record.Request){
		"view":          func(q *record.Request) { q.Document.Internal.View = volume },
		"volume":        func(q *record.Request) { q.Document.Internal.NamespaceVolume = view },
		"origin volume": func(q *record.Request) { q.Origin.Volume = view },
		"class":         func(q *record.Request) { q.Document.Class = 1 },
	} {
		q := good()
		edit(&q)
		want := fsapi.Invalid
		if name == "class" {
			want = fsapi.Unsupported
		}
		if _, err := plan(t.Context(), record.NormalControl{Payload: q}); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", name, err, want)
		}
	}
}
