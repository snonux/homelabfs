package daemoncli

import (
	"bytes"
	"context"
	"errors"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/testport"
)

const nfsJukebox = 10008 // NFS3ERR_JUKEBOX: the client asks again later

// mountsBesideSnapshots are the daemons of labMounts with the snapshot keys too.
func mountsBesideSnapshots(t *testing.T, interval time.Duration) (snapshotClients, *labMounts) {
	t.Helper()
	testNFSLoopback, testNFSUnreservedPorts = true, true
	t.Cleanup(func() { testNFSLoopback, testNFSUnreservedPorts = false, false })
	s := clientsBesideSnapshotsWith(t, interval, false, func(c *Config) {
		c.AllOriginNFSLab, c.AllOriginNFSLabMount = true, true
		c.AllOriginNFSLabListen, c.AllOriginNFSLabClient = "127.0.0.1:"+itoa(testport.Reserve(t)), "127.0.0.1"
	})
	x := &labMounts{catchUpCluster: s.c}
	for _, m := range []int{0, 2} {
		s.await("an export", func() bool { return strings.Contains(s.logs[m].String(), labReady) })
		x.rpc[m] = dialRPC(t, s.configs[m].AllOriginNFSLabListen)
		root := x.rpc[m].mountRoot(t)
		if x.root != nil && !bytes.Equal(root, x.root) {
			t.Fatal("A and C export two roots")
		}
		x.root = root
	}
	return s, x
}

// A kernel client beside a snapshot: it reads, a change is told to come again and has no
// effect, and the run goes on after the release at both ends.
func TestLabMountBesideASnapshot(t *testing.T) {
	s, x := mountsBesideSnapshots(t, time.Hour)
	file := x.create(0, "file")
	if st := x.write(2, file, "before"); st != 0 {
		t.Fatalf("WRITE: %d", st)
	}
	set := s.held(0x91)
	for _, m := range []int{0, 2} {
		if st, got := x.read(m, file); st != 0 || got != "before" {
			t.Fatalf("READ at daemon %d: %d %q", m, st, got)
		}
		if st := x.write(m, file, "during"); st != nfsJukebox {
			t.Fatalf("WRITE at daemon %d beside a set: %d", m, st)
		}
		if st, got := x.read(m, file); st != 0 || got != "before" {
			t.Fatalf("a WRITE that shall come again had an effect: %d %q", st, got)
		}
	}
	s.release(set)
	if got := s.names(); !got["file"] {
		t.Fatalf("the set has %v", got)
	}
	for _, m := range []int{0, 2} {
		data := "after at " + itoa(m)
		if st := x.write(m, file, data); st != 0 {
			t.Fatalf("WRITE at daemon %d after the release: %d", m, st)
		}
		if st, got := x.read(2-m, file); st != 0 || got != data {
			t.Fatalf("READ at daemon %d: %d %q", 2-m, st, got)
		}
		if strings.Contains(s.logs[m].String(), labOver) {
			t.Fatalf("daemon %d calls the run over", m)
		}
	}
}

// The gate closes at any moment of a WRITE, which is a change and its Sync: also between
// the two. That ends neither the run nor the cut, and no Sync counts as failed.
func TestLabMountUnderTheGate(t *testing.T) {
	s, x := mountsBesideSnapshots(t, time.Hour)
	file := x.create(2, "file")
	a := s.serves[0].node.Replication()
	in, ok := a.SnapshotInstalled()
	if !ok {
		t.Fatal("no install")
	}
	gate := a.SnapshotGate(in.Generation)
	stop, ended := make(chan struct{}), make(chan error, 1)
	cuts := 0
	go func() {
		rng := rand.New(rand.NewPCG(1, 91))
		for {
			select {
			case <-stop:
				ended <- nil
				return
			case <-time.After(time.Duration(rng.IntN(40)) * time.Millisecond):
			}
			ctx, end := context.WithTimeout(context.Background(), 10*time.Second)
			err := gate.Close(ctx, s.auth.Closure)
			time.Sleep(time.Duration(rng.IntN(6000)) * time.Microsecond) // a Sync comes after the drain
			if err == nil {
				_, err = a.SnapshotCut(ctx, in.Generation, s.auth.Closure)
			}
			end()
			if err = errors.Join(err, gate.Open(context.Background(), s.auth.Closure)); err != nil {
				ended <- err
				return
			}
			cuts++
		}
	}()
	later, slowest := 0, time.Duration(0)
	for i := range 30 {
		data, from := "turn "+itoa(i), i%2*2
		start := time.Now()
		for st := x.write(from, file, data); st != 0; st = x.write(from, file, data) {
			if later++; st != nfsJukebox || later > 20 {
				t.Fatalf("WRITE %d: %d after %v", i, st, time.Since(start))
			}
			if _, got := x.read(from, file); got == data {
				t.Fatalf("WRITE %d shall come again and is done", i)
			}
		}
		slowest = max(slowest, time.Since(start))
		if st, got := x.read(2-from, file); st != 0 || got != data {
			t.Fatalf("READ %d: %d %q", i, st, got)
		}
	}
	close(stop)
	if err := <-ended; err != nil {
		t.Fatalf("after %d cuts: %v", cuts, err)
	}
	t.Logf("%d cuts under 30 writes, %d of them came again, the slowest took %v", cuts, later, slowest)
}

// The lab client with receipts sends a request once, so it stays apart from snapshots.
func TestLabMountSnapshotKeys(t *testing.T) {
	both := func(c *Config) {
		withSnapshotCheckpoints(c)
		c.AllOriginClientIO, c.AllOriginNFSLab = true, true
		c.AllOriginNFSLabListen, c.AllOriginNFSLabClient = "127.0.0.1:20490", "127.0.0.1"
	}
	refusedConfigs(t, map[string]func(*Config){"without the mount": both})
	c := newServeCluster(t).configs[0]
	both(&c)
	c.AllOriginNFSLabMount = true
	if err := checkW1Keys(c, false); err != nil {
		t.Fatal(err)
	}
	r := serveReplication(c, nil, nil)
	if !r.SnapshotGate || !r.Checkpoints.FromCatchUp || r.PlanSnapshotRequests || !r.Client.LabMount || r.Client.Numbered {
		t.Fatalf("%+v, %+v", r, r.Client)
	}
}
