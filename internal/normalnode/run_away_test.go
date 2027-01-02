package normalnode

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/transport"
)

// C is away while A and B go on (docs/spec/Transactions/18-one-node-away.md).

// leaves takes C off the network once the others have all that it wrote so far (else: TestANodeThatLeavesWithinItsWrite).
func (w *cutWorld) leaves() {
	w.t.Helper()
	w.until("C to run", func() bool { return w.svc[roleC].current() != nil })
	own := w.svc[roleC].current().own
	most := lastOf(own.OriginSource)
	w.until("C's frames at A and B", func() bool {
		return !slices.ContainsFunc([]int{roleA, roleB}, func(m int) bool {
			r := w.svc[m].current()
			if r == nil {
				return true
			}
			src, err := r.receiver.Copy(own.Stream())
			return most > 0 && (err != nil || lastOf(src) < most) // of nothing they have no copy
		})
	})
	w.isCutOff()
}

// isCutOff: nobody hears C, no frame comes or goes, and it takes no step.
func (w *cutWorld) isCutOff() {
	w.t.Helper()
	c := w.nodes[roleC].launch.Node
	w.net.lose.set(func(f transport.Frame) bool { return f.Source == c || f.Destination == c })
	w.uncarried = func(from, to int) bool { return from == roleC || to == roleC }
	w.awake, w.silent = []int{roleA, roleB}, roleC
}

// returns brings the same launch of C back, over new sessions.
func (w *cutWorld) returns() {
	w.t.Helper()
	w.net.lose.set(func(transport.Frame) bool { return false })
	w.uncarried, w.awake, w.silent = nil, nil, -1
	for _, other := range []int{roleA, roleB} {
		id := w.net.b.sessions[[2]int{other, roleC}]
		w.nodes[other].r.CloseSession(id)
		w.nodes[roleC].r.CloseSession(id)
		w.net.settle()
		w.net.open(other, roleC)
	}
	w.net.settle()
}

// withoutC is a write of A's own, one of B, and in each fifth round a transaction, all with answers.
func (w *mix6f1) withoutC(rounds int) {
	w.t.Helper()
	for n := range rounds {
		w.writes2(fmt.Sprint(len(w.log), " ", n))
		w.roomy()
		if n%5 == 0 {
			w.move(0)
		}
	}
	w.well(fmt.Sprint("without C ", rounds))
}

func (w *mix6f1) writes2(name string) {
	w.t.Helper()
	if s := w.asks("own " + name).status(); !effect(s) {
		w.t.Fatalf("A's write behind %v: %+v", w.log, s)
	}
	if s, ok := w.toldAt(roleB, w.asksOf(roleB, "of B "+name)); !ok {
		w.t.Fatalf("B's write behind %v: %+v", w.log, s)
	}
}

// trims lets the nodes trim as far as they may.
func (w *mix6f1) trims(nodes ...int) {
	w.t.Helper()
	w.rounds2(nodes...)
	for _, m := range nodes {
		if err := w.trim(m); err != nil && !errors.Is(err, errTrimNoStart) {
			w.t.Fatal(m, err)
		}
	}
}

func (w *mix6f1) rounds2(nodes ...int) {
	w.until("round", func() bool {
		return !slices.ContainsFunc(nodes, func(m int) bool { return w.svc[m].current() == nil })
	})
}

// A's view has room for ten changes, and A and B make sixty while C is away. Nothing leaves a disk that a
// recovery needs, which begins at the last start that C has too: it gives the history of the full replay, also without A's disk. If C comes
// back it makes every start that it missed, all agree on the last one, and it writes again.
func TestTwoNodesGoOnWhileTheThirdIsAway(t *testing.T) {
	for _, back := range []bool{false, true} {
		t.Run(fmt.Sprint("back ", back), func(t *testing.T) {
			w := newForgetWorld(t, 7900, 2<<20)
			w.nodes[roleB].r.roles.partners.of(review6bHash(t, w.authority)).receipts.limit = 12
			w.writes(4)
			w.open()
			w.agreed(0)
			w.leaves()
			w.withoutC(1)
			before, _ := w.stores[roleA].Agreed()
			w.withoutC(30)
			w.trims(roleA, roleB)
			var agreed, last [roles]keepstore.KeptStart
			for m, s := range w.stores {
				agreed[m], _ = s.Agreed()
				last[m], _ = s.Last()
			}
			if agreed[roleA].Digest != before.Digest || agreed[roleB].Serial > before.Serial || last[roleC].Serial > before.Serial {
				t.Fatalf("without C all agree on slot %d, and that was %d: %+v", agreed[roleA].Serial, before.Serial, agreed)
			}
			a, b, receipts, _ := w.phases()
			if last[roleA].Serial < before.Serial+50 || receipts > 12 || b > 40 || a > 60 {
				t.Fatalf("the last start is at slot %d, and all agree on %d; %d receipts and %d slots at B, %d at A", last[roleA].Serial, before.Serial, receipts, b, a)
			}
			if back {
				w.returns()
				w.until("start of all", func() bool {
					at, _ := w.stores[roleA].Agreed()
					return at.Serial >= last[roleA].Serial
				})
				w.writes(6)
				gone, tries := uint64(0), 0
				for ; gone < 100 && tries < 20; tries++ {
					w.trims(roleA, roleB, roleC)
					w.step2(20)
					gone = w.gone(roleA)[roleA]
				}
				if gone < 100 {
					t.Fatalf("A trimmed up to frame %d", gone)
				}
				t.Logf("frame %d after %d tries", gone, tries)
			}
			w.stop2()
			w.cut(false)
			(&mix6f2{mix6f1: w}).checks(false)
		})
	}
}

// The bounds of what A's journal may have behind the last start that all have. At each A's view gets no room any more, and says so. C ends it.
func TestAStopsWhenANodeIsAwayForLong(t *testing.T) {
	for _, bound := range []string{"bytes", "slots", "disk"} {
		t.Run(bound, func(t *testing.T) { testAStopsAt(t, bound) })
	}
}

func testAStopsAt(t *testing.T, bound string) {
	w := newForgetWorld(t, 7910, 0)
	w.writes(4)
	w.open()
	w.agreed(0)
	starts := w.nodes[roleA].r.roles.cfg.runs.starts
	r := w.svc[roleA].current()
	switch bound {
	case "bytes":
		starts.ahead = pinnedBytes(r.own.OriginSource, 1) + 64<<10
	case "slots":
		starts.aheadSlots = 20
	case "disk":
		at, _ := w.stores[roleA].Agreed()
		own, all := r.behind(w.authority, at)
		var every int64 // of all journals and copies here
		for _, src := range []*segment.OriginSource{r.own.OriginSource, w.copyAt(roleA, roleB), w.copyAt(roleA, roleC)} {
			every += pinnedBytes(src, 1) + int64(lastOf(src))*record.ReportFrameRoom //nolint:gosec // few
		}
		if _, whole := r.behind(w.authority, keepstore.KeptStart{}); own <= 0 || all <= own || all >= every || whole != every {
			t.Fatalf("%d of %d bytes behind the agreed start are of A, and all have %d, not %d", own, all, whole, every)
		}
		starts.disk = all + 128<<10
	}
	w.leaves()
	before, _ := w.stores[roleA].Agreed()
	full := func() bool { return w.reported(roleA, "WAITING(start)", "not every node has the starts") }
	n := 0
	w.until("word that C is away for too long", func() bool {
		if n++; !full() && n%3 == 0 {
			w.asks(fmt.Sprint("filling ", n))
		}
		return full()
	})
	hash := review6bHash(t, w.authority)
	if w.nodes[roleA].r.roomBelowStarts(hash) {
		t.Error("A expects room")
	}
	last, _ := w.stores[roleA].Last()
	if at := last.Serial - before.Serial; bound == "slots" && (at < 20 || at > 40) {
		t.Errorf("A stopped with its last start %d slots behind the agreed one", at)
	}
	denied := 0 // in a row: the last start of A and B can still give its room back behind the first one, and no other does
	for n := 0; n < 40 && denied < 4; n++ {
		if w.asks(fmt.Sprint("behind ", n)).status().Denied == nil {
			denied = -1
		}
		denied++
		w.step2(5)
	}
	if denied < 4 {
		t.Fatal("the view is never full for good")
	}
	if now, _ := w.stores[roleA].Last(); now.Digest != last.Digest {
		t.Fatalf("a start at slot %d behind the bound", now.Serial)
	}
	w.returns()
	w.roomy()
	w.writes(3)
	w.agreed(last.Serial)
	w.stop2()
	w.cut(false)
	(&mix6f2{mix6f1: w}).checks(false)
}

// A node says that it noted the agreed start before A notes the next one. So of any two nodes' last ones the
// earlier is still kept by both.
func TestAStartIsAgreedOnceAllNotedTheOneBefore(t *testing.T) {
	b, c := record.UUID{2}, record.UUID{3}
	a := record.NormalAuthority{Sequencer: record.Launch{Node: record.UUID{1}}, OwnerPartner: record.Launch{Node: b}, Admitted: []record.UUID{{1}, b, c}}
	hash := record.Hash{9}
	k := func(n byte) keepstore.KeptStart {
		return keepstore.KeptStart{Authority: hash, Serial: uint64(n), Digest: record.Hash{n}}
	}
	x := startState{kept: []keepstore.KeptStart{k(1), k(2), k(3), k(4)}, agreed: k(1)}
	for name, c := range map[string]struct {
		b, c      voice
		pair, all uint64
	}{
		"nobody said a word":        {pair: 1},
		"C is behind":               {b: voice{at: 4, noted: record.Hash{1}}, c: voice{at: 1, noted: record.Hash{1}}, pair: 4},
		"C is less behind":          {b: voice{at: 4, noted: record.Hash{1}}, c: voice{at: 3, noted: record.Hash{1}}, pair: 4, all: 3},
		"B has not noted the first": {b: voice{at: 4}, c: voice{at: 3, noted: record.Hash{1}}, pair: 4},
		"C has not noted the first": {b: voice{at: 4, noted: record.Hash{1}}, c: voice{at: 4}, pair: 4},
		"B is behind":               {b: voice{at: 2, noted: record.Hash{1}}, c: voice{at: 4, noted: record.Hash{1}}, pair: 2, all: 2},
	} {
		s := &startRound{hash: hash, partner: b, voices: map[record.UUID]*voice{b: &c.b, {3}: &c.c}}
		if pair, all := s.pair(a, x); pair.Serial != c.pair || all.Serial != c.all {
			t.Errorf("%s: %d and %d, want %d and %d", name, pair.Serial, all.Serial, c.pair, c.all)
		}
	}
}

// C comes and goes at random over two lives, between transactions, writes in flight, and a net that loses frames between A and B. Each cut,
// also one with C away, leaves disks from which each store of starts gives the history of the full replay. AWAY is another seed.
func TestAThirdNodeComesAndGoes(t *testing.T) {
	seed := uint64(1)
	if s, err := strconv.ParseUint(os.Getenv("AWAY"), 10, 64); err == nil {
		seed = s
	}
	w := &mix6f2{mix6f1: newDueWorld(t, 8000+seed), r: rand.New(rand.NewPCG(seed, 18)), lasts: map[fsapi.SessionID]asked6f2{}, n: map[string]int{}}
	for life := range 2 {
		if life > 0 {
			w.serve()
			w.readyChecked()
			for _, x := range w.sessions {
				if s, ok := ask(w.powerWorld, w.closure().runs.service.RegisterSession(w.request(x.id))); !ok || s.State != fsapi.SessionReady {
					t.Fatalf("a session in the next life: %+v", s)
				}
			}
		}
		if len(w.sessions) == 0 {
			w.open()
		}
		away := false
		for range 40 {
			w.drive()
			switch n := w.r.IntN(12); {
			case n < 2 && away:
				w.returns()
				w.well("C is back")
				away = false
			case n < 2:
				w.leaves()
				w.well("C is away")
				away = true
				w.n["away"]++
			case n < 5:
				n := 0
				for _, m := range []int{roleA, roleB} { // each again under another name while A says "not now"
					w.until("a write", func() bool {
						n++
						name := fmt.Sprint("away ", life, " ", len(w.log), " ", n)
						if m == roleA {
							return effect(w.asks(name).status())
						}
						_, ok := w.toldAt(roleB, w.asksOf(roleB, name))
						return ok
					})
				}
				w.n["not now"] += n - 2
				w.well("writes")
			case n < 9:
				w.begins(0)
				w.again(0)
			case n == 9 && !away: // it cuts the net on its own
				w.inFlight()
			case n == 10:
				w.steps()
			default:
				w.trims([]int{roleA, roleB, roleC}[:3-min(1, len(w.awake))]...)
			}
			w.roomy()
			w.counts()
		}
		agreed, _ := w.stores[roleA].Agreed()
		last, _ := w.stores[roleA].Last()
		both := w.r.IntN(2) == 0
		t.Logf("life %d: away %v, both %v, head %d, last start %d, agreed %d; %v", life, away, both, w.head(), last.Serial, agreed.Serial, w.n)
		w.stop2()
		w.net.lose.set(func(transport.Frame) bool { return false })
		w.uncarried, w.awake, w.silent = nil, nil, -1
		w.cut(both)
		w.checks(both)
		w.stop()
	}
}

// A node that cannot prove the next start yet, as B with a full pin, can still say that it noted the agreed one: A asks it for one that it has.
func TestTheWordOfANoteNeedsNoLaterStart(t *testing.T) {
	b, hash := record.UUID{2}, record.Hash{9}
	k := func(n byte) keepstore.KeptStart {
		return keepstore.KeptStart{Authority: hash, Serial: uint64(n), Digest: record.Hash{n}}
	}
	x := startState{kept: []keepstore.KeptStart{k(1), k(2), k(3), k(4)}, agreed: k(2)}
	v := &voice{at: 3, noted: record.Hash{1}, asked: k(4)}
	s := &startRound{hash: hash, partner: b, voices: map[record.UUID]*voice{b: v}}
	ask, _ := s.question(b, x, time.Now())
	if ask == nil || ask.Serial != 3 || ask.Agreed == nil || *ask.Agreed != x.agreed.Digest {
		t.Fatalf("A asks for %+v", ask)
	}
	v.heard(record.OrderStartProven{Serial: 3, Digest: ask.Digest, Agreed: ask.Agreed})
	if ask, _ = s.question(b, x, time.Now()); ask == nil || ask.Serial != 4 {
		t.Fatalf("then A asks for %+v", ask)
	}
}

// B proved a start long ago. Only now all agree on it, as C took its time, and A has made the next one: B owes its note since now, and not
// since A asked for that start. Else A says at once that a full view gets no room (TestReview9nCComesBackFromFarBehind, 2027-01-02).
func TestANodeOwesItsNoteSinceAllAgree(t *testing.T) {
	b, hash, now := record.UUID{2}, record.Hash{9}, time.Now()
	k := func(n byte) keepstore.KeptStart {
		return keepstore.KeptStart{Authority: hash, Serial: uint64(n), Digest: record.Hash{n}}
	}
	s := &startRound{hash: hash, partner: b}
	x := startState{kept: []keepstore.KeptStart{k(1), k(2)}, agreed: k(1)}
	asks := func(after time.Duration, serial uint64, owes time.Duration) *record.OrderStart {
		t.Helper()
		now = now.Add(after)
		ask, got := s.question(b, x, now)
		if ask == nil || ask.Serial != serial || got != owes {
			t.Fatalf("A asks for %+v, which is owed for %v", ask, got)
		}
		return ask
	}
	answers := func(ask *record.OrderStart) {
		s.voices[b].heard(record.OrderStartProven{Serial: ask.Serial, Digest: ask.Digest, Agreed: ask.Agreed})
	}
	answers(asks(0, 1, 0)) // its note of the first one
	asks(time.Second, 2, 0)
	answers(asks(time.Second, 2, time.Second))
	x = startState{kept: append(x.kept, k(3)), agreed: k(2)}
	asks(10*time.Minute, 2, 0)
	answers(asks(time.Minute, 2, time.Minute))
	asks(time.Second, 3, 0)
	asks(6*time.Minute, 3, 6*time.Minute)
}

// C is cut off right behind the answer to a write of its own, before the others have its last frames. A start needs them, so A and B agree on
// none behind that slot, and A says so by name: it takes what its view has room for, and no more until C is back. Nothing is lost. In a daemon A passes
// C's frames on, so that it does not come to this (run_gone.go; part 18, item 8). Nobody does that here.
func TestANodeThatLeavesWithinItsWrite(t *testing.T) {
	w := newForgetWorld(t, 7920, 0)
	w.writes(4)
	w.open()
	w.agreed(0)
	if _, ok := w.toldC(w.asksOfC("the last of C")); !ok {
		t.Fatal("no answer at C")
	}
	at := w.head()
	w.isCutOff()
	n, denied := 0, false
	w.until("a full view", func() bool {
		if n++; n%3 == 0 {
			denied = w.asks(fmt.Sprint("filling ", n)).status().Denied != nil
		}
		return denied && w.reported(roleA, "no start for want of frames")
	})
	if last, _ := w.stores[roleA].Last(); last.Serial >= at {
		t.Fatalf("a start at slot %d, and C's last write has slot %d", last.Serial, at)
	}
	w.returns()
	w.roomy()
	w.writes(3)
	w.agreed(at)
	w.stop2()
	w.cut(false)
	(&mix6f2{mix6f1: w}).checks(false)
}
