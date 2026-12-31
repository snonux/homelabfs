package normalnode

import (
	"context"
	"fmt"
	"net"
	"slices"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/transport"
)

// Attacks of the second look at copy_fill.go and own_frames.go.

// oldTake is how a build of before 2026-12-31 takes a PROGRESS: one that goes back ends its session.
type oldTake struct {
	mu     sync.Mutex
	latest map[record.OriginStream][2]uint64 // sequence, durable
	seen   map[string]bool                   // session and sequence
	bad    []string
}

func (o *oldTake) take(_ record.Launch, session record.UUID, frame []byte) error {
	r, err := record.DecodeNormal(frame)
	if err != nil {
		return err
	}
	f, err := receiver.ValidateCheckpoint(r)
	if err != nil {
		return err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if key := fmt.Sprint(session, r.Sequence); o.seen[key] {
		o.bad = append(o.bad, fmt.Sprintf("frame %d twice on one session", r.Sequence))
	} else {
		o.seen[key] = true
	}
	old := o.latest[f.Stream]
	if f.Durable < old[1] {
		err := fmt.Errorf("frame %d goes back from %d to %d", r.Sequence, old[1], f.Durable)
		o.bad = append(o.bad, err.Error())
		return err
	}
	if r.Sequence >= old[0] {
		o.latest[f.Stream] = [2]uint64{r.Sequence, f.Durable}
	}
	return nil
}

// Writes, pushes and new sessions at once: no peer gets a checkpoint twice on a session, an old one gets none that goes back, and
// a new one has every checkpoint in the end.
func TestReviewStop2TellsBesidePushesAndNewSessions(t *testing.T) {
	for _, old := range []bool{false, true} {
		t.Run(fmt.Sprintf("old=%v", old), func(t *testing.T) {
			p := newTellingPair(t, 9201, 0)
			b := p.tr[roleB]
			o := &oldTake{latest: map[record.OriginStream][2]uint64{}, seen: map[string]bool{}}
			if old {
				take := takeProgress(o.take)
				p.carriers[roleC].progress.Store(&take)
			}
			// Prepared here, since the frames need the test's own goroutine.
			const rounds, each = 4, 40
			p.write(rounds * each)
			all := p.cks
			b.own.mu.Lock()
			b.own.checkpoints = nil
			b.own.mu.Unlock()
			for round := range rounds {
				if !old { // as noteJournal does, before the session is READY
					s := p.carriers[roleB]
					s.mu.Lock()
					s.links[p.w.nodes[roleC].launch.Node].journal = &record.NormalRef{}
					s.mu.Unlock()
				}
				l := p.link()
				part := all[round*each : (round+1)*each]
				var now sync.Mutex
				newest := all[:round*each]
				var wg sync.WaitGroup
				wg.Go(func() {
					for i, c := range part {
						b.own.wrote(c.Ref, c.Frame)
						now.Lock()
						newest = all[:round*each+i+1]
						now.Unlock()
						b.tellBefore(t.Context(), l)
					}
				})
				wg.Go(func() {
					for range 60 {
						now.Lock()
						last := newest
						now.Unlock()
						if len(last) > 0 {
							b.push(t.Context(), last[len(last)-1:])
						}
					}
				})
				wg.Go(func() {
					for range 60 {
						b.showsItTakes(p.w.nodes[roleC].launch)
					}
				})
				wg.Wait()
				if round == rounds-1 {
					break
				}
				id := l.header.Session
				if !p.w.nodes[roleB].r.SessionReady(id) {
					t.Fatal("the session ended by itself", o.bad)
				}
				if err := l.link.(*SocketLink).Close(); err != nil {
					t.Fatal(err)
				}
				p.await("the end of the session", func() bool {
					return !p.w.nodes[roleC].r.SessionReady(id) && !p.w.nodes[roleB].r.SessionReady(id)
				})
				p.open(roleC, roleB)
			}
			if old {
				o.mu.Lock()
				defer o.mu.Unlock()
				if len(o.bad) > 0 {
					t.Fatal(o.bad)
				}
				return
			}
			// What the last session got: its own ones, and those before that fit into keptOwn.
			var got []uint64
			p.await("the checkpoints", func() bool {
				got = nil
				_ = p.tr[roleC].kept.each(p.stream(roleB, "own"), func(ref record.NormalRef, _ []byte) error { got = append(got, ref.Sequence); return nil })
				slices.Sort(got)
				return len(got) > 0 && got[len(got)-1] == all[len(all)-1].Ref.Sequence
			})
			if len(got) < keptOwn {
				t.Fatal(len(got), got)
			}
			for i, s := range got[len(got)-keptOwn:] {
				if want := all[len(all)-keptOwn+i].Ref.Sequence; s != want {
					t.Fatalf("frame %d is missing, got %v", want, got)
				}
			}
			table := p.tr[roleC].table
			table.mu.Lock()
			defer table.mu.Unlock()
			for s, e := range table.latest[p.w.nodes[roleB].launch] {
				if e.restart != 0 {
					t.Error("asked to start again", s.Journal)
				}
			}
		})
	}
}

// A peer that reads nothing holds the DURABLE no longer than before: the limit of one send ends the connection.
func TestReviewStop2APeerThatReadsNothing(t *testing.T) {
	p := newTellingPair(t, 9202, keptOwn)
	b, s := p.tr[roleB], p.carriers[roleB]
	s.limit = 500 * time.Millisecond
	l := p.link()
	l.link = stuckLink{l.link, make(chan struct{}), new(sync.Once)}
	var wg sync.WaitGroup
	began := time.Now()
	for range 3 {
		wg.Go(func() { b.tellBefore(t.Context(), l) })
	}
	wg.Wait()
	t.Log("three DURABLE waited", time.Since(began))
	if took := time.Since(began); took > 4*s.limit {
		t.Fatalf("%v", took)
	}
}

// stuckLink is a connection whose peer reads nothing. The end of a send closes it, as Conn does.
type stuckLink struct {
	Link
	ended chan struct{}
	once  *sync.Once
}

func (l stuckLink) Send(ctx context.Context, _ transport.Class, _ []byte) error {
	select {
	case <-ctx.Done():
		l.once.Do(func() { close(l.ended) })
		return ctx.Err()
	case <-l.ended:
		return net.ErrClosed
	}
}

// B loses its session at message k of a Sync or of a write, comes back, writes on, and stops before the next delivery. Which gaps can
// A not fill?
func TestReviewStop2FindingALostSyncLeavesAGap(t *testing.T) {
	for _, sync := range []bool{true, false} {
		for k := int64(1); k <= 16; k++ {
			t.Run(fmt.Sprintf("sync=%v at %d", sync, k), func(t *testing.T) {
				t.Parallel()
				// rolls: the journals of a daemon, which its manifest names. Only such a peer gets the frame of a lost Sync.
				c := newClientWorldLimited(t, 9300+uint64(k), ClientOptions{Barriers: true, HolderWait: time.Hour, Retirement: true}, simLimits, rolls)
				copies := copiesFor(c)
				c.writes(roleB, "own")
				c.writes(roleC, "foreign")
				c.net.settle()
				copies.feedAll()
				first := c.sessionOf(roleB)
				at := c.lost(first, k)
				var q *fsapi.Request
				if sync {
					q = reviewRootSync(c, roleB)
				} else {
					q, _ = c.create(roleB, "in doubt")
				}
				select {
				case <-at:
				case <-time.After(time.Second):
					t.Skip("no such message")
				}
				c.away(roleB, first)
				c.net.settle()
				c.net.lose.set(nil)
				c.net.open(roleA, roleB)
				_ = c.code(q)
				c.until("A holds nothing", c.quiescent)
				c.writes(roleB, "own again")
				c.net.settle()

				cl := c.closureOfA()
				stream := originStream(c.authority, c.nodes[roleB].launch.Node, c.nodes[roleB].r.roles.cfg.Journal)
				f := &copyFiller{kept: &keptProgress{}, connected: func(record.Launch) bool { return false },
					through: func(s record.OriginStream) uint64 { return copies.rcv.Status(s).Through },
					ingest: func(ctx context.Context, _ uint64, frame []byte) (receiver.Reply, error) {
						return copies.rcv.Ingest(ctx, c.nodes[roleA].launch.Node, frame)
					}}
				for _, s := range cl.machine.Coverage() {
					if s.Stream != stream {
						continue
					}
					before := f.through(stream)
					if err := f.fill(t.Context(), cl, generationOf(c), s, time.Now().Add(time.Minute)); err != nil {
						t.Errorf("the copy has %d of %d: %v", before, s.Through, err)
					}
					return
				}
				t.Fatal("nothing covered")
			})
		}
	}
}

// A set over a copy that is not there and cannot be filled is refused, but only after copyWait, all of it with the gate closed. Before
// awaitNew the inventory refused it at once.
func TestReviewStop2ASetWaitsForACopyWithTheGateClosed(t *testing.T) {
	w := newWorld(t, 9400, false)
	n, gate := withGate(w.clientWorld, w.p)
	w.more(2)
	w.checkpointAtB()
	w.more(4)
	w.net.settle()
	if err := w.copies.feed(roleC, nil); err != nil {
		t.Fatal(err)
	}
	if err := gate.Close(t.Context(), w.authority.Closure); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	_, err := n.CheckpointCapturer(gate.generation).Capture(t.Context(), w.authority.Closure)
	t.Logf("refused after %v of %v: %v", time.Since(began), w.p.copyWait, err)
	if err == nil {
		t.Fatal("captured without B's journal")
	}
}

// What the bookkeeping before a DURABLE costs if a replica is away, so that nothing is ever let go.
func BenchmarkReviewStop2TellBefore(b *testing.B) {
	own := &ownJournals{}
	for i := range keptOwn {
		own.checkpoints = append(own.checkpoints, sentFrame{record.NormalRef{Sequence: uint64(i + 2)}, nil})
	}
	tr := &catchUpTransport{own: own, table: newProgressTable()}
	d := &told{upTo: keptOwn + 2}
	b.ReportAllocs()
	for b.Loop() {
		if err := tr.sendOwn(b.Context(), carrierLink{}, d); err != nil {
			b.Fatal(err)
		}
	}
}
