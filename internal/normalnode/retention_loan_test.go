package normalnode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// timedModel is three nodes under a clock that the test moves by one second a
// step. Deliveries read each frame once, so the default limits can be used up.
type timedModel struct {
	*fullModel
	cursors map[[2]*fullNode]*segment.OriginCursor
}

func newTimedModel(t *testing.T, limits segment.OriginLimits, loan bool) *timedModel {
	m := &fullModel{t: t, limits: limits, loan: loan, timed: true}
	return &timedModel{fullModel: m.start(), cursors: map[[2]*fullNode]*segment.OriginCursor{}}
}

// second is one second: every node gets what is new and writes its due
// checkpoints.
func (m *timedModel) second() {
	m.t.Helper()
	m.clock = m.clock.Add(time.Second)
	for _, from := range m.nodes {
		for _, to := range m.nodes {
			if from != to {
				m.deliverNew(from, to)
			}
		}
	}
	for _, n := range m.nodes {
		m.flush(n)
	}
}

func (m *timedModel) deliverNew(from, to *fullNode) {
	m.t.Helper()
	ctx, key := context.Background(), [2]*fullNode{from, to}
	if m.cursors[key] == nil {
		c, err := from.src.Cursor(ctx, nil)
		if err != nil {
			m.t.Fatal(err)
		}
		m.cursors[key] = c
	}
	for {
		b, ref, err := m.cursors[key].Next(ctx)
		if errors.Is(err, io.EOF) {
			return
		}
		if err != nil {
			m.t.Fatal(err)
		}
		if rep, err := to.rcv.Ingest(ctx, from.id, b); err != nil || rep.Action != receiver.Appended && rep.Action != receiver.Duplicate {
			m.t.Fatalf("deliver %d: %+v %v", ref.Sequence, rep, err)
		}
	}
}

// crash is a power cut of n, which goes on with the same journal.
func (m *timedModel) crash(n *fullNode) {
	m.restart(n)
	clear(m.cursors)
}

// unconfirmed describes the first stream of which a node has not confirmed all
// that it was given, or is empty. Trailing checkpoints are not owed, so what
// counts is whether a checkpoint is due.
func (m *fullModel) unconfirmed() string {
	for _, from := range m.nodes {
		for _, to := range m.nodes {
			if st := to.rcv.Status(from.stream); from != to && (st.Pending || st.Blocked || st.State != receiver.StateOK || st.CheckpointThrough == 0) {
				return fmt.Sprintf("node %d of node %d's stream: %+v", to.id[15], from.id[15], st)
			}
		}
	}
	return ""
}

// Two nodes write one frame a second for eleven minutes and the third one every
// three minutes, at the default limits and without any trim. Every node
// confirms every frame within the second, also after a power cut of the quiet
// one. Without the loan the quiet node stops in less than five minutes, and the
// two writers later too: they write less than seven frames for each checkpoint.
func TestQuietReceiverKeepsConfirmingForMinutes(t *testing.T) {
	const seconds = 11 * 60
	for _, loan := range []bool{false, true} {
		t.Run(fmt.Sprintf("loan %v", loan), func(t *testing.T) {
			t.Parallel()
			m := newTimedModel(t, segment.OriginLimits{}, loan)
			a, b, quiet := m.nodes[0], m.nodes[1], m.nodes[2]
			stopped, why := 0, ""
			for s := 1; s <= seconds && stopped == 0; s++ {
				m.write(a)
				m.write(b)
				if s%180 == 1 {
					m.write(quiet)
				}
				if s == 400 {
					m.crash(quiet)
				}
				if m.second(); m.unconfirmed() != "" {
					stopped, why = s, m.unconfirmed()
				}
			}
			switch {
			case loan && stopped != 0:
				t.Fatalf("second %d: %s", stopped, why)
			case !loan && (stopped == 0 || stopped > 5*60):
				t.Fatalf("the budget alone lasted %d seconds, so this test shows nothing", stopped)
			}
			t.Logf("stopped at second %d (0: never) %s", stopped, why)
		})
	}
}

// The quiet node borrows while the third node is away and nothing can be
// trimmed, until the loan is used up. Once the third is back, trims run and
// give the loan back: the quiet node confirms on, longer than one loan lasts.
func TestTrimsRenewTheLoan(t *testing.T) {
	limits := segment.OriginLimits{Instance: segment.Limits{Segments: 16, Bytes: 1 << 20}, Instances: 64} // a loan of 32
	m := (&fullModel{t: t, limits: limits, loan: true}).start()
	busy, quiet, away := m.nodes[0], m.nodes[1], m.nodes[2]
	m.round()
	for cycle := range 4 {
		away.away = true
		blocked := false
		for range 120 {
			m.write(busy)
			m.round()
			blocked = blocked || quiet.rcv.Status(busy.stream).Blocked
		}
		if !blocked {
			t.Fatalf("cycle %d: the loan was never used up, so this test shows nothing", cycle)
		}
		before := quiet.trims
		m.drain(fmt.Sprintf("cycle %d", cycle))
		for range 4 {
			m.round()
		}
		if why := m.unconfirmed(); why != "" || quiet.trims == before {
			t.Fatalf("cycle %d: %d trims of the quiet stream, %s", cycle, quiet.trims-before, why)
		}
	}
}

// A snapshot record in the quiet node's stream holds every instance from its own
// on until the record book has it (task qb5). The loan is counted from what is
// retained, so until then no trim gives it back, though everyone is there.
func TestSnapshotRecordKeepsTheLoan(t *testing.T) {
	limits := segment.OriginLimits{Instance: segment.Limits{Segments: 16, Bytes: 1 << 20}, Instances: 64} // a loan of 32
	for name, book := range map[string]SnapshotRecords{"no book": nil, "book without it": &heldRecords{}, "book": &heldRecords{n: -1}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := (&fullModel{t: t, limits: limits, loan: true, records: book}).start()
			quiet, busy := m.nodes[0], m.nodes[1]
			m.write(quiet)
			m.writeSnapshotRecord(quiet)
			blocked := 0
			for i := 1; i <= 200 && blocked == 0; i++ {
				m.write(busy)
				if m.round(); m.loanUsedUp() {
					blocked = i
				}
			}
			if kept := name != "book"; kept != (blocked > 0) || kept != (quiet.trims == 0) {
				t.Fatalf("the loan was used up at frame %d (0: never), after %d trims", blocked, quiet.trims)
			}
			t.Logf("used up at frame %d (0: never), %d trims", blocked, quiet.trims)
		})
	}
}

func (m *fullModel) writeSnapshotRecord(n *fullNode) {
	m.t.Helper()
	r := ownSnapshotRecord()
	r.Stream, r.Sequence, r.Operation, r.Creator = n.stream, nextSeq(n.src), r.Payload.(record.BackupRelease).Set, n.self
	b, err := record.EncodeNormal(r)
	if err != nil {
		m.t.Fatal(err)
	}
	if _, err := n.src.Append(context.Background(), b); err != nil {
		m.t.Fatal(err)
	}
}

// Random work, deliveries, trims, absences and restarts with the loan never
// leave a set of streams that stays full, or a node that confirms no more, once
// everyone is back. At rest a stream keeps its open instance and the one before,
// and what these borrowed must leave some of the loan: that needs 56 instances.
// With 28 or fewer this test fails.
func TestFullStreamModelWithLoan(t *testing.T) {
	var usedUp atomic.Int64
	t.Run("seeds", func(t *testing.T) {
		for seed := range uint64(12) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				usedUp.Add(int64(loanModel(t, seed)))
			})
		}
	})
	if usedUp.Load() == 0 {
		t.Fatal("no loan was ever used up, so this test shows nothing")
	}
	t.Logf("a used-up loan held back a checkpoint after %d steps", usedUp.Load())
}

// loanModel runs one seed and counts the steps after which the loan was used up.
func loanModel(t *testing.T, seed uint64) (usedUp int) {
	r := rand.New(rand.NewPCG(seed, 7))
	limits := segment.OriginLimits{Instance: segment.Limits{Segments: 8 + int(seed%3)*4, Bytes: 1 << 20}, Instances: 56}
	m := (&fullModel{t: t, limits: limits, loan: true}).start()
	quiet, gone := m.nodes[seed%3], m.nodes[(seed+1)%3]
	for step := range 1800 {
		gone.away = step%600 < 450 // nothing is trimmed for that long
		m.randomStep(r, quiet)
		if m.loanUsedUp() {
			usedUp++
		}
		if step%600 != 599 {
			continue
		}
		m.drain(fmt.Sprintf("step %d", step))
		for range 8 {
			m.round()
		}
		if why := m.unconfirmed(); why != "" {
			t.Fatalf("step %d: %s", step, why)
		}
	}
	return usedUp
}

// loanUsedUp reports whether a node holds back a checkpoint though its stream
// has room.
func (m *fullModel) loanUsedUp() bool {
	for _, n := range m.nodes {
		for _, from := range m.nodes {
			if n != from && !n.src.Reserve().Full && n.rcv.Status(from.stream).Blocked {
				return true
			}
		}
	}
	return false
}

// randomStep lets a random node do something; quiet writes little.
func (m *fullModel) randomStep(r *rand.Rand, quiet *fullNode) {
	n, to := m.nodes[r.IntN(3)], m.nodes[r.IntN(3)]
	switch k := r.IntN(200); {
	case k < 90:
		if n != quiet || k == 0 {
			for range 1 + r.IntN(8) {
				m.write(n)
			}
		}
	case k < 130 && n != to:
		m.deliver(n, to, 1+r.IntN(20))
	case k < 175:
		m.flush(n)
	case k < 190 && !n.away:
		m.trim(n)
	case k == 199:
		m.restart(n)
	}
}

// The running service lends: a node that writes nothing confirms more frames
// than the budget of its instance, which is 8 here.
func TestCatchUpQuietNodeConfirmsBeyondBudget(t *testing.T) {
	c := newCatchUpWorld(t, 67)
	c.openAll()
	for n := range uint64(20) {
		c.write(roleA, 1)
		c.until(fmt.Sprintf("frame %d at C", n+1), func() bool { return c.through(roleA, roleC) >= n+1 })
	}
}
