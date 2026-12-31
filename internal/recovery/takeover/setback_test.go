package takeover

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func endOf(l record.Launch, through uint64) record.JournalEnd {
	return record.JournalEnd{Stream: streamOf(l), Through: through}
}

// The controller is at B, so B is looked at first, then C, and B once more only if it seems to have less.
func TestADiskThatWasSetBack(t *testing.T) {
	b, c, stray := launch(nodeB, lifeB), launch(nodeC, lifeC), launch(nodeC, 90)
	for name, x := range map[string]struct {
		edit func(atB, atC *Facts)
		want string
		more int // looks at B behind the first
	}{
		"both whole":                         {func(_, _ *Facts) {}, "", 0},
		"C has less than B's copy":           {func(_, c *Facts) { c.Ends.Own[0].Through = 6 }, "ends there at frame 6, and node " + id(nodeB).String() + " knows of frame 7", 0},
		"C has nothing of it":                {func(_, c *Facts) { c.Ends.Own = nil }, "ends there at frame 0", 0},
		"C does not know a start by a join":  {func(b, _ *Facts) { b.Ends.Joined = []record.Launch{stray} }, "knows its launch " + stray.Incarnation.String(), 0},
		"C does not know a start by a trace": {func(b, _ *Facts) { b.Launches = append(b.Launches, stray) }, "knows its launch " + stray.Incarnation.String(), 0},
		"B has less":                         {func(b, _ *Facts) { b.Ends.Own[0].Through = 3 }, "ends there at frame 3, and node " + id(nodeC).String(), 1},
		"B has less than its own certificate": {func(b, _ *Facts) { b.Ends.Named = append(b.Ends.Named, endOf(b.By, 9)) },
			"and node " + id(nodeB).String() + " knows of frame 9", 1},
		"a copy that is behind": {func(b, c *Facts) { b.Ends.Named[0].Through, c.Ends.Named[0].Through = 1, 1 }, "", 0},
		"a journal of A":        {func(b, _ *Facts) { b.Ends.Named = append(b.Ends.Named, endOf(launch(nodeA, lifeA), 99)) }, "", 0},
		"an older build at C":   {func(_, c *Facts) { c.Ends = nil }, "", 0},
		"an older build at B":   {func(b, c *Facts) { b.Ends, c.Ends.Own = nil, nil }, "", 0},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			atB, atC := &w.nodes[b.Node].facts, &w.nodes[c.Node].facts
			atB.Ends = &record.FactsEnds{Starts: []record.UUID{b.Incarnation}, Own: []record.JournalEnd{endOf(b, 5)}, Named: []record.JournalEnd{endOf(c, 7)}}
			atC.Ends = &record.FactsEnds{Starts: []record.UUID{c.Incarnation}, Own: []record.JournalEnd{endOf(c, 7)}, Named: []record.JournalEnd{endOf(b, 5)}}
			x.edit(atB, atC)
			s, looks := w.atB(), 0
			was := s.cfg.Facts
			s.cfg.Facts = func(ctx context.Context, n record.UUID) (Facts, error) {
				if n == b.Node {
					looks++
				}
				return was(ctx, n)
			}
			_, l, err := s.look(t.Context(), w.command(), record.UUID{})
			l = slices.DeleteFunc(l, func(x Line) bool { return x.Name != BlockSetBack })
			if err != nil || looks != 1+x.more || (x.want == "") != (len(l) == 0) || len(l) > 1 || x.want != "" && !strings.Contains(l[0].Reason, x.want) {
				t.Fatalf("%d looks, %+v, %v", looks, l, err)
			}
		})
	}
}

// B writes while the two looks are made: C has a frame of B's that the first look at B did not have. It is no older disk.
func TestAFrameBetweenTheTwoLooks(t *testing.T) {
	w := newWorld(t)
	b, c := launch(nodeB, lifeB), launch(nodeC, lifeC)
	w.nodes[b.Node].facts.Ends = &record.FactsEnds{Starts: []record.UUID{b.Incarnation}, Own: []record.JournalEnd{endOf(b, 5)}}
	w.nodes[c.Node].facts.Ends = &record.FactsEnds{Starts: []record.UUID{c.Incarnation}, Named: []record.JournalEnd{endOf(b, 6)}}
	s := w.atB()
	was := s.cfg.Facts
	s.cfg.Facts = func(ctx context.Context, n record.UUID) (Facts, error) {
		f, err := was(ctx, n)
		if n == c.Node {
			w.mu.Lock()
			w.nodes[b.Node].facts.Ends = &record.FactsEnds{Starts: []record.UUID{b.Incarnation}, Own: []record.JournalEnd{endOf(b, 8)}}
			w.mu.Unlock()
		}
		return f, err
	}
	if _, l, err := s.look(t.Context(), w.command(), record.UUID{}); err != nil || slices.ContainsFunc(l, func(x Line) bool { return x.Name == BlockSetBack }) {
		t.Fatalf("%+v %v", l, err)
	}
}

// The node that is given up answers still, and knows a frame of C that neither of the others has. Without its word that write is lost.
func TestTheLostNodeKnowsMore(t *testing.T) {
	b, c := launch(nodeB, lifeB), launch(nodeC, lifeC)
	for name, x := range map[string]struct {
		through uint64 // of C's journal, by the word of A
		later   uint64 // where that ends in the second look at C
		by      record.UUID
		fails   bool
		want    bool
	}{
		"it knows more":         {9, 7, id(nodeA), false, true},
		"C wrote it meanwhile":  {9, 9, id(nodeA), false, false},
		"it knows no more":      {7, 7, id(nodeA), false, false},
		"it is gone":            {9, 7, id(nodeA), true, false},
		"another node answered": {9, 7, id(nodeB), false, false},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			atB, atC := &w.nodes[b.Node].facts, &w.nodes[c.Node].facts
			atB.Ends = &record.FactsEnds{Starts: []record.UUID{b.Incarnation}}
			atC.Ends = &record.FactsEnds{Starts: []record.UUID{c.Incarnation}, Own: []record.JournalEnd{endOf(c, 7)}}
			s := w.atB()
			was, looks := s.cfg.Facts, 0
			s.cfg.Facts = func(ctx context.Context, n record.UUID) (Facts, error) {
				if n == id(nodeA) {
					if x.fails {
						return Facts{}, context.DeadlineExceeded
					}
					return Facts{By: record.Launch{Node: x.by, Incarnation: id(lifeA)}, Authority: atB.Authority, Ends: &record.FactsEnds{Named: []record.JournalEnd{endOf(c, x.through)}}}, nil
				}
				f, err := was(ctx, n)
				if n == c.Node {
					if looks++; looks > 1 {
						f.Ends = &record.FactsEnds{Starts: []record.UUID{c.Incarnation}, Own: []record.JournalEnd{endOf(c, x.later)}}
					}
				}
				return f, err
			}
			_, l, err := s.look(t.Context(), w.command(), record.UUID{})
			if got := slices.ContainsFunc(l, func(x Line) bool { return x.Name == BlockSetBack }); err != nil || got != x.want {
				t.Fatalf("%+v, %v", l, err)
			}
		})
	}
}

// The node that is given up hangs. The look goes on, and whoever asks is told why its question was ended.
func TestTheLostNodeHangs(t *testing.T) {
	w := newWorld(t)
	s := w.atB()
	was, cause := s.cfg.Facts, make(chan error, 1)
	s.cfg.Facts = func(ctx context.Context, n record.UUID) (Facts, error) {
		if n == id(nodeA) {
			<-ctx.Done()
			cause <- context.Cause(ctx)
			return Facts{}, ctx.Err()
		}
		return was(ctx, n)
	}
	if _, _, err := s.look(t.Context(), w.command(), record.UUID{}); err != nil {
		t.Fatal(err)
	}
	if err := <-cause; !errors.Is(err, ErrLostSilent) {
		t.Fatal(err)
	}
}

func TestTheEndsOfAnAnswer(t *testing.T) {
	w := newWorld(t)
	f := w.nodes[id(nodeC)].facts
	f.Ends = &record.FactsEnds{Starts: []record.UUID{id(3)}, Joined: []record.Launch{launch(nodeB, lifeB)}, Own: []record.JournalEnd{endOf(launch(nodeC, lifeC), 7)}, Named: []record.JournalEnd{endOf(launch(nodeB, lifeB), 5)}}
	if got, err := factsOf(f.Message(id(99))); err != nil || !reflect.DeepEqual(got.Ends, f.Ends) {
		t.Fatalf("%+v %v", got.Ends, err)
	}
}
