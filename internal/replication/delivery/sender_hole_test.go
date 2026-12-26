package delivery_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/delivery"
)

// seqs returns the sequences of delivered frames from index from on.
func seqs(t *testing.T, delivered [][]byte, from int) []uint64 {
	t.Helper()
	var out []uint64
	for _, b := range delivered[from:] {
		ref, err := record.NormalReference(b)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, ref.Sequence)
	}
	return out
}

func wantSeqs(t *testing.T, what string, got []uint64, want ...uint64) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("%s delivered %v, want %v", what, got, want)
	}
}

// dropOnR1 loses sequence n once in r1's first session.
func dropOnR1(c *memCluster, n uint64) {
	c.configure = func(p *memPeer) {
		if p.r.launch.Node == r1Node && len(c.sessions[r1Node]) == 0 {
			p.dropOnce = n
		}
	}
}

// A frame lost in transit makes the receiver answer the next frame with a
// HOLE; the sender rewinds and resends the missing frame in the same session.
func TestHoleReplyRewindsInSameSession(t *testing.T) {
	c := newCluster(t)
	c.origin.append(5)
	dropOnR1(c, 2)
	rep := pass(t, c.sender(catchUpBudget(t), 0))
	if len(c.sessions[r1Node]) != 1 {
		t.Fatalf("r1 sessions %d, want the hole repaired in one session", len(c.sessions[r1Node]))
	}
	wantSeqs(t, "r1", seqs(t, c.sessions[r1Node][0].delivered, 0), 1, 2, 3, 2, 3, 4, 5)
	c.assertConverged(rep)
}

// A rewind that ends a batch also rewinds the session's send cursor, so the
// next pass resumes at the hole and not past the frames already handed over.
func TestHoleRewindResetsSessionCursor(t *testing.T) {
	c := newCluster(t)
	c.origin.append(5)
	dropOnR1(c, 2)
	s := c.sender(catchUpBudget(t), 3)
	pass(t, s)
	p := c.sessions[r1Node][0]
	wantSeqs(t, "r1 pass 1", seqs(t, p.delivered, 0), 1, 2, 3)
	before := len(p.delivered)
	pass(t, s)
	wantSeqs(t, "r1 pass 2", seqs(t, p.delivered, before), 2, 3, 4)
	c.assertConverged(pass(t, s))
}

// A hole reported by a need (not by a DATA reply) still moves the resume
// point back below what the session already sent.
func TestNeedHoleHintRewindsResume(t *testing.T) {
	c := newCluster(t)
	c.origin.append(3)
	dropOnR1(c, 2)
	s := c.sender(catchUpBudget(t), 2)
	pass(t, s)
	p := c.sessions[r1Node][0]
	wantSeqs(t, "r1 pass 1", seqs(t, p.delivered, 0), 1, 2) // 2 lost, no later frame
	p.needHoleOnce = true
	before := len(p.delivered)
	pass(t, s)
	wantSeqs(t, "r1 pass 2", seqs(t, p.delivered, before), 2, 3)
	c.assertConverged(pass(t, s))
}

// A reported hole below the obligation's From is not a resend request: the
// prefix is discharged by r's durable checkpoint, so the rewind stops at From.
func TestHoleRewindClampedAtCheckpoint(t *testing.T) {
	c := newCluster(t)
	c.origin.append(3)
	s := c.sender(catchUpBudget(t), 0)
	c.assertConverged(pass(t, s))
	c.origin.append(3)
	p := c.sessions[r1Node][0]
	p.forgeHoleOnce = 1
	before := len(p.delivered)
	rep := pass(t, s)
	wantSeqs(t, "r1", seqs(t, p.delivered, before), 4, 4, 5, 6)
	c.assertConverged(rep)
}

// appendCheckpoint durably appends a top-level NormalFrontier (this node's own
// receiver checkpoint) to the origin's stream.
func (o *originLog) appendCheckpoint(of record.OriginStream) {
	o.t.Helper()
	n := uint64(len(o.frames) + 1)
	b, err := record.EncodeNormal(record.NormalRecord{Stream: o.stream, Sequence: n, Operation: u(byte(80 + n)), Creator: o.launch, Payload: record.NormalFrontier{Stream: of}})
	if err != nil {
		o.t.Fatal(err)
	}
	if _, err := o.src.Append(context.Background(), b); err != nil {
		o.t.Fatal(err)
	}
	o.frames = append(o.frames, b)
}

// An owner-origin sender that is itself in R (A sending to B and C) never
// dials itself, and a trailing checkpoint in its own stream is not owed: it
// causes no send and no PROGRESS refresh (D7).
func TestSenderInRSkipsSelfAndTrailingCheckpoints(t *testing.T) {
	c := newCluster(t)
	c.origin.append(3)
	var dialed []record.UUID
	s, err := delivery.NewSender(delivery.SenderConfig{
		Self: c.origin.launch, Volume: u(2),
		Replicas: append([]record.Launch{c.origin.launch}, c.launches()...),
		Held:     []delivery.Held{{Stream: c.origin.stream, Source: c.origin.src}},
		Dial: func(ctx context.Context, l record.Launch) (delivery.Peer, error) {
			dialed = append(dialed, l.Node)
			return c.dial(ctx, l)
		},
		Credits: catchUpBudget(t),
	})
	if err != nil {
		t.Fatal(err)
	}
	rep := pass(t, s)
	if slices.Contains(dialed, originNode) || len(rep.Disconnected) != 0 {
		t.Fatalf("sender dialed itself: dialed %v disconnected %+v", dialed, rep.Disconnected)
	}
	c.assertConverged(rep)
	c.origin.appendCheckpoint(unitStream(r1Node))
	needs := map[record.UUID]int{}
	for n, ps := range c.sessions {
		needs[n] = ps[0].needs
	}
	rep = pass(t, s)
	if rep.Sent != 0 || !rep.Converged() {
		t.Fatalf("trailing checkpoint owed: sent %d lag %+v", rep.Sent, rep.Lag)
	}
	for _, l := range rep.Lag {
		if l.OwedTail != 3 {
			t.Fatalf("owed tail %d, want 3 (trailing checkpoint excluded)", l.OwedTail)
		}
	}
	for n, ps := range c.sessions {
		if ps[0].needs != needs[n] {
			t.Fatalf("replica %x refreshed for a trailing checkpoint", n[0])
		}
	}
}

// Run stops with the error of a local journal read failure.
func TestRunStopsOnLocalJournalError(t *testing.T) {
	c := newCluster(t)
	c.origin.append(2)
	s := c.sender(catchUpBudget(t), 0)
	name := fmt.Sprintf("%s/s%020d.hfsn", segment.OriginDirectory(c.origin.stream), 1)
	if err := c.disk.Unlink(context.Background(), name); err != nil {
		t.Fatal(err)
	}
	tick := make(chan time.Time, 1)
	tick <- time.Time{}
	done := make(chan error, 1)
	go func() { done <- s.Run(context.Background(), tick) }()
	select {
	case err := <-done:
		if err == nil || errors.Is(err, context.Canceled) {
			t.Fatalf("Run returned %v, want the journal read error", err)
		}
	case <-time.After(30 * time.Second): // for ever, if it is ignored: no other tick comes
		t.Fatal("Run ignored a local journal read failure")
	}
}
