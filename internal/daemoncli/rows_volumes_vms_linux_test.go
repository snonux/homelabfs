package daemoncli

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// rowStall is how long the writes of a volume that is not taken over may pause. What a fault stops waits for the takeover, which takes
// many times that.
const rowStall = time.Minute

// newThreeVolumes makes three volumes on the three nodes. Each has a daemon of its own on every node, with its own directories and port,
// and another node as its A: volume s has it on host s, its B on the next host and its C on the one after. A node has one ID for all, and
// one etcd, one cluster and one fence broker serve them all.
func newThreeVolumes(t *testing.T) (all [3]*takeoverVMs) {
	t.Helper()
	t.Setenv("MEM", "3072") // three daemons in a VM
	volumes := []record.UUID{uuidN(7), uuidN(8), uuidN(9)}
	for s := range all {
		x := &takeoverVMs{labVMs: newLabVMs(t, withVMTakeover), at: 2, lost: 0, next: 1, volumes: volumes, memory: "400MiB"}
		all[s] = x
		x.volume, x.port, x.dir = volumes[s], 7640+10*s, x.dir+"-v"+itoa(s)
		if s > 0 {
			first := all[0]
			x.fences, x.etcd, x.bin = first.fences, first.etcd, first.bin
			names, addresses := x.names, x.addresses
			for m := range x.configs {
				host := (m + s) % 3
				x.names[m], x.addresses[m], x.nodeIDs[m] = names[host], addresses[host], first.configs[host].NodeID
			}
		}
		x.launchesAll(true)
	}
	for s, x := range all {
		x.builds()
		if s > 0 { // the first registration names all, so their files go to its node
			name := all[0].dir + "/exchange/also" + itoa(s)
			all[0].put(0, "exchange/also"+itoa(s), strings.NewReader(string(x.on(0, nil, "cat "+x.dir+"/exchange/source"))))
			all[0].also = append(all[0].also, name)
		}
	}
	for _, x := range all {
		x.register()
	}
	for _, x := range all {
		a := x.installs()
		x.carriesFormation()
		x.forms(a)
	}
	for s, x := range all {
		for _, m := range []int{1, 2} {
			x.on(m, nil, "touch "+x.client(m)+"/rows")
		}
		x.ready()
		x.rowsGoOn(1, 5)
		x.rowsGoOn(2, 5)
		t.Logf("volume %d is served: A is %s, B %s, C %s", s, x.names[0], x.names[1], x.names[2])
	}
	return all
}

// R06: a node loses its power, and it is A of one volume, C of the second and B of the third. The first stands still until C takes it
// over. The other two go on, before, during and after that, each under the authority that it had, and A of the second keeps what its C
// lacks.
//
// The clients of the lost node in the second and third volume have no call open then: a node that is gone with a write of its own open
// stops that volume until a takeover, by design.
func TestLabRowThreeVolumesThreeVMs(t *testing.T) {
	all := newThreeVolumes(t)
	lostA, lostC, lostB := all[0], all[1], all[2]
	lostC.at = 1 // where its clients go on and read
	for x, m := range map[*takeoverVMs]int{lostC: 2, lostB: 1} {
		x.on(m, nil, "touch "+x.client(m)+"/hold "+x.client(m)+"/rows-hold")
		x.rests(m)
	}
	lacked := lostC.behind(0, 2)
	lostA.gone[0], lostC.gone[2], lostB.gone[1] = true, true, true
	lostA.host("cut", 0)
	t.Logf("%s has lost its power", lostA.names[0])
	stalls := watchStalls(t.Context(), lostC, lostB)

	lostA.quiet("A of this volume is lost", 1, 2)
	lostC.goesOnFar(1)
	lostB.goesOnFar(2)
	if lacks := lostC.behind(0, 2); lacks.FramesBehind <= lacked.FramesBehind || lacks.Through < lacked.Through {
		t.Errorf("A of the second volume says of its lost C %+v, and before %+v", lacks, lacked)
	} else {
		t.Logf("A of the second volume keeps %d frames that its lost C lacks", lacks.FramesBehind)
	}

	attempt := lostA.begins("")
	lostA.ends(attempt, nil)
	lostA.rowsGoOn(1, 5)
	lostA.rowsGoOn(2, 5)
	for i, longest := range stalls() {
		x := []*takeoverVMs{lostC, lostB}[i]
		if longest > rowStall {
			t.Errorf("the writes of volume %s stood still for %v", x.volume, longest)
		} else {
			t.Logf("the writes of volume %s never paused for more than %v", x.volume, longest)
		}
	}
	lostC.goesOnFar(1)
	lostB.goesOnFar(2)

	for _, x := range all {
		x.holdsAll()
		others := []int(nil)
		if x == lostA {
			others = []int{1}
		}
		x.rowsShow(x.at, "bc", others...)
	}
	sameAuthority(t, lostC, lostB)
}

// watchStalls looks at the confirmed calls at the node x.at of each volume until its answer is asked for: the longest pause of each.
func watchStalls(ctx context.Context, all ...*takeoverVMs) func() []time.Duration {
	ctx, cancel := context.WithCancel(ctx)
	longest := make([]time.Duration, len(all))
	var looks sync.WaitGroup
	for i, x := range all {
		looks.Go(func() {
			most, since := x.confirmed(x.at), time.Now()
			for ; ctx.Err() == nil; time.Sleep(time.Second) {
				n := x.confirmed(x.at)
				longest[i] = max(longest[i], time.Since(since))
				if n > most {
					most, since = n, time.Now()
				}
			}
		})
	}
	return func() []time.Duration { cancel(); looks.Wait(); return longest }
}

// sameAuthority holds that etcd has the first authority of each volume still, and no attempt at it.
func sameAuthority(t *testing.T, all ...*takeoverVMs) {
	t.Helper()
	for _, x := range all {
		c := (&proof{e: x.etcd, catchUpCluster: &catchUpCluster{serveCluster: x.serveCluster}}).attemptsAt("controller", x.etcd.endpoints[0])
		o, err := c.Observe(t.Context(), x.volume)
		if err != nil || o.Activation == nil || o.Activation.Activation.Authority != hexHash(x.hash) {
			t.Errorf("etcd has %+v of volume %s, not its first authority: %v", o, x.volume, err)
		}
		if r, err := c.GetReservation(t.Context(), x.volume); !errors.Is(err, coord.ErrNotFound) {
			t.Errorf("volume %s has an attempt: %+v, %v", x.volume, r, err)
		}
	}
}
