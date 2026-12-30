package normalnode

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs"
)

func newRetireTakeoverMount(t *testing.T, seed, every uint64) *retireMount {
	t.Helper()
	limits := ledgerLimits(4000)
	limits.MaxSnapshotBytes = 512 << 10
	c := newClientWorldLimited(t, seed, ClientOptions{ReadTimeout: time.Second, HolderWait: testHolderWait, ReplyTimeout: gcWait, Barriers: true, LabMount: true, Retirement: true, LabTakeover: true}, limits)
	copies := copiesFor(c)
	copies.asInventory()
	w := &retireMount{&labMountWorld{clientWorld: c}, &retireWorld{claimWorld: &claimWorld{clientWorld: c, disk: newStoreDisk(t, vfs.Config{Seed: seed, DataLoss: vfs.Random, NamespaceLoss: vfs.Random})}, copies: copies, every: every}}
	w.p = w.producerAt(roleA, w.disk, every)
	t.Cleanup(func() { stopProducer(t, w.p) })
	w.opensB()
	var err, rootErr error
	w.mount, err = c.clients[roleC].LabMount(t.Context())
	w.root, rootErr = c.clients[roleC].Root()
	if err = errors.Join(err, rootErr); err != nil {
		t.Fatal(err)
	}
	return w
}

// The session with the same A is lost again and again while many clients change names, and A retires all the time, also while C is
// away. No client is told something false: a change that is done twice, or told as not done, shows as EXIST or NOENT.
func TestReviewMountFlapsWhileARetires(t *testing.T) {
	for seed := uint64(1); seed <= 2; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			w := newRetireTakeoverMount(t, 90450+seed, 1+seed%3)
			const clients, rounds = 4, 10
			var stop atomic.Bool
			var all sync.WaitGroup
			var later, done atomic.Int64
			call := func(what string, q fsapi.Command) (r fsapi.Result) {
				q.Mount = w.root.Home
				for {
					r = w.mount.call(t.Context(), fsapi.Cred{}, q)
					if r.Code == fsapi.Unavailable && !w.mount.Failed() {
						later.Add(1)
						time.Sleep(5 * time.Millisecond)
						continue
					}
					if r.Code != fsapi.OK {
						t.Errorf("%s: %v, failed %v", what, r.Code, w.mount.Failed())
						stop.Store(true)
					}
					return r
				}
			}
			for i := range clients {
				all.Go(func() {
					for n := 0; n < rounds && !stop.Load(); n++ {
						at := fmt.Sprintf("%d of %d", n, i)
						dir, file, last := fmt.Sprint("d", i), fmt.Sprint("n", i, "-", n), fmt.Sprint("f", i)
						sync := func() {
							call("sync "+at, fsapi.Command{Operation: fsapi.Sync, Object: w.root, Durability: fsapi.DirectoryDurability})
						}
						call("MKDIR "+at, fsapi.Command{Operation: fsapi.Mkdir, Parent: w.root, Name: dir, Mode: 0o755})
						sync()
						r := call("CREATE "+at, fsapi.Command{Operation: fsapi.Create, Parent: w.root, Name: file, Mode: 0o644, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly, Create: true, Exclusive: true}})
						if r.Attr == nil {
							t.Error("no attributes")
							return
						}
						data := fmt.Sprintf("round %d of %d", n, i)
						call("WRITE "+at, fsapi.Command{Operation: fsapi.Write, Object: r.Attr.Object, Data: []byte(data)})
						sync()
						call("RENAME "+at, fsapi.Command{Operation: fsapi.RenameOp, Parent: w.root, Name: file, Destination: w.root, DestinationMount: w.root.Home, NewName: last})
						call("RMDIR "+at, fsapi.Command{Operation: fsapi.Rmdir, Parent: w.root, Name: dir})
						sync()
						if got := call("READ "+at, fsapi.Command{Operation: fsapi.Read, Object: r.Attr.Object, Size: 64}); string(got.Data) != data {
							t.Errorf("%s: %q", at, got.Data)
						}
						done.Add(1)
					}
				})
			}
			ended := make(chan struct{})
			go func() { all.Wait(); close(ended) }()
			rnd := rand.New(rand.NewPCG(seed, 7))
			retires := func() {
				_ = errors.Join(w.copies.feed(roleC, nil), w.closureOfA().releasePublished())
				_ = w.p.pass(t.Context())
			}
			flaps := 0
			for running := true; running; {
				select {
				case <-ended:
					running = false
					continue
				case <-time.After(time.Duration(rnd.IntN(40)) * time.Millisecond):
				}
				retires()
				if rnd.IntN(2) > 0 {
					continue
				}
				flaps++
				seen := w.cutAt(int64(1 + rnd.IntN(12)))
				for end := time.Now().Add(300 * time.Millisecond); seen() == 0 && time.Now().Before(end); {
					time.Sleep(time.Millisecond)
				}
				time.Sleep(5 * time.Millisecond)
				for _, i := range []int{roleA, roleC} {
					w.nodes[i].r.CloseSession(w.ac)
				}
				w.net.settle()
				for range 1 + rnd.IntN(3) {
					retires()
				}
				w.net.lose.set(nil)
				w.net.settle()
				w.ac = w.net.open(roleA, roleC)
			}
			t.Logf("%d rounds, %d flaps, %d times asked to wait, slot %d, live %v", done.Load(), flaps, later.Load(), w.published(), w.live())
			if n := w.clients[roleC].open.Load(); n != 0 || w.mount.Failed() {
				t.Errorf("%d in doubt, failed %v", n, w.mount.Failed())
			}
		})
	}
}
