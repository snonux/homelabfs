package normalnode

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/sim"
)

// Review of task hb5, H2 and H3.

// More streams than one push takes move on before every push, all of the time, and now
// and then a stream is new or the session begins again. Every stream still has its
// turn: none waits longer than one round over all of them.
func TestReviewNoStreamStarvesBehindBusyOnes(t *testing.T) {
	for _, busy := range []int{pushFrames, 2*pushFrames + 7} {
		t.Run(fmt.Sprint(busy, " busy"), func(t *testing.T) {
			n, session := pushingPair(t, 8601+uint64(busy))
			r := rand.New(rand.NewPCG(uint64(busy), 3))
			tr, all := n.tr[roleB], n.manyCheckpoints(3*pushFrames+50)
			slices.SortFunc(all, func(a, b receiver.Checkpoint) int { return slices.Compare(a.Stream.Journal[:], b.Stream.Journal[:]) })
			var refs []record.NormalRef // a frame that does not move on, for each stream
			for _, c := range all {
				last, err := record.NormalReference(n.frame(c.Stream, roleC, 1))
				if err != nil {
					t.Fatal(err)
				}
				refs = append(refs, last)
			}
			hidden := all[len(all)-40:] // streams that begin later
			now := slices.Clone(all[:len(all)-40])
			next, waits, longest := uint64(len(all)+10), map[record.OriginStream]int{}, 0
			sent := func() map[record.OriginStream]uint64 {
				for _, s := range tr.pushed {
					return s.sent
				}
				return nil
			}
			n.await("a session that is pushed to", func() bool { tr.push(t.Context(), now); return len(sent()) > 0 })
			pushes := 0
			for range 40 {
				for _, i := range r.Perm(len(now))[:busy] {
					next++
					at := slices.IndexFunc(all, func(c receiver.Checkpoint) bool { return c.Stream == now[i].Stream })
					now[i] = n.checkpointOf(roleB, next, now[i].Stream, refs[at])
				}
				if len(hidden) > 0 && r.IntN(3) == 0 {
					now = slices.Insert(now, r.IntN(len(now)), hidden[0])
					hidden = hidden[1:]
					slices.SortFunc(now, func(a, b receiver.Checkpoint) int { return slices.Compare(a.Stream.Journal[:], b.Stream.Journal[:]) })
				}
				if r.IntN(6) == 0 { // as a new session
					clear(sent())
				}
				before := maps.Clone(sent())
				tr.push(t.Context(), now)
				got := sent()
				if maps.Equal(before, got) || got == nil {
					// This test's network ends a session that says nothing for 10 s, and
					// nobody dials again. With one, more than a push is always due.
					if n.w.nodes[roleB].r.SessionReady(session) {
						t.Fatal("a push on a live session sent nothing")
					}
					break
				}
				pushes++
				for _, c := range now {
					if waits[c.Stream]++; got[c.Stream] >= c.Ref.Sequence {
						waits[c.Stream] = 0
					}
					longest = max(longest, waits[c.Stream])
				}
				n.await("the pushed frames", func() bool {
					return !slices.ContainsFunc(now, func(c receiver.Checkpoint) bool {
						return got[c.Stream] >= c.Ref.Sequence && n.tr[roleC].table.checkpoint(n.w.nodes[roleB].launch, c.Stream) == nil
					})
				})
			}
			if round := (len(all) + pushFrames - 1) / pushFrames; longest > round {
				t.Fatalf("a stream waited for %d pushes, a round has %d", longest, round)
			}
			if pushes < 12 {
				t.Fatalf("only %d pushes: this shows little", pushes)
			}
			t.Logf("no stream waited for more than %d of %d pushes", longest, pushes)
		})
	}
}

// What is owed of a stream that the table dropped stays owed: the sender hears nothing
// of its checkpoint, so the replica is not CURRENT, and no trim finds evidence.
func TestReviewDroppedStreamStaysOwed(t *testing.T) {
	n := newCatchUpNet(t, 8701)
	b, session, table := n.w.nodes[roleB].launch, sim.UUID(1, "s"), newProgressTable()
	cks := n.manyCheckpoints(maxStreams + 1)
	for _, c := range cks {
		if err := table.take(b, session, c.Frame); err != nil {
			t.Fatal(err)
		}
	}
	derive := func(c receiver.Checkpoint) (delivery.State, int) {
		raw := n.frame(c.Stream, roleC, 1)
		ref, err := record.NormalReference(raw)
		if err != nil {
			t.Fatal(err)
		}
		in := delivery.Input{Volume: c.Stream.Volume, Replicas: []record.Launch{b}, Frames: []delivery.Frame{{Ref: ref, Bytes: int64(len(raw))}}}
		p := table.on(session, b, c.Stream)
		if p.Checkpoint != nil {
			r, err := record.DecodeNormal(p.Checkpoint)
			if err != nil {
				t.Fatal(err)
			}
			in.Frames = append(in.Frames, delivery.Frame{Ref: c.Ref, Bytes: int64(len(p.Checkpoint))})
			in.Checkpoints = []delivery.Checkpoint{{Frame: c.Ref, Frontier: r.Payload.(record.NormalFrontier)}}
		}
		d := delivery.Derive(in)
		for _, l := range d.Lag {
			if l.Stream == c.Stream {
				return l.State, len(d.Obligations)
			}
		}
		return 0, len(d.Obligations)
	}
	if s, owed := derive(cks[0]); s != delivery.StateCurrent || owed != 0 {
		t.Fatalf("a stream in the table: state %d, %d obligations", s, owed)
	}
	if s, owed := derive(cks[maxStreams]); s == delivery.StateCurrent || owed != 1 || table.checkpoint(b, cks[maxStreams].Stream) != nil {
		t.Fatalf("a dropped stream: state %d, %d obligations", s, owed)
	}
}

// A promise that closes the authority during the first write of a flush, or a later one,
// ends the flush (F2): that one write may still land, as limit 11 of
// Checkpoints-W3-daemon-wiring says, and no other.
func TestReviewFlushGoesOnAfterAPromise(t *testing.T) {
	for _, at := range []uint64{0, 1, 5, 17, 39} {
		t.Run(fmt.Sprint(at), func(t *testing.T) { flushAndPromise(t, at) })
	}
}

// flushAndPromise closes the authority in the write behind done checkpoints.
func flushAndPromise(t *testing.T, done uint64) {
	const streams = 40
	w := newCatchUpWorld(t, 8801)
	n := &catchUpNet{socketNet: w.socketNet}
	svc := w.svc[roleB]
	own := func() uint64 { return svc.current().own.Next() }
	floor := &promiseFloor{}
	if err := svc.repl.auth.SetPromiseFloor(floor); err != nil {
		t.Fatal(err)
	}
	svc.step(t.Context()) // begins the round
	for i := range streams {
		s := n.stream(roleC, "c")
		s.Journal = record.UUID{0: 1, 15: byte(i + 1)}
		if _, err := svc.ingest(t.Context(), w.w.nodes[roleC].launch.Node, n.frame(s, roleC, 1)); err != nil {
			t.Fatal(err)
		}
	}
	before, writes := own(), uint64(0)
	step := func(op string) error { // each frame is a file of its own
		if strings.HasPrefix(op, "create ") {
			if writes == done {
				floor.accepted.Store(true)
			}
			writes++
		}
		return nil
	}
	w.disks[roleB].step.Store(&step)
	svc.step(t.Context())
	w.disks[roleB].step.Store(nil)
	after := own()
	if !floor.accepted.Load() || after != before+done+1 {
		t.Fatalf("next frame %d before the flush, %d after it: a promise in write %d was followed by others", before, after, done)
	}
	if w.reported(roleB, "may not append") {
		t.Fatal("a promise is reported as a fault")
	}
	svc.step(t.Context())
	if own() != after {
		t.Fatal("the next step writes too")
	}
	if n := len(slices.DeleteFunc(svc.current().receiver.Copies(), func(s record.OriginStream) bool { return !svc.current().receiver.Status(s).Pending })); n == 0 {
		t.Fatal("nothing is pending: the flush wrote everything")
	}
}

// After a new session the checkpoint of the journal that the peer writes now goes first,
// wherever the turn is; the old ones go on where they were (F5).
func TestPresentJournalIsPushedFirst(t *testing.T) {
	n, _ := pushingPair(t, 87)
	tr, cks := n.tr[roleB], n.manyCheckpoints(3*pushFrames)
	present := 3*pushFrames - 1
	for i := range cks {
		if i != present {
			cks[i].Last.Creator.Incarnation = id(77) // an earlier lifetime
		}
	}
	sent := func() map[record.OriginStream]uint64 {
		for _, s := range tr.pushed {
			return s.sent
		}
		return nil
	}
	n.await("the first push", func() bool { tr.push(t.Context(), cks); return len(sent()) > 0 })
	for round := range 3 {
		got := sent()
		if len(got) != pushFrames || got[cks[present].Stream] == 0 {
			t.Fatalf("push %d: %d sent, the present journal: %v", round, len(got), got[cks[present].Stream] != 0)
		}
		for i := range pushFrames - 1 { // the others in turn, none left out
			if got[cks[(round*(pushFrames-1)+i)%len(cks)].Stream] == 0 {
				t.Fatalf("push %d leaves out stream %d", round, i)
			}
		}
		clear(got) // as a new session
		if round < 2 {
			tr.push(t.Context(), cks)
		}
	}
}

// The journal that the peer writes now is due in every push and always goes ahead, all the
// others move on all of the time, and sessions begin again. The ones behind it still have
// their turn, one round over all of them with one place less in each push.
func TestLookNoneStarvesBehindTheOneAhead(t *testing.T) {
	n, session := pushingPair(t, 8911)
	r := rand.New(rand.NewPCG(8911, 5))
	tr, cks := n.tr[roleB], n.manyCheckpoints(3*pushFrames+20)
	present := r.IntN(len(cks))
	for i := range cks {
		if i != present {
			cks[i].Last.Creator.Incarnation = id(77)
		}
	}
	sent := func() map[record.OriginStream]uint64 {
		for _, s := range tr.pushed {
			return s.sent
		}
		return nil
	}
	n.await("a session that is pushed to", func() bool { tr.push(t.Context(), cks); return len(sent()) > 0 })
	waits, longest, pushes := make([]int, len(cks)), 0, 0
	for range 30 {
		if r.IntN(5) == 0 {
			clear(sent())
		}
		// Only the frame's place decides what is due, so each moves on by a new one.
		for i := range cks {
			cks[i].Ref.Sequence += 1000
		}
		tr.push(t.Context(), cks)
		got, frames := sent(), 0
		for i, c := range cks {
			if waits[i]++; got[c.Stream] == c.Ref.Sequence {
				waits[i] = 0
				frames++
			}
			longest = max(longest, waits[i])
		}
		if frames == 0 {
			if n.w.nodes[roleB].r.SessionReady(session) {
				t.Fatal("a push on a live session sent nothing")
			}
			break
		}
		if frames != pushFrames || waits[present] != 0 {
			t.Fatalf("push %d: %d frames, the present journal waits for %d", pushes, frames, waits[present])
		}
		pushes++
	}
	if round := (len(cks) - 1 + pushFrames - 2) / (pushFrames - 1); longest > round || pushes < 12 {
		t.Fatalf("a stream waited for %d of %d pushes, a round has %d", longest, pushes, round)
	}
	t.Logf("no stream waited for more than %d of %d pushes", longest, pushes)
}

// The floor closes the authority for one write only and is open again. The step ends
// without a fault, and the next one goes on where it was: nothing is lost by it.
func TestLookPromiseThatGoesAgain(t *testing.T) {
	const streams = 40
	w := newCatchUpWorld(t, 8912)
	n := &catchUpNet{socketNet: w.socketNet}
	svc := w.svc[roleB]
	floor := &promiseFloor{}
	if err := svc.repl.auth.SetPromiseFloor(floor); err != nil {
		t.Fatal(err)
	}
	svc.step(t.Context()) // begins the round
	for i := range streams {
		s := n.stream(roleC, "c")
		s.Journal = record.UUID{0: 1, 15: byte(i + 1)}
		if _, err := svc.ingest(t.Context(), w.w.nodes[roleC].launch.Node, n.frame(s, roleC, 1)); err != nil {
			t.Fatal(err)
		}
	}
	pending := func() int {
		return len(slices.DeleteFunc(svc.current().receiver.Copies(), func(s record.OriginStream) bool { return !svc.current().receiver.Status(s).Pending }))
	}
	writes := 0
	step := func(op string) error {
		if strings.HasPrefix(op, "create ") {
			writes++
			floor.accepted.Store(writes%7 == 0)
		}
		return nil
	}
	w.disks[roleB].step.Store(&step)
	steps := 0
	for last := pending(); last > 0; steps++ {
		floor.accepted.Store(false)
		svc.step(t.Context())
		now := pending()
		if now >= last {
			t.Fatalf("step %d: %d pending, then %d", steps, last, now)
		}
		last = now
	}
	w.disks[roleB].step.Store(nil)
	if steps < streams/7 {
		t.Fatalf("%d steps: this shows little", steps)
	}
	if err := svc.current().own.Err(); err != nil || w.reported(roleB, "may not append") {
		t.Fatalf("a promise that went again is a fault: %v", err)
	}
}
