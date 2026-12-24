package sequencer_test

import (
	"cmp"
	"context"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/replication/simtest"
)

type reviewSource struct{}

func (reviewSource) Append(_ context.Context, frame []byte) (record.NormalRef, error) {
	return record.NormalReference(frame)
}

// Review of "One order for ordinary and phase grants", F2: "appends through the
// Machine's Ledger". That ledger is one stream of one volume. A phase grant lies
// in the stream of the volume it is for, and the graph rules require that. So the
// frames of one real rename do not go through it, and a refused install poisons.
func TestReviewARunFitsTheMachinesLedger(t *testing.T) {
	w := simtest.NewTxnWorld(t, 13, simtest.Rotate(0), simtest.NodeD, origintxn.BugNone)
	w.Execute("rename", simtest.NodeD, 1, "rename", "d/f", "g")
	w.Run()
	_, frames, err := w.Seq.Graph()
	if err != nil || w.Seq.Err() != nil {
		t.Fatal(err, w.Seq.Err())
	}
	var own []record.NormalRef // A's grants and certificates, in the order of the slots
	serial := map[record.NormalRef]uint64{}
	for ref, raw := range frames {
		r, err := record.DecodeNormal(raw)
		if err != nil {
			t.Fatal(err)
		}
		if s, ok := r.Payload.(record.SlotSelection); ok {
			own = append(own, s.Grant)
			serial[s.Grant] = s.Slot.Serial
			_ = ref
		}
	}
	slices.SortFunc(own, func(a, b record.NormalRef) int { return cmp.Compare(serial[a], serial[b]) })
	home := own[0].Stream
	foreign := 0
	for _, ref := range own {
		if ref.Stream != home {
			foreign++
		}
	}
	for _, ref := range own {
		if ref.Stream == home {
			continue
		}
		ledger, err := sequencer.NewStreamAllocator(home, ref.Sequence, reviewSource{})
		if err != nil {
			t.Fatal(err)
		}
		if err := ledger.Install(t.Context(), ref, frames[ref]); err != nil {
			t.Fatalf("%d of %d grants lie in another member's stream; the first (kind %d, serial %d): %v", foreign, len(own), ref.Kind, serial[ref], err)
		}
	}
}

// Review, F4: a successor queues its setup records in an order that they need
// (SN23 FIFO): sessions, then the affinity copies, then the open transaction. As
// single turns of the budget, keyed like every request of the Machine by origin
// and home volume, they come out in another one.
func TestReviewTurnsKeepTheOrderOfSetupRecords(t *testing.T) {
	b, err := admission.New(admission.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	names := map[*admission.Lease]string{}
	want := []string{"session 1 (a)", "session 2 (a)", "session 3 (a)", "affinity a", "affinity b", "open transaction (b)"}
	for i, volume := range []string{"a", "a", "a", "a", "b", "b"} {
		l, err := b.Enqueue(admission.Request{Peer: "A", Volume: volume, Closure: "k", Class: admission.Live, Cost: admission.Resources{Operations: 1, Workers: 1}, Mutating: true})
		if err != nil {
			t.Fatal(err)
		}
		names[l] = want[i]
	}
	var got []string
	for l, ok := b.Next(); ok; l, ok = b.Next() {
		got = append(got, names[l])
		if err := l.Release(); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("turns: %q\nwant:  %q", got, want)
	}
}
