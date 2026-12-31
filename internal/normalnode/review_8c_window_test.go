package normalnode

import (
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// takes8c is takes8b at a node that promised itself to an attempt.
func (k *keeping) takes8c(file string, promised record.UUID) error {
	k.t.Helper()
	r := k.reportOf(roleB)
	r.copies = r.openCopies
	r.promise = record.TransitionPromise{PredecessorAuthority: k.promise.PredecessorAuthority}
	r.promised = promised
	return r.takeJournals(k.t.Context(), k.promise.PredecessorAuthority, file)
}

func (m *pairMix) another8c(n byte) {
	m.promise.Transition, m.promise.Epoch, m.promise.Term = id(n), m.promise.Epoch+1, m.promise.Term+1
}

// The right file comes between S5 and M4. The launch that made the report takes nothing, and its attempt goes on. One behind it takes the
// file, and is asked nothing of that attempt any more (promiseOf); if it was, B would write nothing of a choice. Then another one has every answered write.
func TestReview8cTheRightFileBetweenS5AndM4(t *testing.T) {
	for _, atC := range []bool{false, true} { // C wrote its recovery already
		for _, again := range []bool{false, true} {
			t.Run(fmt.Sprintf("C chose %v, B started again %v", atC, again), func(t *testing.T) {
				m, old, right, _, frames, last := twoFiles8b(t, 14200)
				if err := m.takes8b(old); err != nil {
					t.Fatal(err)
				}
				m.promise.Exclusions = []record.NormalRef{refOf7c(t, frames[selectionsIn(t, frames[:last])[0]])}
				first := m.promise.Transition
				x := m.asks7c()
				if err := x.toS5(); err != nil {
					t.Fatal(err)
				}
				said, err := x.says(record.ReportSelect, 1)
				if err != nil {
					t.Fatal(err)
				}
				x.q.Agreed = &said
				if atC {
					if _, err := x.says(record.ReportRecover, 1); err != nil {
						t.Fatal(err)
					}
				}
				before := m.looksAt(roleB, m.old).work
				if !again {
					if err := m.takes8c(right, first); !errors.Is(err, segment.ErrWorkEnded) {
						t.Fatalf("the launch of the report: %v", err)
					}
					if now := m.looksAt(roleB, m.old).work; now != before {
						t.Fatalf("%d of work, %d before", now, before)
					}
					if err := x.toM4(); err != nil {
						t.Fatalf("the attempt does not go on: %v", err)
					}
					return
				}
				m.next8b(roleB, 233)
				if err := m.takes8c(right, first); err != nil {
					t.Fatalf("the launch behind: %v", err)
				}
				node := m.choosingNode(roleB)
				node.copies = node.openCopies
				for _, what := range []uint8{record.ReportSelect, record.ReportRecover, record.ReportView} {
					_, err := node.chosen(t.Context(), what, x.q)
					t.Logf("ask %d at B: %v", what, err)
					if err == nil {
						t.Fatal("B goes on with the attempt")
					}
				}
				if d := m.looksAt(roleB, m.old); len(d.chose) > 0 {
					t.Fatalf("B chose %v", d.chose)
				}
				m.another8c(202)
				x = m.asks7c()
				if err := errors.Join(x.toS5(), x.toM4()); err != nil {
					t.Fatal(err)
				}
				m.judge8b(x)
			})
		}
	}
}

// B's power goes at each sync of L1 to M4. Whatever it then does with the right file, under this attempt or the next: once its recovery is on
// the disk nothing changes under the attempt, and with another promise the file is always taken and every answered write is there.
func TestReview8cACutOfBWithinTheChoice(t *testing.T) {
	refused, taken := 0, 0
	for cut, done := 1, false; !done; cut++ {
		m, old, right, _, frames, last := twoFiles8b(t, 14210)
		if err := m.takes8b(old); err != nil {
			t.Fatal(err)
		}
		m.promise.Exclusions = []record.NormalRef{refOf7c(t, frames[selectionsIn(t, frames[:last])[0]])}
		first := m.promise.Transition
		x := m.asks7c()
		if err := x.toS5(); err != nil {
			t.Fatal(err)
		}
		p := m.power[roleB]
		p.mu.Lock()
		p.at = p.syncs + cut
		p.mu.Unlock()
		done = x.toM4() == nil // then it goes behind the last one
		m.next8b(roleB, 233)
		before := m.looksAt(roleB, m.old)
		err := m.takes8c(right, first)
		after := m.looksAt(roleB, m.old)
		if has := len(before.chose) > 0; has != (err != nil) || has && after.work != before.work {
			t.Fatalf("cut %d: chose %v, %v, work %d and %d", cut, before.chose, err, before.work, after.work)
		}
		if err != nil {
			refused++
		} else {
			taken++
		}
		m.another8c(202)
		if err := m.takes8c(right, m.promise.Transition); err != nil {
			t.Fatalf("cut %d, under the next promise: %v", cut, err)
		}
		m.next8b(roleC, 234)
		x = m.asks7c()
		if err := errors.Join(x.toS5(), x.toM4()); err != nil {
			t.Fatalf("cut %d: %v", cut, err)
		}
		m.judge8b(x)
	}
	t.Logf("%d refused, %d taken", refused, taken)
	if refused == 0 || taken == 0 {
		t.Error("it does not reach the rule")
	}
}

// Two attempts chose one behind the other by the old file. Only the promise of a third lets the right one in.
func TestReview8cTwoAttemptsChose(t *testing.T) {
	m, old, right, _, frames, last := twoFiles8b(t, 14220)
	if err := m.takes8b(old); err != nil {
		t.Fatal(err)
	}
	m.promise.Exclusions = []record.NormalRef{refOf7c(t, frames[selectionsIn(t, frames[:last])[0]])}
	for n := range byte(2) {
		x := m.asks7c()
		if err := errors.Join(x.toS5(), x.toM4()); err != nil {
			t.Fatal(err)
		}
		m.next8b(roleB, 233+2*n)
		m.next8b(roleC, 234+2*n)
		for _, promised := range []record.UUID{m.promise.Transition, {}} {
			if err := m.takes8c(right, promised); err == nil {
				t.Fatalf("taken under attempt %d", n)
			}
		}
		if err := m.takes8c(old, m.promise.Transition); err == nil { // it has the same ends as the record, and nothing changes
			t.Log("the old one again: nothing new")
		}
		m.another8c(202 + n)
	}
	if err := m.takes8c(right, m.promise.Transition); err != nil {
		t.Fatal(err)
	}
	x := m.asks7c()
	if err := errors.Join(x.toS5(), x.toM4()); err != nil {
		t.Fatal(err)
	}
	m.judge8b(x)
}
