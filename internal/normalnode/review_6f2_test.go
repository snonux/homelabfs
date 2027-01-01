package normalnode

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/transport"
)

// newDueWorld is a mix world in which A makes a start each time that its stream grew by a few frames.
func newDueWorld(t *testing.T, seed uint64) *mix6f1 {
	return newDueWorldOver(newBelowWorld(t, seed, 10))
}

func newDueWorldOver(below *cutWorld) *mix6f1 {
	w := &mix6f1{cutWorld: below}
	edit := w.edit
	w.edit = func(m int, s *startsConfig) {
		edit(m, s)
		s.frames, s.pause = 8, 200*time.Millisecond
	}
	w.serve()
	w.readyChecked()
	return w
}

// provenAnswer is a node's word that it made the start that A asked for.
func provenAnswer(f transport.Frame) bool {
	if f.Kind != transport.NormalControl {
		return false
	}
	c, err := record.DecodeControl(f.Body)
	if err != nil {
		return false
	}
	_, answer := c.Payload.(record.OrderStartProven)
	return answer
}

// deaf loses each answer to a question for a start on its way to A, until the function that it gives is called.
func (w *mix6f1) deaf() (hears func()) {
	w.t.Helper()
	w.net.lose.set(provenAnswer)
	return func() { w.net.lose.set(func(transport.Frame) bool { return false }) }
}

// asked makes phase slots until A made a start on which not all agree.
func (w *mix6f1) asked() (serial uint64) {
	w.t.Helper()
	for range 20 {
		w.tries(0, "nothing", "at all")
		w.step2(20)
		last, _ := w.stores[roleA].Last()
		if agreed, _ := w.stores[roleA].Agreed(); agreed.Digest != last.Digest {
			return last.Serial
		}
	}
	w.t.Fatal("no start")
	return 0
}

func (w *mix6f1) head() uint64 { return w.closure().machine.Head().Slot.Serial }

// forgot is the slot of the start below which A's view gave up what it had, 0 while a run that may change it is under way.
func (w *startsWorld) forgot() uint64 {
	if s := w.svc[roleA].current().starts; s.run == nil || s.run.over() {
		return s.retired
	}
	return 0
}

// forgotten is forgot once no run is under way. It takes no step if there is none.
func (w *startsWorld) forgotten() uint64 {
	w.t.Helper()
	w.until("end of the run on a start", func() bool { s := w.svc[roleA].current().starts; return s.run == nil || s.run.over() })
	return w.svc[roleA].current().starts.retired
}

// A start at a phase slot is agreed while a write is on its way, which was granted behind later phase slots. The
// verifier's proof for the write must outlast what A proves before it forgets.
func TestReview6f2AWriteInFlightWhileAForgets(t *testing.T) {
	for _, earlier := range []int{0, 1} {
		t.Run(fmt.Sprint("starts before ", earlier), func(t *testing.T) {
			w := newDueWorld(t, 7500)
			w.writes(1)
			w.open()
			for range earlier { // what lies between the visible cut and the next start is forgotten in part then
				for range 8 {
					w.tries(0, "nothing", "at all")
				}
				at := w.agreed(w.closure().view.Frontiers().Visible.Slot.Serial)
				w.until("forgotten", func() bool { return w.forgot() >= at.Serial })
			}
			hears := w.deaf()
			at := w.asked()
			w.tries(0, "nothing", "at all")
			visible := w.closure().view.Frontiers().Visible
			t.Logf("visible %+v, start %d, head %d", visible.Slot.Serial, at, w.head())
			if at >= w.head() {
				t.Fatal("no slot behind the start")
			}
			w.a.handsOver.Store(false)
			w.beforeGrant = func(ownWrite) {
				hears()
				w.until("word that all agree", func() bool { now, _ := w.stores[roleA].Agreed(); return now.Serial >= at })
				hears, n := w.deaf(), 0
				defer hears()
				w.until("start below which A forgets", func() bool {
					n++
					return w.forgot() >= at || n > 1500
				})
				t.Logf("retired %d, stuck %v", w.forgot(), w.svc[roleA].current().starts.stuck.Load())
				w.a.handsOver.Store(true)
			}
			x, granted := w.own("in flight")
			w.beforeGrant = nil
			w.net.settle()
			if w.reported(roleA, "stay in memory") {
				w.mu.Lock()
				i := slices.IndexFunc(w.reports[roleA], func(r string) bool { return strings.Contains(r, "stay in memory") })
				t.Errorf("A could not forget below an agreed start: %s", w.reports[roleA][i])
				w.mu.Unlock()
			}
			if s := x.told(); !granted || x.err != nil || !effect(s) {
				w.step2(2000) // nothing that goes on by itself helps
				t.Fatalf("the write: granted %v, %v, state %v and then %v; A's machine %v; the carrier %v", granted, x.err, s.State, x.told().State, w.closure().machine.Stuck(), w.net.carriers[roleA].LastError())
			}
			w.writes(1)
			w.move(0)
			w.recovers()
		})
	}
}

// drive lets a transaction go as far as it comes.
func (w *mix6f1) drive() {
	w.t.Helper()
	for range 10 {
		w.net.settle()
		if err := w.closure().checkHolder(time.Now, time.Hour); err != nil {
			w.t.Fatal(err)
		}
	}
	w.net.settle()
}

// The last word of B about a write, or about a transaction, does not reach A for a while. All disks have the slot
// by then, and the nodes agree on a start with it, but A's view does not show it yet. That contradicts nothing.
func TestReview6f2AStartBeforeTheViewShowsItsLastSlot(t *testing.T) {
	for _, transaction := range []bool{false, true} {
		t.Run(fmt.Sprint("a transaction ", transaction), func(t *testing.T) {
			w := newDueWorld(t, 7700)
			w.writes(1)
			w.open()
			w.writes(3)
			hash := review6bHash(t, w.authority)
			one, two := w.nodes[roleA].launch.Node, w.nodes[roleB].launch.Node
			seen := 0
			frames := int32(0)
			if transaction {
				frames = 34 // B sends 36 for one: only its last slot matters here
			}
			for ; ; frames++ {
				w.roomy()
				before := w.closure().view.Frontiers().Visible.Slot.Serial
				var passed atomic.Int32
				w.net.lose.set(func(f transport.Frame) bool {
					return f.Source == two && f.Destination == one && !provenAnswer(f) && passed.Add(1) > frames
				})
				var over func() bool
				if transaction {
					x := &w.sessions[0]
					x.issued++
					number, step := x.issued, script[w.file%len(script)]
					w.session, w.file = x.id, w.file+1
					w.rename(number, step[0], step[1])
					w.drive()
					over = func() bool {
						out, ok := ask(w.powerWorld, w.rename(number, step[0], step[1]))
						return ok && out.State == fsapi.Committed
					}
				} else {
					x := w.asks(fmt.Sprint("late ", frames))
					over = func() bool { return effect(x.status()) }
				}
				w.net.settle()
				w.step2(100)
				lost := passed.Load() > frames
				agreed, _ := w.stores[roleA].Agreed()
				if v := w.closure().view.Frontiers().Visible.Slot.Serial; v == before && agreed.Authority == hash && agreed.Serial > before {
					seen++
				}
				if err := w.svc[roleA].current().starts.broken; err != nil {
					t.Fatalf("behind %d frames of B, start %d, visible slot %d: %v", frames, agreed.Serial, before, err)
				}
				w.net.lose.set(func(transport.Frame) bool { return false })
				w.reopen()
				w.until("answer", over)
				if !lost {
					break
				}
			}
			t.Logf("%d starts beyond the visible cut", seen)
			w.recovers()
		})
	}
}

// B notes that all agree on a start and is sealed before it forgets, or behind it. The seal is whole from that start
// on, a late order to forget takes nothing of it, and each recovery has the history of the full replay.
func TestReview6f2BSealedBetweenItsNoteAndTheForgetting(t *testing.T) {
	for _, forgets := range []bool{false, true} {
		t.Run(fmt.Sprint("forgets first ", forgets), func(t *testing.T) {
			w := &mix6f2{mix6f1: newDueWorld(t, 7800), r: rand.New(rand.NewPCG(1, 62)), lasts: map[fsapi.SessionID]asked6f2{}, n: map[string]int{}}
			hash, b := review6bHash(t, w.authority), w.nodes[roleB].launch.Node
			w.open()
			w.move(0)
			w.writes(1)
			first := w.agreed(0)
			w.until("B's note", func() bool { at, _ := w.stores[roleB].Agreed(); return at.Serial >= first.Serial })
			w.net.lose.set(func(f transport.Frame) bool { // B hears of no start any more
				c, err := record.DecodeControl(f.Body)
				if f.Destination != b || f.Kind != transport.NormalControl || err != nil {
					return false
				}
				_, order := c.Payload.(record.OrderStart)
				return order
			})
			w.move(0)
			w.more()
			known, _ := w.stores[roleB].Last()
			w.until("a start that B lacks", func() bool {
				at, _ := w.stores[roleA].Last()
				return at.Serial > max(first.Serial, known.Serial)
			})
			at, _ := w.stores[roleA].Last()
			w.tries(0, "nothing", "at all")
			w.keepsAlone(roleB, at)
			_, before, _, _ := w.phases()
			if forgets {
				if below, err := w.svc[roleB].forgetBelow(hash, at.Digest); below != at.Serial || err != nil {
					t.Fatal(below, err)
				}
			}
			_, after, _, _ := w.phases()
			if (after < before) != forgets {
				t.Fatalf("B had %d slots, and %d then", before, after)
			}
			whole, err := w.nodes[roleB].r.roles.partners.Seal(hash)
			if err != nil {
				t.Fatal(err)
			}
			if below, err := w.svc[roleB].forgetBelow(hash, at.Digest); below != 0 || !errors.Is(err, errSealed) {
				t.Fatalf("a sealed B forgets below %d: %v", below, err)
			}
			if again, err := w.nodes[roleB].r.roles.partners.Seal(hash); err != nil || len(again) != len(whole) {
				t.Fatalf("the seal had %d frames, and has %d: %v", len(whole), len(again), err)
			}
			w.stop2()
			w.cut(false)
			w.checks(false)
		})
	}
}

// keepsAlone lets node m prove the start at and every one before it, and keep them, as proveStart does before B forgets.
func (w *mix6f2) keepsAlone(m int, at keepstore.KeptStart) {
	w.t.Helper()
	all, err := w.stores[roleA].KeptIn(at.Authority)
	if err != nil {
		w.t.Fatal(err)
	}
	svc := w.svc[m]
	w.until("the frames of the start", func() bool {
		for _, k := range all {
			if _, has := w.stores[m].Digest(k.Authority, k.Serial); has || k.Serial > at.Serial {
				continue
			}
			p, err := svc.startProver(w.t.Context(), svc.current(), w.authority)
			if err != nil {
				w.t.Fatal(err)
			}
			if _, err := p.prove(w.t.Context(), w.authority, madeStart{Authority: k.Authority, Serial: k.Serial, Digest: k.Digest, Base: k.Predecessor}); err != nil {
				return false
			}
		}
		return true
	})
}

// asked6f2 is what the client of a session asked for last, and the answer.
type asked6f2 struct {
	number   uint64
	from, to string
	out      fsapi.TransactionOutcome
}

type mix6f2 struct {
	*mix6f1
	r     *rand.Rand
	lasts map[fsapi.SessionID]asked6f2
	n     map[string]int
}

func (w *mix6f2) steps() { w.step2(1 + w.r.IntN(40)) }

// losesAB loses what A and B say to each other behind the next frames, until heals, which begins another session.
func (w *mix6f2) losesAB(frames int) (heals func()) {
	one, two := w.nodes[roleA].launch.Node, w.nodes[roleB].launch.Node
	var passed atomic.Int32
	w.net.lose.set(func(f transport.Frame) bool {
		between := f.Source == one && f.Destination == two || f.Source == two && f.Destination == one
		return between && (f.Kind == transport.Data || f.Kind == transport.Accepted) && passed.Add(1) > int32(frames)
	})
	return func() {
		w.net.lose.set(func(transport.Frame) bool { return false })
		w.reopen()
	}
}

// begins asks for a transaction of session i. In a part of the cases what A and B say to each other is lost from some
// frame on, and the nodes go on with their starts meanwhile; then there is another session, and the client asks again.
func (w *mix6f2) begins(i int) {
	w.t.Helper()
	x := &w.sessions[i]
	w.session = x.id
	x.issued++
	a := asked6f2{number: x.issued, from: "nothing", to: "at all"}
	if w.r.IntN(2) == 0 {
		a.from, a.to = script[w.file%len(script)][0], script[w.file%len(script)][1]
		w.file++
	}
	tries := 0
	ask1 := func() bool {
		var ok bool
		if tries++; tries > 1000 {
			cl, s := w.closure(), w.svc[roleA].current().starts
			w.mu.Lock()
			defer w.mu.Unlock()
			if e := cl.runs.gate.refused.Load(); e != nil {
				w.t.Log(*e)
			}
			w.t.Fatalf("no answer behind %s: %+v; service %v, blocked %v, stuck %v, gate %v; starts %d stuck %v; carriers %v, %v; %s", strings.Join(w.log, ", "), a.out, cl.runs.service.Err(), cl.machine.RunsBlocked(), cl.machine.Stuck(),
				cl.runs.gate.refused.Load(), s.retired, s.stuck.Load(), w.net.carriers[roleA].LastError(), w.net.carriers[roleB].LastError(), strings.Join(slices.Compact(slices.Clone(w.reports[roleA])), "\n"))
		}
		a.out, ok = ask(w.powerWorld, w.rename(a.number, a.from, a.to))
		return ok && a.out.Code != fsapi.AuthorityUnavailable && a.out.State != fsapi.Pending && a.out.State != fsapi.Indeterminate
	}
	if w.r.IntN(3) == 0 {
		w.n["cut transactions"]++
		heals := w.losesAB(w.r.IntN(30))
		c := w.rename(a.number, a.from, a.to)
		w.drive()
		w.steps()
		select {
		case <-c.Done():
		default:
			w.n["open transactions"]++
		}
		heals()
		w.steps()
	}
	w.until("answer to a transaction", ask1)
	want := fsapi.Rejected
	if a.from != "nothing" {
		want = fsapi.Committed
	}
	if a.out.State != want {
		w.t.Fatalf("a transaction behind %s: %+v", strings.Join(w.log, ", "), a.out)
	}
	w.lasts[x.id] = a
	w.n[a.from]++
	w.well(fmt.Sprintf("transaction %d %s", i, a.from))
}

// pair is a write of C and one of A's own, each again under another name for as long as A has no room for it.
func (w *mix6f2) pair() {
	w.t.Helper()
	n := 0
	w.until("room for a write of C", func() bool {
		n++
		_, ok := w.toldC(w.asksOfC(fmt.Sprintf("of C %d %d", len(w.log), n)))
		return ok
	})
	w.until("room for a write of A", func() bool {
		n++
		return effect(w.asks(fmt.Sprintf("of A %d %d", len(w.log), n)).status())
	})
	w.n["pairs"]++
	w.n["refused for a while"] += n - 2
	w.well("pair")
}

// again asks for the last transaction of session i once more: the answer stays.
func (w *mix6f2) again(i int) {
	w.t.Helper()
	x := w.sessions[i]
	a, ok := w.lasts[x.id]
	if !ok || x.over >= a.number {
		return
	}
	w.session = x.id
	var out fsapi.TransactionOutcome
	w.until("answer to a repeat", func() bool {
		out, ok = ask(w.powerWorld, w.rename(a.number, a.from, a.to))
		return ok && out.Code != fsapi.AuthorityUnavailable
	})
	if !reflect.DeepEqual(out, a.out) {
		w.t.Fatalf("another answer behind %s: %+v, not %+v", strings.Join(w.log, ", "), out, a.out)
	}
	w.n["repeats"]++
}

// inFlight is an own write behind whose grant the nodes go on with their starts.
func (w *mix6f2) inFlight() {
	w.t.Helper()
	if len(w.lineage) > 1 || w.r.IntN(2) == 0 {
		heals := w.losesAB(w.r.IntN(8))
		x := w.asks(fmt.Sprint("in flight ", len(w.log)))
		w.steps()
		if s := x.status(); s.State != origin.Replied {
			w.n["open writes"]++
		}
		heals()
		w.until("answer to a write in flight", func() bool { return effect(x.status()) })
		w.n["in flight"]++
		w.well("in flight")
		return
	}
	w.a.handsOver.Store(false)
	w.beforeGrant = func(ownWrite) { w.steps(); w.a.handsOver.Store(true) }
	x, granted := w.own(fmt.Sprint("in flight ", len(w.log)))
	w.beforeGrant = nil
	w.a.handsOver.Store(true)
	w.net.settle()
	if s := x.told(); !granted || !effect(s) {
		w.t.Fatalf("a write in flight behind %s: %v, %v, %+v; %v", strings.Join(w.log, ", "), granted, x.err, s, w.net.carriers[roleA].LastError())
	}
	w.n["in flight"]++
	w.well("in flight")
}

// counts holds what A counts at B against what B has.
func (w *mix6f2) counts() {
	w.t.Helper()
	p, held := w.nodes[roleB].r.roles.partners.of(review6bHash(w.t, w.authority)), 0
	_ = p.Locked(w.t.Context(), func() error {
		for slots := reflect.ValueOf(p.Phases()).Elem().FieldByName("held").MapRange(); slots.Next(); {
			slot := slots.Value().Elem()
			for _, of := range []string{"grant", "fragment", "choice", "result"} { // A's; the acceptances are B's own
				held += slot.FieldByName(of).FieldByName("raw").Len()
			}
			held += slot.FieldByName("selection").Len()
		}
		return nil
	})
	_, _, _, bytes := w.phases()
	if int64(held) > bytes {
		w.t.Fatalf("B holds %d bytes of phases behind %s, and A counts %d", held, strings.Join(w.log, ", "), bytes)
	}
}

func TestReview6f2RandomMix(t *testing.T) {
	seeds := []uint64{1}
	if s, err := strconv.ParseUint(os.Getenv("REVIEW6F2"), 10, 64); err == nil {
		seeds = []uint64{s, s + 1, s + 2}
	}
	reviewRandomMix(t, seeds, newDueWorld)
}

// The same with both keys and room for a part of the answers only. Each write and each transaction gets its answer, whatever is lost meanwhile.
func TestRandomMixWhileAnswersGo(t *testing.T) {
	seeds := []uint64{1}
	if s, err := strconv.ParseUint(os.Getenv("REVIEW6F2"), 10, 64); err == nil {
		seeds = []uint64{s, s + 1, s + 2}
	}
	reviewRandomMix(t, seeds, func(t *testing.T, seed uint64) *mix6f1 { return newDueWorldOver(newNamedWorld(t, seed, 10, 60)) })
}

func reviewRandomMix(t *testing.T, seeds []uint64, world func(*testing.T, uint64) *mix6f1) {
	for _, seed := range seeds {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			w := &mix6f2{mix6f1: world(t, 7600+seed), r: rand.New(rand.NewPCG(seed, 62)), lasts: map[fsapi.SessionID]asked6f2{}, n: map[string]int{}}
			forgot := uint64(0)
			defer func() {
				if t.Failed() && w.svc[roleA] != nil && w.svc[roleA].current() != nil {
					s := w.svc[roleA].current().starts
					w.mu.Lock()
					defer w.mu.Unlock()
					t.Logf("behind %s: starts retired %d, stuck %v, broken %v; machine %v, %v; carriers %v, %v, %v; %d claims; %s", strings.Join(w.log, ", "), s.retired, s.stuck.Load(), s.broken, w.closure().machine.Stuck(), w.closure().machine.RunsBlocked(),
						w.net.carriers[roleA].LastError(), w.net.carriers[roleB].LastError(), w.net.carriers[roleC].LastError(), len(w.closure().view.Claims()), strings.Join(slices.Compact(slices.Clone(w.reports[roleA])), "\n"))
				}
			}()
			for life := range 2 {
				if life > 0 {
					w.serve()
					w.readyChecked()
					for _, x := range w.sessions { // the client comes back, which drives the first run
						if s, ok := ask(w.powerWorld, w.closure().runs.service.RegisterSession(w.request(x.id))); !ok || s.State != fsapi.SessionReady {
							t.Fatalf("a session in the next life: %+v", s)
						}
					}
				}
				both := w.r.IntN(2) == 0
				for range 30 {
					i := 0
					if len(w.sessions) > 0 {
						i = w.r.IntN(len(w.sessions))
					}
					w.drive() // the last run may still hold the order
					switch n := w.r.IntN(20); {
					case n < 2:
						w.pair()
					case n < 4:
						w.declined()
					case n < 6:
						w.inFlight()
					case n == 6:
						w.reopen()
					case n == 7:
						w.steps()
					case n == 8:
						w.deaf()
						w.steps()
						w.net.lose.set(func(transport.Frame) bool { return false })
					case len(w.sessions) == 0 || n == 9 && len(w.sessions) < 4:
						w.open()
					case n < 16:
						w.begins(i)
						w.again(w.r.IntN(len(w.sessions)))
					case n == 16:
						w.retire(i, false)
					case n == 17:
						w.retire(i, true)
					case n == 18:
						w.again(i)
					default:
						w.rounds()
						for m := range w.nodes {
							if err := w.trim(m); err != nil && !errors.Is(err, errTrimNoStart) {
								t.Fatal(m, err)
							}
						}
					}
					w.roomy()
					w.counts()
				}
				retired := w.forgotten()
				forgot += retired
				a, b, receipts, bytes := w.phases()
				t.Logf("%d slots answered by all, %d answers kept of %+v", w.svc[roleA].current().starts.dropped, len(w.closure().published.serials), w.closure().view.Ledger())
				t.Logf("life %d: both %v, head %d, retired %d; %d slots at A, %d at B, %d receipts, %d bytes; %v", life, both, w.head(), retired, a, b, receipts, bytes, w.n)
				w.stop2()
				w.cut(both)
				w.checks(both)
				w.stop()
			}
			if forgot == 0 {
				t.Fatal("nothing was forgotten")
			}
		})
	}
}

// checks holds each recovery against the full replay of all disks: from all stores of starts, and from each alone.
func (w *mix6f2) checks(both bool) {
	w.t.Helper()
	look5cOn(w.powerWorld)
	whole, err := w.find(func(e *runEvidence) {
		e.Starts, e.Copies, e.Ended = nil, nil, append(e.Ended, w.nodes[roleB].launch) // no seal is whole without the starts
		for i := range e.Disks {
			e.Disks[i].Root = w.untrimmed(i)
		}
	})
	if err != nil {
		w.t.Fatalf("the full replay behind %s: %v", strings.Join(w.log, ", "), err)
	}
	got, err := w.find(func(*runEvidence) {})
	if err != nil {
		w.t.Fatalf("behind %s: %v", strings.Join(w.log, ", "), err)
	}
	sameHistory(w.t, strings.Join(w.log, ", "), got, whole)
	if !both {
		if r := w.withoutA(); r.Baseline() != whole.history.Baseline() {
			w.t.Fatal("another history without A's disk")
		}
	}
	for i := range roles {
		one, err := w.find(func(e *runEvidence) { e.Starts = e.Starts[i : i+1] })
		if i == roleC && errors.Is(err, origintxn.ErrWaiting) { // B forgets only what A and B noted; C may not know it yet
			continue
		}
		if err != nil {
			w.t.Errorf("with the starts of node %d alone: %v", i, err)
			continue
		}
		sameHistory(w.t, fmt.Sprintf("the starts of node %d alone behind %s", i, strings.Join(w.log, ", ")), one, whole)
	}
}
