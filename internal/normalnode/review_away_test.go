package normalnode

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Reviewer's attacks on docs/spec/Transactions/18-one-node-away.md.

type awayWorld struct {
	*mix6f2
	mu       sync.Mutex
	answered []string // names of writes with an effect that a client was told of
}

func newAwayWorld(t *testing.T, seed uint64) *awayWorld {
	return &awayWorld{mix6f2: &mix6f2{mix6f1: newDueWorld(t, 8300+seed), r: rand.New(rand.NewPCG(seed, 77)), lasts: map[fsapi.SessionID]asked6f2{}, n: map[string]int{}}}
}

func seedsOf(name string, n uint64) (seeds []uint64) {
	from := uint64(1)
	if s, err := strconv.ParseUint(os.Getenv(name), 10, 64); err == nil {
		from = s
	}
	for i := range n {
		seeds = append(seeds, from+i)
	}
	return seeds
}

func (w *awayWorld) knows(name string) {
	w.mu.Lock()
	w.answered = append(w.answered, name)
	w.mu.Unlock()
}

func (w *awayWorld) sofar() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.answered)
}

// one is one answered write of node m, under another name while there is no room.
func (w *awayWorld) one(m int) {
	n := 0
	w.until("a write", func() bool {
		n++
		name := fmt.Sprintf("w %d %d %d", m, len(w.log), n)
		ok := false
		if m == roleA {
			ok = effect(w.asks(name).status())
		} else {
			_, ok = w.toldAt(m, w.asksOf(m, name))
		}
		if ok {
			w.knows(name)
		}
		return ok
	})
	w.well(fmt.Sprint("one ", m))
}

func (w *awayWorld) mixes(n int) {
	for range n {
		w.drive()
		switch k := w.r.IntN(8); {
		case k < 3:
			w.one(roleA)
		case k < 5:
			w.one(roleB)
		case k < 7:
			w.begins(0)
		default:
			w.steps()
		}
		w.roomy()
	}
}

func hasName(r *runStart, name string) bool {
	return slices.ContainsFunc(r.history.Images()[0].Image.Entries, func(e storage.Entry) bool { return e.Name == name && e.Target != nil })
}

// without is what the engine finds without A's disk, by the plain rule, or by that of a takeover which lost A for good: then also with
// every frame of A's that the copies of B and C have (withCopies).
func (w *awayWorld) without(lost bool, edit func(*runEvidence)) (*origintxn.Recovered, error) {
	ctx, s := w.t.Context(), w.nodes[roleA].r.roles
	w.lineage = append(w.lineage, w.authority)
	defer func() { w.lineage = w.lineage[:len(w.lineage)-1] }()
	e, err := w.evidence(ctx, w.authority)
	if err != nil {
		w.t.Fatal(err)
	}
	e.Disks = slices.Delete(e.Disks, roleA, roleA+1)
	edit(&e)
	_, _, baseline, err := s.captured(ctx, e.Predecessors[0])
	if err != nil {
		w.t.Fatal(err)
	}
	start, _, err := e.agreedStart(ctx)
	if err != nil {
		return nil, err
	}
	in, _, copies, err := s.runInput(ctx, s.cfg.Journals.(*SharedJournals).limits, w.authority, e, baseline, start)
	if err != nil {
		return nil, err
	}
	if lost {
		hash := review6bHash(w.t, e.Predecessors[len(e.Predecessors)-1])
		in.Lost = []record.Hash{hash}
		i := slices.IndexFunc(in.Equivalents, func(x origintxn.Equivalent) bool { return x.Authority == hash })
		x := &in.Equivalents[i]
		has := map[record.NormalRef]bool{}
		for _, raw := range x.Frames {
			ref, _ := record.NormalReference(raw)
			has[ref] = true
		}
		for _, held := range copies {
			for stream, frames := range held {
				if stream.Origin != x.Missing || !under(e.Predecessors[len(e.Predecessors)-1], stream) {
					continue
				}
				for _, raw := range frames {
					if ref, _ := record.NormalReference(raw); !has[ref] {
						has[ref], x.Frames = true, append(x.Frames, raw)
					}
				}
			}
		}
	}
	return origintxn.Recover(in)
}

// C is away while A and B go on. A's power goes at a random moment. Whatever stores of starts are handed in, with A's disk and without it,
// a recovery has the history of the full replay with each answered write, or it is refused.
func TestReviewAwaySubsets(t *testing.T) {
	total := map[string]int{}
	for _, seed := range seedsOf("AWAYSUB", 3) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			w := newAwayWorld(t, seed)
			unsealed := false // a B before lost its memory, so A's disk is needed
			w.open()
			w.mixes(2 + w.r.IntN(6))
			if w.r.IntN(4) > 0 {
				w.agreed(0)
			}
			for lives := w.r.IntN(3); lives > 0; lives-- { // authorities before, each ended with C far behind
				w.leaves()
				w.mixes(8 + w.r.IntN(8))
				w.stop2()
				w.net.lose.set(func(transport.Frame) bool { return false })
				w.uncarried, w.awake, w.silent = nil, nil, -1
				both := w.r.IntN(3) == 0
				unsealed = unsealed || both
				w.cut(both)
				w.stop()
				w.serve()
				w.readyChecked()
				if s, ok := ask(w.powerWorld, w.closure().runs.service.RegisterSession(w.request(w.sessions[0].id))); !ok || s.State != fsapi.SessionReady {
					t.Fatalf("a session in the next life: %+v", s)
				}
				if w.r.IntN(2) == 0 {
					w.mixes(3)
				}
			}
			w.leaves()
			w.mixes(10 + w.r.IntN(15))
			switch w.r.IntN(4) {
			case 0: // everything that may be forgotten is, and the last slot is one of B
				w.one(roleB)
				w.quiets()
			case 1:
				w.quiets()
				w.one(roleA)
			case 2:
				w.step2(w.r.IntN(12))
			default:
				w.one(roleB)
				w.step2(w.r.IntN(12))
			}
			agreed, _ := w.stores[roleA].Agreed()
			last, _ := w.stores[roleB].Last()
			_, slots, receipts, _ := w.phases()
			head := w.head()
			w.stop2()
			w.net.lose.set(func(transport.Frame) bool { return false })
			w.uncarried, w.awake, w.silent = nil, nil, -1
			w.cut(false)
			look5cOn(w.powerWorld)
			whole, err := w.find(func(e *runEvidence) {
				e.Starts, e.Copies, e.Ended = nil, nil, append(e.Ended, w.nodes[roleB].launch)
				for i := range e.Disks {
					e.Disks[i].Root = w.untrimmed(i)
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range w.sofar() {
				if !hasName(whole, name) {
					t.Errorf("the full replay lacks %q", name)
				}
			}
			t.Logf("%d authorities; agreed %d, B's last %d, head %d, %d slots and %d receipts at B", len(w.lineage), agreed.Serial, last.Serial, head, slots, receipts)
			for set := range 8 {
				some := func(e *runEvidence) {
					all := e.Starts
					e.Starts = nil
					for m := range roles {
						if set>>m&1 == 1 {
							e.Starts = append(e.Starts, all[m])
						}
					}
				}
				count := func(what string, base record.Hash, err error) {
					what = fmt.Sprintf("%s, stores %03b", what, set)
					switch {
					case errors.Is(err, origintxn.ErrWaiting) || errors.Is(err, fsapi.Unavailable) || errors.Is(err, fsapi.Unsupported):
						total[what+" waits"]++
						if (set>>roleB&1 == 1 || set>>roleA&1 == 1) && (!unsealed || what[:6] == "with A") {
							t.Errorf("%s: %v", what, err)
						}
					case err != nil:
						t.Errorf("%s: %v", what, err)
					case base != whole.history.Baseline():
						t.Errorf("%s: another history", what)
					default:
						total[what+" same"]++
					}
				}
				one, err := w.find(some)
				if err == nil {
					sameHistory(t, fmt.Sprint("stores ", set), one, whole)
					count("with A", one.history.Baseline(), nil)
				} else {
					count("with A", record.Hash{}, err)
				}
				for _, lost := range []bool{false, true} {
					r, err := w.without(lost, some)
					what := fmt.Sprintf("without A, lost %v", lost)
					if err == nil && len(r.Unledgered()) > 0 {
						what += ", unledgered"
					}
					if err != nil {
						count(what, record.Hash{}, err)
					} else {
						count(what, r.Baseline(), nil)
					}
				}
			}
		})
	}
	for _, k := range slices.Sorted(mapsKeys(total)) {
		t.Log(k, total[k])
	}
}

func mapsKeys(m map[string]int) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// quiets waits until B forgot all that it may.
func (w *awayWorld) quiets() {
	n := 0
	w.until("a start of the pair at the head", func() bool {
		if n++; n > 60 {
			return true
		}
		last, _ := w.stores[roleB].Last()
		s := w.svc[roleA].current().starts
		s.mu.Lock()
		defer s.mu.Unlock()
		return last.Serial == w.head() && s.let == last.Serial
	})
}

// The power of A, of B or of both goes at each few syncs of either one's journals, while C is away, and later while it catches up. Each answered
// write that a client had by then is in what a recovery finds.
func TestReviewAwayPower(t *testing.T) {
	for _, seed := range seedsOf("AWAYPOW", 2) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			w := newAwayWorld(t, 100+seed)
			w.open()
			w.mixes(4)
			w.agreed(0)
			type moment struct {
				outage
				told []string
			}
			var mu sync.Mutex
			var cuts []moment
			hook := func(m int) {
				p := w.power[m]
				p.mu.Lock()
				from := p.syncs
				p.each = func(sync int) {
					if n := sync - from; n%23 == 0 {
						told := w.sofar() // before the disks
						o := w.left(fmt.Sprintf("node %d, sync %d", m, n), seed*1000+uint64(n), vfs.Lose, [][]int{{roleA, roleB}, {roleA}, {roleA, roleB, roleC}}[n/23%3]...)
						mu.Lock()
						cuts = append(cuts, moment{o, told})
						mu.Unlock()
					}
				}
				p.mu.Unlock()
			}
			hook(roleA)
			hook(roleB)
			w.leaves()
			w.mixes(14)
			w.trims(roleA, roleB)
			w.returns()
			w.mixes(8)
			w.trims(roleA, roleB, roleC)
			w.mixes(4)
			for _, m := range []int{roleA, roleB} {
				w.power[m].mu.Lock()
				w.power[m].each = nil
				w.power[m].mu.Unlock()
			}
			w.stop2()
			w.cut(true)
			look5cOn(w.powerWorld)
			for _, o := range cuts {
				got, err := w.recoveredFrom(o.outage)
				if err != nil {
					t.Errorf("%s: %v", o.what, err)
					continue
				}
				for _, name := range o.told {
					if !hasName(got, name) {
						t.Errorf("%s: %q was answered and is lost", o.what, name)
					}
				}
			}
			t.Logf("%d moments, %d answers", len(cuts), len(w.answered))
		})
	}
}

var _ = context.Background

// B's pin fills with a slot open while C is away, as A's bound is not below it (many large writes behind the last start could do that). With C back
// everything goes on and the open write is answered; without it a recovery has each answered write.
func TestReviewAwayPinFull(t *testing.T) {
	for _, back := range []bool{true, false} {
		t.Run(fmt.Sprint("back ", back), func(t *testing.T) {
			w := newAwayWorld(t, 500)
			w.open()
			w.mixes(4)
			w.agreed(0)
			w.leaves()
			w.mixes(3)
			a, b := w.nodes[roleA].r.roles.cfg.runs, w.nodes[roleB].r.roles.cfg.runs
			a.starts.ahead = 1 << 40
			pin := w.nodes[roleB].r.PartnerPin()
			if pin == nil {
				t.Fatal("no pin")
			}
			// The step to the next start is at most half of the pin, as in a daemon (startBytes, partnerPinDefault). With a pin smaller than one
			// step B could never have the frames of the next start.
			b.partnerPin = pin.Bytes + 300<<10
			for _, n := range w.nodes {
				n.r.roles.cfg.runs.starts.bytes = int(b.partnerPin / 2)
			}
			denied := 0
			w.until("a full pin at B, and no room or a slot open at A", func() bool {
				if p := w.nodes[roleB].r.PartnerPin(); p != nil && p.Full {
					if _, is := w.closure().machine.Holder(); is || denied > 3 {
						return true
					}
				}
				if _, is := w.closure().machine.Holder(); !is {
					name := fmt.Sprint("fill ", len(w.sofar()), " ", denied)
					x := w.asks(name)
					if effect(x.status()) {
						w.knows(name)
					} else if s := x.status(); s.Denied == nil {
						t.Logf("open: %+v", s)
					} else {
						denied++
					}
				}
				return false
			})
			last, _ := w.stores[roleA].Last()
			agreed, _ := w.stores[roleA].Agreed()
			t.Logf("%v; A's last start %d, agreed %d, head %d", w.nodes[roleB].r.PartnerPin(), last.Serial, agreed.Serial, w.head())
			if back {
				w.returns()
				w.until("room at B's pin", func() bool {
					_, is := w.closure().machine.Holder()
					p := w.nodes[roleB].r.PartnerPin()
					return !is && (p == nil || !p.Full)
				})
				w.mixes(10)
			}
			w.stop2()
			w.net.lose.set(func(transport.Frame) bool { return false })
			w.uncarried, w.awake, w.silent = nil, nil, -1
			w.cut(false)
			w.checks(false)
			got, err := w.find(func(*runEvidence) {})
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range w.sofar() {
				if !hasName(got, name) {
					t.Errorf("%q is lost", name)
				}
			}
		})
	}
}

// C finds another digest for a start by which A and B forgot long ago. A makes no more, says why and answers NO_SPACE; behind A's end the recovery has
// everything.
func TestReviewAwayLateContradiction(t *testing.T) {
	w := newAwayWorld(t, 600)
	w.open()
	w.mixes(4)
	w.agreed(0)
	c := w.nodes[roleC].launch.Node
	s := w.svc[roleA].current().starts
	w.until("C's word that it noted the start", func() bool { // else A asks for that first, by a start that C has
		s.mu.Lock()
		defer s.mu.Unlock()
		at, _ := w.stores[roleA].Agreed()
		return s.voices[c] != nil && s.voices[c].noted == at.Digest
	})
	w.leaves()
	w.mixes(15)
	w.trims(roleA, roleB)
	hash := review6bHash(t, w.authority)
	w.until("a question for C", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		v := s.voices[c]
		return v != nil && v.asked.Serial > 0 && v.said == nil
	})
	s.mu.Lock()
	asked := s.voices[c].asked
	s.mu.Unlock()
	w.svc[roleA].heardStart(c, hash, record.OrderStartProven{Serial: asked.Serial, Digest: record.Hash{7}})
	w.until("word of it", func() bool { return w.reported(roleA, c.String(), "nothing may be trimmed") })
	was, _ := w.stores[roleA].Last()
	w.returns() // and now it says A's digest, too late
	n := 0
	w.until("a full view that says so", func() bool {
		n++
		name := fmt.Sprint("late ", n)
		st := w.asks(name).status()
		if effect(st) {
			w.knows(name)
		}
		return st.Denied != nil && !w.nodes[roleA].r.roomBelowStarts(hash)
	})
	now, _ := w.stores[roleA].Last()
	agreed, _ := w.stores[roleA].Agreed()
	t.Logf("asked %d, last %d then %d, agreed %d, head %d", asked.Serial, was.Serial, now.Serial, agreed.Serial, w.head())
	if agreed.Serial >= asked.Serial {
		t.Errorf("all agree on slot %d", agreed.Serial)
	}
	w.stop2()
	w.net.lose.set(func(transport.Frame) bool { return false })
	w.cut(false)
	w.checks(false)
	got, err := w.find(func(*runEvidence) {})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range w.sofar() {
		if !hasName(got, name) {
			t.Errorf("%q is lost", name)
		}
	}
}

// A's store of starts is half full of starts that C never had, and then the authority ends. They stay in the store under the next one, which nobody
// can agree on any more. With a node away again the next authority should go on over more changes than a view holds, and with that node back it has to.
func TestReviewAwayHalfFullBehindATakeover(t *testing.T) {
	w := newAwayWorldWith(t, 700, 28) // each authority gets half of what the ones before left
	w.open()
	w.mixes(3)
	w.agreed(0)
	w.leaves()
	n := 0
	w.until("half a store", func() bool {
		n++
		w.asks(fmt.Sprint("fill ", n))
		return w.reported(roleA, "half full")
	})
	kept, _ := w.stores[roleA].KeptIn(review6bHash(t, w.authority))
	t.Logf("%d starts, %d claims", len(kept), n)
	w.stop2()
	w.net.lose.set(func(transport.Frame) bool { return false })
	w.uncarried, w.awake, w.silent = nil, nil, -1
	w.cut(false)
	w.checks(false)
	w.stop()
	w.serve()
	w.readyChecked()
	w.leaves()
	took := 0
	for i := 0; i < 400 && took < 40; i++ {
		if effect(w.asks(fmt.Sprint("next ", i)).status()) {
			took++
		}
		w.step2(2)
	}
	hash := review6bHash(t, w.authority)
	now, _ := w.stores[roleA].KeptIn(hash)
	t.Logf("%d changes in the next authority with C away, %d starts of it, half full %v", took, len(now), w.stores[roleA].HalfFull(hash))
	if took < 40 {
		t.Errorf("the next authority stops after %d changes", took)
	}
	w.returns()
	w.until("a write with C back", func() bool { n++; return effect(w.asks(fmt.Sprint("back ", n)).status()) })
	took = 0
	for i := 0; i < 600 && took < 60; i++ {
		if effect(w.asks(fmt.Sprint("later ", i)).status()) {
			took++
		}
		w.step2(2)
	}
	if took < 60 {
		t.Errorf("%d changes with C back", took)
	}
	t.Logf("half full at last: %v", w.stores[roleA].HalfFull(hash))
}

// newAwayWorldWith is a world whose stores of starts take that many.
func newAwayWorldWith(t *testing.T, seed uint64, records int) *awayWorld {
	m := &mix6f1{cutWorld: newBelowWorld(t, seed, 10)}
	edit := m.edit
	m.edit = func(i int, s *startsConfig) {
		edit(i, s)
		s.frames, s.pause = 8, 200*time.Millisecond
		_ = m.stores[i].Close()
		store, err := keepstore.OpenStarts(t.Context(), m.disks[i], "starts", keepstore.StartLimits{Images: m.images(), Limits: keepstore.Limits{Records: records}})
		if err != nil {
			t.Fatal(err)
		}
		m.stores[i], s.store = store, store
	}
	m.serve()
	m.readyChecked()
	return &awayWorld{mix6f2: &mix6f2{mix6f1: m, r: rand.New(rand.NewPCG(seed, 77)), lasts: map[fsapi.SessionID]asked6f2{}, n: map[string]int{}}}
}

// A volume with transactions has no checkpoint, so the plan counts its slots from the first one, wherever the nodes agreed on a start. And the bound of
// what A and B do alone (startsAhead) is in bytes of A's stream: about how many slots is that, against the number that one takeover takes?
func TestReviewAwayPlanCountsSlots(t *testing.T) {
	at := func(agreed, slot uint64) []string {
		f := planGood(t)
		f.authority.ManifestSHA256, f.runs, f.disk.runs.on = record.RunsManifest(), true, true
		f.disk.authority = f.authority
		f.disk.spaces = []spaceAt{{place: record.PlaceControl, free: 3 * maxEvidence}}
		f.disk.checkpoint, f.disk.slot, f.disk.selected = nil, slot, slot
		start := record.AgreedStart{Serial: agreed, Digest: record.Hash{1}}
		f.disk.runs.starts = &record.FactsStarts{Agreed: &start, Kept: []record.AgreedStart{start}}
		return planNames(f.plan(time.Unix(0, 0)).Blocks)
	}
	if names := at(100, 110); slices.Contains(names, BlockSlots) {
		t.Fatal(names)
	}
	if names := at(3999, 4000); slices.Contains(names, BlockSlots) {
		t.Errorf("one slot behind the agreed start, at slot 4000 of the authority: %v", names)
	}
	w := newAwayWorld(t, 800)
	w.open()
	w.mixes(4)
	w.agreed(0)
	from, first := w.head(), lastOf(w.svc[roleA].current().own.OriginSource)
	w.leaves()
	w.mixes(40)
	own := w.svc[roleA].current().own.OriginSource
	slots, bytes := w.head()-from, pinnedBytes(own, first)
	t.Logf("%d slots took %d bytes of A's stream: the bound of %d MiB is %d slots; a takeover takes %d", slots, bytes, startsAhead>>20, uint64(startsAhead)*slots/uint64(bytes), planSlots-planSlotsLeft)
}

// A model of three stores under one A after the other: words that are late, repeated or lost, nodes that are away, a cut between A's note and what
// it drops, and a new authority that begins at the last start that any two nodes noted. A's rules are the real ones (question, heard, pair). Of any
// two nodes the later agreed start is kept by both, and so is what each question names as its base and as agreed.
func TestReviewAwayModelOfTheNotes(t *testing.T) {
	ids := []record.UUID{{1}, {2}, {3}}
	type node struct {
		kept  []keepstore.KeptStart // in order
		noted []record.Hash
	}
	has := func(n *node, d record.Hash) int {
		return slices.IndexFunc(n.kept, func(k keepstore.KeptStart) bool { return k.Digest == d })
	}
	agree := func(n *node, d record.Hash) bool {
		i := has(n, d)
		if i < 0 {
			return false
		}
		if len(n.noted) == 0 || i > has(n, n.noted[len(n.noted)-1]) {
			n.noted = append(n.noted, d)
		}
		return true
	}
	drop := func(n *node) {
		if len(n.noted) > 1 {
			i := has(n, n.noted[len(n.noted)-2])
			n.kept, n.noted = slices.Clone(n.kept[i:]), slices.Clone(n.noted[len(n.noted)-2:])
		}
	}
	last := func(n *node) (k keepstore.KeptStart) {
		if len(n.noted) > 0 {
			k = n.kept[has(n, n.noted[len(n.noted)-1])]
		}
		return k
	}
	type word struct {
		to int
		q  *record.OrderStart
		p  *record.OrderStartProven
	}
	agreements, ahead := 0, 0
	for seed := range uint64(300) {
		rng := rand.New(rand.NewPCG(seed, 5))
		nodes := [3]*node{{}, {}, {}}
		for life := byte(1); life < 5; life++ {
			hash := record.Hash{life}
			ia := rng.IntN(3)
			ib := (ia + 1 + rng.IntN(2)) % 3
			a := record.NormalAuthority{Sequencer: record.Launch{Node: ids[ia]}, OwnerPartner: record.Launch{Node: ids[ib]}, Admitted: ids}
			round := &startRound{hash: hash, partner: ids[ib]}
			var net []word
			serial, clock, away := uint64(0), time.Unix(0, 0), -1
			state := func() startState {
				x := startState{agreed: last(nodes[ia])}
				for _, k := range nodes[ia].kept {
					if k.Authority == hash {
						x.kept = append(x.kept, k)
					}
				}
				return x
			}
			for range 200 {
				clock = clock.Add(startRetry)
				if rng.IntN(25) == 0 {
					if away = rng.IntN(5); away == ia || away > 2 {
						away = -1
					}
				}
				x := state()
				pair, all := round.pair(a, x)
				switch k := rng.IntN(6); {
				case k == 0 && (len(x.kept) == 0 || pair.Digest == x.last().Digest):
					base := x.agreed
					if len(x.kept) > 0 {
						base = x.last()
					}
					serial++
					nodes[ia].kept = append(nodes[ia].kept, keepstore.KeptStart{Authority: hash, Serial: serial, Predecessor: base.Digest, Digest: record.Hash{life, byte(serial), byte(serial >> 8)}})
				case k == 1 && all.Digest != (record.Hash{}):
					agreements++
					if pair.Serial > all.Serial {
						ahead++
					}
					agree(nodes[ia], all.Digest)
					if rng.IntN(3) > 0 { // else the power goes here
						drop(nodes[ia])
					}
				case k < 4:
					to := (ia + 1 + rng.IntN(2)) % 3
					if q, _ := round.question(ids[to], x, clock, time.Hour); q != nil {
						net = append(net, word{to: to, q: q})
					}
				}
				for range rng.IntN(3) {
					if len(net) == 0 {
						break
					}
					i := rng.IntN(len(net))
					w := net[i]
					if rng.IntN(4) > 0 {
						net = slices.Delete(net, i, i+1) // else it comes again
					}
					if w.to == away || rng.IntN(6) == 0 {
						continue
					}
					if w.p != nil {
						round.mu.Lock()
						if v := round.voices[ids[w.to]]; v != nil {
							v.heard(*w.p)
						}
						round.mu.Unlock()
						continue
					}
					n := nodes[w.to]
					if w.q.Agreed != nil {
						if !agree(n, *w.q.Agreed) {
							if has(nodes[ia], *w.q.Agreed) >= 0 && last(nodes[ia]).Digest == *w.q.Agreed {
								t.Fatalf("seed %d: node %d lacks the start that all agree on", seed, w.to)
							}
							continue // a late word
						}
						if last(n).Authority == hash {
							drop(n)
						}
					}
					if has(n, w.q.Digest) < 0 {
						if w.q.Base != nil && has(n, *w.q.Base) < 0 || len(n.kept) > 0 && n.kept[len(n.kept)-1].Authority == hash && n.kept[len(n.kept)-1].Serial >= w.q.Serial {
							continue // late, or it is refused
						}
						k := keepstore.KeptStart{Authority: hash, Serial: w.q.Serial, Digest: w.q.Digest}
						if w.q.Base != nil {
							k.Predecessor = *w.q.Base
						}
						n.kept = append(n.kept, k)
					}
					net = append(net, word{to: w.to, p: &record.OrderStartProven{Serial: w.q.Serial, Digest: w.q.Digest, Agreed: w.q.Agreed}})
				}
				for i := range nodes {
					for j := range i {
						at := last(nodes[i])
						if o := last(nodes[j]); o.Authority[0] > at.Authority[0] || o.Authority == at.Authority && o.Serial > at.Serial {
							at = o
						}
						if at.Digest != (record.Hash{}) && (has(nodes[i], at.Digest) < 0 || has(nodes[j], at.Digest) < 0) {
							t.Fatalf("seed %d, life %d: nodes %d and %d have no common start at %d of %d", seed, life, i, j, at.Serial, at.Authority[0])
						}
					}
				}
			}
			// The next authority begins at the later one that two nodes noted; both note it, and the third one as it comes back.
			i := rng.IntN(3)
			j := (i + 1) % 3
			at := last(nodes[i])
			if o := last(nodes[j]); o.Authority[0] > at.Authority[0] || o.Authority == at.Authority && o.Serial > at.Serial {
				at = o
			}
			for _, n := range nodes {
				if at.Digest != (record.Hash{}) && !agree(n, at.Digest) && last(n).Digest == (record.Hash{}) {
					t.Fatalf("seed %d: a node cannot begin at the start", seed)
				}
			}
		}
	}
	t.Logf("%d agreements, %d of them with the pair ahead", agreements, ahead)
	if ahead == 0 {
		t.Error("nobody was ever behind")
	}
}

// A node is lost with its disk and its store while the pair was ahead: B, so that A's disk and the one of C are left, or C. The recovery waits by
// name, as it cannot know what that node chose, or it has the whole history.
func TestReviewAwayANodeIsGone(t *testing.T) {
	for _, gone := range []int{roleB, roleC} {
		for _, both := range []bool{false, true} {
			t.Run(fmt.Sprint(gone, both), func(t *testing.T) {
				w := newAwayWorld(t, 900)
				w.open()
				w.mixes(5)
				w.agreed(0)
				w.leaves()
				w.mixes(12)
				w.trims(roleA, roleB)
				w.stop2()
				w.net.lose.set(func(transport.Frame) bool { return false })
				w.uncarried, w.awake, w.silent = nil, nil, -1
				w.cut(both || gone == roleB)
				look5cOn(w.powerWorld)
				got, err := w.find(func(e *runEvidence) {
					e.Disks = slices.Delete(e.Disks, gone, gone+1)
					e.Starts = slices.Delete(e.Starts, gone, gone+1)
				})
				if err != nil {
					if !errors.Is(err, origintxn.ErrWaiting) {
						t.Error(err)
					}
					t.Logf("%.300v", err)
					return
				}
				for _, name := range w.sofar() {
					if !hasName(got, name) {
						t.Errorf("%q is lost", name)
					}
				}
				t.Log("the whole history")
			})
		}
	}
}

// Behind the bound of slots A makes no more starts, and then its view is to fill. A transaction that is refused takes slots and no place in the
// view, so those go on: how many slots come behind the last start, against what a takeover leaves (planSlots)?
func TestReviewAwaySlotsBehindTheBound(t *testing.T) {
	w := newAwayWorld(t, 1000)
	w.open()
	w.mixes(3)
	w.agreed(0)
	from := w.head()
	w.move(0)
	t.Logf("a transaction that took effect has %d slots", w.head()-from)
	starts := w.nodes[roleA].r.roles.cfg.runs.starts
	starts.aheadSlots, starts.stopSlots = 20, 200
	w.leaves()
	n := 0
	w.until("word that C is away for too long", func() bool {
		n++
		w.asks(fmt.Sprint("filling ", n))
		return w.reported(roleA, "not every node has the starts")
	})
	last, _ := w.stores[roleA].Last()
	_, _, _, before := w.phases()
	refused, x := 0, &w.sessions[0]
	w.session = x.id
	for range 150 {
		x.issued++
		out, ok := ask(w.powerWorld, w.rename(x.issued, "nothing", "at all"))
		if !ok || out.State != fsapi.Rejected || out.Code == fsapi.AuthorityUnavailable {
			t.Logf("stopped by %+v", out)
			break
		}
		refused++
	}
	w.step2(20)
	now, _ := w.stores[roleA].Last()
	_, _, _, bytes := w.phases()
	behind := w.head() - last.Serial
	t.Logf("%d refused transactions behind the bound, %d slots behind the last start %d (now %d), %d bytes of the room at B, which is %d", refused, behind, last.Serial, now.Serial, bytes-before, 64<<20)
	if refused > 0 {
		t.Logf("the room at B would take about %d slots", uint64(64<<20)*(w.head()-last.Serial)/uint64(max(bytes, 1)))
	}
	agreed, _ := w.stores[roleA].Agreed()
	if at := w.head() - agreed.Serial; at > 200 || at < 80 {
		t.Errorf("the runs ended %d slots behind the agreed start", at)
	}
	if refused == 150 {
		t.Errorf("nothing stops them: %d slots behind the last start, and a takeover leaves %d behind the bound", behind, planSlots-planSlotsLeft-slotsAhead)
	}
}
