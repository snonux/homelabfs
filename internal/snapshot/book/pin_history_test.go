package book

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func openHistory(t *testing.T, n *node) {
	t.Helper()
	ctx := t.Context()
	n.life++
	n.stream.Journal = id(0x80 + n.n*8 + n.life)
	b, err := Open(ctx, n.sim, "records.log", n.launch(), cluster, volume)
	if err != nil {
		t.Fatal(err)
	}
	n.book = b
	if err := b.ScanWithPinHistory(ctx, n.sim, n.stream.Journal); err != nil {
		t.Fatal(err)
	}
}

func closeHistory(t *testing.T, n *node) {
	t.Helper()
	if err := n.book.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestPinHistoryOutlastsPartnerRepair(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	r, _ := join(t, b, a)
	ref := write(t, r, requested())
	settle(t, r)
	if b.book.Durable(t.Context(), []record.NormalRef{ref}) != 1 {
		t.Fatal("missing note")
	}
	closeHistory(t, b)
	unlinkStream(t, b, b.stream)
	harmBook(t, b, "gone", nil)
	openHistory(t, b)
	closeHistory(t, a)
	openHistory(t, a)
	repaired, _ := join(t, a, b)
	if len(repaired.Entries()) != 1 {
		t.Fatal("did not recover the record")
	}
	for _, n := range []*node{a, b} {
		closeHistory(t, n)
		openHistory(t, n)
		es, err := n.book.Entries(t.Context())
		if err != nil || len(es) != 1 || es[0].Ref != ref {
			t.Fatalf("node %d lost the known record: %v", n.n, err)
		}
		if len(n.book.lacks) != 0 {
			t.Fatal("still missing the known record")
		}
		var marks int
		for _, e := range n.book.log.Entries() {
			if e.Kind == uint16(itemPair+1) {
				marks++
			}
		}
		if marks != 1 {
			t.Errorf("node %d after repair and reopen: %d warnings about possibly forgotten sets, want one", n.n, marks)
		}
	}
}
