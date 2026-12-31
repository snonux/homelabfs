package takeover

// How long the name of a question stays (task ad5, findings 3 and 4 of docs/reviews/REVIEW-ad5-long-look.md).

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
)

// slowDisks is a door in front of each node where a question from S5 on takes long asks, more than a try has. Work goes on without its
// asker, and what it left is told to who asks by the same name.
type slowDisks struct {
	long int
	runs map[record.UUID]*slowWork
	left map[record.UUID][]record.Hash // the last eight of each, as a node has them (transfers.left)
	made int                           // works that began
}

type slowWork struct {
	is    record.Hash
	still int
}

func (s *slowDisks) after(q ReportCall, part *record.ReportPart) error {
	node := q.Ask.To.Node
	if q.Ask.What < record.ReportSurvey || s.runs[node] == nil && slices.Contains(s.left[node], q.Ask.Digest) {
		return nil
	}
	w := s.runs[node]
	if w == nil {
		w = &slowWork{q.Ask.Digest, s.long}
		s.runs[node] = w
		s.made++
	}
	if w.still--; w.still == 0 {
		s.left[node] = append(s.left[node], w.is)
		s.left[node] = s.left[node][max(0, len(s.left[node])-8):]
		delete(s.runs, node)
	}
	*part = record.ReportPart{Ask: q.Ask.Ask, By: part.By, State: record.ReportBusy, Detail: "it works on this ask, and is not done"}
	return nil
}

// Each question from S5 to V1 takes longer than a whole try of the controller, at both nodes. The takeover ends. Before the cure S5 did
// not: each try asked by a new name, and the node began again.
func TestATakeoverAtSlowDisksEnds(t *testing.T) {
	d := serving(t)
	s := &slowDisks{long: busyFor + 5, runs: map[record.UUID]*slowWork{}, left: map[record.UUID][]record.Hash{}}
	d.after = func(q ReportCall, part *record.ReportPart) error {
		if s.made > 200 {
			t.Fatalf("it does not end: ask %d at work %d", q.Ask.What, s.made)
		}
		return s.after(q, part)
	}
	waits := map[string]map[string]bool{}
	x, err := d.open(t.Context(), launch(nodeB, lifeB), newDisk(t, 1, vfs.Lose, vfs.Lose), newDisk(t, 2, vfs.Lose, vfs.Lose), func(s Stand) {
		if s.Hold == transition.Waiting {
			if waits[s.Step] == nil {
				waits[s.Step] = map[string]bool{}
			}
			waits[s.Step][s.Reason] = true
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	a := x.start(d.command())
	names := uint64(0)
	x.cfg.NewID = func() (id record.UUID, err error) { // the seat has few IDs, and a name must not come back by chance
		names++
		binary.BigEndian.PutUint64(id[8:], names|1<<63)
		id[6] = 0x40
		return id, nil
	}
	if got := x.run(a); !a.over.Finished {
		t.Fatalf("%s: %s", got, a.detail)
	}
	t.Log("works:", s.made)
	// The line while a step asks has the name of the wait behind it, or it would begin anew there.
	for step, want := range map[string]string{"S5": "report:", "L1": "choice:", "M2": "choice:", "M4": "choice:", "I2": "install:", "I3": "install:", "I5": "serve:", "V1": "serve:"} {
		if len(waits[step]) == 0 {
			t.Errorf("%s: no line", step)
		}
		for why := range waits[step] {
			if !strings.HasPrefix(why, want) {
				t.Errorf("%s waits as %s", step, why)
			}
		}
	}
	if len(a.looks) != 0 {
		t.Errorf("names behind the end: %v", a.looks)
	}
}

// The session of the controller ends again and again within a try, as plans at its node do that (finding 9). Each question from S5 to V1
// takes longer than the time between two of them, and the takeover ends all the same.
func TestATakeoverWithSessionsThatEndEnds(t *testing.T) {
	d := serving(t)
	s := &slowDisks{long: 35, runs: map[record.UUID]*slowWork{}, left: map[record.UUID][]record.Hash{}}
	asks := 0
	d.after = func(q ReportCall, part *record.ReportPart) error {
		if s.made > 200 {
			t.Fatalf("it does not end: ask %d at work %d", q.Ask.What, s.made)
		}
		err := s.after(q, part)
		if asks++; q.Ask.What >= record.ReportSurvey && asks%29 == 0 { // the node was asked, and nobody hears it
			return errors.New("the session ended")
		}
		return err
	}
	x := d.atC()
	a := x.start(d.command())
	names := uint64(0)
	x.cfg.NewID = func() (id record.UUID, err error) {
		names++
		binary.BigEndian.PutUint64(id[8:], names|1<<63)
		id[6] = 0x40
		return id, nil
	}
	if got := x.run(a); !a.over.Finished {
		t.Fatalf("%s: %s", got, a.detail)
	}
	t.Log("works:", s.made)
}

// A name stays only while nothing but BUSY was heard of exactly this question at this launch.
func TestANameStaysOnlyWhileTheNodeIsBusy(t *testing.T) {
	b, c := launch(nodeB, lifeB), launch(nodeC, lifeC)
	var digests []record.Hash
	answer := record.ReportPart{State: record.ReportBusy}
	var lost error
	n := byte(0)
	way := Courier{Looks: Looks{}, Wait: func(context.Context, time.Duration) error { return nil },
		NewID: func() (record.UUID, error) { n++; return record.UUID{6: 0x40, 8: 0x80, 14: n, 15: 1}, nil },
		Ask: func(_ context.Context, q ReportCall) (record.ReportPart, error) {
			if len(digests) == 0 || digests[len(digests)-1] != q.Ask.Digest {
				digests = append(digests, q.Ask.Digest)
			}
			part := answer
			part.Ask, part.By = q.Ask.Ask, q.Ask.To
			return part, lost
		}}
	way.Call.Ask.Attempt = id(9)
	ask := func(what uint8, at record.Launch, says string) record.Hash {
		t.Helper()
		digests = nil
		_, _ = way.question(t.Context(), what, at, func(look record.UUID) ([]byte, error) { return append([]byte(says), look[:]...), nil })
		if len(digests) != 1 {
			t.Fatalf("one try asked by %d names", len(digests))
		}
		return digests[0]
	}
	first := ask(record.ReportView, b, "x")
	again := func(what string, want bool) {
		t.Helper()
		got := ask(record.ReportView, b, "x")
		if (got == first) != want {
			t.Errorf("%s: the same name is %t", what, got == first)
		}
		first = got
	}
	again("behind BUSY", true)
	for what, other := range map[string]record.Hash{"another ask": ask(record.ReportSelect, b, "x"), "another node": ask(record.ReportView, c, "x"),
		"another launch": ask(record.ReportView, launch(nodeB, 77), "x"), "another question": ask(record.ReportView, b, "y")} {
		if other == first {
			t.Errorf("%s has the same name", what)
		}
	}
	again("behind BUSY to others", true)
	for what, part := range map[string]record.ReportPart{"it was told": {State: record.ReportTold, Digest: sha256.Sum256(nil)}, "not said": {State: record.ReportNotSaid, Detail: "x"},
		"a person": {State: record.ReportPerson}} {
		answer = part
		again(what+", the ask itself", true) // by the name that was kept
		answer = record.ReportPart{State: record.ReportBusy}
		again(what, false)
	}
	lost = errors.New("the session ended")
	again("no answer, the ask itself", true)
	lost = nil
	again("behind no answer", true)
	answer = record.ReportPart{State: record.ReportTold, Digest: sha256.Sum256(nil)}
	again("it was told behind that, the ask itself", true)
	answer = record.ReportPart{State: record.ReportBusy}
	again("it was told behind that", false)
	way.Looks = nil
	again("nothing keeps it", false)
	again("nothing keeps it", false)
}

// A name does not go into another step, nor behind a log that was read again.
func TestANameIsOfOneStep(t *testing.T) {
	d := surveyed3(t)
	planted := oneQuestion{what: 99}
	steps := map[string]int{}
	var a *Attempt
	d.before = func(*ReportCall) error {
		if steps[a.now]++; steps[a.now] == 1 {
			if _, ok := a.looks[planted]; ok {
				t.Errorf("a name of another step at %s", a.now)
			}
			a.looks[planted] = keptLook{id(1), time.Now()}
		}
		return nil
	}
	s := d.atC()
	a = s.start(d.command())
	if got := s.run(a); got != atI4 || steps["S5"] == 0 || steps["L1"] == 0 || steps["I2"] == 0 {
		t.Fatal(got, steps)
	}
	a.looks, a.steps = Looks{planted: {id(1), time.Now()}}, nil
	if err := a.reopen(t.Context()); err != nil || len(a.looks) != 0 {
		t.Fatalf("%v, %v", err, a.looks)
	}
}
