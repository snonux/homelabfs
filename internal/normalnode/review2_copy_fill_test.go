package normalnode

import (
	"context"
	"fmt"
	"net"
	"slices"
	"sync"
	"testing"
	"time"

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
