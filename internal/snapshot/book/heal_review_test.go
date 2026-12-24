package book

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Second look at hb5: the healing of a partner that lost its book, and the mended note.

// setAbout is the first record of set n, which no other test uses.
func setAbout(n int) record.SnapshotBarrier {
	r := requested()
	r.Set = id(0x90)
	r.Set[1], r.Set[2] = byte(n>>8), byte(n)
	return r
}

// model says which records each node has: in its book, or in a stream that a start reads.
type model struct {
	t      *testing.T
	r      *rand.Rand
	nodes  []*node
	books  map[*node]map[record.NormalRef]bool
	stream map[*node]map[record.NormalRef]bool // not trimmed yet
	let    map[*node]map[record.NormalRef]bool // trimmed: the note names it
	set    int

	opened, closed, healed int
}

// join lets a be the sequencer beside b and checks what a success and a refusal mean.
func (m *model) join(a, b *node, cut int) *Records {
	m.t.Helper()
	l := &states{link: &link{a: a, b: b}, t: m.t}
	n := 0
	l.lose = func(record.SnapshotAsk) bool { n++; return n == cut }
	missed := len(b.book.lacks) > 0
	r, err := l.join(m.t.Context())
	l.lose = nil
	union := map[record.NormalRef]bool{}
	for _, v := range []*node{a, b} {
		for _, of := range []map[*node]map[record.NormalRef]bool{m.books, m.stream} {
			for ref := range of[v] {
				union[ref] = true
			}
		}
	}
	for _, v := range []*node{a, b} { // what each has after it, also when it was cut
		for ref := range union {
			if v.book.at[position{ref.Stream, ref.Sequence}] == ref {
				m.books[v][ref] = true
			}
		}
	}
	whole := true
	for _, v := range []*node{a, b} {
		for ref := range m.let[v] {
			whole = whole && union[ref]
		}
	}
	if err != nil {
		if whole && cut == 0 && !errors.Is(err, ErrMissing) {
			m.t.Fatalf("a pair that has everything it let go stays closed: %v", err)
		}
		m.closed++
		return nil
	}
	if !whole {
		m.t.Fatal("a service opens without a record that one of the two let go")
	}
	for _, v := range []*node{a, b} {
		for ref := range union {
			if v.book.at[position{ref.Stream, ref.Sequence}] != ref {
				m.t.Fatalf("node %d lacks a record that the pair had", v.n)
			}
		}
		es, err := v.book.Entries(m.t.Context())
		if err != nil || len(es) != len(union) {
			m.t.Fatalf("node %d lists %d of %d: %v", v.n, len(es), len(union), err)
		}
	}
	m.opened++
	if missed {
		m.healed++
	}
	return r
}

// Any pair of three nodes, with writes, trims, cut exchanges, power cuts and books that are
// lost or set back: B confirms only while it is whole (states), a service opens only with
// every record that either of the two let go, and then both have all that either had.
func TestLookHealingAgainstAModel(t *testing.T) {
	var opened, closed, healed int
	for seed := range uint64(50) {
		m := &model{t: t, r: rand.New(rand.NewPCG(seed, 31)), books: map[*node]map[record.NormalRef]bool{}, stream: map[*node]map[record.NormalRef]bool{}, let: map[*node]map[record.NormalRef]bool{}}
		older := map[*node][]byte{}
		olderHas := map[*node]map[record.NormalRef]bool{}
		for n := range byte(3) {
			v := newNode(t, n+1)
			m.nodes = append(m.nodes, v)
			m.books[v], m.stream[v], m.let[v] = map[record.NormalRef]bool{}, map[record.NormalRef]bool{}, map[record.NormalRef]bool{}
		}
		for range 25 {
			p := m.r.Perm(3)
			a, b := m.nodes[p[0]], m.nodes[p[1]]
			cut := 0
			if m.r.IntN(4) == 0 {
				cut = 1 + m.r.IntN(12)
			}
			if r := m.join(a, b, cut); r != nil {
				for range m.r.IntN(3) {
					m.set++
					ref := write(t, r, setAbout(m.set))
					m.stream[a][ref], m.books[a][ref] = true, true
				}
				if m.r.IntN(3) > 0 {
					settle(t, r)
					for ref := range m.books[a] {
						m.books[b][ref] = true
					}
				}
			}
			v := m.nodes[m.r.IntN(3)]
			if m.r.IntN(2) == 0 { // a trim, as far as the book allows it
				var refs []record.NormalRef
				for ref := range m.stream[v] {
					refs = append(refs, ref)
				}
				held := v.book.Durable(t.Context(), refs)
				if held > 0 && len(v.book.lacks) > 0 {
					t.Fatal("a book that lost records lets others go")
				}
				for _, ref := range refs[:held] {
					if !m.books[v][ref] {
						t.Fatal("a record goes that the book does not have")
					}
					m.let[v][ref] = true
				}
				if held > 0 && held == len(refs) { // files go only as whole streams here
					streams := map[record.OriginStream]bool{}
					for _, ref := range refs {
						streams[ref.Stream] = true
						delete(m.stream[v], ref)
					}
					for s := range streams {
						m.unlink(v, s)
					}
				}
			}
			if m.r.IntN(5) == 0 {
				older[v] = wholeBook(t, v)
				olderHas[v] = map[record.NormalRef]bool{}
				for ref := range m.books[v] {
					olderHas[v][ref] = true
				}
			}
			switch k := m.r.IntN(8); {
			case k == 0:
				harmBook(t, v, "gone", nil)
				m.books[v], older[v] = map[record.NormalRef]bool{}, nil
			case k == 1 && older[v] != nil:
				harmBook(t, v, "older", older[v])
				m.books[v] = olderHas[v]
				older[v] = nil
			}
			v.crash()
			for ref := range m.stream[v] {
				m.books[v][ref] = true
			}
		}
		opened, closed, healed = opened+m.opened, closed+m.closed, healed+m.healed
	}
	t.Logf("%d joins opened, %d of them beside a partner that had lost records, %d stayed closed", opened, healed, closed)
	if opened < 500 || healed < 20 || closed < 100 {
		t.Fatal("this shows little")
	}
}

// wholeBook reads all of v's book file; readFile stops at 4 KiB.
func wholeBook(t *testing.T, v *node) []byte {
	t.Helper()
	f, err := v.sim.Open(t.Context(), "records.log", os.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 1<<20)
	n, _ := f.ReadAt(t.Context(), b, 0)
	if err := f.Close(); err != nil || n == len(b) {
		t.Fatalf("%d bytes, %v", n, err)
	}
	return b[:n]
}

func (m *model) unlink(v *node, s record.OriginStream) {
	m.t.Helper()
	m.set++
	dir := "trimmed-" + fmt.Sprint(m.set)
	from := segment.OriginDirectory(s)
	if err := errors.Join(v.sim.Rename(m.t.Context(), from, dir), v.sim.SyncDir(m.t.Context(), parent(from)), v.sim.SyncDir(m.t.Context(), ".")); err != nil {
		m.t.Fatal(err)
	}
}

// pinsOf are the pins that retention gets from n's records.
func pinsOf(t *testing.T, n *node) int {
	t.Helper()
	es, err := n.book.Entries(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	table := &barrier.MemPins{}
	if err := barrier.ReinstallPins(es, table); err != nil {
		t.Fatal(err)
	}
	return len(table.Pins())
}

// What stays missing after a healing. The set that a held with b is pinned on both. Then a
// goes away and b loses its book. c was never beside a, but has b's own old records. It
// makes b "whole": a service opens without the set, and its pins are gone, on both nodes
// and without an error. Without the healing (54901b8b) this pair stayed closed.
//
// The same silence comes without a healing when b never let a record go (as before
// hb5), or when the note is lost with the book. A cure should turn these around.
func TestLookHealedByOneWhoNeverKnewTheSet(t *testing.T) {
	for _, name := range []string{"healed", "nothing was let go", "book and note lost"} {
		t.Run(name, func(t *testing.T) {
			a, b, c := newNode(t, 1), newNode(t, 2), newNode(t, 3)
			r, _ := join(t, b, c)
			first := write(t, r, setAbout(1))
			settle(t, r)
			old := b.stream
			if name != "nothing was let go" {
				if b.book.Durable(t.Context(), []record.NormalRef{first}) != 1 {
					t.Fatal("not durable")
				}
				unlinkStream(t, b, old)
			}
			b.crash()
			r, _ = join(t, a, b)
			body := held(t, r)
			settle(t, r)
			if err := r.Decide(t.Context(), body); err != nil {
				t.Fatal(err)
			}
			if pinsOf(t, a) == 0 || pinsOf(t, b) == 0 {
				t.Fatal("the set has no pins: this shows nothing")
			}

			harmBook(t, b, "gone", nil)
			if name == "book and note lost" {
				harmNote(t, b, "gone")
			}
			b.crash()
			if lost := len(b.book.lacks) > 0; lost != (name == "healed") {
				t.Fatalf("b misses its own record: %v", lost)
			}
			next, _ := join(t, c, b)
			if len(next.Entries()) != 1 || pinsOf(t, c) != 0 || pinsOf(t, b) != 0 || next.Decided(set) != nil {
				t.Fatal("the set is known, or its loss is noticed, now: change this test")
			}
			if b.book.NoteFault() != nil {
				t.Fatal("the start says something now: change this test")
			}

			// Once a is back beside either of them, the set and its pins are too.
			b.crash()
			back, _ := join(t, b, a)
			if len(back.Entries()) != 4 || pinsOf(t, b) == 0 || back.Decided(set) == nil {
				t.Fatal("a does not bring the set back")
			}
		})
	}
}

// An exchange that heals b is cut after b has its own records, but not all of a's. b is not
// whole then for anyone: it was told how many there are.
func TestLookPartlyHealedPartnerStaysClosed(t *testing.T) {
	cuts := 0
	for at := 2; at < 6; at++ {
		a, b, c := newNode(t, 1), newNode(t, 2), newNode(t, 3)
		r, _ := join(t, b, a)
		first := write(t, r, setAbout(1))
		settle(t, r)
		if b.book.Durable(t.Context(), []record.NormalRef{first}) != 1 {
			t.Fatal("not durable")
		}
		unlinkStream(t, b, b.stream)
		b.crash()
		r, _ = join(t, a, b)
		held(t, r) // three more that only a and b have
		settle(t, r)
		harmBook(t, b, "gone", nil)
		b.crash()

		n := 0
		l := &states{link: &link{a: a, b: b}, t: t}
		l.lose = func(record.SnapshotAsk) bool { n++; l.down = n >= at; return l.down }
		if _, err := l.join(t.Context()); err == nil || n != at {
			t.Fatalf("not cut at %d: %v", at, err)
		}
		if got := len(b.book.items); got != at-1 {
			t.Fatalf("b has %d items after %d asks", got, at)
		}
		if len(b.book.items) == 4 {
			continue // it got all
		}
		cuts++
		b.crash()
		if _, err := b.book.Entries(t.Context()); !errors.Is(err, ErrMissing) {
			t.Fatalf("b lists a part: %v", err)
		}
		for _, pair := range [][2]*node{{c, b}, {b, newNode(t, 4)}} {
			if _, err := (&link{a: pair[0], b: pair[1]}).join(t.Context()); !errors.Is(err, ErrMissing) {
				t.Fatalf("a pair with a part of the records: %v", err)
			}
		}
		b.crash()
		join(t, a, b)
		if pinsOf(t, b) == 0 {
			t.Fatal("no pins after the healing")
		}
	}
	if cuts != 3 {
		t.Fatalf("%d cuts", cuts)
	}
}

// Each of the two lost its book, and each has what the other lacks. Before the healing
// neither order opened.
func TestLookTwoThatLostTheirBooksHealEachOther(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	var refs [2]record.NormalRef
	for i, p := range [][2]*node{{a, b}, {b, a}} {
		r, _ := join(t, p[0], p[1])
		refs[i] = write(t, r, setAbout(i))
		settle(t, r)
		if p[0].book.Durable(t.Context(), refs[i:i+1]) != 1 {
			t.Fatal("not durable")
		}
		if i == 0 {
			unlinkStream(t, a, a.stream)
		}
		p[0].crash()
	}
	// a's book is set back to nothing but b's record, and b's to nothing but a's.
	for i, v := range []*node{a, b} {
		other := []*node{a, b}[1-i]
		var keep item
		for _, it := range v.book.items {
			if ref, err := record.NormalReference(it.body); err == nil && ref == refs[1-i] {
				keep = it
			}
		}
		harmBook(t, v, "gone", nil)
		if v == b {
			unlinkStream(t, b, refs[1].Stream)
		}
		v.crash()
		if err := v.book.put(t.Context(), keep, 0); err != nil {
			t.Fatal(err)
		}
		if _, err := v.book.Entries(t.Context()); !errors.Is(err, ErrMissing) {
			t.Fatalf("node %d beside %d misses nothing: %v", v.n, other.n, err)
		}
	}
	r, err := (&states{link: &link{a: a, b: b}, t: t}).join(t.Context())
	if err != nil || len(r.Entries()) != 2 {
		t.Fatalf("they do not heal each other: %v", err)
	}
	if es, err := b.book.Entries(t.Context()); err != nil || len(es) != 2 {
		t.Fatalf("b: %d, %v", len(es), err)
	}
}

// The last STORE of a healing by an earlier sequencer arrives after a later one read the
// book. It is a decision that the later one does not know. The later one cannot end the
// set otherwise then.
func TestLookLateDecisionOfAnEarlierSequencer(t *testing.T) {
	a, b, c := newNode(t, 1), newNode(t, 2), newNode(t, 3)
	r, l := join(t, a, b)
	body := held(t, r)
	settle(t, r)
	i := item{record.SnapshotItemDecision, ofRecords(t, r, body)}
	next, _ := join(t, c, b)
	if next.Decided(set) != nil {
		t.Fatal("c knows it already")
	}
	late, err := l.Ask(t.Context(), record.SnapshotAsk{Op: record.SnapshotStore, Index: 4, Item: i.kind, Body: i.body})
	if err != nil || late.State != record.SnapshotOK {
		t.Fatalf("%+v, %v", late, err)
	}
	if err := next.Decide(t.Context(), aborted(t, body)); err == nil || decided(c, placeEnd) {
		t.Fatalf("a set has two ends: %v", err)
	}
	c.crash()
	again, _ := join(t, c, b)
	if string(again.Decided(set)) != string(body) {
		t.Fatal("the next one does not keep the end")
	}
}

// An older a does not know LOST. It cannot take it for a confirmation: the answer does
// not decode at all.
func TestLookUnknownAnswerIsNoConfirmation(t *testing.T) {
	encode := func(state uint8) ([]byte, error) {
		return record.EncodeControl(record.NormalControl{Header: record.ControlHeader{Authority: record.Hash{1}, Closure: closure, Sender: record.Launch{Node: id(1), Incarnation: id(2)},
			Receiver: record.Launch{Node: id(3), Incarnation: id(4)}, Session: id(5)}, Payload: record.SnapshotAnswer{Nonce: id(6), State: state}})
	}
	raw, err := encode(record.SnapshotLost)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := record.DecodeControl(raw); err != nil {
		t.Fatal(err)
	}
	// What an older one does with 4 is what this one does with 5.
	if _, err := encode(record.SnapshotLost + 1); err == nil {
		t.Fatal("an unknown state is sent")
	}
	at := -1
	for i, x := range raw {
		other, err := encode(record.SnapshotOK)
		if err != nil {
			t.Fatal(err)
		}
		if x == record.SnapshotLost && other[i] == record.SnapshotOK {
			at = i
		}
	}
	if at < 0 {
		t.Fatal("no state byte found")
	}
	raw[at]++
	if c, err := record.DecodeControl(raw); err == nil {
		t.Fatalf("decoded: %+v", c.Payload)
	}
}

// The mending of a damaged or lost note is cut or fails at each of its steps, with and
// without effect, and the power goes. If the start goes on, nothing is let go before the
// note is whole. After the next start the note asks for the record, so that a book lost
// from then on is missed; and no fault closes a node whose book is sound.
func TestLookMendingCutAtEachStep(t *testing.T) {
	refused, failed, mended := 0, 0, 0
	for _, harm := range []string{"last entry", "gone"} {
		for _, loss := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Random} {
			for _, done := range []bool{false, true} {
				for at := 1; at < 30; at++ {
					what := fmt.Sprintf("note %s, loss %d, effect %v, step %d", harm, loss, done, at)
					sim, err := vfs.NewSimulator(vfs.Config{Seed: uint64(at), DataLoss: loss, NamespaceLoss: loss})
					if err != nil {
						t.Fatal(err)
					}
					a := &node{t: t, n: 1, sim: sim}
					if err := a.start(); err != nil {
						t.Fatal(err)
					}
					r, _ := join(t, a, newNode(t, 2))
					first := write(t, r, requested())
					if a.book.Durable(t.Context(), []record.NormalRef{first}) != 1 {
						t.Fatal("not durable")
					}
					unlinkStream(t, a, a.stream)
					harmNote(t, a, harm)
					sim.Crash()

					book, err := Open(t.Context(), sim, "records.log", a.launch(), cluster, volume)
					if err != nil {
						t.Fatal(err)
					}
					disk := &stepDisk{Simulator: sim, at: at, done: done}
					switch err := book.Scan(context.Background(), disk, id(0x7f)); {
					case err != nil:
						refused++
					case len(book.renote) > 0:
						failed++
						if book.NoteFault() == nil {
							t.Fatalf("%s: nobody hears that the note is not whole", what)
						}
					default:
						mended++
						if !book.letGo[first.SHA256] {
							t.Fatalf("%s: not noted", what)
						}
					}
					a.crash()
					if es, err := a.book.Entries(t.Context()); err != nil || len(es) != 1 || !a.book.letGo[first.SHA256] {
						t.Fatalf("%s: a sound book after it: %d, %v", what, len(es), err)
					}
					harmBook(t, a, "gone", nil)
					a.crash()
					if _, err := a.book.Entries(t.Context()); !errors.Is(err, ErrMissing) {
						t.Fatalf("%s: the lost book is not missed: %v", what, err)
					}
				}
			}
		}
	}
	t.Logf("%d starts refused, %d went on without the note, %d mended it", refused, failed, mended)
	if refused < 10 || failed < 10 || mended < 50 {
		t.Fatal("this shows little")
	}
}

// The streams are not there for one start, as when their disk is not mounted, and then
// they are again. The mended note names records that no trim took, and that costs
// nothing: a stream gives back to a lost book what the note asks for.
func TestLookNoteMendedWithoutTheStreams(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	r, _ := join(t, a, b)
	first := write(t, r, requested())
	dir := segment.OriginDirectory(a.stream)
	move := func(from, to string) {
		t.Helper()
		if err := errors.Join(a.sim.Rename(t.Context(), from, to), a.sim.SyncDir(t.Context(), parent(dir)), a.sim.SyncDir(t.Context(), ".")); err != nil {
			t.Fatal(err)
		}
	}
	move(dir, "away")
	a.crash()
	if !a.book.letGo[first.SHA256] || a.book.NoteFault() == nil {
		t.Fatal("not noted: this shows nothing")
	}
	move("away", dir)
	harmBook(t, a, "gone", nil)
	a.crash()
	if es, err := a.book.Entries(t.Context()); err != nil || len(es) != 1 || es[0].Ref != first {
		t.Fatalf("the stream does not give it back: %d, %v", len(es), err)
	}
}

// A disk step fails while b takes the record that makes it whole, with or without its
// effect. b does not confirm it, and stays lost until a write succeeded, also when it is
// only asked and gets nothing more. The next try heals it, and a power cut keeps that.
func TestLookHealingWriteFails(t *testing.T) {
	failed := 0
	for _, done := range []bool{false, true} {
		for at := 1; at < 6; at++ {
			a, b, _ := lostPartner(t, true)
			disk := &stepDisk{Simulator: b.sim, at: 1 << 30, done: done}
			life := b.book.self
			book, err := Open(t.Context(), disk, "records.log", life, cluster, volume)
			if err != nil {
				t.Fatal(err)
			}
			if err := book.Scan(t.Context(), disk, id(0x7f)); err != nil {
				t.Fatal(err)
			}
			b.book = book
			disk.n, disk.at = 0, at
			l := &states{link: &link{a: a, b: b}, t: t}
			if _, err := l.join(t.Context()); err != nil {
				failed++
				if len(book.lacks) == 0 && len(book.items) < 2 {
					t.Fatalf("step %d: whole with %d of 2 records", at, len(book.items))
				}
				if _, err := book.Entries(t.Context()); err == nil && len(book.items) < 2 {
					t.Fatalf("step %d: lists a part", at)
				}
			}
			if r, err := l.join(t.Context()); err != nil || len(r.Entries()) != 2 {
				t.Fatalf("step %d: the next try: %v", at, err)
			}
			b.crash()
			if es, err := b.book.Entries(t.Context()); err != nil || len(es) != 2 {
				t.Fatalf("step %d: after a power cut: %d, %v", at, len(es), err)
			}
		}
	}
	if failed < 4 {
		t.Fatalf("%d failures: this shows little", failed)
	}
}

// c has the set's records but not its end, which a and b decided later. b loses its book,
// c heals it, and the pair decides the set the other way. a alone knows the first end. The
// note names no decision, so nobody notices. A cure should turn this around.
func TestLookHealedPairDecidesOtherwise(t *testing.T) {
	a, b, c := newNode(t, 1), newNode(t, 2), newNode(t, 3)
	r, _ := join(t, b, a)
	body := held(t, r)
	settle(t, r)
	var refs []record.NormalRef
	for _, e := range r.Entries() {
		refs = append(refs, e.Ref)
	}
	if b.book.Durable(t.Context(), refs) != len(refs) {
		t.Fatal("not durable")
	}
	unlinkStream(t, b, b.stream)
	b.crash()
	join(t, c, b)
	r, _ = join(t, a, b)
	if err := r.Decide(t.Context(), body); err != nil {
		t.Fatal(err)
	}

	harmBook(t, b, "gone", nil)
	b.crash()
	if len(b.book.lacks) != len(refs) {
		t.Fatal("b misses nothing: this shows nothing")
	}
	next, _ := join(t, c, b)
	if next.Decided(set) != nil {
		t.Fatal("the end is known now: change this test")
	}
	if err := next.Decide(t.Context(), aborted(t, body)); err != nil {
		t.Fatalf("the pair does not decide otherwise now, so change this test: %v", err)
	}
	if !decided(a, placeEnd) || string(a.book.last[place{set, placeEnd}].payload) != string(body) {
		t.Fatal("a does not hold the first end")
	}
}
