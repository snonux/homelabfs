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

// Check A's gated READ against the exact selection on C's own disk.
func orderedReadBytes(t *testing.T, e *evidenceCluster, file fsapi.ObjectID, cut record.SelectedRef, want []byte) {
	t.Helper()
	a, id := e.serves[0], e.serves[2].node.Identity()
	r := a.node.Replication()
	h := record.ControlHeader{Authority: cut.Slot.Authority, Closure: e.auth.Closure,
		Sender: record.Launch{Node: id.Node, Incarnation: id.Incarnation}, Receiver: e.auth.Sequencer}
	e.await("A admits C", func() bool {
		session, ok := r.SessionWith(id.Node)
		h.Session = session
		return ok && r.Admit(h) == nil
	})
	q := record.ReadRequest{Kind: 4, Read: uuidN(byte(215 + cut.Slot.Serial)), View: a.roles.PermissionView,
		Volume: file.Home, Object: file, Length: uint32(len(want) + 1), AtLeast: &cut}
	reply, err := r.Reads().Serve(t.Context(), record.NormalControl{Header: h, Payload: q})
	got, ok := reply.Payload.(record.ReadReply)
	if err != nil || !ok || got.Cut != cut || got.Code != 0 || !got.EOF || !bytes.Equal(got.Data, want) {
		t.Fatalf("READ at %d: code %d, EOF %t, %d bytes: %v", cut.Slot.Serial, got.Code, got.EOF, len(got.Data), err)
	}
}

func orderedWriteCut(t *testing.T, e *evidenceCluster, o serveOptions, stream record.OriginStream, frames int, serial uint64) record.SelectedRef {
	t.Helper()
	scan, err := recovery.ScanStream(t.Context(), e.serves[2].journal, stream, o.journals)
	if err != nil || len(scan.Frames) != frames {
		t.Fatalf("C frames %d: %v", len(scan.Frames), err)
	}
	result, ok := scan.Frames[frames-1].Record.Payload.(record.NormalResult)
	if !ok || result.Selected.Slot.Serial != serial || result.Value.Code != uint16(fsapi.OK) {
		t.Fatalf("C result at %d: %+v", serial, result)
	}
	return result.Selected
}

func orderedMutation(t *testing.T, e *evidenceCluster, intent record.Intent) {
	t.Helper()
	_, st := sendDeliveredIntent(t, e, 2, intent)
	if st.State != origin.Replied || st.NoEffect || st.Grant == nil {
		t.Fatalf("C operation %d: %+v", intent.Kind, st)
	}
}

// One real origin stream before restart, a different one after. A stays up.
// Both WRITEs arrive without a local handle or a mounted Client.
func TestOrderedPublishedWrite(t *testing.T) {
	s, m, o, a := coordinatedMembers(t, true)
	e := &evidenceCluster{snapshotCluster: &snapshotCluster{serveCluster: s, auth: a}, patience: 20 * time.Second}
	b, _, err := s.serves[0].roles.Committed.(normalnode.EmptyBaseline).BaselineFor(t.Context(), a)
	if err != nil {
		t.Fatal(err)
	}
	root := b.Image.Root
	file := fsapi.ObjectID{Home: root.Home, Allocation: uuidN(164)}
	create := record.Create{Parent: root, Name: "data", Object: file, Exclusive: true, RequestedMode: 0600}
	orderedMutation(t, e, record.Intent{Kind: 1, Arguments: create})
	want := bytes.Repeat([]byte{0, 7, 9, 0}, 1250)
	orderedMutation(t, e, record.Intent{Kind: 8, Arguments: record.Write{Object: file, Data: bytes.Clone(want)}})
	before := orderedWriteCut(t, e, o, e.streamOf(2), 6, 2)
	orderedReadBytes(t, e, file, before, want)
	_, o, _, old := stopOrderedOrigin(t, e, m, o)
	o.orderedPublished = true
	s.startOne(2, o)
	s.await("C rejoined", s.allReady)
	if e.streamOf(2) == old || s.serves[2].node.Client() != nil {
		t.Fatal("wanted a new unmounted origin")
	}
	orderedReadBytes(t, e, file, before, want)
	orderedMutation(t, e, record.Intent{Kind: 8, Arguments: record.Write{Object: file, Offset: 4095, Data: []byte("after")}})
	copy(want[4095:], "after")
	after := orderedWriteCut(t, e, o, e.streamOf(2), 3, 3)
	orderedReadBytes(t, e, file, after, want)
}
