//go:build linux

package daemoncli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

func cutThird9m(o *serveOptions, which int, mark string) {
	next := 0
	o.network = func(_ Config, below transport.Network) transport.Network {
		if next++; next == which+1 {
			return cutNet{below, mark}
		}
		return below
	}
}

// Part 17, item 6: "A network outage heals." Also with a mount.
func TestReview9mAnOutageOfC(t *testing.T) {
	mark := filepath.Join(t.TempDir(), "cut")
	o := txnServeOptions()
	cutThird9m(&o, 2, mark)
	x, s := mountTransactions(t, o)
	x.create(2, "a")
	time.Sleep(time.Second) // nothing is under way
	if err := os.WriteFile(mark, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	a, c := s.serves[0].node.Replication(), s.serves[2].node.Identity().Node
	s.await("the end of the session", func() bool { _, ok := a.SessionWith(c); return !ok })
	if err := os.Remove(mark); err != nil {
		t.Fatal(err)
	}
	if out := s.rename("a", "b"); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if _, ok := a.SessionWith(c); ok {
			return
		}
	}
	t.Errorf("the network is back for 15 s and C has no session with A; A says: slot %v, partner %v", a.SlotWait(), a.PartnerWait())
}

// B is off the network for a moment, again and again, while a client of C writes and syncs and transactions go on. B is no part of a mount without
// transactions. Nothing may end, and nobody may wait for good.
func TestReview9mBGoesAwayForAMoment(t *testing.T) {
	mark := filepath.Join(t.TempDir(), "cut")
	o := txnServeOptions()
	cutThird9m(&o, 1, mark)
	x, s := mountTransactions(t, o)
	file := x.create(2, "file")
	x.create(0, "n")
	stop, done, wrote := make(chan struct{}), make(chan struct{}), 0
	var longest time.Duration
	codes := map[uint32]int{}
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			began := time.Now()
			st := x.write(2, file, "w"+itoa(wrote))
			longest = max(longest, time.Since(began))
			codes[st]++
			switch st {
			case 0:
				wrote++
			case nfsJukebox, nfsNoSpace:
				time.Sleep(50 * time.Millisecond)
			default:
				t.Errorf("WRITE %d: %d", wrote, st)
				return
			}
		}
	}()
	name, moved := "n", 0
	for turn := range 5 {
		for end := time.Now().Add(700*time.Millisecond + time.Duration(turn)*31*time.Millisecond); time.Now().Before(end); {
			to := "n" + itoa(moved)
			if out := s.rename(name, to); out.State != fsapi.Committed {
				t.Fatalf("turn %d: %+v", turn, out)
			}
			name = to
			moved++
		}
		s.number++
		waiting := s.service().Execute(s.request(s.number, name, name+"x")) // under way at the cut
		if err := os.WriteFile(mark, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		time.Sleep(1500 * time.Millisecond)
		if err := os.Remove(mark); err != nil {
			t.Fatal(err)
		}
		_ = waiting
		if out := s.asks(s.number, name, name+"x"); out.State != fsapi.Committed {
			t.Fatalf("turn %d behind the cut: %+v, status %v", turn, out, s.serves[0].node.Replication().SlotWait())
		}
		name += "x"
	}
	close(stop)
	<-done
	t.Logf("%d writes, %d transactions, %v, longest %v", wrote, moved, codes, longest)
	x.neverOver()
}

// With trims below the starts: syncs' frames go from each disk like the others.
func TestReview9mTrimsWithSyncs(t *testing.T) {
	o := txnServeOptions()
	trimsSoon(&o)
	x, s := mountTransactions(t, o)
	file, name := x.create(2, "file"), "file"
	of := s.configs[2].NodeID
	trimmed := func() (n int) {
		for m := range 3 {
			for _, r := range s.retention(m).Streams {
				if r.StreamOrigin == of && r.Trims > 0 {
					n++
					break
				}
			}
		}
		return n
	}
	n := 0
	for ; n < 1200 && (n < 200 || trimmed() < 3); n++ {
		x.untilRoom("WRITE "+itoa(n), func() uint32 { return x.write(n%2*2, file, "turn "+itoa(n)) })
		if n%10 == 9 {
			to := "t" + itoa(n)
			if out := s.rename(name, to); out.State != fsapi.Committed {
				t.Fatalf("%+v", out)
			}
			name = to
		}
	}
	t.Logf("%d changes, C's stream was trimmed at %d nodes", n, trimmed())
	if trimmed() < 3 {
		t.Error("no trim of C's stream at a node")
	}
	for m, l := range s.logs {
		for line := range strings.Lines(l.String()) {
			// With the race detector a node may need longer for a start than A waits before it says so. The trims above show that it went on.
			if strings.Contains(line, "stays in A's memory role") || !proofRace && strings.Contains(line, "WAITING(start)") {
				t.Errorf("daemon %d: %.400s", m, line)
			}
		}
	}
	x.neverOver()
}

func TestReview9mMixedMounts(t *testing.T) {
	for name, edit := range map[string]func(*Config){
		"15 beside 79": func(c *Config) {
			d := *c
			withoutLab9m(&d)
			*c = d
		},
		"67 beside 79": func(c *Config) { c.AllOriginTransactions = false },
	} {
		t.Run(name, func(t *testing.T) {
			x := newLabMounts(t, withLabTransactions)
			edit(&x.configs[2])
			writeAllOrigin(t, configName(x.configs[2]), x.configs[2])
			x.settings = record.RunsManifest()
			if !x.configs[2].AllOriginTransactions {
				x.settings = record.Hash{}
			}
			x.start(txnServeOptions())
			x.install(0, 1)
			a := x.serves[0].node.Replication()
			x.await("A and B", func() bool { _, ok := a.SessionWith(x.serves[1].node.Identity().Node); return ok })
			time.Sleep(500 * time.Millisecond)
			for _, m := range []int{0, 1} {
				if _, ok := x.serves[m].node.Replication().SessionWith(x.serves[2].node.Identity().Node); ok {
					t.Errorf("daemon %d has a session with the other kind", m)
				}
			}
			if a.FirstWriteWait() == nil {
				t.Error("A grants")
			}
		})
	}
}

func withoutLab9m(c *Config) {
	c.AllOriginNFSLab, c.AllOriginNFSLabMount, c.AllOriginNFSLabListen, c.AllOriginNFSLabClient = false, false, "", ""
}

func TestReview9mKeysBesideAMount(t *testing.T) {
	good := newServeCluster(t).configs[0]
	withTransactions(&good)
	withLabMount(&good, "127.0.0.1:20490")
	check := func(c Config) error {
		err := checkW1Keys(c, true)
		if err == nil {
			_, err = labNFSSettingsOf(c)
		}
		return err
	}
	for name, change := range map[string]func(*Config){
		"readiness":     func(c *Config) { c.AllOriginReadiness = true },
		"takeover":      func(c *Config) { c.AllOriginTakeover = true },
		"no retention":  func(c *Config) { c.AllOriginRetention = false },
		"resync":        func(c *Config) { c.AllOriginReplicaResync, c.AllOriginAdmin = true, true },
		"inspect":       func(c *Config) { c.AllOriginReplicaInspect = true },
		"nameless":      func(c *Config) { c.AllOriginNamelessEnd = true },
		"holder":        func(c *Config) { c.AllOriginSnapshotHolder = testHolder },
		"second client": func(c *Config) { c.AllOriginNFSLabSecondClient = "127.0.0.2" },
		"etcd gate":     func(c *Config) { c.AllOriginEtcdGate = true },
	} {
		c := good
		change(&c)
		t.Logf("%s: %v", name, check(c))
	}
}
