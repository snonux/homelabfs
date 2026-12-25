package daemoncli

// Review of T6 slice 6i-2a (f7c2db6b): the client of etcd that all share. "Shows" in a name: it
// passes while its finding is open. See REVIEW-ad5-t6-4.md, part 16.

import (
	"context"
	"errors"
	"math/rand/v2"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// countedGrants is a client that knows how many of its kind are open. Its errors are random.
type countedGrants struct {
	*scriptedGrants
	open *atomic.Int32
	rng  *rand.Rand
	mu   sync.Mutex
}

func (g *countedGrants) GetGrant(ctx context.Context, id fsapi.UUID) (coord.Allocation, error) {
	g.mu.Lock()
	n := g.rng.IntN(40)
	g.mu.Unlock()
	if n == 0 {
		g.busy.Add(1)
		time.Sleep(300 * time.Microsecond) // a slow one, over some changes of the client
		g.busy.Add(-1)
	}
	a, _ := g.scriptedGrants.GetGrant(ctx, id)
	if n%3 == 0 {
		return a, coord.ErrUnavailable
	}
	return a, nil
}

func (g *countedGrants) Close() error {
	g.open.Add(-1)
	return g.scriptedGrants.Close()
}

// Readers with and without an end of their time, openings that fail and that are slow, and the end of
// the daemon somewhere in it. No client is closed under a read, used behind its end or closed twice
// (scriptedGrants); there are never more open ones than readers and two; and none is left.
func TestReviewT66i2aManyReadersAndTheEnd(t *testing.T) {
	const readers = 6
	opened, late := 0, atomic.Int32{}
	for seed := range uint64(30) {
		var open, most, made, running atomic.Int32
		rng := rand.New(rand.NewPCG(seed, 620))
		var mu sync.Mutex
		pick := func(n int) int { mu.Lock(); defer mu.Unlock(); return rng.IntN(n) }
		var all []*countedGrants
		client := func() *countedGrants {
			mu.Lock()
			defer mu.Unlock()
			c := &countedGrants{scriptedGrants: &scriptedGrants{t: t}, open: &open, rng: rand.New(rand.NewPCG(seed, uint64(len(all))))}
			all = append(all, c)
			if n := open.Add(1); n > most.Load() {
				most.Store(n) // under mu
			}
			return c
		}
		g := &reopeningGrants{client: client(), open: func() (grantClient, error) {
			if running.Add(1) != 1 {
				t.Error("two openings at a time")
			}
			defer running.Add(-1)
			switch pick(6) {
			case 0:
				return nil, errors.New("no certificate")
			case 1:
				time.Sleep(time.Duration(pick(300)) * time.Microsecond)
			}
			made.Add(1)
			return client(), nil
		}}
		var wg sync.WaitGroup
		for r := range readers {
			wg.Go(func() {
				for range 150 {
					ctx, cancel := t.Context(), context.CancelFunc(func() {})
					if r%2 == 0 {
						ctx, cancel = context.WithTimeout(ctx, time.Duration(pick(200))*time.Microsecond)
					}
					_, err := g.GetGrant(ctx, uuidN(7))
					cancel()
					if err != nil && !errors.Is(err, coord.ErrUnavailable) {
						t.Error(err)
					}
					if err != nil && strings.Contains(err.Error(), "this daemon ends") {
						late.Add(1)
					}
				}
			})
		}
		after := time.Duration(pick(8000)) * time.Microsecond
		wg.Go(func() {
			time.Sleep(after)
			if err := errors.Join(g.Close(), g.Close()); err != nil {
				t.Error(err)
			}
		})
		wg.Wait()
		for end := time.Now().Add(10 * time.Second); open.Load() != 0; time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("seed %d: %d clients left open", seed, open.Load())
			}
		}
		if n := most.Load(); n > readers+2 {
			t.Fatalf("seed %d: %d clients open at a time", seed, n)
		}
		opened += int(made.Load())
	}
	if t.Logf("%d clients, %d reads behind the end", opened, late.Load()); opened < 100 || late.Load() == 0 {
		t.Fatal("hardly any change")
	}
}

// With real clients and an etcd that is away: many failed reads at once leave neither goroutines nor
// clients behind, and the end does not either. In a process of its own: what an earlier test
// left behind may start goroutines here, or end some and so hide a leak.
func TestReviewT66i2aRealClientsWhileEtcdIsAway(t *testing.T) {
	if !ownProcess(t) {
		return
	}
	c, _ := loadTakeover(t, func(*Config) {})
	takeoverKeys(t, newEtcdPKI(t), closedEndpoint(t))(&c)
	opts := takeoverOptions()
	opts.etcdTimeout = 30 * time.Millisecond
	mark := goroutines()
	g, err := openTakeoverGrants(t.Context(), c, uuidN(1), opts)
	if err != nil {
		t.Fatal(err)
	}
	first := g.client
	round := func(n int) {
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				for range n {
					if _, err := g.GetAttempt(t.Context(), uuidN(7)); !errors.Is(err, coord.ErrUnavailable) {
						t.Error(err)
					}
				}
			})
		}
		wg.Wait()
	}
	settle := func(limit int) int {
		n := runtime.NumGoroutine()
		for end := time.Now().Add(10 * time.Second); n > limit && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			n = runtime.NumGoroutine()
		}
		return n
	}
	round(2)
	time.Sleep(200 * time.Millisecond)
	before := runtime.NumGoroutine()
	round(15)
	if n := settle(before + 5); n > before+5 {
		t.Fatalf("%d goroutines, and %d before", n, before)
	}
	g.mu.Lock()
	same, left := g.client == first, len(g.reads)
	g.mu.Unlock()
	if same || left != 0 {
		t.Fatalf("the first client is still there: %v; %d counts left", same, left)
	}
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
	if left := newGoroutines(mark, 0); len(left) != 0 {
		t.Fatalf("%d goroutines left after the end:\n%s", len(left), strings.Join(left, "\n\n"))
	}
}

// The certificate is changed file by file while reads fail. A pair of two halves opens nothing, the
// old client stays and the error says why; so does a half-written file. Once both are there, the next
// read has a client with them.
func TestReviewT66i2aACertificateChangedHalfWay(t *testing.T) {
	c, _ := loadTakeover(t, func(*Config) {})
	pki := newEtcdPKI(t)
	takeoverKeys(t, pki, closedEndpoint(t))(&c)
	opts := takeoverOptions()
	opts.etcdTimeout = 30 * time.Millisecond
	g, err := openTakeoverGrants(t.Context(), c, uuidN(1), opts)
	if err != nil {
		t.Fatal(err)
	}
	cert, key := pki.identity(t, "next", false)
	read := func(what string, changes bool) {
		t.Helper()
		was := g.client
		_, err := g.GetGrant(t.Context(), uuidN(7))
		if !errors.Is(err, coord.ErrUnavailable) || (g.client != was) != changes {
			t.Fatalf("%s: a new client %v: %v", what, g.client != was, err)
		}
	}
	put := func(from, to string, part int) {
		t.Helper()
		raw, err := os.ReadFile(from)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(to, raw[:len(raw)/part], 0o600); err != nil {
			t.Fatal(err)
		}
	}
	read("whole", true)
	put(cert, c.AllOriginEtcdCert, 2)
	read("half a certificate", false)
	put(cert, c.AllOriginEtcdCert, 1)
	read("the new certificate with the old key", false)
	put(key, c.AllOriginEtcdKey, 2)
	read("half a key", false)
	put(key, c.AllOriginEtcdKey, 1)
	read("both", true)
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
}

// answering gives the answers of an etcd whose counter goes up, and holds the one of the volume 1
// between its making and its telling.
type answering struct {
	*scriptedGrants
	counter     *atomic.Uint64
	inside, let chan struct{}
}

func (a *answering) GetGrant(_ context.Context, id fsapi.UUID) (coord.Allocation, error) {
	n := a.counter.Load()
	if id == uuidN(1) {
		close(a.inside)
		<-a.let
	}
	return coord.Allocation{Revision: int64(n)}, a.err
}

// A reader that asks again never hears less than before, over any change of the client. Only a read
// that began before can come back later with an older answer, as with one client.
func TestReviewT66i2aNoOlderAnswerToALaterRead(t *testing.T) {
	var counter atomic.Uint64
	counter.Store(1)
	client := func() *answering {
		return &answering{&scriptedGrants{t: t}, &counter, make(chan struct{}), make(chan struct{})}
	}
	old, next := client(), client()
	g := &reopeningGrants{client: old, open: func() (grantClient, error) { return next, nil }}
	hung := make(chan int64, 1)
	go func() { a, _ := g.GetGrant(t.Context(), uuidN(1)); hung <- a.Revision }()
	<-old.inside
	counter.Store(5)
	if err := g.reopen(t.Context(), old); err != nil {
		t.Fatal(err)
	}
	for want := int64(5); want < 9; want++ {
		counter.Store(uint64(want))
		if a, err := g.GetGrant(t.Context(), uuidN(2)); err != nil || a.Revision != want {
			t.Fatal(a, err)
		}
	}
	close(old.let)
	if n := <-hung; n != 1 {
		t.Fatal(n)
	}
	if !old.closed.Load() || next.closed.Load() {
		t.Fatal("not the old one is closed")
	}
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
}

// Finding 74, cured with C76 and turned round: while one opening hangs at a certificate file, each read
// that fails says so, once it took longer than a read waits for one.
func TestReviewT66i2aAnOpeningThatHangsIsToldByEach(t *testing.T) {
	let := make(chan struct{})
	next := &scriptedGrants{t: t}
	g := &reopeningGrants{client: &scriptedGrants{t: t, err: coord.ErrUnavailable}, open: func() (grantClient, error) { <-let; return next, nil }}
	began := time.Now()
	for i := range 5 {
		if i == 2 {
			time.Sleep(openingWait)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		_, err := g.GetGrant(ctx, uuidN(7))
		cancel()
		if told := strings.Contains(err.Error(), "no new client"); i == 1 && told && time.Since(began) < openingWait || i != 1 && !told {
			t.Fatalf("read %d: %v", i, err)
		}
	}
	close(let)
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		if _, err := g.GetGrant(t.Context(), uuidN(7)); err == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the new client never comes")
		}
	}
	if err := g.Close(); err != nil || !next.closed.Load() {
		t.Fatal(err)
	}
}
