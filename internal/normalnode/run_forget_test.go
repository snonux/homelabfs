package normalnode

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
)

// newForgetWorld is a mix world whose B has room for the phases of a few transactions only.
func newForgetWorld(t *testing.T, seed uint64, phases int64) *mix6f1 {
	return newForgetWorldOver(newBelowWorld(t, seed, 10), phases)
}

func newForgetWorldOver(below *cutWorld, phases int64) *mix6f1 {
	w := &mix6f1{cutWorld: below}
	edit := w.edit
	w.edit = func(m int, s *startsConfig) {
		edit(m, s)
		w.nodes[m].r.roles.cfg.runs.phases = phases
	}
	w.serve()
	w.readyChecked()
	return w
}

// phases is what A's engine and B's roles hold: phase slots at A and at B, receipts at B, and the bytes that A counts at B.
func (w *mix6f1) phases() (a, b, receipts int, bytes int64) {
	w.t.Helper()
	cl := w.closure()
	p := w.nodes[roleB].r.roles.partners.of(review6bHash(w.t, w.authority))
	_ = p.Locked(w.t.Context(), func() error {
		b, receipts = p.Phases().Slots(), len(p.receipts.choices)
		return nil
	})
	_ = cl.serial.Sequence(w.t.Context(), func(ctx context.Context) error {
		a, bytes = len(cl.runs.service.Frames().(*origintxn.Sequencer).Issued()), cl.machine.RunBytes()
		return nil
	})
	return a, b, receipts, bytes
}

// tries asks for a rename until there is room for it, and gives the outcome.
func (w *mix6f1) tries(i int, from, to string) (out fsapi.TransactionOutcome) {
	w.t.Helper()
	x := &w.sessions[i]
	x.issued++
	w.session = x.id
	w.until("room for a transaction", func() bool {
		out, _ = ask(w.powerWorld, w.rename(x.issued, from, to))
		return out.Code != fsapi.AuthorityUnavailable
	})
	w.well(fmt.Sprint("try ", from))
	return out
}

// Transactions alone, far more of them than B has room for: some move a file, and the others change nothing, so that
// the view stays where it was and only the verifier's proof leads over what A forgot.
func TestTransactionsGoOnBeyondTheRoomForPhases(t *testing.T) {
	const phases = 2 << 20
	w := newForgetWorld(t, 7400, phases)
	w.writes(1)
	w.open()
	var fell [2]int
	last := int64(0)
	for n := range 130 {
		if n < 30 {
			if out := w.tries(0, script[n%3][0], script[n%3][1]); out.State != fsapi.Committed {
				t.Fatalf("%d: %+v", n, out)
			}
		} else if out := w.tries(0, "nothing", "at all"); out.State != fsapi.Rejected {
			t.Fatalf("%d: %+v", n, out)
		}
		a, b, _, bytes := w.phases()
		if a -= int(w.sessions[0].issued); max(a, b) > 170 || bytes > phases { // the next floor names each result
			t.Fatalf("%d: %d slots at A, %d at B, %d bytes", n, a, b, bytes)
		}
		if bytes < last {
			fell[min(n/30, 1)]++
		}
		last = bytes
	}
	if fell[0] == 0 || fell[1] == 0 {
		t.Fatalf("B's room was given back %v times", fell)
	}
	w.retire(0, false)
	for range 30 {
		w.tries(0, "nothing", "at all")
	}
	if out := w.tries(0, script[0][0], script[0][1]); out.State != fsapi.Committed { // 30 moves are ten times the script
		t.Fatalf("the last one: %+v", out)
	}
	w.recovers()
}

// B keeps the receipts of A's own writes above the last start alone, and what comes late of a slot below it gets no answer
// and does no harm. A dies then, with its disk or without: what B sealed, and the starts, have every write.
func TestOwnWritesGoOnBeyondTheReceiptsOfB(t *testing.T) {
	for _, lost := range []bool{false, true} {
		t.Run(fmt.Sprint("A's disk is lost ", lost), func(t *testing.T) {
			w := newForgetWorld(t, 7401, 0)
			hash := review6bHash(t, w.authority)
			b := w.nodes[roleB].r
			b.roles.partners.of(hash).receipts.limit = 12
			w.open()
			var early []byte
			for n := range 30 {
				w.more()
				w.roomy()
				if n%5 == 0 {
					w.move(0)
				}
				if early == nil {
					for _, choice := range b.roles.partners.of(hash).receipts.choices {
						early = choice
					}
				}
			}
			a, atB, receipts, _ := w.phases()
			if receipts > 12 || receipts == 0 || atB > 40 || a > 60 {
				t.Fatalf("%d receipts and %d slots at B, %d at A", receipts, atB, a)
			}
			p := b.roles.partners.of(hash)
			ref, err := record.NormalReference(early)
			if err != nil || !p.receipts.late(ref) || p.receipts.answers[ref] != nil {
				t.Fatalf("the choice of the first write is not forgotten: %v", err)
			}
			header := w.net.b.header(roleA, roleB)
			for range ownWaiting + 1 {
				if mine, err := b.partnerData(t.Context(), header, ref, early); !mine || err != nil {
					t.Fatal(mine, err)
				}
				if mine, err := b.partnerDurable(t.Context(), header, record.Durable{Stream: ref.Stream, Through: ref.Sequence, Last: ref}); !mine || err != nil {
					t.Fatal(mine, err)
				}
			}
			w.more()
			w.stop2()
			w.cut(false)
			look5cOn(w.powerWorld)
			// The full replay is that of A's whole disk, as if B had died too: its seal alone, without the starts, is not whole.
			whole, err := w.find(func(e *runEvidence) {
				e.Starts, e.Copies, e.Ended = nil, nil, append(e.Ended, w.nodes[roleB].launch)
				for i := range e.Disks {
					e.Disks[i].Root = w.untrimmed(i)
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			got, err := w.find(func(*runEvidence) {})
			if err != nil {
				t.Fatal(err)
			}
			sameHistory(t, "from the starts", got, whole)
			if lost { // a node serves nothing without A's ledger, but what B sealed and the starts have all
				if r := w.withoutA(); r.Baseline() != whole.history.Baseline() || len(r.Unledgered()) != 1 {
					t.Fatal("another history without A's disk")
				}
			}
			if _, err := w.find(func(e *runEvidence) { e.Starts = nil }); !errors.Is(err, origintxn.ErrWaiting) {
				t.Fatalf("without the starts: %v", err)
			}
		})
	}
}

// withoutA is what the engine recovers from the starts, B's seal and the disks of B and C.
func (w *mix6f1) withoutA() *origintxn.Recovered {
	w.t.Helper()
	ctx, s := w.t.Context(), w.nodes[roleA].r.roles
	w.lineage = append(w.lineage, w.authority)
	defer func() { w.lineage = w.lineage[:len(w.lineage)-1] }()
	e, err := w.evidence(ctx, w.authority)
	if err != nil {
		w.t.Fatal(err)
	}
	e.Disks = slices.Delete(e.Disks, roleA, roleA+1)
	_, _, baseline, err := s.captured(ctx, e.Predecessors[0])
	if err != nil {
		w.t.Fatal(err)
	}
	start, _, err := e.agreedStart(ctx)
	if err != nil {
		w.t.Fatal(err)
	}
	in, _, _, err := s.runInput(ctx, s.cfg.Journals.(*SharedJournals).limits, w.authority, e, baseline, start)
	if err != nil {
		w.t.Fatal(err)
	}
	r, err := origintxn.Recover(in)
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}
