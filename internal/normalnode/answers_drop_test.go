package normalnode

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Once every origin has the answers below slot 3, A lets them go (part 23 of the transactions, item 5). A result that comes again late gets
// no answer and ends no session, a frame that was never sent before is refused, and a reader that names an old cut is served.
func TestDroppedAnswersAreMissedByNobody(t *testing.T) {
	c, first := answersWorld(t, 8890)
	cl := c.closureOfA()
	old, _ := cl.published.PublishedAt(1)
	if left := cl.published.dropBelow(3); left != 1 || cl.published.PublishedBelow() != 3 {
		t.Fatalf("%d answers are left", left)
	}
	if _, ok := cl.published.PublishedAt(1); ok || !cl.published.over(old.Slot) || !cl.published.wrote() {
		t.Fatalf("the cut of slot 1 is there: %t; over %t, wrote %t", ok, cl.published.over(old.Slot), cl.published.wrote())
	}
	if err := c.readAt(old); err != nil {
		t.Errorf("a reader that names slot 1: %v", err)
	}
	c.away(roleC, c.ac)
	c.net.settle()
	id := c.net.open(roleA, roleC)
	for _, frame := range []bool{true, false} {
		c.again(first[1], frame)
	}
	c.again(first[3], true)
	talks := c.talks()
	if got := [2]int{len(talks[1].accepted), len(talks[3].accepted)}; got != [2]int{1, 2} {
		t.Errorf("%v answers to the results of slots 1 and 3", got)
	}
	if _, kept := cl.frames.Frame(first[1].ref(t)); kept || !c.nodes[roleA].r.SessionReady(id) {
		t.Errorf("kept %t; A: %v", kept, c.net.carriers[roleA].LastError())
	}
	r, err := record.DecodeNormal(first[1].result)
	if err != nil {
		t.Fatal(err)
	}
	r.Sequence += 1000
	frame, err := record.EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := record.NormalReference(frame)
	if err != nil {
		t.Fatal(err)
	}
	if err := cl.data(t.Context(), c.net.b.header(roleC, roleA), ref, frame); !errors.Is(err, fsapi.Stale) {
		t.Errorf("another result for slot 1: %v", err)
	}
	if _, err := cl.published.record(old); !errors.Is(err, fsapi.Invalid) {
		t.Errorf("slot 1 is published again: %v", err)
	}
	// The newest one stays, whatever is said: a session manifest and a status name it.
	if left := cl.published.dropBelow(10); left != 1 {
		t.Errorf("%d answers are left of the newest", left)
	}
	if newest, ok := cl.published.Newest(); !ok || newest.Slot.Serial != 3 {
		t.Errorf("newest %+v, %t", newest, ok)
	}
	if err := c.readAt(old); err != nil {
		t.Errorf("a reader that names slot 1: %v", err)
	}
}

// A drops nothing before each other node said that it awaits nothing there. B's word counts also if it came before B had a voice.
func TestAnswersWaitForTheWordOfEachNode(t *testing.T) {
	a := record.NormalAuthority{Sequencer: record.Launch{Node: record.UUID{1}}, OwnerPartner: record.Launch{Node: record.UUID{2}}, Admitted: []record.UUID{{1}, {2}, {3}}}
	s := &startRound{partner: record.UUID{2}, partnerBelow: 9, let: 30}
	if got, _ := s.answered(a, 20); got != 0 {
		t.Errorf("without a word: below %d", got)
	}
	s.voices = map[record.UUID]*voice{{2}: {}, {3}: {}}
	for _, c := range []struct{ ofC, limit, want uint64 }{{0, 20, 0}, {5, 20, 5}, {12, 20, 9}, {12, 7, 7}} {
		s.voices[record.UUID{3}].below = c.ofC
		if got, _ := s.answered(a, c.limit); got != c.want {
			t.Errorf("C says %d, up to %d: below %d, want %d", c.ofC, c.limit, got, c.want)
		}
	}
}
