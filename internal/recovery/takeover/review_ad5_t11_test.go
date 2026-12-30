package takeover

// Attacks of the independent review of T11 (docs/reviews/REVIEW-ad5-t11.md).

import (
	"context"
	"crypto/sha256"
	"fmt"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// slowNode answers as the door and nodeReport do: one work at a time, BUSY meanwhile, and what is done is kept under its
// question. An ask with another Look gets that once the node has read its disk again (normalnode.keptChoice, the cure of H1;
// before it, what was done was kept under the digest of its ask alone). The time is that of the controller's pauses and of one ask.
type slowNode struct {
	at      record.Launch
	now     time.Duration
	needs   time.Duration        // to choose
	reads   time.Duration        // the disk
	made    map[record.Hash]bool // the questions that are answered
	what    record.Hash
	running *record.Hash
	until   time.Duration
	left    map[record.Hash]bool // one, as reportMemory.parts.in
	begun   int
}

func (n *slowNode) ask(_ context.Context, q ReportCall) (record.ReportPart, error) {
	const oneAsk = 6 * time.Second
	busy := record.ReportPart{Ask: q.Ask.Ask, By: n.at, State: record.ReportBusy}
	if n.running != nil && n.now >= n.until {
		n.made = map[record.Hash]bool{n.what: true}
		n.left, n.running = map[record.Hash]bool{*n.running: true}, nil
	}
	if n.running != nil {
		return busy, nil // the place is taken: at once
	}
	if n.left[q.Ask.Digest] {
		raw, err := record.EncodeReportChosen(record.ReportChosen{Through: 9, Cut: record.Hash{1}, Recovery: record.Hash{1}, History: record.Hash{1}, Ledger: record.Hash{1}})
		return wholePart(n.at, q, raw), err
	}
	asked, err := record.DecodeReportChoice(q.Ask.Bytes)
	if err != nil {
		return busy, err
	}
	asked.Look = record.UUID{}
	n.what = sha256.Sum256(fmt.Appendf(nil, "%+v", asked))
	if n.running, n.until = new(q.Ask.Digest), n.now+n.reads; !n.made[n.what] {
		n.begun, n.until = n.begun+1, n.until+n.needs
	}
	n.now += oneAsk
	return busy, nil
}

func wholePart(by record.Launch, q ReportCall, raw []byte) record.ReportPart {
	p := record.ReportPart{Ask: q.Ask.Ask, By: by, State: record.ReportTold}
	p.Bytes, p.Total, p.Digest = raw, uint64(len(raw)), sha256.Sum256(raw)
	return p
}

// A choice that takes longer than one try of the controller waits (about three minutes) has to end once the node is done. Each try has a
// new Look, so another digest, and the node throws away what it made for the one before.
func TestReviewT11AChoiceLongerThanOneTryEnds(t *testing.T) {
	d := surveyed3(t)
	n := &slowNode{at: launch(nodeB, lifeB), needs: 5 * time.Minute, reads: time.Minute}
	id := byte(0)
	c := Courier{Ask: n.ask, NewID: func() (record.UUID, error) { id++; return record.UUID{6: 0x40, 8: 0x80, 14: id, 15: 1}, nil },
		Wait: func(_ context.Context, p time.Duration) error { n.now += p; return nil }}
	q := record.ReportChoice{Survey: record.Hash{1}, Successor: d.authority}
	var err error
	for try := range 12 {
		if _, err = c.Choice(t.Context(), record.ReportSelect, n.at, q); err == nil {
			t.Logf("done at try %d, after %v", try+1, n.now)
			if n.begun != 1 {
				t.Fatalf("the node made it %d times", n.begun)
			}
			return
		}
	}
	t.Fatalf("after %v and %d times the same work: %v", n.now, n.begun, err)
}
