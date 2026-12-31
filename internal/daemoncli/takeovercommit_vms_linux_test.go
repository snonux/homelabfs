package daemoncli

// C loses its power in VMs right behind the commit of a takeover (task ad5): etcd has the successor, and C has served nobody under it. The
// same in process: takeovercold_commit_linux_test.go.

import (
	"context"
	"encoding/hex"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
)

// commits approves what the attempt asks for, and returns with the hash of the successor as soon as etcd has it. confirmed is what the
// client of C was told of before. With serves it returns only when C begins to serve: the broker is asked once more before that.
func (x *takeoverVMs) commits(attempt string, serves bool) (confirmed int) {
	x.t.Helper()
	ctx, cancel := context.WithCancel(x.t.Context())
	var carrier sync.WaitGroup
	carrier.Go(func() { x.carries(ctx, x.at, x.fence()) })
	defer func() { cancel(); carrier.Wait() }()
	etcd := (&proof{e: x.etcd, catchUpCluster: &catchUpCluster{serveCluster: x.serveCluster}}).attemptsAt("controller", x.etcd.endpoints[0])
	want := x.asks(attempt)
	confirmed = len(x.writes(x.at, "done"))
	x.approves(want, attempt)
	old := hexHash(x.hash)
	for end := time.Now().Add(3 * vmTakeoverPatience); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		got, err := etcd.GetActivation(x.t.Context(), uuidN(7))
		if now := got.Activation.Authority; err == nil && now != old {
			if n, err := hex.Decode(x.hash[:], []byte(now)); err != nil || n != len(x.hash) {
				x.t.Fatalf("%q, %v", now, err)
			}
			if serves {
				x.comesTo(attempt, "V1", func(c *admin.TakeoverController) bool { return c.Step == "V1" })
			}
			return confirmed
		}
	}
	lag, err := x.lag(x.at)
	x.t.Fatalf("no commit: %+v, %v", lag.Takeover.Controller, err)
	return 0
}

// A is lost, and C loses its power as soon as the successor is in etcd, or as soon as it begins to serve. The next takeover has to
// replace B, which runs, or the C of before is the one that never comes: C starts again and gives A's node what it needs, and that pair
// goes on with all that any client was told of. The command is given at C's node in one case and at A's in the other.
func TestLabTakeoverCommitThreeVMs(t *testing.T) {
	for _, c := range []struct {
		step string
		at   int
	}{{"I4", 2}, {"V1", 0}} {
		t.Run(c.step, func(t *testing.T) {
			x := newTakeoverVMs(t)
			x.ready()
			t.Log("A loses its power")
			x.gone[0] = true
			x.host("cut", 0)
			attempt := x.begins("")
			confirmed := x.commits(attempt, c.step == "V1")
			x.gone[2] = true
			x.host("cut", 2)
			if n := len(x.writes(2, "done")) - confirmed; c.step == "I4" && n != 0 {
				t.Errorf("C confirmed %d writes to its client under the successor", n)
			} else {
				t.Logf("C lost its power at %s, with %d writes confirmed under the successor", c.step, n)
			}

			x.brokerStops(2)
			x.rises(2)
			x.until("the status of "+x.names[2], func() error { _, err := x.lag(2); return err })
			x.joins(0)
			x.at, x.lost, x.next = c.at, 1, 2-c.at
			attempt = x.begins(" --cold")
			x.gone[1] = true // the broker stops it, by the second approval: the first one is of the guest launch that C had
			x.finishes(attempt, func() {})
			x.at, x.next = 0, 2 // C's node was in the pair before and has the order now, wherever the command was given
			x.goesOn(0, 2*vmFiles)
			x.holdsAll()
			t.Logf("%s has all that the clients wrote, and goes on", x.names[0])
		})
	}
}
