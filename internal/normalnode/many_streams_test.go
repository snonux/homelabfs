package normalnode

import (
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/vfs"
)

// manyCheckpoints are B's checkpoints of n journals of C, in stable order.
func (n *catchUpNet) manyCheckpoints(count int) []receiver.Checkpoint {
	n.w.t.Helper()
	out := make([]receiver.Checkpoint, count)
	for i := range out {
		s := n.stream(roleC, "c")
		s.Journal = record.UUID{0: 1, 14: byte(i >> 8), 15: byte(i)}
		last, err := record.NormalReference(n.frame(s, roleC, 1))
		if err != nil {
			n.w.t.Fatal(err)
		}
		out[i] = n.checkpointOf(roleB, uint64(i+2), s, last)
	}
	return out
}

func (n *catchUpNet) known(checkpoints []receiver.Checkpoint) int {
	b := n.w.nodes[roleB].launch
	return len(slices.DeleteFunc(slices.Clone(checkpoints), func(c receiver.Checkpoint) bool { return n.tr[roleC].table.checkpoint(b, c.Stream) == nil }))
}

// pushingPair is C with a bulk connection to B, so that B may push to it.
func pushingPair(t *testing.T, seed uint64) (*catchUpNet, record.UUID) {
	t.Helper()
	n := catchUpOver(t, newSocketNetWith(t, seed, true, anySilence)) // a push may take longer than 10 s
	id, _ := n.open(roleC, roleB)
	n.deliver(n.dialB(roleC), n.frame(n.stream(roleC, "c"), roleC, 1))
	n.await("the frame", func() bool { return n.ingested() == 1 })
	return n, id
}

// The stream beyond what a closure checkpoint can list is refused alone: its
// session goes on, the others move on, and it is said by name (review of hc5, H2).
func TestStreamBeyondTheTableKeepsTheSession(t *testing.T) {
	n := newCatchUpNet(t, 81)
	b, session, table := n.w.nodes[roleB].launch, sim.UUID(1, "s"), newProgressTable()
	cks := n.manyCheckpoints(maxStreams + 1)
	for i, c := range cks[:maxStreams] {
		if err := table.take(b, session, c.Frame); err != nil {
			t.Fatalf("stream %d: %v", i, err)
		}
	}
	if err := table.refused(b); err != nil {
		t.Fatalf("a table that is just full: %v", err)
	}
	extra := cks[maxStreams]
	if err := table.take(b, session, extra.Frame); err != nil {
		t.Fatalf("one more ends the session: %v", err)
	}
	if table.checkpoint(b, extra.Stream) != nil || table.most() != maxStreams {
		t.Fatalf("it was taken: %d streams", table.most())
	}
	if err := table.refused(b); err == nil || !strings.Contains(err.Error(), "4096") {
		t.Fatalf("not named: %v", err)
	}
	last, err := record.NormalReference(n.frame(cks[0].Stream, roleC, 2))
	if err != nil {
		t.Fatal(err)
	}
	next := n.checkpointOf(roleB, maxStreams+9, cks[0].Stream, last)
	if err := table.take(b, session, next.Frame); err != nil || !slices.Equal(table.checkpoint(b, cks[0].Stream), next.Frame) {
		t.Fatalf("a known stream does not move on: %v", err)
	}
	table.keep(func(record.Launch) bool { return false })
	if err := table.refused(b); err != nil {
		t.Fatalf("a forgotten lifetime: %v", err)
	}
}

// The same end to end: the refusal is reported and the session stays READY.
func TestRefusedStreamIsReported(t *testing.T) {
	n, id := pushingPair(t, 82)
	table := n.tr[roleC].table
	b := n.w.nodes[roleB].launch
	for _, c := range n.manyCheckpoints(maxStreams) {
		if err := table.take(b, sim.UUID(1, "old"), c.Frame); err != nil {
			t.Fatal(err)
		}
	}
	extra := n.checkpointOf(roleB, 2, n.stream(roleC, "c"), n.got[0])
	n.await("the refusal", func() bool {
		n.tr[roleB].push(t.Context(), []receiver.Checkpoint{extra})
		n.tr[roleC].push(t.Context(), nil)
		return n.reported("more than 4096 streams")
	})
	if !n.w.nodes[roleB].r.SessionReady(id) || !n.w.nodes[roleC].r.SessionReady(id) {
		t.Fatal("the refused stream ended the session")
	}
}

// A push never fills the inbox of a peer whose worker is busy, and later ones
// bring the rest (review of hc5, H3).
func TestPushIsPacedToTheInbox(t *testing.T) {
	n, id := pushingPair(t, 83)
	carrier, free, held := n.carriers[roleC], make(chan struct{}), make(chan struct{}, 1)
	release := sync.OnceFunc(func() { close(free) })
	defer release()
	take := *carrier.progress.Load()
	slow := takeProgress(func(l record.Launch, session record.UUID, frame []byte) error {
		select {
		case held <- struct{}{}:
		default:
		}
		<-free
		return take(l, session, frame)
	})
	carrier.progress.Store(&slow)
	cks := n.manyCheckpoints(maxInbox + 2*pushFrames)
	n.await("a push", func() bool {
		n.tr[roleB].push(t.Context(), cks)
		return len(held) == 1
	})
	time.Sleep(50 * time.Millisecond) // what the socket still carries arrives
	carrier.mu.Lock()
	waiting := len(carrier.inbox)
	carrier.mu.Unlock()
	if waiting >= pushFrames {
		t.Fatalf("%d messages wait after one push", waiting)
	}
	release()
	pushes := 0
	n.await("all checkpoints", func() bool {
		if pushes++; pushes%2 == 0 {
			n.tr[roleB].push(t.Context(), cks)
		}
		return n.known(cks) == len(cks)
	})
	if !n.w.nodes[roleB].r.SessionReady(id) || !n.w.nodes[roleC].r.SessionReady(id) {
		t.Fatal("the push ended the session")
	}
}

// A session that ends early does not keep the last streams from ever being
// pushed: the next one goes on where it stopped.
func TestPushGoesOnInTheNextSession(t *testing.T) {
	n, _ := pushingPair(t, 84)
	cks := n.manyCheckpoints(3 * pushFrames)
	tr := n.tr[roleB]
	n.await("the first part", func() bool {
		if n.known(cks) == 0 {
			tr.push(t.Context(), cks)
		}
		return n.known(cks) == pushFrames
	})
	for range 2 {
		for _, s := range tr.pushed { // as a new session
			clear(s.sent)
		}
		before := n.known(cks)
		tr.push(t.Context(), cks)
		n.await("the next part", func() bool { return n.known(cks) == before+pushFrames })
	}
}

// A sequencer that moves in the middle of a snapshot set comes with a new epoch
// (the record book refuses a new pair without one), and with that every node has a
// new own stream. The room of the set stays behind in the old one, to which nobody
// appends, and takes nothing from new work (review of hc5, H4).
func TestOpenSetDoesNotFollowTheSequencer(t *testing.T) {
	n := newCatchUpNet(t, 85)
	disk, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	a, authority := n.w.nodes[roleA].launch, n.w.authority
	journals := NewSharedJournals(disk, segment.OriginLimits{Instance: segment.Limits{Segments: 128}, Instances: 8})
	own := func() *SharedJournal {
		t.Helper()
		j, err := journals.Journal(t.Context(), originStream(authority, a.Node, id(210)))
		if err == nil {
			err = j.ReserveRelease(t.Context(), []record.UUID{})
		}
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	old := own()
	set := record.SnapshotBarrier{Closure: id(1), Set: id(2), Phase: record.SnapshotRequested, Request: record.Hash{1}, GateMS: 1, CutMS: 1, HoldMS: 1}
	frame := n.encode(record.NormalRecord{Stream: old.Stream(), Sequence: old.Next(), Operation: set.Set, Creator: a, Payload: set})
	if _, err := old.Append(t.Context(), frame); err != nil || old.Reserve().Sets != 1 {
		t.Fatalf("%v, %+v", err, old.Reserve())
	}
	authority.Sequencer, authority.OwnerPartner = authority.OwnerPartner, authority.Sequencer
	authority.Volumes = slices.Clone(authority.Volumes)
	authority.Volumes[0].Epoch++
	now := own()
	if s := now.Reserve(); now.Stream() == old.Stream() || s.Withheld == 0 || s.Sets != 0 || s.Owed != 0 {
		t.Fatalf("own stream %+v: %+v", now.Stream(), s)
	}
}
