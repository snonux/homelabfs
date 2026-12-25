package participant

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// bare is a request of D3 or D4 over one predecessor.
func bare(t *testing.T, step uint16, to record.Launch, a record.NormalAuthority, attempt byte) Request {
	r := onePredecessor(t, step, to, a, attempt, 1, 2, 1)
	r.Closes[0].Promise = nil
	return r
}

// C41, C55. A step that ends without an answer holds its launch by another name than one that was
// answered, and leaves nothing for the next launch. A write with an uncertain end has a reason of its
// own, on the wire too.
func TestAStopWithoutAnAnswer(t *testing.T) {
	root, self, a := newDisk(t, 1, vfs.Lose), launch(nodeA, life1), authority(0x20)
	d, _ := startOver(t, root, self, &etcd{}, a)
	d.ledger.err = fmt.Errorf("frame: %w", ErrUncertain)
	r := bare(t, StepPreserve, self, a, 9)
	_, err := d.node.Handle(t.Context(), r)
	if got := refusedAs(t, r, err, "PERSON(write-uncertain)"); !strings.Contains(Needs(got), "restart this daemon") || WayOut(got) != "" {
		t.Fatalf("%+v needs %q", got, Needs(got))
	}
	hash := hashOf(t, a)
	if err := d.node.store.Held(hash); !errors.Is(err, ErrGatesUnanswered) || !errors.Is(err, ErrGatesStopped) {
		t.Fatal(err)
	}
	want := Trace{Attempt: id(9), Unanswered: []record.Hash{hash}}
	if got := d.node.store.Traces(); len(got) != 1 || !reflect.DeepEqual(got[0], want) || !got[0].Names(hash) || got[0].Names(record.Hash{1}) {
		t.Fatalf("%+v", got)
	}
	// Another attempt answers about it: now only a successor helps, for both.
	handle(t, d, bare(t, StepGate, self, a, 10))
	if err := d.node.store.Held(hash); !errors.Is(err, ErrGatesStopped) || errors.Is(err, ErrGatesUnanswered) {
		t.Fatal(err)
	}
	if got := d.node.store.Traces(); len(got) != 2 || len(got[0].Unanswered)+len(got[1].Unanswered) != 0 {
		t.Fatalf("%+v", got)
	}
	d, _ = startOver(t, root, launch(nodeA, life2), &etcd{}, a)
	want = Trace{Attempt: id(10), Steps: []uint16{StepGate}, Launches: []record.Launch{self}, Predecessors: []record.Hash{hash}}
	if got := d.node.store.Traces(); len(got) != 1 || !reflect.DeepEqual(got[0], want) {
		t.Fatalf("the next launch: %+v", got)
	}
}

// An unanswered stop beside a damaged answer: the damage is told too, as the next launch meets it.
func TestAStopWithoutAnAnswerBesideDamage(t *testing.T) {
	disk := newDisk(t, 1, vfs.Lose)
	s := openStore(t, disk)
	if _, err := s.put(t.Context(), gateAnswer(t, 8)); err != nil {
		t.Fatal(err)
	}
	plant(t, disk, s.dir()+"/"+id(7).String()+"/"+fileName(StepGate), []byte("damaged"))
	s = openStore(t, disk)
	other := record.Hash{5}
	s.stopping(Request{Key: key(9, StepGate, nodeC), Closes: []Close{{Predecessor: other}}})
	if err := s.Held(other); !errors.Is(err, ErrGatesUnanswered) || !errors.Is(err, ErrBlocked) {
		t.Fatal(err)
	}
	got := s.Traces()
	if len(got) != 3 || got[0].Attempt != id(7) || got[0].Unread == nil || !got[0].Names(record.Hash{6}) || len(got[1].Steps) != 1 || len(got[2].Unanswered) != 1 {
		t.Fatalf("%+v", got)
	}
}

// C43. Before a node tells anybody to raise the registry it tells what no registry cures, whichever
// predecessor has it, and whether the promise is below the kept revision or above the node's own.
func TestAWorseRefusalComesFirst(t *testing.T) {
	self, x, y := launch(nodeC, life1), authority(0x20), authority(0x30)
	for _, turned := range []bool{false, true} {
		if h, g := hashOf(t, x), hashOf(t, y); (slices.Compare(h[:], g[:]) > 0) != turned {
			x, y = y, x // x is asked first, and then last
		}
		for name, c := range map[string]struct {
			attempt     byte   // of the promise that y keeps
			epoch       uint64 // its counters
			want, ahead string
		}{
			"nothing":     {0, 0, "NEVER(registry-revision)", "PERSON(revision-ahead)"},
			"superseded":  {8, 7, "NEVER(registry-revision)", "PERSON(revision-ahead)"},
			"exhausted":   {8, math.MaxUint64, "NEVER(counters-exhausted)", "NEVER(counters-exhausted)"},
			"at the same": {8, 3, "PERSON(other)", "PERSON(other)"},
		} {
			d, _ := startOver(t, newDisk(t, 1, vfs.Lose), self, &etcd{}, x, y)
			handle(t, d, both(t, StepPromise, self, 7, 9, 2, x))
			if c.attempt != 0 {
				handle(t, d, both(t, StepPromise, self, c.attempt, 1, c.epoch, y))
			}
			low := both(t, StepPromise, self, 9, 4, 3, x, y)
			_, err := d.node.Handle(t.Context(), low)
			refusedAs(t, low, err, c.want)
			open := d.open()
			d.node.revision = func() uint64 { return 20 }
			counter := uint64(4) // above what the first request left at whoever took it
			if name == "at the same" {
				counter = 3
			}
			high := both(t, StepPromise, self, 10, 21, counter, x, y)
			_, err = d.node.Handle(t.Context(), high)
			if got := refusedAs(t, high, err, c.ahead); (WayOut(got) != "") != strings.Contains(c.ahead, "revision") || d.open() != open {
				t.Errorf("%s, turned %v: %+v", name, turned, got)
			}
		}
	}
	// Counters that are not above the predecessor's are for good too.
	d, _ := startOver(t, newDisk(t, 1, vfs.Lose), self, &etcd{}, x)
	r := onePredecessor(t, StepPromise, self, x, 9, 4, 1, 1)
	refusedAs(t, r, d.node.worse(r), "NEVER(invalid-promise)")
	// The same promise again is no refusal, also at the last counters.
	last := both(t, StepPromise, self, 9, 4, math.MaxUint64, x)
	handle(t, d, last)
	if err := d.node.worse(last); err != nil {
		t.Fatal(err)
	}
}

// The door keeps the last request of the controller for a person, and nothing of anybody else.
func TestTheDoorKeepsTheLastRequest(t *testing.T) {
	etcd, _, d, door := contested(t)
	self, owner := launch(nodeA, life1), launch(nodeB, life1)
	etcd.reserve(t, id(40), owner)
	r := bare(t, StepPreserve, self, authority(0x20), 40)
	if _, err := door.Ask(t.Context(), launch(nodeC, life1), r); err == nil || len(door.Asked()) != 0 {
		t.Fatalf("a stranger left %+v (%v)", door.Asked(), err)
	}
	d.ledger.err = ErrUncertain
	var first Asked
	for i := range 2 {
		if _, err := door.Ask(t.Context(), owner, r); err == nil {
			t.Fatal("answered")
		}
		got := door.Asked()[id(40)]
		if got.Refused == nil || got.Refused.Name() != "PERSON(write-uncertain)" || got.Refused.Detail == "" || got.Last.IsZero() {
			t.Fatalf("%+v", got)
		}
		if i == 0 {
			first = got
		} else if got.Since != first.Since || !got.Last.After(first.Last) {
			t.Fatalf("%+v, first %+v", got, first)
		}
	}
	d.ledger.err = nil
	if _, err := door.Ask(t.Context(), owner, r); err != nil {
		t.Fatal(err)
	}
	if got := door.Asked()[id(40)]; got.Refused != nil || !got.Since.IsZero() || !got.Last.After(first.Last) {
		t.Fatalf("after an answer: %+v", got)
	}
}

// What a person is told about a refusal never is to raise a registry or to stop a guest.
func TestNeedsOfARefusal(t *testing.T) {
	for verdict := range uint8(8) {
		for reason := range uint16(20) {
			r := record.StepRefusal{Verdict: verdict, Reason: reason}
			needs := Needs(r)
			if _, _, known := r.Read(); !known && needs != "" {
				t.Errorf("%s needs %q", r.Name(), needs)
			}
			if WayOut(r) != "" && !strings.HasPrefix(needs, "raise nothing and stop no guest") {
				t.Errorf("%s needs %q", r.Name(), needs)
			}
		}
	}
}
