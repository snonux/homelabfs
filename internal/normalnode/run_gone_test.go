package normalnode

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// B takes from A what C made, beside A's own frames on the same connection, and from C nothing of A.
func TestOnlyAPassesFramesOfAnother(t *testing.T) {
	n := newCatchUpNet(t, 57)
	a := n.w.nodes[roleA].launch.Node
	n.tr[roleB].passes = func(from record.UUID) bool { return from == a }
	n.open(roleA, roleB)
	n.open(roleC, roleB)
	own, ofC := n.stream(roleA, "a"), n.stream(roleC, "c")
	p := n.dialB(roleA)
	n.deliver(p, n.frame(own, roleA, 1))
	if err := p.(*bulkPeer).pass(t.Context(), n.frame(ofC, roleC, 1)); err != nil {
		t.Fatal(err)
	}
	n.deliver(p, n.frame(own, roleA, 2))
	n.await("three frames", func() bool { return n.ingested() == 3 })
	q := n.dialB(roleC)
	n.deliver(q, n.frame(ofC, roleC, 2)) // C is back and goes on where A ended
	n.await("C's own frame", func() bool { return n.ingested() == 4 })
	n.deliver(q, n.frame(own, roleA, 3))
	n.ended(q, ofC)
	n.await("the report", func() bool { return n.reported("only the creator's own") })
	if n.ingested() != 4 {
		t.Fatal("B took a frame of A from C")
	}
}

// Receiver checkpoints at the end of a journal are owed to nobody: no copy confirms them, so they would be sent for ever.
func TestLastOwedIsNoReceiverCheckpoint(t *testing.T) {
	src := openOrigin(t, newDisk(t, id(2)), id(2))
	h := &heldLog{t: t, src: src}
	h.append(4)
	owed := func(first, last, want uint64) {
		t.Helper()
		if got, err := lastOwed(t.Context(), src, first, last); err != nil || got != want {
			t.Fatalf("from %d to %d: %d, %v, not %d", first, last, got, err, want)
		}
	}
	owed(1, 4, 4)
	self, of := record.Launch{Node: id(2), Incarnation: id(99)}, deliveryStream(id(3))
	last := record.NormalRef{Stream: of, Sequence: 9, Kind: record.NormalSeal, SHA256: record.Hash{1}, Creator: self}
	last.Creator.Node = id(3)
	for n := uint64(5); n < 7; n++ {
		raw, err := record.EncodeNormal(record.NormalRecord{Stream: deliveryStream(id(2)), Sequence: n, Operation: id(byte(80 + n)), Creator: self,
			Payload: record.NormalFrontier{Stream: of, Received: 9, Durable: 9, Sources: []record.SourceCoverage{{Stream: of, Holder: self, Through: 9, Last: last}}}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := src.Append(t.Context(), raw); err != nil {
			t.Fatal(err)
		}
	}
	owed(1, 6, 4)
	owed(5, 6, 0)
}
