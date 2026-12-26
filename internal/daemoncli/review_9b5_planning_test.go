package daemoncli

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// The carrier passes the same control to the planner and to Request.
// An edit to the decoded command must leave Exact's input unchanged.
func TestReview9B5PlanOwnership(t *testing.T) {
	volume, view := evidenceFile.Home, uuidN(63)
	plan := normalnode.InternalPlanner(volume, view)
	command := func(kind uint16, args any) fsapi.Command {
		doc := &record.InternalRequest{Version: 1, NamespaceVolume: volume, View: view, Intent: record.Intent{Kind: kind, Arguments: args}}
		q := record.Request{Origin: record.OriginStream{Volume: volume}, Document: record.RequestDocument{Class: 2, Internal: doc}}
		p, err := plan(t.Context(), record.NormalControl{Payload: q})
		if err != nil {
			t.Fatal(err)
		}
		return p.Command
	}
	text := []byte("original")
	link := command(3, record.Symlink{Parent: evidenceRoot, Name: "link", Object: evidenceFile, Text: text})
	link.Data[0] = 'x'
	if string(text) != "original" {
		t.Error("symlink plan changed the wire intent")
	}
	data := []byte("bytes")
	write := command(8, record.Write{Object: evidenceFile, Data: data})
	write.Data[0] = 'x'
	if string(data) != "bytes" {
		t.Error("write plan changed the wire intent")
	}
	mode, uid, gid := uint16(0640), uint32(42), uint32(43)
	attrs := command(10, record.Setattr{Object: evidenceFile, Mask: 7, Mode: &mode, UID: &uid, GID: &gid}).Attributes
	*attrs.Mode, *attrs.UID, *attrs.GID = 0600, 0, 0
	if mode != 0640 || uid != 42 || gid != 43 {
		t.Error("attribute plan changed the wire intent")
	}
}

func TestReview9B5InternalUnion(t *testing.T) {
	volume, view := evidenceFile.Home, uuidN(63)
	plan := normalnode.InternalPlanner(volume, view)
	d := record.InternalRequest{Version: 1, NamespaceVolume: volume, View: view, Intent: record.Intent{Kind: 9, Arguments: record.Truncate{Object: evidenceFile, Size: 9}}}
	q := record.Request{Origin: record.OriginStream{Volume: volume}}
	for _, doc := range []record.RequestDocument{
		{Class: 2}, {Class: 2, Internal: &d, Original: &record.OriginalRequest{}}, {Class: 3, Internal: &d},
	} {
		q.Document = doc
		if _, err := plan(t.Context(), record.NormalControl{Payload: q}); !errors.Is(err, fsapi.Unsupported) {
			t.Fatalf("union %+v: %v", doc, err)
		}
	}
	q.Document = record.RequestDocument{Class: 2, Internal: &d}
	d.Intent.SelectedMetadata = []record.ObjectEdit{{}}
	if _, err := plan(t.Context(), record.NormalControl{Payload: q}); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("origin selected metadata: %v", err)
	}
	d.Intent.SelectedMetadata = nil
	d.View = fsapi.UUID{}
	if _, err := normalnode.InternalPlanner(volume, d.View)(t.Context(), record.NormalControl{Payload: q}); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("missing view: %v", err)
	}
}

func TestReview9B5ExactSymlink(t *testing.T) {
	var planner atomic.Pointer[normalnode.Planner]
	e := deliveredWithPlanner(t, func(ctx context.Context, c record.NormalControl) (normalnode.Planning, error) {
		plan := planner.Load()
		if plan == nil {
			return normalnode.Planning{}, normalnode.ErrNotReady
		}
		p, err := (*plan)(ctx, c)
		if err == nil && p.Command.Operation == fsapi.SymlinkOp {
			p.Command.Data[0] = 'x'
		}
		return p, err
	})
	volume := e.auth.Volumes[0].Volume
	plan := normalnode.InternalPlanner(volume, e.serves[0].roles.PermissionView)
	planner.Store(&plan)
	object := fsapi.ObjectID{Home: volume, Allocation: uuidN(72)}
	intent := record.Intent{Kind: 3, Arguments: record.Symlink{Parent: evidenceRoot, Name: "proof", Object: object, Text: []byte("target")}}
	op, st := sendDeliveredIntent(t, e, 2, intent)
	if st.Grant != nil || st.Denied == nil || st.Denied.Code != uint16(fsapi.Unavailable) {
		t.Fatalf("changed symlink got %+v", st)
	}
	e.await("C observed the matching refusal", func() bool {
		e.mu.Lock()
		defer e.mu.Unlock()
		r, ok := e.replies[op]
		return ok && r.Operation == op && r.Code == st.Denied.Code && r.State == st.Denied.State
	})
}

func TestReview9B5DefaultRoles(t *testing.T) {
	e := deliveredCluster(t)
	for i, s := range e.serves {
		if s.roles.ExactRequests || s.node.Client() != nil {
			t.Fatalf("default delivered node %d started exact or client mode", i)
		}
	}
}
