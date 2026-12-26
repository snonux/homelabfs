package authz

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// Task 4m5 sends StageRequest and StageChunk on bulk. The authorizer's
// controlClass must admit that class, and control() must not call the bodies
// unknown, or a replica cannot fetch a checkpoint over a real session.
func TestReview4m5AuthorizerAdmitsStageControlOnBulk(t *testing.T) {
	a := installedFor(t, nodeA)
	session := id(0xd8)
	ready(t, a, nodeB, session)
	req := stageFrame(t, nodeB, nodeA, session, record.StageRequest{Checkpoint: record.Hash{1}, Part: 1, Count: 1})
	if err := a.Check(ident(nodeB), req, transport.Incoming); err != nil {
		t.Fatalf("StageRequest on bulk denied: %v", err)
	}
	chunk := stageFrame(t, nodeA, nodeB, session, record.StageChunk{Checkpoint: record.Hash{1}, Part: 1, Length: 1, Code: 0, Data: []byte{1}})
	b := installedFor(t, nodeB)
	ready(t, b, nodeA, session)
	if err := b.Check(ident(nodeA), chunk, transport.Incoming); err != nil {
		t.Fatalf("StageChunk on bulk denied: %v", err)
	}
}

func TestReview4m5StageControlOnLiveIsRefused(t *testing.T) {
	a := installedFor(t, nodeA)
	session := id(0xd9)
	ready(t, a, nodeB, session)
	req := stageFrame(t, nodeB, nodeA, session, record.StageRequest{Checkpoint: record.Hash{1}, Part: 1, Count: 1})
	req.Class = transport.Live
	if err := a.Check(ident(nodeB), req, transport.Incoming); err == nil {
		t.Fatal("StageRequest on live was admitted")
	}
}

func stageFrame(t *testing.T, sender, receiver record.Launch, session record.UUID, payload any) transport.Frame {
	t.Helper()
	b, err := record.EncodeControl(record.NormalControl{Header: record.ControlHeader{Authority: authHash(t), Closure: id(4), Sender: sender, Receiver: receiver, Session: session}, Payload: payload})
	if err != nil {
		t.Fatal(err)
	}
	return frame(sender, receiver, session, transport.NormalControl, transport.Bulk, b)
}

func TestStageNeedsAReadyReplicaAndTheSequencer(t *testing.T) {
	session := id(0xd7)
	for _, p := range []struct {
		from, to record.Launch
		isReady  bool
	}{
		{nodeO, nodeA, true}, {nodeB, nodeC, true}, {nodeB, nodeA, false},
	} {
		a := installedFor(t, p.to)
		if p.isReady {
			ready(t, a, p.from, session)
		} else {
			negotiate(t, a, p.from, session)
		}
		req := stageFrame(t, p.from, p.to, session, record.StageRequest{Checkpoint: record.Hash{1}, Part: 1, Count: 1})
		if err := a.Check(ident(p.from), req, transport.Incoming); err == nil {
			t.Fatalf("accepted %+v", p)
		}
	}
}
