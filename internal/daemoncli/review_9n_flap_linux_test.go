//go:build linux

package daemoncli

import (
	"math/rand/v2"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/transport"
)

// The network of C goes and comes, for short and longer than A's patience, at any step of its client's changes. Each change of the client can be
// done only once: a second time, or an answer "not done" to one that was done, gives EXIST or NOENT. Transactions move other files beside it.
func TestReview9nEachChangeOnceOverManyOutages(t *testing.T) {
	mark := filepath.Join(t.TempDir(), "cut")
	o := txnServeOptions()
	trimsSoon(&o)
	next := 0
	o.network = func(_ Config, below transport.Network) transport.Network {
		if next++; next == 3 {
			return cutNet{below, mark}
		}
		return below
	}
	x, s := mountTransactions(t, o)
	x.create(2, "t")
	x.create(2, "f0")
	whole, each := 5*time.Minute, 30*time.Second
	if proofRace { // on a loaded machine one transaction took 35 s and the test over 5 min
		whole, each = 20*time.Minute, 4*time.Minute
	}
	_ = x.rpc[2].conn.SetDeadline(time.Now().Add(whole))
	none := make([]byte, 6*4)
	stop, done := make(chan struct{}), make(chan struct{})
	var rounds atomic.Int64
	go func() {
		defer close(done)
		for n := 0; ; n++ {
			from, to, dir := "f"+itoa(n), "f"+itoa(n+1), "d"+itoa(n)
			for _, op := range []struct {
				what string
				proc uint32
				args []byte
			}{
				{"MKDIR", 9, append(dirop(x.root, dir), none...)},
				{"RENAME", 14, append(dirop(x.root, from), dirop(x.root, to)...)},
				{"CREATE GUARDED", 8, append(be32(dirop(x.root, from), 1), none...)},
				{"REMOVE", 12, dirop(x.root, from)},
				{"RMDIR", 13, dirop(x.root, dir)},
			} {
				for again := 0; ; again++ {
					body, err := x.rpc[2].call(100003, 3, op.proc, op.args)
					if err != nil || len(body) < 4 {
						t.Errorf("%s %d: %v", op.what, n, err)
						return
					}
					st := uint32(body[0])<<24 | uint32(body[1])<<16 | uint32(body[2])<<8 | uint32(body[3])
					if st == 0 {
						break
					}
					if !comesAgain(st) {
						t.Errorf("%s of round %d: %d, asked for the %d. time", op.what, n, st, again+1)
						return
					}
					time.Sleep(10 * time.Millisecond)
				}
			}
			rounds.Add(1)
			select {
			case <-stop:
				return
			default:
			}
		}
	}()
	name, moved := "t", 0
	moves := func(wait time.Duration) {
		s.number++
		q := s.request(s.number, name, "t"+itoa(moved))
		for end := time.Now().Add(wait); ; time.Sleep(20 * time.Millisecond) {
			if out := waitFor(s, s.service().Execute(q)); out.State == fsapi.Committed {
				name = "t" + itoa(moved)
				moved++
				return
			}
			if time.Now().After(end) {
				t.Fatalf("no transaction %d; %v", moved, s.serves[0].node.Replication().SlotWait())
			}
		}
	}
	r := rand.New(rand.NewPCG(9, 15))
	for n := range 14 {
		before := rounds.Load()
		time.Sleep(time.Duration(r.IntN(200)) * time.Millisecond)
		if err := os.WriteFile(mark, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		away := time.Duration(r.IntN(400)) * time.Millisecond
		if n%7 == 6 {
			away = 6 * time.Second
		}
		time.Sleep(away)
		if err := os.Remove(mark); err != nil {
			t.Fatal(err)
		}
		moves(each)
		x.await("the client behind outage "+itoa(n), func() bool {
			select {
			case <-done:
				return true
			default:
			}
			return rounds.Load() > before
		})
	}
	close(stop)
	<-done
	t.Logf("%d rounds of five changes, %d transactions", rounds.Load(), moved)
}

// C is away for so long that A and B trimmed what it lacks. Behind it C's client makes more changes than the view has room for: each start
// needs C again.
func TestReview9nCComesBackFromFarBehind(t *testing.T) {
	mark := filepath.Join(t.TempDir(), "cut")
	o := txnServeOptions()
	trimsSoon(&o)
	cutThird9m(&o, 2, mark)
	x, s := mountTransactions(t, o)
	file := x.create(2, "file")
	x.untilRoom("WRITE", func() uint32 { return x.write(2, file, "before") })
	time.Sleep(time.Second)
	if err := os.WriteFile(mark, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if proofRace {
		// Behind the outage C proves the starts that it missed. One write waited for over 10 minutes for that on a loaded machine (2027-01-02),
		// without the race detector for some seconds: A needs 3 s for a start of 400 slots then.
		x.patience, x.limit = 30*time.Minute, 30*time.Minute
	}
	name := "file"
	for n := range 160 {
		to := "a" + itoa(n)
		if out := s.rename(name, to); out.State != fsapi.Committed {
			t.Fatalf("transaction %d without C: %+v", n, out)
		}
		name = to
	}
	if err := os.Remove(mark); err != nil {
		t.Fatal(err)
	}
	back := time.Now()
	x.untilRoom("the first READ of C", func() uint32 { st, _ := x.read(2, file); return st })
	t.Logf("C reads again after %v", time.Since(back))
	for n := range 150 {
		x.untilRoom("WRITE "+itoa(n), func() uint32 { return x.write(2, file, "behind "+itoa(n)) })
		if n%10 == 9 {
			to := "b" + itoa(n)
			if out := s.rename(name, to); out.State != fsapi.Committed {
				t.Fatalf("transaction behind write %d: %+v", n, out)
			}
			name = to
		}
	}
	if st, got := x.read(2, file); st != 0 || got != "behind 149" {
		t.Fatal(st, got)
	}
}
