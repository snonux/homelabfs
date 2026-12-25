package sequencer_test

import (
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/origintxn"
)

// Review of r15 slice 4d-4 (0858cadd), my own attacks. Report: REVIEW-r15-4d4-look.md.

// lookRename is rename with the direction given, so that runs in a row all have work.
func (w *crashWorld) lookRename(o *crashNode, number uint64) {
	from, to := record.Endpoint{Volume: volume, View: uid(55), Components: []string{"a"}}, record.Endpoint{Volume: second, View: uid(55), Components: []string{"b"}}
	if number%2 == 0 {
		from, to = to, from
	}
	r := origintxn.Request{Origin: o.launch, Session: uid(byte(220 + o.at)), Operation: w.op(o), Credentials: record.Credentials{UID: 1000, GID: 1000},
		Original: record.OriginalRequest{Version: 1, ID: record.RequestID{Session: w.session, Number: number}, Operation: 1, Replacement: 1, Source: from, Destination: to}}
	w.requests[number] = r
	w.seq.Execute(r)
}

// lookReserve is the reserve of A's stream of v.
func (w *crashWorld) lookReserve(v record.UUID) segment.ReserveState {
	w.t.Helper()
	a := w.nodes[inA]
	a.mu.Lock()
	defer a.mu.Unlock()
	src, err := a.source(w.journal(a.launch.Node, v))
	if err != nil {
		w.t.Fatal(err)
	}
	return src.Reserve()
}

// Attack 1, two runs and more: the room of a run is known by the kind of its frames, not by
// the run. So a frame that an ended run still owes could take the room of the next one, and
// a slot that an ended run leaves open is owed for ever. Here runs of A's own follow each
// other, one by one and two at a time, alone and with other work that takes all it may
// between any two steps. Each run ends or is refused before its first grant; after each
// one nothing is owed in either stream of A; and without other work the stream never gets
// too full for the next one.
func TestLook4d4RunsInARow(t *testing.T) {
	for _, pairs := range []bool{false, true} {
		for _, fill := range []int{0, 1, 1 << 20} {
			t.Run(fmt.Sprintf("pairs %v, fill %d", pairs, fill), func(t *testing.T) {
				t.Parallel()
				w := aFullA(t, func() error { return nil })
				done, refused := 0, 0
				for number := uint64(1); number <= 12; number++ {
					before := len(w.slots())
					_ = before
					w.lookRename(w.nodes[inA], number)
					last := number
					if pairs {
						number++
						last = number
						w.lookRename(w.nodes[inA], number)
					}
					for w.move() {
						if fill > 0 {
							w.fill(volume, fill)
							w.fill(second, fill)
						}
					}
					if w.seq.Err() != nil || w.errs() != "" {
						t.Fatalf("request %d: engine %v, %s", number, w.seq.Err(), w.errs())
					}
					first := last
					if pairs {
						first--
					}
					granted := 0
					for n := first; n <= last; n++ {
						switch told := w.told[n]; {
						case told.State == origintxn.Committed:
							done++
							granted += 12
						case told.State == origintxn.Unknown: // refused before its first grant
							refused++
						default:
							t.Fatalf("request %d: %+v", n, told)
						}
					}
					if got := len(w.slots()) - before; got != granted {
						t.Fatalf("requests %d to %d: %d slots, and %d of runs that ended", first, last, got, granted)
					}
					for _, v := range []record.UUID{volume, second} {
						if r := w.lookReserve(v); r.Open != 0 || r.Owed != 0 || r.Short {
							t.Fatalf("after request %d the stream of %x still owes: %+v", number, v[15], r)
						}
					}
				}
				t.Logf("%d done, %d refused", done, refused)
				if done == 0 && fill <= 1 || fill == 0 && done < 6 {
					t.Fatalf("only %d runs went to their end", done)
				}
			})
		}
	}
}

// Attack on RunGate with a successor: the gate answers for runs of A's own only, and a
// first run is asked again and again, never refused. A successor's first run carries what
// an earlier authority left, whose origin is an earlier launch. Here A, with the daemon's
// gate, dies at the steps of a rename of its own, and the next A (the same node, or B) has
// the daemon's gate too. The run that resumes must get through the gate: else a decided
// COMMIT stays unfinished and A refuses every read, for good.
func TestLook4d4TheGateAndASuccessorsFirstRun(t *testing.T) {
	for _, next := range [][2]int{{inA, inB}, {inB, inA}} {
		t.Run(fmt.Sprintf("next A is node %d", next[0]), func(t *testing.T) {
			t.Parallel()
			resumed, unfinished := 0, 0
			for k := 1; ; k += 3 {
				w := aFullA(t, func() error { return nil })
				w.rename(w.nodes[inA], 1)
				ended := false
				for range k {
					ended = ended || !w.move()
				}
				w.crash(w.nodes[inA])
				decided := w.decisions()
				if err := w.takeover(next[0], next[1]); err != nil {
					t.Fatalf("after message %d: %v", k, err)
				}
				for range 3000 {
					if !w.move() {
						break
					}
				}
				if err := w.machine.Unfinished(); err != nil {
					unfinished++
					t.Errorf("after message %d (decided %v) the successor does not finish: %v; the gate: %v", k, decided, err, w.gate.(interface{ Refused() error }).Refused())
					continue
				}
				// as crashWorld.finish, but all through the new A: the gate takes no work of others
				now := w.node(w.authority.Sequencer)
				if w.seq.Err() != nil || w.errs() != "" || w.seq.Resuming() || w.plans.shut {
					t.Fatalf("after message %d: engine %v, %s, resuming %v", k, w.seq.Err(), w.errs(), w.seq.Resuming())
				}
				if !w.seq.SessionOpen(w.session) || !w.seq.AffinityOpen() {
					w.setup(now)
					w.settle()
				}
				w.rename(now, 1)
				w.settle()
				visible := 0
				for _, n := range w.plans.visible {
					if n == 1 {
						visible++
					}
				}
				told, ok := w.told[1]
				commit, fixed := decided[1]
				if !ok || (told.State == origintxn.Committed) != (visible == 1) || visible > 1 || fixed && commit != (told.State == origintxn.Committed) {
					t.Fatalf("after message %d: answer %+v (%v), visible %d times, decided %v (%v); engine %v, %s; gate %v", k, told.State, ok, visible, commit, fixed, w.seq.Err(), w.errs(), w.gate.(interface{ Refused() error }).Refused())
				}
				w.slots()
				resumed++
				if ended || unfinished > 2 {
					break
				}
			}
			t.Logf("%d resumed, %d left unfinished", resumed, unfinished)
		})
	}
}
