package origintxn

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Attack of the independent review of ad5 T4: a client has the answer COMMITTED, then the
// origin's disk loses its end and A's memory is gone. Recover holds the short journal
// against the other disks. It counts how often a told commit is silently not in the
// recovered history, and in how many of these another disk still names a lost frame. Before
// the cure (F2) that was 6 of 6. These six did not lose the commit: with so few frames only the
// result is gone, and the successor finishes the open commit (review of F2). See
// TestPartOfTheLedgerStillShowsTheLoss for losses that reach the decision.
func TestReviewRecoverRefusesToLoseATransactionThatWasAnswered(t *testing.T) {
	rid := func(w *world) record.RequestID { return record.RequestID{Session: w.session, Number: 2} }
	silent, named, refused := 0, 0, 0
	t.Parallel()
	for i, c := range scenarios[:2] {
		for drop := 1; drop < 5; drop++ {
			w := decided(t, c)
			for w.told[rid(w)].State != Committed && w.move() {
			}
			if w.told[rid(w)].State != Committed {
				break
			}
			w.crash(w.la)
			w.crash(w.lb)
			log := w.logs[w.lw]
			if i == 1 {
				log = w.logs[w.la]
			}
			if drop >= len(log.durable) {
				break
			}
			lost := log.durable[len(log.durable)-drop:]
			log.durable = log.durable[:len(log.durable)-drop]
			r, err := Recover(w.input(w.next(w.la, w.lb)))
			if err != nil {
				refused++
				continue
			}
			if slices.ContainsFunc(r.Visible(), func(x RecoveredTransaction) bool { return x.ID.Request == rid(w) }) {
				continue
			}
			silent++
			t.Logf("scenario %d, %d frames lost: request 2 was answered and is not in the history", i, drop)
			if w.names(t, lost) {
				named++
			}
		}
	}
	t.Logf("silent %d (another disk names a lost frame in %d), refused %d", silent, named, refused)
	if silent != 0 || refused != 6 {
		t.Fatal("an answered commit is lost silently")
	}
}

// names reports whether a frame on any disk names one of lost by its hash.
func (w *world) names(t *testing.T, lost [][]byte) bool {
	t.Helper()
	for _, raw := range lost {
		ref, err := record.NormalReference(raw)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range w.nodes() {
			for _, frame := range w.logs[l].durable {
				if slices.ContainsFunc(windows(frame, len(ref.SHA256)), func(b []byte) bool { return slices.Equal(b, ref.SHA256[:]) }) {
					return true
				}
			}
		}
	}
	return false
}

func windows(b []byte, n int) (out [][]byte) {
	for i := 0; i+n <= len(b); i++ {
		out = append(out, b[i:i+n])
	}
	return out
}
