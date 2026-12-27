//go:build linux

package daemoncli

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Capture the original certificate before the successor starts. Its first
// mutation must act on an object that only the previous C created.
func TestReview9d5OrderedContinuation(t *testing.T) {
	s, o, a, stream := orderedPublishedOrigin(t)
	disk, err := vfs.NewOS(t.Context(), filepath.Join(s.configs[2].ControlDir, "normal-journal"))
	if err != nil {
		t.Fatal(err)
	}
	old, err := recovery.ScanStream(t.Context(), disk, stream, o.journals)
	if err := errors.Join(err, disk.Close()); err != nil {
		t.Fatal(err)
	}
	pin, ok := s.serves[0].node.Replication().Authorizer().Expected(stream.Origin)
	if !ok {
		t.Fatal("missing original launch")
	}
	reviewOrderedGrants(t, old, pin, s.serves[0].roles.PermissionView)
	prior := old.Frames[5].Record.Payload.(record.NormalResult).Selected
	o.orderedPublished = true
	s.startOne(2, o)
	s.await("C back on the ordinary session", s.allReady)
	e := &evidenceCluster{snapshotCluster: &snapshotCluster{serveCluster: s, auth: a}, patience: 20 * time.Second}
	file := fsapi.ObjectID{Home: stream.Volume, Allocation: uuidN(141)}
	reviewSuccessorGetattr(t, e, file, prior, 0)
	intent := record.Intent{Kind: 9, Arguments: record.Truncate{Object: file, Size: 73}}
	op, st := sendDeliveredIntent(t, e, 2, intent)
	if st.State != origin.Replied || st.NoEffect || st.Grant == nil {
		t.Fatalf("truncate on the prior object: %+v", st)
	}
	cut := reviewSuccessorSelection(t, e, prior, op, *st.Grant)
	reviewSuccessorGetattr(t, e, file, cut, 73)
	after, err := recovery.ScanStream(t.Context(), s.serves[2].journal, stream, o.journals)
	if err != nil || len(after.Frames) != 7 || after.Inspection.Torn != nil ||
		!slices.EqualFunc(old.Frames, after.Frames[:6], func(x, y recovery.Frame) bool { return x.Ref == y.Ref }) {
		t.Fatalf("old history changed: %v", err)
	}
}

// Cross-check the selected reference C recorded against the exact choice
// and certificate on either side of the session.
func reviewSuccessorSelection(t *testing.T, e *evidenceCluster, prior record.SelectedRef, op record.UUID, grant record.NormalRef) record.SelectedRef {
	t.Helper()
	c, a := e.serves[2], e.serves[0]
	fresh, err := recovery.ScanStream(t.Context(), c.journal, e.streamOf(2), c.opts.journals)
	if err != nil || fresh.Inspection.Torn != nil || len(fresh.Frames) != 3 {
		t.Fatalf("new C journal: %d frames %v", len(fresh.Frames), err)
	}
	id := c.node.Identity()
	next := record.Launch{Node: id.Node, Incarnation: id.Incarnation}
	for _, f := range fresh.Frames {
		if f.Ref.Creator != next || f.Record.Operation != op {
			t.Fatal("wrong launch or operation in C's journal")
		}
	}
	result, ok := fresh.Frames[2].Record.Payload.(record.NormalResult)
	if !ok || result.Grant != grant || result.Selected.Slot.Serial != 3 || result.Value.Code != uint16(fsapi.OK) {
		t.Fatal("wrong third result")
	}
	ledger, err := recovery.ScanStream(t.Context(), a.journal, e.streamOf(0), a.opts.journals)
	if err != nil || ledger.Inspection.Torn != nil {
		t.Fatalf("A journal: %v", err)
	}
	var published, granted, sealed bool
	for _, f := range ledger.Frames {
		switch p := f.Record.Payload.(type) {
		case record.LifetimeSeal:
			sealed = p.Successor == next && p.IssuedThrough == prior.Slot.Serial
		case record.NormalGrant:
			if f.Ref == grant {
				granted = sealed && p.OriginLaunch == next && p.Origin == fresh.Stream &&
					p.Predecessor != nil && *p.Predecessor == prior && p.Operation == op
			}
		case record.SlotSelection:
			if f.Ref == result.Selected.Certificate {
				published = granted && p.Slot == result.Selected.Slot && p.Grant == grant && p.Choice == fresh.Frames[1].Ref &&
					p.Predecessor != nil && *p.Predecessor == prior
			}
		}
	}
	if !published {
		t.Fatal("A did not link the third certificate to C's old cut and new choice")
	}
	return result.Selected
}

func reviewSuccessorGetattr(t *testing.T, e *evidenceCluster, file fsapi.ObjectID, cut record.SelectedRef, size uint64) {
	t.Helper()
	a, id := e.serves[0], e.serves[2].node.Identity()
	r := a.node.Replication()
	h := record.ControlHeader{Authority: cut.Slot.Authority, Closure: e.auth.Closure,
		Sender: record.Launch{Node: id.Node, Incarnation: id.Incarnation}, Receiver: e.auth.Sequencer}
	e.await("A admits the successor", func() bool {
		session, ok := r.SessionWith(id.Node)
		h.Session = session
		return ok && r.Admit(h) == nil
	})
	q := record.ReadRequest{Kind: 2, Read: uuidN(byte(190 + cut.Slot.Serial)), View: a.roles.PermissionView,
		Volume: file.Home, Object: file, AtLeast: &cut}
	reply, err := r.Reads().Serve(t.Context(), record.NormalControl{Header: h, Payload: q})
	got, ok := reply.Payload.(record.ReadReply)
	if err != nil || !ok || got.Cut != cut || got.Code != 0 || got.Attr == nil || got.Attr.Size != size {
		t.Fatalf("GETATTR at %d: %+v %v", cut.Slot.Serial, got, err)
	}
	cut.Certificate.SHA256[0] ^= 1
	other := record.NormalControl{Header: h, Payload: q}
	if _, err := record.EncodeControl(other); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reads().Serve(t.Context(), other); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("different certificate at the same serial: %v", err)
	}
}
