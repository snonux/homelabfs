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
