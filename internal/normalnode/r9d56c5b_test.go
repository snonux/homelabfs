package normalnode

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// Review of 9d5 slice 6c5b: can CopyExtent give a number although this node once confirmed
// more?

// r9dWorld is a world in which C wrote n files, and a first lifetime of A that has and
// confirmed all of C's frames.
func r9dWorld(t *testing.T, seed uint64, n int) (w *releaseWorld, first *CatchUp, last uint64) {
	t.Helper()
	w = newReleaseWorld(t, seed)
	for i := range n {
		w.writes(roleC, fmt.Sprint("file", i))
	}
	w.net.settle()
	first = w.lifetime(151)
	w.feedAll()
	w.confirms(first)
	last = uint64(len(w.journal(roleC)))
	w.knows("the whole copy", first, last)
	return w, first, last
}

// The own stream with the confirmation does not open in the first round of a lifetime, whose
// receiver so finds no loss and writes a lower checkpoint. The next round of the same
// lifetime opens that stream, and must not call the short copy whole (F1).
func TestR9d56c5bLossBehindACutOwnStream(t *testing.T) {
	for i, all := range []bool{false, true} {
		t.Run(fmt.Sprintf("the whole copy lost %v", all), func(t *testing.T) {
			w, first, last := r9dWorld(t, 9970+uint64(i), 1)
			own := first.round.own
			tear(t, w.disk.Simulator, own.Stream(), own.Next())
			from := last
			if all {
				from = 1
			}
			w.drops(from, last)
			c := w.lifetime(152)
			w.unknown("the own stream is cut", c, "own stream")
			if all {
				if _, err := w.rcv.Need(t.Context(), w.streamOfC()); err != nil {
					t.Fatal(err)
				}
			}
			w.confirms(c)
			w.releaseOwnTail(own.Stream())
			w.opens(c)
			if c.round.unknown != nil {
				t.Fatal(c.round.unknown)
			}
			if n, err := c.CopyExtent(t.Context(), w.streamOfC()); err == nil {
				t.Errorf("the copy goes to %d without a doubt, but this node confirmed %d", n, last)
			}
			if refused := c.refusedCopies(c.round); len(refused) == 0 || !errors.Is(refused[0].Err, errOwnWasUnknown) {
				t.Errorf("the status has %+v", refused)
			}
			w.unknown("the next lifetime", w.lifetime(153), "lost")
		})
	}
}

// A copy in conflict that also lost frames is not listed as lost, and the receiver writes the
// lower checkpoint all the same. Once the conflict is resolved the loss must still count (F1).
func TestR9d56c5bLossBehindAConflict(t *testing.T) {
	w, _, last := r9dWorld(t, 9975, 1)
	w.ingestsAnother()
	w.drops(last, last)
	c := w.lifetime(152)
	w.unknown("a conflict", c, "conflict")
	w.confirms(c)
	gone := 0
	for name := range diskFiles(t, w.disk.Simulator) {
		if strings.Contains(name, "quarantine") && !strings.HasSuffix(name, "/") {
			if err := w.disk.Simulator.Unlink(t.Context(), name); err != nil {
				t.Fatal(err)
			}
			gone++
		}
	}
	if gone != 1 {
		t.Fatalf("%d files of the conflict", gone)
	}
	w.opens(c)
	if n, err := c.CopyExtent(t.Context(), w.streamOfC()); err == nil {
		t.Errorf("the copy goes to %d without a doubt, but this node confirmed %d", n, last)
	}
	w.unknown("the next lifetime", w.lifetime(153), "lost")
}

// r9dModel lives through random losses, cuts, rounds and lifetimes over one disk.
type r9dModel struct {
	*releaseWorld
	rnd            *rand.Rand
	c              *CatchUp
	frames         [][]byte
	journal        byte
	confirmed      uint64 // the highest checkpoint that any lifetime wrote
	numbers, doubt int
}

func (m *r9dModel) lives() {
	m.journal++
	m.c = m.lifetime(m.journal)
	m.c.o.Interval = 1 // each confirms writes
	m.opens(m.c)
}

func (m *r9dModel) takes() {
	st := m.rcv.Status(m.streamOfC())
	for n := st.Through; n < uint64(len(m.frames)) && m.rnd.IntN(4) > 0; n++ {
		_, _ = m.rcv.Ingest(m.t.Context(), m.nodes[roleC].launch.Node, m.frames[n])
	}
}

func (m *r9dModel) writesCheckpoint() {
	m.confirms(m.c)
	if st := m.rcv.Status(m.streamOfC()); st.State != 0 {
		m.confirmed = max(m.confirmed, st.CheckpointThrough)
	}
}

// ruins changes the disk; the caller opens the copies again at once.
func (m *r9dModel) ruins() {
	if !slices.Contains(m.rcv.Copies(), m.streamOfC()) {
		return
	}
	have := m.rcv.Status(m.streamOfC()).Through
	if have == 0 {
		return
	}
	switch m.rnd.IntN(8) {
	case 0, 1, 2:
		m.drops(have-m.rnd.Uint64N(min(have, 3)), have)
	case 3:
		m.drops(1, have)
	case 4:
		if have < uint64(len(m.frames)) {
			m.cutCopy(have + 1)
		}
	}
}

func (m *r9dModel) holds(what string) {
	m.t.Helper()
	n, err := m.c.CopyExtent(m.t.Context(), m.streamOfC())
	if err != nil {
		if !errors.Is(err, ErrCopyUnknown) || n != 0 {
			m.t.Fatalf("%s: %d, %v", what, n, err)
		}
		m.doubt++
		return
	}
	m.numbers++
	if n < m.confirmed {
		m.t.Fatalf("%s: the copy goes to %d, but this node confirmed %d", what, n, m.confirmed)
	}
	files := diskFiles(m.t, m.disk.Simulator)
	for seq := uint64(1); seq <= n; seq++ {
		if files[m.copyFile(seq)] != string(m.frames[seq-1]) {
			m.t.Fatalf("%s: the copy goes to %d, and frame %d is not on the disk", what, n, seq)
		}
	}
}

// Whatever the disk loses between two opens of the copies, a number is never below what any
// lifetime confirmed, and every frame up to it is on the disk. Own streams always open here:
// with one that does not see TestR9d56c5bLossBehindACutOwnStream.
func TestR9d56c5bModel(t *testing.T) {
	numbers, doubt := 0, 0
	for seed := range uint64(12) {
		w := newReleaseWorld(t, 9980)
		for i := range 4 {
			w.writes(roleC, fmt.Sprint("file", i))
		}
		w.net.settle()
		m := &r9dModel{releaseWorld: w, rnd: rand.New(rand.NewPCG(seed, 6)), frames: w.journal(roleC), journal: 160}
		m.lives()
		for step := range 60 {
			what := fmt.Sprintf("seed %d, step %d", seed, step)
			switch m.rnd.IntN(7) {
			case 0, 1, 2:
				m.takes()
			case 3, 4:
				m.writesCheckpoint()
			case 5:
				m.ruins()
				m.opens(m.c)
			case 6:
				m.ruins()
				m.lives()
			}
			m.holds(what)
		}
		numbers, doubt = numbers+m.numbers, doubt+m.doubt
	}
	t.Logf("%d numbers, %d times unknown", numbers, doubt)
	if numbers < 50 || doubt < 50 {
		t.Fatal("too little")
	}
}

// The number only grows while frames arrive and checkpoints are written beside the question.
func TestR9d56c5bBesideArrivals(t *testing.T) {
	w := newReleaseWorld(t, 9990)
	for i := range 6 {
		w.writes(roleC, fmt.Sprint("file", i))
	}
	w.net.settle()
	c := w.lifetime(171)
	if _, err := w.rcv.Need(t.Context(), w.streamOfC()); err != nil {
		t.Fatal(err)
	}
	stream, frames, node := w.streamOfC(), w.journal(roleC), w.nodes[roleC].launch.Node
	done := make(chan error, 1)
	go func() {
		var first error
		for _, frame := range frames {
			_, err := c.ingest(t.Context(), node, frame)
			first = errors.Join(first, err, c.round.flush(t.Context()))
		}
		done <- first
	}()
	var before uint64
	for {
		n, err := c.CopyExtent(t.Context(), stream)
		if err != nil || n < before {
			t.Fatalf("%d after %d, %v", n, before, err)
		}
		before = n
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			w.knows("all", c, uint64(len(frames)))
			return
		default:
		}
	}
}

// No slot goes in a round with an own stream that does not open, whichever of several it is,
// also when the copy has every frame and was opened well by the round before.
func TestR9d56c5bNoReleaseBesideAnyCutOwnStream(t *testing.T) {
	w, _, last := r9dWorld(t, 9995, 2)
	second := w.lifetime(152)
	w.confirms(second)
	own := second.round.own
	third := w.lifetime(153)
	w.confirms(third)
	w.knows("three lifetimes", third, last)
	tear(t, w.disk.Simulator, own.Stream(), own.Next())
	fourth := w.lifetime(154)
	w.releases("the middle one is cut", true, 1, 2)
	w.opens(fourth)
	w.releases("another round", true, 1, 2)
	w.releaseOwnTail(own.Stream())
	w.opens(fourth)
	if st := w.rcv.Status(w.streamOfC()); st.State != receiver.StateOK {
		t.Fatalf("%+v", st)
	}
	w.releases("its tail is released", false)
}
