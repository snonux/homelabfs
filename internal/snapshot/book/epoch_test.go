package book

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// N1 of the second ab5 review. Two pairs of one epoch could decide a set
// differently, and the pair that then holds both decisions would never serve
// again. So the second pair of an epoch gets no service. Two pairs of three
// nodes share a node, and that one knows, after a crash too.
func TestReusedEpochIsRefused(t *testing.T) {
	for name, c := range map[string]struct {
		a, b  int
		crash []int
	}{
		"another B":                 {a: 0, b: 2},
		"another A":                 {a: 2, b: 1},
		"the old B as A":            {a: 1, b: 2},
		"the old A as B":            {a: 2, b: 0},
		"swapped":                   {a: 1, b: 0},
		"A restarted":               {a: 0, b: 1, crash: []int{0}},
		"B restarted":               {a: 0, b: 1, crash: []int{1}},
		"A restarted, another B":    {a: 0, b: 2, crash: []int{0}},
		"B restarted, now with C":   {a: 2, b: 1, crash: []int{1}},
		"all restarted, B now is A": {a: 1, b: 2, crash: []int{0, 1, 2}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newEndsWorld(t)
			w.must(w.install(0, 1, false).open()) // it wrote no record
			for _, n := range c.crash {
				w.nodes[n].crash()
			}
			reused := w.install(c.a, c.b, true)
			var atB error
			w.refused = func(err error) { atB = err }
			err := errors.Join(reused.open(), atB)
			if reused.m != nil || err == nil || !strings.Contains(err.Error(), "higher epoch") {
				t.Fatalf("a second pair in epoch 1: %v", err)
			}
			w.must(w.install(c.a, c.b, false).open()) // the way out
		})
	}
}

// An earlier epoch is refused after a restart too, and the same pair may get
// another authority in its epoch.
func TestEpochBelongsToThePair(t *testing.T) {
	w := newEndsWorld(t)
	s := w.install(0, 1, false)
	w.must(s.open())
	again := w.install(0, 1, true)
	again.auth.ManifestVersion++
	w.must(again.open())
	w.must(w.install(0, 1, false).open())
	w.nodes[0].crash()
	w.epoch = 1
	if err := w.install(0, 2, true).open(); err == nil || !strings.Contains(err.Error(), "higher epoch") {
		t.Fatalf("an earlier epoch: %v", err)
	}
}

// The mark is durable before A serves and before B answers.
func TestEpochMarkOverAFailedBook(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	for _, n := range []*node{b, a} {
		if err := n.book.log.Close(); err != nil {
			t.Fatal(err)
		}
		l := &link{a: a, b: b}
		if r, err := l.join(t.Context()); err == nil {
			t.Fatalf("records without a durable mark: %v", r)
		}
		n.crash()
	}
	_, _ = join(t, a, b)
	if _, err := a.book.check(item{itemPair, make([]byte, 5)}); err == nil {
		t.Fatal("a short mark was read")
	}
	for _, n := range []*node{a, b} {
		n.crash()
		if n.book.pair == (pair{}) || n.book.pair.a != (record.Launch{Node: id(1), Incarnation: id(0x42)}) {
			t.Fatalf("after a restart: %+v", n.book.pair)
		}
	}
}
