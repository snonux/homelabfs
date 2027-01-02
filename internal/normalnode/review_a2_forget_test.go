package normalnode

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// The origin forgets behind the answer (review of ed3d1bde9). The gate of C shuts and opens and the session is lost, again and again, while
// clients change names and sync. Each answer is true, also one that comes while a doubt ends beside it, and in the end nothing is kept.
func TestReviewA2ForgetBehindTheAnswer(t *testing.T) {
	// Nothing retires here, and a change takes a place in the view each time that A began it, also where a cut left it without
	// effect. So a cut costs one place at most, and their number follows the work that is done (cuts below), not the time.
	limits := ledgerLimits(2000)
	limits.Versions, limits.Claims, limits.MaxClaimBytes = 120, 120, 16<<10 // together no more memory than before
	w := newTakeoverMountLimited(t, 77200, limits)
	repl, c := w.nodes[roleC].r, w.clients[roleC]
	g := &EtcdGate{node: w.hosts[roleC], changed: make(chan struct{})}
	repl.etcdGate = g
	hash := repl.hashNow()
	g.Open(hash)
	const rounds = 24 // of two changes
	var begun atomic.Int64
	var clients sync.WaitGroup
	var changes, again, most atomic.Int64
	look := func() { most.Store(max(most.Load(), int64(c.open.Load()))) }
	call := func(q fsapi.Command) fsapi.Errno {
		q.Mount = w.root.Home
		for {
			r := w.mount.call(t.Context(), fsapi.Cred{}, q)
			look()
			if r.Code != fsapi.Unavailable || w.mount.Failed() {
				return r.Code
			}
			again.Add(1)
			time.Sleep(2 * time.Millisecond)
		}
	}
	for i := range 4 {
		clients.Go(func() {
			dir := fmt.Sprint("d", i)
			for begun.Add(1) <= rounds && !t.Failed() {
				for _, q := range []fsapi.Command{{Operation: fsapi.Mkdir, Parent: w.root, Name: dir, Mode: 0o755}, {Operation: fsapi.Sync, Object: w.root, Durability: fsapi.DirectoryDurability}, {Operation: fsapi.Rmdir, Parent: w.root, Name: dir}} {
					if code := call(q); code != fsapi.OK {
						t.Errorf("%v of %s: %v, the mount failed: %v", q.Operation, dir, code, w.mount.Failed())
						return
					}
					changes.Add(1)
				}
			}
		})
	}
	rng := rand.New(rand.NewPCG(77200, 1))
	flaps, cuts := 0, 0
	done := make(chan struct{})
	go func() { clients.Wait(); close(done) }()
	for over := false; !over; flaps++ {
		time.Sleep(time.Duration(rng.IntN(30)) * time.Millisecond)
		g.Close()
		time.Sleep(time.Duration(rng.IntN(10)) * time.Millisecond)
		if rng.IntN(2) == 0 && int64(cuts) < 12+changes.Load()*2/3 { // up to 60, and 48 changes
			cuts++
			w.away(roleC, w.ac)
			w.net.settle()
			w.ac = w.net.open(roleA, roleC)
		}
		look() // here too: on a loaded machine none of the 72 answers came beside a doubt
		g.Open(hash)
		select {
		case <-done:
			over = true
		default:
		}
	}
	w.file("last")
	w.until("the last forget", func() bool { return c.open.Load() == 0 })
	o, err := repl.Origin()
	if err != nil {
		t.Fatal(err)
	}
	ops := 0
	for try := 0; try == 0 || ops > 1 && try < 20; try++ {
		if s := w.syncDir(); s.Code != fsapi.OK { // the forget of the CREATE is over once the next job has run, which can be behind this answer
			t.Fatal(s.Code)
		}
		time.Sleep(time.Duration(try) * 10 * time.Millisecond)
		ops = reflect.ValueOf(o).Elem().FieldByName("ops").Len()
	}
	t.Logf("%d changes and syncs, %d asked again, %d flaps with %d cuts, up to %d in doubt, %d operations kept", changes.Load(), again.Load(), flaps, cuts, most.Load(), ops)
	if ops > 1 || most.Load() == 0 {
		t.Error("operations stay, or none was in doubt")
	}
}
