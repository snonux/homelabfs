package normalnode

import (
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/transport"
)

// C's session is lost at message k of its Sync, and the next one at message j of the
// return. The Sync has no success, and once C is back nothing of it holds up A or C:
// both writers go on, and so does the next Sync (task 9b5; Replication-protocol part 2,
// "Remote Sync").
func TestClientSyncLossAndReturn(t *testing.T) {
	const total = 7 // GETATTR and its reply, BARRIER, the cut, DATA, DURABLE, DONE
	for _, i := range []int{roleB, roleC} {
		for k := int64(1); k <= total; k++ {
			for j := int64(0); j <= 12; j++ {
				t.Run(fmt.Sprintf("node %d, %d-%d", i, k, j), func(t *testing.T) {
					t.Parallel()
					c := newClientWorldWith(t, 6100+uint64(10000*i)+uint64(100*k+j), ClientOptions{Barriers: true, HolderWait: time.Hour})
					c.writes(i, "own")
					c.writes(roleB+roleC-i, "foreign")
					c.net.settle()
					first := c.sessionOf(i)
					at := c.lost(first, k)
					q := reviewRootSync(c, i)
					select {
					case <-at:
					case <-time.After(20 * time.Second):
						t.Fatalf("no message %d", k)
					}
					c.away(i, first)
					if code := c.code(q); code == fsapi.OK {
						t.Fatal("a Sync that lost its session succeeded")
					}
					c.net.settle()
					if j > 0 { // the second session does not live long either
						var count atomic.Int64
						node := c.nodes[i].launch.Node
						c.net.lose.set(func(f transport.Frame) bool {
							if f.Source != node && f.Destination != node {
								return false
							}
							return f.Session == first || count.Add(1) >= j
						})
						second := c.net.open(roleA, i)
						c.net.settle()
						c.away(i, second)
						c.net.settle()
					}
					c.net.lose.set(nil)
					c.net.open(roleA, i)
					c.until("A holds nothing", c.quiescent)
					c.writes(i, "own again")
					c.writes(roleB+roleC-i, "foreign again")
					for _, n := range []int{i, roleB + roleC - i} {
						if code := c.code(reviewRootSync(c, n)); code != fsapi.OK {
							t.Fatalf("Sync of node %d after the return: %v; A: %v", n, code, c.net.carriers[roleA].LastError())
						}
					}
					if err := c.nodes[i].r.OriginGate(); err != nil {
						t.Fatal(err)
					}
				})
			}
		}
	}
}
