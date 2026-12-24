package normalnode

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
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

// A promise is asked once in a step. One that closes the authority during the first
// write of a flush does not end it: every turn that is left still writes. Limit 11 of
// Checkpoints-W3-daemon-wiring says that one checkpoint can. A change that asks in each
// turn should turn this test around.
func TestReviewFlushGoesOnAfterAPromise(t *testing.T) {
	const streams = 40
	w := newCatchUpWorld(t, 8801)
	n := &catchUpNet{socketNet: w.socketNet}
	svc, own := w.svc[roleB], func() uint64 { return w.svc[roleB].current().own.Next() }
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
	before, turns := own(), 0
	step := func(string) error { floor.accepted.Store(true); turns++; return nil }
	w.disks[roleB].step.Store(&step)
	svc.step(t.Context())
	w.disks[roleB].step.Store(nil)
	after := own()
	t.Logf("%d frames after the promise", after-before)
	if after-before < streams {
		t.Fatalf("%d frames in %d disk steps: the flush ends now, so change this test", after-before, turns)
	}
	svc.step(t.Context())
	if own() != after {
		t.Fatal("the next step writes too")
	}
}
