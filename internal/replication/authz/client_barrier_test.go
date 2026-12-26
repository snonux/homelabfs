package authz

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

func syncBody(t *testing.T) record.NormalBarrier {
	t.Helper()
	from := ref(nodeC, 1, record.NormalResultKind)
	return record.NormalBarrier{Authority: authority(), Origin: stream(nodeO.Node), Recipient: nodeA,
		Cuts:    []record.NormalCut{{Volume: from.Stream.Volume, Selected: selected(t)}},
		Sources: []record.SourceCoverage{{Stream: from.Stream, Holder: nodeC, Through: 1, Last: from}}}
}

func syncMessages(t *testing.T, sid record.UUID) []transport.Frame {
	t.Helper()
	op := id(0x71)
	request := record.BarrierRequest{Operation: op, Origin: stream(nodeO.Node), Scope: 2}
	cut := record.BarrierCut{Operation: op, Body: syncBody(t)}
	body := record.NormalRecord{Stream: request.Origin, Sequence: 2, Operation: op, Creator: nodeO, Payload: cut.Body}
	data := normal(t, transport.Data, transport.Live, nodeO, nodeA, sid, body)
	last, err := record.NormalReference(data.Body)
	if err != nil {
		t.Fatal(err)
	}
	durable := snapshotFrame(t, nodeO, nodeA, sid, record.Durable{Stream: request.Origin, Through: last.Sequence, Last: last})
	durable.Class = transport.Control
	return []transport.Frame{
		snapshotFrame(t, nodeO, nodeA, sid, request),
		snapshotFrame(t, nodeA, nodeO, sid, cut),
		data,
		durable,
		snapshotFrame(t, nodeA, nodeO, sid, record.BarrierDone{Operation: op, Barrier: &last}),
		snapshotFrame(t, nodeA, nodeO, sid, record.BarrierDone{Operation: op}),
	}
}

func TestClientBarrierSession(t *testing.T) {
	sid := id(0xda)
	for _, local := range []record.Launch{nodeA, nodeO} {
		peer := nodeA
		if local == nodeA {
			peer = nodeO
		}
		off, on, waiting := installedFor(t, local), installedFor(t, local), installedFor(t, local)
		on.AdmitClientBarriers()
		waiting.AdmitClientBarriers()
		ready(t, off, peer, sid)
		ready(t, on, peer, sid)
		negotiate(t, waiting, peer, sid)
		for i, m := range syncMessages(t, sid) {
			dir := transport.Outgoing
			if m.Source == peer.Node {
				dir = transport.Incoming
			}
			if err := on.Check(ident(peer), m, dir); err != nil {
				t.Fatalf("local %v message %d: %v", local, i, err)
			}
			if off.Check(ident(peer), m, dir) == nil || waiting.Check(ident(peer), m, dir) == nil {
				t.Fatalf("local %v message %d admitted without opt-in or READY", local, i)
			}
		}
	}
}

func TestClientBarrierDataIdentity(t *testing.T) {
	sid := id(0xda)
	a := installedFor(t, nodeA)
	a.AdmitClientBarriers()
	ready(t, a, nodeO, sid)
	for _, what := range []string{"journal", "authority", "cut", "origin", "history"} {
		p := syncBody(t)
		s := p.Origin
		switch what {
		case "journal":
			p.Origin.Journal = id(91)
		case "authority":
			p.Authority.RegistryRevision++
		case "cut":
			p.Cuts[0].Volume = id(83)
		case "origin":
			p.Origin = stream(nodeC.Node)
		case "history":
			s.Epoch++
			p.Origin = s
		}
		r := record.NormalRecord{Stream: s, Sequence: 2, Operation: id(0x71), Creator: nodeO, Payload: p}
		m := normal(t, transport.Data, transport.Live, nodeO, nodeA, sid, r)
		if a.Check(ident(nodeO), m, transport.Incoming) == nil {
			t.Errorf("%s mismatch passed", what)
		}
	}
}
