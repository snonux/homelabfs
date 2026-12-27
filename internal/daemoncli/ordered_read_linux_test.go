//go:build linux

package daemoncli

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

func readOverOrderedSession(t *testing.T, e *evidenceCluster, ch <-chan record.NormalControl, old record.Launch, floor, want record.SelectedRef, data []byte) {
	t.Helper()
	c := e.serves[2].node
	id := c.Identity()
	current := record.Launch{Node: id.Node, Incarnation: id.Incarnation}
	if current.Node != old.Node || old == current || floor.Slot.Serial != 2 {
		t.Fatal("wanted C's first successor and the second selection")
	}
	to := e.auth.Sequencer
	h := record.ControlHeader{Authority: floor.Slot.Authority, Closure: e.auth.Closure, Sender: current, Receiver: to}
	e.await("C connected to A", func() bool {
		session, ok := c.Replication().SessionWith(to.Node)
		h.Session = session
		return ok && c.Replication().SessionReady(session) && e.serves[0].node.Replication().Admit(h) == nil
	})
	file := fsapi.ObjectID{Home: uuidN(7), Allocation: uuidN(141)}
	q := record.ReadRequest{Kind: 4, Read: uuidN(byte(180 + want.Slot.Serial)), View: e.serves[0].roles.PermissionView,
		Volume: file.Home, Object: file, Length: 8192, AtLeast: &floor}
	request := record.NormalControl{Header: h, Payload: q}
	request.Header.Sender = old
	ctx, cancel := context.WithTimeout(t.Context(), e.patience)
	defer cancel()
	if err := c.Carrier().Control(ctx, to, request); !errors.Is(err, origin.ErrNotSent) {
		t.Fatalf("predecessor on new connection: %v", err)
	}
	request.Header.Sender = current
	if err := c.Carrier().Control(ctx, to, request); err != nil {
		t.Fatal(err)
	}
	select {
	case reply := <-ch:
		if err := record.CheckReadReply(request, reply); err != nil {
			t.Fatal(err)
		}
		got := reply.Payload.(record.ReadReply)
		if got.Code != 0 || got.Cut != want || !got.EOF || !bytes.Equal(got.Data, data) {
			t.Fatalf("READ at %d: code %d, EOF %t, %d bytes", got.Cut.Slot.Serial, got.Code, got.EOF, len(got.Data))
		}
	case <-ctx.Done():
		t.Fatalf("no READ reply: C %v, A %v", c.Carrier().LastError(), e.serves[0].node.Carrier().LastError())
	}
}

// Ask for the same minimum cut twice. After C writes to the predecessor's
// empty file A must send the newer bytes and certificate over the wire.
func TestOrderedSuccessorReadSession(t *testing.T) {
	s, o, a, stream := orderedPublishedOrigin(t)
	ch := make(chan record.NormalControl, 2)
	o.orderedReadReplies = ch
	if o.checkStart(s.configs[2]) == nil {
		t.Fatal("observer admitted on ordinary ordered restart")
	}
	o.orderedPublished = true
	s.startOne(2, o)
	s.await("C rejoined", s.allReady)
	e := &evidenceCluster{snapshotCluster: &snapshotCluster{serveCluster: s, auth: a}, patience: 20 * time.Second}
	scan, err := recovery.ScanStream(t.Context(), s.serves[2].journal, stream, o.journals)
	if err != nil || len(scan.Frames) != 7 {
		t.Fatalf("C frames %d: %v", len(scan.Frames), err)
	}
	last := scan.Frames[5]
	floor := last.Record.Payload.(record.NormalResult).Selected
	readOverOrderedSession(t, e, ch, last.Ref.Creator, floor, floor, nil)
	data := bytes.Repeat([]byte{0, 7, 0, 9}, 1250)
	file := fsapi.ObjectID{Home: stream.Volume, Allocation: uuidN(141)}
	orderedMutation(t, e, record.Intent{Kind: 8, Arguments: record.Write{Object: file, Data: bytes.Clone(data)}})
	cut := orderedWriteCut(t, e, o, e.streamOf(2), 3, 3)
	readOverOrderedSession(t, e, ch, last.Ref.Creator, floor, cut, data)
}
