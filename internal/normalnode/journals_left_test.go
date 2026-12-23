package normalnode

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The node's observation carries both counts while a round runs, for its volume
// only.
func TestJournalsLeft(t *testing.T) {
	w := newTrimWorld(t, 380)
	svc, volume := w.svc[roleB], w.w.authority.Volumes[0].Volume
	n := &Node{repl: w.w.nodes[roleB].r}
	if o := n.MetricsObservation(volume); o.JournalsLeft != nil {
		t.Fatalf("without the service: %+v", o.JournalsLeft)
	}
	n.catchUp.Store(svc)
	left := n.MetricsObservation(volume).JournalsLeft
	if left == nil || left.CheckpointRoom == nil {
		t.Fatalf("in a round: %+v", left)
	}
	// B holds its own stream, one earlier journal and a copy of A's and of C's.
	if want := w.own(roleB).Reserve().StreamsLeft; *left.CheckpointRoom != want || want == 0 || left.Streams != maxStreams-4 {
		t.Fatalf("%+v, checkpoint room %d, want %d", left, *left.CheckpointRoom, want)
	}
	if o := n.MetricsObservation(id(251)); o.JournalsLeft != nil {
		t.Fatalf("another volume: %+v", o.JournalsLeft)
	}
	if err := svc.end(); err != nil {
		t.Fatal(err)
	}
	if left := svc.JournalsLeft(volume); left != nil {
		t.Fatalf("between two rounds: %+v", left)
	}
	if left := (*CatchUp)(nil).JournalsLeft(record.UUID{}); left != nil {
		t.Fatal("a service that is off reports")
	}
}
