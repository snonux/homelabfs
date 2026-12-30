package normalnode

import (
	"fmt"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// newSyncRetire is A with retirement beside clients that sync, without a mount: there an
// origin comes back on a new session, and so do the syncs that it had open.
func newSyncRetire(t *testing.T, seed uint64) *retireWorld {
	t.Helper()
	c := newClientWorldLimited(t, seed, ClientOptions{Barriers: true, Retirement: true, HolderWait: time.Hour}, ledgerLimits(1000))
	copies := copiesFor(c)
	copies.asInventory()
	w := &retireWorld{claimWorld: &claimWorld{clientWorld: c, disk: newStoreDisk(t, vfs.Config{Seed: seed, DataLoss: vfs.Random, NamespaceLoss: vfs.Random})}, copies: copies, every: 1}
	w.p = w.producerAt(roleA, w.disk, 1)
	t.Cleanup(func() { stopProducer(t, w.p) })
	return w
}

// C's session is lost at message k of its Sync, and the next one at message j of the return,
// while both sides forget syncs. The Sync has no success. After the return a new one has, and
// then neither A nor C keeps anything of any of them: what A held of a sync that had no answer
// goes with its frame as well. Every slot can retire and is on two disks after a power cut.
func TestReviewSyncLostBesideRetirement(t *testing.T) {
	for k := int64(1); k <= 7; k++ { // GETATTR and its reply, BARRIER, the cut, DATA, DURABLE, DONE
		for _, j := range []int64{0, 1, 3, 6, 9} {
			t.Run(fmt.Sprintf("%d-%d", k, j), func(t *testing.T) {
				t.Parallel()
				w := newSyncRetire(t, 90500+uint64(100*k+j))
				w.writes(roleB, "foreign")
				w.writes(roleC, "own")
				if code := w.code(reviewRootSync(w.clientWorld, roleC)); code != fsapi.OK {
					t.Fatal(code)
				}
				w.net.settle()
				w.copies.feedAll()
				w.mustPass(w.p)
				w.writes(roleC, "own two")
				w.net.settle()
				first := w.sessionOf(roleC)
				at := w.lost(first, k)
				q := reviewRootSync(w.clientWorld, roleC)
				<-at
				w.copies.feedAll()
				if err := w.closureOfA().releasePublished(); err != nil {
					t.Fatal(err)
				}
				w.away(roleC, first)
				if code := w.code(q); code == fsapi.OK {
					t.Fatal("a Sync that lost its session succeeded")
				}
				w.net.settle()
				if j > 0 {
					n := int64(0)
					node := w.nodes[roleC].launch.Node
					w.net.lose.set(func(f transport.Frame) bool {
						if f.Source != node && f.Destination != node {
							return false
						}
						w.net.mu.Lock()
						defer w.net.mu.Unlock()
						n++
						return f.Session == first || n >= j
					})
					second := w.net.open(roleA, roleC)
					w.net.settle()
					w.away(roleC, second)
					w.net.settle()
				}
				w.net.lose.set(nil)
				w.net.open(roleA, roleC)
				w.until("A holds nothing", w.quiescent)
				w.writes(roleC, "own again")
				w.writes(roleB, "foreign again")
				for _, n := range []int{roleC, roleB} {
					if code := w.code(reviewRootSync(w.clientWorld, n)); code != fsapi.OK {
						t.Fatalf("Sync of node %d after the return: %v; A: %v", n, code, w.net.carriers[roleA].LastError())
					}
				}
				w.writes(roleC, "last")
				w.net.settle()
				w.copies.feedAll()
				w.mustPass(w.p)
				o, err := w.nodes[roleC].r.Origin()
				if err != nil {
					t.Fatal(err)
				}
				if n := o.ForgetBarriers(); n != 0 || len(w.closureOfA().recipient.HeldBarriers()) != 0 || len(w.live()) != 0 {
					t.Fatalf("C keeps %d syncs, A %d and the claims %v", n, len(w.closureOfA().recipient.HeldBarriers()), w.live())
				}
				if got := w.newest().serial(); got != w.published() {
					t.Fatalf("the checkpoint is at %d of %d", got, w.published())
				}
				w.crashed(w.published())
			})
		}
	}
}
