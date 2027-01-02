package takeover

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
)

// hanging is a look that does not hear the end of its time, as one at a disk that does not return.
type hanging struct {
	begun atomic.Int32
	free  chan struct{}
}

func (h *hanging) look(context.Context) { h.begun.Add(1); <-h.free }

// A look that hangs, at either node or at the emergency registry, is a wait by its name. While it
// runs no second one is begun, and a command beside it is told to come again, not to start a daemon. When it returns the
// attempt goes on.
func TestALookThatHangsIsAWaitAndHasNoSecondBesideIt(t *testing.T) {
	for want, hang := range map[string]func(*world, *seat, func(context.Context)){
		"WAITING(discovery)":           func(w *world, _ *seat, look func(context.Context)) { w.nodes[id(nodeB)].look = look },
		"WAITING(partner-unavailable)": func(w *world, _ *seat, look func(context.Context)) { w.nodes[id(nodeC)].look = look },
		BlockEmergencyUnknown:          func(_ *world, s *seat, look func(context.Context)) { s.hangs = look },
	} {
		w := newWorld(t)
		s := w.atB()
		s.clock.rounds(20 * time.Millisecond)
		h := &hanging{free: make(chan struct{})}
		hang(w, s, h.look)
		_, err := s.Start(t.Context(), w.command())
		if got := names(err); !slices.Contains(got, want) || !strings.Contains(err.Error(), "it still runs") {
			t.Fatalf("%s: %v", want, err)
		}
		beside := BlockOtherLook
		if want == BlockEmergencyUnknown {
			beside = want
		}
		_, err = s.Start(t.Context(), w.command())
		if got := names(err); !slices.Equal(got, []string{beside}) || !strings.Contains(err.Error(), ErrLookRuns.Error()) || h.begun.Load() != 1 {
			t.Fatalf("%s, the second time: %v after %d looks", want, err, h.begun.Load())
		}
		if n := w.needs(err, beside); beside == BlockOtherLook && (!strings.HasPrefix(n, "give the command again") || strings.Contains(n, "start the daemon")) {
			t.Fatal(n)
		}
		s.clock.rounds(0)
		close(h.free)
		for err = ErrLookRuns; err != nil && strings.Contains(err.Error(), ErrLookRuns.Error()); time.Sleep(time.Millisecond) {
			_, err = s.Start(t.Context(), w.command())
		}
		if err != nil {
			t.Fatalf("%s, after it returned: %v", want, err)
		}
	}
}

// Also after D3 an emergency look that hangs ends nothing.
func TestAnEmergencyLookThatHangsAfterD3IsAWait(t *testing.T) {
	w := newWorld(t)
	s := w.atB()
	a := s.start(w.command())
	h := &hanging{free: make(chan struct{})}
	w.nodes[id(nodeC)].onAsk = func(r participant.Request) {
		if r.Key.Code == participant.StepGate {
			s.clock.rounds(20 * time.Millisecond)
			s.hangs = h.look
		}
	}
	s.clock.onWait = func(n int) {
		if n == 2 {
			if h.begun.Load() != 1 {
				t.Errorf("%d looks beside each other", h.begun.Load())
			}
			s.clock.rounds(0)
			close(h.free) // from now on each look returns at once
		}
	}
	if got := s.run(a); got != atD5 || s.clock.waits < 2 {
		t.Fatalf("%s after %d waits", got, s.clock.waits)
	}
}

// What another node calls its blocks is taken only if this build knows the name, and never as advice.
func TestWhatANodeSaysIsNoTextOfThisOne(t *testing.T) {
	esc := "\x1b[2J" + strings.Repeat("x", 200) + "ü"
	f := Facts{Blocks: []Line{{Name: BlockTransaction, Reason: esc}, {Name: "WAITING(for-ever)", Reason: "wait"}, {Name: "NEEDS_OPERATOR(\x1b)"}}}.bounded()
	want := []string{BlockTransaction, BlockUnknown, BlockUnknown}
	for i, b := range f.Blocks {
		if b.Name != want[i] || len(b.Reason) > 128 || strings.ContainsAny(b.Reason, "\x1bü") || b.Needs != planThere {
			t.Errorf("%d: %q", i, b)
		}
	}
	if !strings.HasPrefix(f.Blocks[1].Reason, "WAITING(for-ever): wait") {
		t.Errorf("the name is lost: %q", f.Blocks[1].Reason)
	}
	if h, _ := (lines(f.Blocks[1:2])).hold(); h.String() != "NEEDS_OPERATOR" {
		t.Errorf("an unknown name that looks like a wait is %v", h)
	}
}

// Nothing is left out silently: neither blocks nor answered attempts.
func TestFactsOverTheirLimits(t *testing.T) {
	var f Facts
	for range record.MaxFactsBlocks {
		f.Blocks = append(f.Blocks, Line{Name: BlockSlots})
	}
	if got := f.bounded(); len(got.Blocks) != record.MaxFactsBlocks || slices.ContainsFunc(got.Blocks, func(l Line) bool { return l.Name == BlockMore }) {
		t.Fatalf("%d blocks fit: %v", len(f.Blocks), got.Blocks)
	}
	for i := range record.MaxFactsAnswered {
		f.Answered = append(f.Answered, record.UUID{1, byte(i >> 8), byte(i), 15: 1})
	}
	if got := f.bounded(); len(got.Answered) != record.MaxFactsAnswered || len(got.Blocks) != record.MaxFactsBlocks {
		t.Fatal("1024 answered attempts fit")
	}
	f.Answered = append(f.Answered, id(9))
	got := f.bounded()
	if len(got.Answered) != record.MaxFactsAnswered || len(got.Blocks) != record.MaxFactsBlocks || got.Blocks[0].Name != BlockAnswers ||
		got.Blocks[31].Name != BlockMore || !strings.HasPrefix(got.Blocks[31].Reason, "2 more") {
		t.Fatalf("%d answered, %+v", len(got.Answered), got.Blocks)
	}
	if again := got.bounded(); !reflect.DeepEqual(again.Blocks, got.Blocks) {
		t.Fatalf("a second time changes it: %+v", again.Blocks)
	}
}

func TestFactsAreTheSameBehindTheMessage(t *testing.T) {
	w := newWorld(t)
	f := w.nodes[id(nodeC)].facts
	f.Answered, f.Blocks = []record.UUID{id(8), id(7)}, []Line{{Name: BlockLoss, Reason: "retired", Needs: "see here"}}
	f.Spare = id(9)
	m := f.Message(id(70))
	if _, err := record.EncodeControl(controlOf(m)); err != nil {
		t.Fatal(err)
	}
	got, err := factsOf(m)
	f.Answered, f.Blocks[0].Needs = []record.UUID{id(7), id(8)}, planThere
	if err != nil || !reflect.DeepEqual(got, f) {
		t.Fatalf("%v\n%+v\n%+v", err, got, f)
	}
	f.Authority = record.NormalAuthority{}
	if got, err := factsOf(f.Message(id(70))); err != nil || got.Authority.Cluster.Valid() {
		t.Fatalf("a node without an authority: %+v %v", got.Authority, err)
	}
	f.Registry = 0
	if m := f.Message(id(70)); m.State != record.FactsNotSaid || m.Detail == "" {
		t.Fatalf("without a registry: %+v", m)
	}
}

func controlOf(payload any) record.NormalControl {
	return record.NormalControl{Header: record.ControlHeader{Authority: record.Hash{1}, Closure: id(23), Session: id(99), Sender: launch(nodeC, lifeC), Receiver: launch(nodeB, lifeB)}, Payload: payload}
}

// line is a session with a node of which the test says what it does with the question.
type line struct {
	reply func(record.TakeoverQuestion) (any, error)
	bend  func(*record.NormalControl)
	sent  record.TakeoverQuestion
	head  record.ControlHeader
	over  chan struct{}
	shut  bool
}

func (c *line) Send(_ context.Context, a record.Hash, closure record.UUID, q any) error {
	c.sent = q.(record.TakeoverQuestion)
	c.head = record.ControlHeader{Authority: a, Closure: closure, Session: id(99), Sender: launch(nodeC, lifeC), Receiver: launch(nodeB, lifeB)}
	return nil
}

func (c *line) Receive(context.Context) (record.NormalControl, error) {
	p, err := c.reply(c.sent)
	m := record.NormalControl{Header: c.head, Payload: p}
	if c.bend != nil {
		c.bend(&m)
	}
	return m, err
}
func (c *line) Done() <-chan struct{} { return c.over }
func (c *line) Close() error          { c.shut = true; return nil }

func (c *line) question(peer record.Launch) Question {
	return Question{ID: id(70), Node: id(nodeC), Authority: record.Hash{1}, Closure: id(23), Dial: func(context.Context, record.UUID) (participant.Ends, participant.Carrier, error) {
		return participant.Ends{Cluster: id(theCluster), Session: id(99), Self: launch(nodeB, lifeB), Peer: peer}, c, nil
	}}
}

// The question to the other node: its facts, or an error for which D1 waits.
func TestQuestionToAnotherNode(t *testing.T) {
	good := newWorld(t).nodes[id(nodeC)].facts
	told := func(q record.TakeoverQuestion) (any, error) { return good.Message(q.Ask), nil }
	state := func(s uint8, detail string) func(record.TakeoverQuestion) (any, error) {
		return func(q record.TakeoverQuestion) (any, error) {
			return record.TakeoverFacts{Ask: q.Ask, State: s, By: good.By, Detail: detail}, nil
		}
	}
	gone := func(record.TakeoverQuestion) (any, error) { return nil, errors.New("EOF") }
	over := make(chan struct{})
	close(over)
	for what, c := range map[string]struct {
		line *line
		peer record.Launch
		want string
	}{
		"it says them":               {&line{reply: told}, good.By, ""},
		"a look runs there":          {&line{reply: state(record.FactsBusy, "")}, good.By, "still runs"},
		"it does not know this node": {&line{reply: state(record.FactsRefused, "")}, good.By, "does not take this one"},
		"it cannot say":              {&line{reply: state(record.FactsNotSaid, "a\x1bb")}, good.By, "could not say it: a?b"},
		"an earlier build":           {&line{reply: gone, over: over}, good.By, "a build that does not know the question"},
		"the line is cut":            {&line{reply: gone}, good.By, "EOF"},
		"another node":               {&line{reply: told}, launch(nodeA, lifeA), "session is with node"},
		"another launch looked": {&line{reply: func(q record.TakeoverQuestion) (any, error) {
			f := good
			f.By = launch(nodeC, 77)
			return f.Message(q.Ask), nil
		}}, good.By, "not the launch that answers"},
		"the answer to another question": {&line{reply: func(record.TakeoverQuestion) (any, error) { return good.Message(id(71)), nil }}, good.By, "Ask differs"},
		"another session":                {&line{reply: told, bend: func(m *record.NormalControl) { m.Header.Session = id(98) }}, good.By, "ControlHeader differs"},
	} {
		f, err := c.line.question(c.peer).Facts(t.Context())
		if c.want == "" && (err != nil || !reflect.DeepEqual(f, good.bounded())) || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %+v %v", what, f, err)
		}
		if busy := what == "a look runs there"; errors.Is(err, ErrLookRuns) != busy {
			t.Errorf("%s: %v", what, err)
		}
		if !c.line.shut {
			t.Errorf("%s: the session stays open", what)
		}
	}
}

// An emergency that may have come and gone is no wait: no later look says more. A command is refused by that name, and an attempt
// that has stopped nodes ends by it.
func TestAChangedEmergencyIsNoWait(t *testing.T) {
	changed := fmt.Errorf("%w: revision 3", ErrEmergencyChanged)
	w := newWorld(t)
	s := w.atC()
	s.emergency = changed
	_, err := s.Start(t.Context(), w.command())
	if !slices.Equal(names(err), []string{BlockEmergencyChanged}) {
		t.Fatal(err)
	}
	safeAdvice(t, err)
	s.emergency = nil
	a := s.start(w.command())
	w.nodes[id(nodeB)].onAsk = func(participant.Request) { s.emergency = changed }
	if got := s.run(a); got != BlockEmergencyChanged || s.clock.waits != 0 {
		t.Fatal(got, s.clock.waits)
	}
	// What the other node says by that name is known here.
	if f := (Facts{Blocks: []Line{{Name: BlockEmergencyChanged}}}).bounded(); f.Blocks[0].Name != BlockEmergencyChanged {
		t.Fatalf("%+v", f.Blocks)
	}
}

// The launches of a node come in the order of a message, each once, and too many are a block. Of a damaged attempt log at
// the other node the operator hears which directory to move there.
func TestFactsWithLaunches(t *testing.T) {
	f := Facts{By: launch(nodeC, lifeC), Registry: 1, Launches: []record.Launch{launch(nodeC, 9), launch(nodeA, 77), launch(nodeC, 9), launch(nodeC, 8)}}
	got, err := factsOf(f.Message(id(1)))
	if want := []record.Launch{launch(nodeA, 77), launch(nodeC, 8), launch(nodeC, 9)}; err != nil || !slices.Equal(got.Launches, want) || len(got.Blocks) != 0 {
		t.Fatal(got.Launches, got.Blocks, err)
	}
	for i := range record.MaxFactsLaunches - 2 {
		f.Launches = append(f.Launches, record.Launch{Node: id(nodeB), Incarnation: record.UUID{1, byte(i >> 8), byte(i), 15: 1}})
	}
	if got = f.bounded(); len(got.Launches) != record.MaxFactsLaunches || len(got.Blocks) != 1 || got.Blocks[0].Name != BlockLaunches {
		t.Fatal(len(got.Launches), got.Blocks)
	}
	const dir = "transition-v1/x/attempts/y"
	b := Facts{Blocks: []Line{{Name: BlockAttemptLog, Reason: dir}}}.bounded().Blocks[0]
	if b.Name != BlockAttemptLog || b.Reason != dir || !strings.Contains(b.Needs, "at that node") || !strings.Contains(b.Needs, RestartCost) {
		t.Fatal(b)
	}
}
