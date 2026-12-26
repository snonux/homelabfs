package nfsfront

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"net"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
)

var astraVerf = [8]byte{0x0a, 0x0b, 0x0c, 0x0d, 0x10, 0x20, 0x30, 0x40}

func astraWantTimes(v [8]byte) (uint32, uint32) {
	return binary.BigEndian.Uint32(v[:4]), binary.BigEndian.Uint32(v[4:])
}

type astraLog struct {
	inner fsapi.Filesystem
	mu    sync.Mutex
	cmds  []fsapi.Command
}

func (g *astraLog) Dispatch(ctx context.Context, r *fsapi.Request, c fsapi.Command) error {
	g.mu.Lock()
	g.cmds = append(g.cmds, c)
	g.mu.Unlock()
	return g.inner.Dispatch(ctx, r, c)
}

func (g *astraLog) snapshot() []fsapi.Command {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]fsapi.Command(nil), g.cmds...)
}

func astraLoggedRig(t *testing.T) (*rig, *astraLog) {
	t.Helper()
	g := &astraLog{}
	r := newRig(t, func(fs fsapi.Filesystem) fsapi.Filesystem { g.inner = fs; return g })
	return r, g
}

func TestReviewAstraExclusiveCreateCarriesTimesAndTwoSyncs(t *testing.T) {
	r, g := astraLoggedRig(t)
	c := r.dial()
	root := c.mnt("/")
	st, fh, attr := c.createExclusive(root, "x", astraVerf)
	if st != nfs3OK {
		t.Fatal(st)
	}
	at, mt := astraWantTimes(astraVerf)
	if attr.atime[0] != at || attr.mtime[0] != mt || attr.atime[1] != 0 || attr.mtime[1] != 0 {
		t.Fatalf("reply times %+v", attr)
	}
	astraWantCreateThenSyncs(t, g.snapshot(), at, mt)
	astraWantRetry(t, c, root, fh)
	r.restart()
	c = r.dial()
	c.mnt("/")
	if st, again, a := c.createExclusive(root, "x", astraVerf); st != nfs3OK || !bytes.Equal(again, fh) || a.atime[0] != at {
		t.Fatal("retry after restart", st, a)
	}
}

func astraWantCreateThenSyncs(t *testing.T, cmds []fsapi.Command, at, mt uint32) {
	t.Helper()
	var create, syncs int
	var order []fsapi.DurabilityRequest
	seenCreate := false
	for _, cmd := range cmds {
		switch cmd.Operation {
		case fsapi.Create:
			create++
			seenCreate = true
			if cmd.Attributes.Atime == nil || cmd.Attributes.Mtime == nil || cmd.Attributes.Atime.Seconds != int64(at) || cmd.Attributes.Mtime.Seconds != int64(mt) {
				t.Fatal("CREATE times", cmd.Attributes)
			}
		case fsapi.Setattr:
			t.Fatal("EXCLUSIVE CREATE stored the verifier with SETATTR")
		case fsapi.Sync:
			syncs++
			if seenCreate {
				order = append(order, cmd.Durability)
			}
		}
	}
	if create != 1 || syncs < 2 || len(order) < 2 || order[0] != fsapi.FileDurability || order[1] != fsapi.DirectoryDurability {
		t.Fatal("create", create, "syncs", order)
	}
}

func astraWantRetry(t *testing.T, c *client, root, fh []byte) {
	t.Helper()
	if st, again, _ := c.createExclusive(root, "x", astraVerf); st != nfs3OK || !bytes.Equal(again, fh) {
		t.Fatal("retry", st)
	}
	other := astraVerf
	other[0] ^= 0xff
	if st, _, _ := c.createExclusive(root, "x", other); st != nfs3ErrExist {
		t.Fatal("other verifier", st)
	}
}

func TestReviewAstraReplyWaitsForBothSyncs(t *testing.T) {
	astraHoldSync(t, fsapi.FileDurability)
	astraHoldSync(t, fsapi.DirectoryDurability)
}

func astraHoldSync(t *testing.T, hold fsapi.DurabilityRequest) {
	t.Helper()
	g := &recorder{}
	r := newRig(t, func(fs fsapi.Filesystem) fsapi.Filesystem { g.inner = fs; return g })
	t.Cleanup(g.release)
	c := r.dial()
	root := c.mnt("/")
	g.mu.Lock()
	g.holdOn, g.hold, g.held = hold, make(chan struct{}), make(chan struct{}, 1)
	g.mu.Unlock()
	got := make(chan uint32, 1)
	go func() {
		st, _, _ := c.createExclusive(root, "held", astraVerf)
		got <- st
	}()
	select {
	case <-g.held:
	case st := <-got:
		t.Fatal("answered before", hold, st)
	case <-time.After(30 * time.Second):
		t.Fatal("never reached", hold)
	}
	select {
	case st := <-got:
		t.Fatal("answered while", hold, "held", st)
	default:
	}
	g.release()
	if st := <-got; st != nfs3OK {
		t.Fatal("after", hold, st)
	}
}

func TestReviewAstraUncheckedCreateHasNoTimes(t *testing.T) {
	r, g := astraLoggedRig(t)
	c := r.dial()
	root := c.mnt("/")
	if st, _ := c.create(root, "u", createUnchecked, 0o644); st != nfs3OK {
		t.Fatal(st)
	}
	for _, cmd := range g.snapshot() {
		if cmd.Operation == fsapi.Create && (cmd.Attributes.Atime != nil || cmd.Attributes.Mtime != nil) {
			t.Fatal("unchecked create carried times")
		}
	}
}

type astraKill struct {
	inner fsapi.Filesystem
	after fsapi.Operation
	sync  fsapi.DurabilityRequest
	armed atomic.Bool
}

func (k *astraKill) Dispatch(ctx context.Context, r *fsapi.Request, c fsapi.Command) error {
	if k.armed.Load() {
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
		select {}
	}
	err := k.inner.Dispatch(ctx, r, c)
	if err == nil && c.Operation == k.after && (k.after != fsapi.Sync || c.Durability == k.sync) {
		k.armed.Store(true)
	}
	return err
}

func TestReviewAstraCrashChild(t *testing.T) {
	dir := os.Getenv("HFS_REVIEW_ASTRA_DIR")
	if dir == "" {
		t.Skip("review crash child")
	}
	v, err := nfsdev.Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	var fs fsapi.Filesystem = v.Service
	switch os.Getenv("HFS_REVIEW_ASTRA_MODE") {
	case "after-create":
		fs = &astraKill{inner: fs, after: fsapi.Create}
	case "after-file-sync":
		fs = &astraKill{inner: fs, after: fsapi.Sync, sync: fsapi.FileDurability}
	default:
		t.Fatal("mode")
	}
	s, err := New(Config{Enabled: true, Service: fs, Volume: v.Info.Volume, Root: v.Info.Root, IOBytes: v.Info.IOBytes, Clients: []netip.Addr{netip.MustParseAddr("127.0.0.1")}, AllowUnreservedPorts: true})
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(os.Stdout).Encode(map[string]string{"listen": l.Addr().String()}); err != nil {
		t.Fatal(err)
	}
	_ = s.Serve(l)
}

func TestReviewAstraKillAfterCreateThenRetry(t *testing.T) {
	astraKillThenRetry(t, "after-create")
	astraKillThenRetry(t, "after-file-sync")
}

func TestReviewAstraSeveralExclusiveCreatesKeepTheirOwnTimes(t *testing.T) {
	r := newRig(t, nil)
	c := r.dial()
	root := c.mnt("/")
	for i := 0; i < 8; i++ {
		v := astraVerf
		v[7] = byte(i)
		name := string(rune('a' + i))
		st, _, a := c.createExclusive(root, name, v)
		at, mt := astraWantTimes(v)
		if st != nfs3OK || a.atime[0] != at || a.mtime[0] != mt {
			t.Fatal(name, st, a)
		}
		if st, _, _ := c.createExclusive(root, name, v); st != nfs3OK {
			t.Fatal("retry", name, st)
		}
	}
}
