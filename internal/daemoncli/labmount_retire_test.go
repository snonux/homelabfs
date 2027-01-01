package daemoncli

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/vfs"
)

func withLabRetirement(c *Config) {
	c.AllOriginCheckpoints, c.AllOriginRetirement, c.AllOriginNamelessEnd = true, true, true
}

// labRetireOptions leave the producer its own pace: 16 slots, or a look in a second when 32
// have no checkpoint.
func labRetireOptions() serveOptions {
	opts := retentionServeOptions
	opts.checkpoints = func(o *normalnode.ClientCheckpoints) {
		o.Space = func(context.Context) (vfs.Space, error) { return vfs.Space{Total: 1 << 40, Free: 1 << 40}, nil } // not the machine's own disk
	}
	return opts
}

// untilRoom repeats a call as a kernel does that is told to come again later. Beside transactions, which have no producer of checkpoints, a full
// view may also say with -race that there is no room (comesAgain).
func (x *labMounts) untilRoom(what string, call func() uint32) (later int) {
	x.t.Helper()
	for end := time.Now().Add(max(x.limit, 2*time.Minute)); ; later++ {
		st := call()
		if st == 0 {
			return later
		}
		o, producer := x.serves[0].node.CheckpointObservation()
		if again := st == nfsJukebox || !producer && comesAgain(st); !again || time.Now().After(end) {
			x.t.Fatalf("%s: %d after %d answers to come again: %+v", what, st, later, o)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (x *labMounts) remove(m int, name string) uint32 {
	x.t.Helper()
	st, _ := x.nfs(m, 12, opaque(opaque(nil, x.root), []byte(name)))
	return st
}

// More changes than the view has room for, through both mounts, each synced, with files that
// come and go, and without B for the second half. Nothing is lost and the run goes on.
func TestLabMountRetires(t *testing.T) {
	x := startLabMountsWith(t, labRetireOptions(), withLabRetirement)
	a := x.serves[0].node.Replication()
	file := x.create(0, "file")
	later, changes := 0, 2
	for n := range 60 { // CREATE, WRITE, REMOVE of one file, and a WRITE of the other
		if n == 30 {
			x.await("a retirement", func() bool { o := x.checkpoints(0); return o.Published > 0 && o.Kept == nil })
			x.stopOne(1)
			x.await("B gone", func() bool { _, ok := a.SessionWith(x.auth.OwnerPartner.Node); return !ok })
		}
		m, data := n%2*2, "turn "+itoa(n)
		var temporary []byte
		later += x.untilRoom("CREATE", func() (st uint32) {
			args := append(opaque(opaque(nil, x.root), []byte("temporary")), make([]byte, 4+6*4)...)
			st, body := x.nfs(m, 8, args)
			if st == 0 {
				temporary = handleAt(t, "CREATE", body)
			}
			return st
		})
		later += x.untilRoom("WRITE", func() uint32 { return x.write(m, temporary, strings.Repeat("x", 4000)) })
		later += x.untilRoom("REMOVE", func() uint32 { return x.remove(m, "temporary") })
		later += x.untilRoom("WRITE", func() uint32 { return x.write(m, file, data) })
		changes += 4
		if st, got := x.read(2-m, file); st != 0 || !strings.HasPrefix(got, data) {
			t.Fatalf("READ %d at daemon %d: %d %q", n, 2-m, st, got)
		}
	}
	x.await("the last releases", func() bool { return a.HeldResults() == 0 })
	for _, m := range []int{0, 2} {
		if strings.Contains(x.logs[m].String(), labOver) {
			t.Errorf("daemon %d calls a good run over", m)
		}
	}
	t.Logf("%d changes, %d answers to come again, %+v", changes, later, x.checkpoints(0))
}

// The larger volume takes more than its 255 changes too. Its memory follows the changes that
// have no checkpoint yet, each with an image of its own, and not all changes of the run: with
// 2,400 changes (2026-12-30) the three daemons together went up and down between 80 and
// 126 MiB of heap from the 1,600th on.
func TestLabLargeRetires(t *testing.T) {
	x := startLabMountsWith(t, labRetireOptions(), withLabRetirement, withLabLarge)
	file := x.create(0, "file")
	content := x.fill(file, 255)
	var s runtime.MemStats
	for n := 255; n < 600; n++ {
		at := n * 37 % len(content)
		x.untilRoom("WRITE", func() uint32 { return x.writeAt(n%2*2, file, at, []byte{byte(n)}) })
		content[at] = byte(n)
		if n == 300 || n == 599 {
			runtime.GC()
			runtime.ReadMemStats(&s)
			t.Logf("after %d changes: %d MiB of heap in use", n+1, s.HeapInuse>>20)
		}
	}
	for _, m := range []int{0, 2} {
		if st, got := x.read(m, file); st != 0 || got != string(content[:4096]) {
			t.Errorf("READ at daemon %d: %d", m, st)
		}
		if a := x.answers(m); !a.nfs.Serving || a.nfs.LogicalBytes != 512<<10 {
			t.Errorf("daemon %d: %+v", m, a.nfs)
		}
		if strings.Contains(x.logs[m].String(), labOver) {
			t.Errorf("daemon %d ended the run", m)
		}
	}
}

// Beside the mount checkpoints come only with retirement, from one producer, and never
// with what needs every frame of the run at A.
func TestLabRetirementKeys(t *testing.T) {
	base := func(set func(*Config)) func(*Config) {
		return func(c *Config) { withLabMount(c, "127.0.0.1:20490"); withLabRetirement(c); set(c) }
	}
	refusedConfigs(t, map[string]func(*Config){
		"checkpoints alone":  base(func(c *Config) { c.AllOriginRetirement, c.AllOriginNamelessEnd = false, false }),
		"without the mount":  base(func(c *Config) { c.AllOriginNFSLabMount = false }),
		"two producers":      base(func(c *Config) { c.AllOriginSnapshotHolder, c.AllOriginSnapshotCheckpoints = "holder", true }),
		"a set of the large": base(func(c *Config) { c.AllOriginSnapshotHolder, c.AllOriginNFSLabLarge = "holder", true }),
		"readiness":          base(func(c *Config) { c.AllOriginReadiness = true }),
		"trim of old frames": base(func(c *Config) { c.Trim = true }),
	})
	for _, x := range []struct {
		large  bool
		holder string // the barrier captures with the same producer (cb5)
	}{{}, {large: true}, {holder: "holder"}} {
		large := x.large
		c := newServeCluster(t).configs[0]
		withLabMount(&c, "127.0.0.1:20490")
		withLabRetirement(&c)
		c.AllOriginNFSLabLarge = large
		c.AllOriginSnapshotHolder = x.holder
		if err := checkW1Keys(c, false); err != nil {
			t.Fatalf("large %t, holder %q: %v", large, c.AllOriginSnapshotHolder, err)
		}
		if o := serveReplication(c, nil, nil).Client; !o.Retirement || o.Checkpoints == nil || !o.Barriers || !o.LabMount {
			t.Fatalf("%+v", o)
		}
	}
}
