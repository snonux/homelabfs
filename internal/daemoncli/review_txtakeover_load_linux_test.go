//go:build linux

package daemoncli

// Attacks of the review of all_origin_takeover beside all_origin_transactions (r15): clients that write at B and C and transactions that
// go on all the time, over several agreed starts, while A is lost or still runs as the takeover begins.

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// txnLoad asks for one transaction after the other in several lines, as f<n> to g<n>, and notes the last answer to each.
type txnLoad struct {
	l    *txnLab
	mu   sync.Mutex
	next int
	max  int
	told map[int]fsapi.TransactionOutcome // of number n, the last answer
	at   map[int]time.Time                // when it came
	stop chan struct{}
	wg   sync.WaitGroup
}

func (x *txnLoad) begins(lines int) {
	service := x.l.x.service()
	for range lines {
		x.wg.Go(func() {
			for {
				x.mu.Lock()
				n := x.next
				if n < x.max {
					x.next++
				}
				x.mu.Unlock()
				if n >= x.max {
					return
				}
				q := x.l.x.request(uint64(n+1), "f"+strconv.Itoa(n), "g"+strconv.Itoa(n))
				for {
					ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
					out, err := service.Execute(q).Wait(ctx)
					cancel()
					if err != nil {
						x.l.t.Errorf("transaction %d hangs: %v", n, err)
						return
					}
					x.mu.Lock()
					was, had := x.told[n]
					x.told[n], x.at[n] = out, time.Now()
					x.mu.Unlock()
					if had && final(was) && !reflect.DeepEqual(was, out) {
						x.l.t.Errorf("transaction %d was %+v and is %+v under the same authority", n, was, out)
					}
					if final(out) {
						break
					}
					select {
					case <-x.stop:
						return
					case <-time.After(10 * time.Millisecond):
					}
				}
			}
		})
	}
}

func final(o fsapi.TransactionOutcome) bool {
	return o.State == fsapi.Committed || o.State == fsapi.Aborted
}

func (x *txnLoad) finals() (n int) {
	x.mu.Lock()
	defer x.mu.Unlock()
	for _, o := range x.told {
		if final(o) {
			n++
		}
	}
	return n
}

// Both clients write and transactions run in three lines, over agreed starts. In the middle A is lost, or it runs on, cut off by the
// takeover alone. Every final answer that somebody was told stands behind the takeover, each other one gets one, and no write is lost.
func TestReviewTxLoad(t *testing.T) {
	for _, alive := range []bool{false, true} {
		t.Run(map[bool]string{false: "lost", true: "alive"}[alive], func(t *testing.T) {
			l := newTxnLab(t)
			x := l.x
			const files, before = 36, 8
			for n := range files {
				l.p.await("a file", func() bool {
					_, err := x.call(1+n%2, clientRoot, createCommand(x.root(1+n%2), "f"+strconv.Itoa(n)))
					return err == nil || errors.Is(err, fsapi.Exists)
				})
			}
			l.p.write(1, 2)
			load := &txnLoad{l: l, max: files, told: map[int]fsapi.TransactionOutcome{}, at: map[int]time.Time{}, stop: make(chan struct{})}
			load.begins(3)
			l.p.await("transactions", func() bool { return load.finals() >= before })
			at := time.Now()
			if !alive {
				l.stopOne(0)
			}
			attempt := l.begins(2)
			want := l.waitsForAPerson()
			reserved := time.Now()
			time.Sleep(500 * time.Millisecond)
			close(load.stop)
			load.wg.Wait()
			l.p.ends()
			l.nobodyServes()
			late := 0
			for n, o := range load.told {
				if final(o) && load.at[n].After(reserved) {
					late++
					t.Logf("transaction %d was answered %v %v behind the wait for a person: %+v", n, load.at[n].Sub(at), o.State, o)
				}
			}
			t.Logf("%d of %d asked, %d final, %d of them behind the wait for a person", len(load.told), files, load.finals(), late)
			l.approves(want, attempt)
			l.takenOver(attempt)
			x.register()
			l.p.await("the end of what the authority before decided", func() bool { // until then A refuses each read
				_, err := x.call(2, clientRoot, fsapi.Command{Operation: fsapi.Lookup, Unreferenced: true, Parent: x.root(2), Name: "of1"})
				return err == nil
			})
			(&activated{surveying: &surveying{lead: &lead{controller: &controller{t: t, s: l.serveCluster}, p: l.p}}}).kept()
			told := load.told
			fresh := 0
			for n := range files {
				if fresh >= 25 {
					break // the volume takes only so many with a node away
				}
				was, asked := told[n]
				from, to := "f"+strconv.Itoa(n), "g"+strconv.Itoa(n)
				if !asked || !final(was) {
					fresh++
				}
				out := x.asks(uint64(n+1), from, to)
				if asked && final(was) && !reflect.DeepEqual(was, out) {
					t.Errorf("%d was told %+v and is %+v", n, was, out)
				}
				if !final(out) {
					t.Errorf("%d has no final answer: %+v, was %+v", n, out, was)
					continue
				}
				there, gone := to, from
				if out.State == fsapi.Aborted {
					there, gone = from, to
				}
				for _, m := range []int{1, 2} {
					if m == 1 && n > 5 {
						continue
					}
					look := fsapi.Command{Operation: fsapi.Lookup, Unreferenced: true, Parent: x.root(m), Name: there}
					if _, err := x.call(m, clientRoot, look); err != nil && (m != 1 || !errors.Is(err, fsapi.Unsupported)) {
						t.Errorf("%d: %s at %d: %v", n, there, m, err)
					}
					if look.Name = gone; m == 2 {
						if _, err := x.call(m, clientRoot, look); !errors.Is(err, fsapi.NotFound) {
							t.Errorf("%d: %s at %d is there too: %v", n, gone, m, err)
						}
					}
				}
			}
			if alive { // its daemon runs still, and may decide nothing
				if s, err := l.serves[0].node.Transactions(); err == nil {
					ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
					defer cancel()
					out, err := s.Execute(x.request(1000, "of1", "stolen")).Wait(ctx)
					t.Logf("the old A: %+v, %v", out, err)
					if final(out) {
						t.Errorf("the old A decides: %+v", out)
					}
				} else {
					t.Logf("the old A: %v", err)
				}
			}
		})
	}
}
