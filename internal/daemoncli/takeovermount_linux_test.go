//go:build linux

package daemoncli

// A mounted volume over a whole takeover (key all_origin_nfs_lab_takeover, task ad5; docs/design/Lab-mount.md, "Over a takeover").

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/testport"
	"git.buetow.org/homelabfs/internal/transport"
)

// silence is a network whose bytes vanish: those that the node sends once mute is set, and those that it gets once deaf is.
type silence struct {
	transport.Network
	mute, deaf *atomic.Bool
}

type silentConn struct {
	net.Conn
	by *silence
}

func (n *silence) Dial(ctx context.Context, local, remote netip.AddrPort) (net.Conn, error) {
	c, err := n.Network.Dial(ctx, local, remote)
	if err != nil {
		return nil, err
	}
	return &silentConn{c, n}, nil
}

func (n *silence) Listen(ctx context.Context, at netip.AddrPort) (net.Listener, error) {
	l, err := n.Network.Listen(ctx, at)
	if err != nil {
		return nil, err
	}
	return &silentListener{l, n}, nil
}

type silentListener struct {
	net.Listener
	by *silence
}

func (l *silentListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &silentConn{c, l.by}, nil
}

func (c *silentConn) Write(b []byte) (int, error) {
	if c.by.mute.Load() {
		return len(b), nil
	}
	return c.Conn.Write(b)
}

func (c *silentConn) Read(b []byte) (int, error) {
	for {
		n, err := c.Conn.Read(b)
		if err != nil || !c.by.deaf.Load() {
			return n, err
		}
	}
}

// mountClient does one change after the other through one NFS connection, as a kernel does: it asks again when it is told to, and it
// takes an answer for the truth. A change that was done and is told otherwise shows as EXIST or NOENT.
type mountClient struct {
	t     *testing.T
	rpc   *rpcClient
	root  []byte
	name  string
	mu    sync.Mutex
	done  int
	waits int // answers "ask again"
	held  int // answers that came only after a while, as that of a change in doubt
	files map[string]string

	hard     string // the address of a mount that outlives the daemon there: the client connects again and repeats its call. Empty: it fails
	repeated int    // calls that were sent again to another daemon
	untrue   int    // of those, the ones that the client was told to have failed because they were done before
	unknown  int    // calls that got IO from a daemon that stopped
}

func (c *mountClient) ask(what string, proc uint32, args []byte) []byte {
	again := false
	for c.t.Context().Err() == nil {
		_ = c.rpc.conn.SetDeadline(time.Now().Add(time.Hour)) // a change in doubt has no answer before the takeover, and with -race all of that took half an hour (2027-01-01)
		asked := time.Now()
		body, err := c.rpc.call(100003, 3, proc, args)
		if time.Since(asked) > 5*time.Second {
			c.mu.Lock()
			c.held++
			c.mu.Unlock()
		}
		if err != nil && c.hard != "" {
			c.connects()
			again = true
			continue
		}
		if err != nil || len(body) < 4 {
			c.t.Errorf("%s of %s: %v %x", what, c.name, err, body)
			return nil
		}
		switch st := binary.BigEndian.Uint32(body); st {
		case 0:
			return body[4:]
		case 10008: // JUKEBOX
			c.mu.Lock()
			c.waits++
			c.mu.Unlock()
			time.Sleep(20 * time.Millisecond)
		case 5: // of a daemon that stops: nobody knows, and the program tries again
			if c.hard == "" {
				c.t.Errorf("%s of %s: IO after %d changes", what, c.name, c.count())
				return nil
			}
			c.mu.Lock()
			c.unknown++
			c.mu.Unlock()
			again = true
			time.Sleep(20 * time.Millisecond)
		case 2, 17: // NOENT, EXIST
			if !again {
				c.t.Errorf("%s of %s: status %d after %d changes", what, c.name, st, c.count())
				return nil
			}
			return c.wasDone(what, proc, args)
		default:
			c.t.Errorf("%s of %s: status %d after %d changes", what, c.name, st, c.count())
			return nil
		}
	}
	return nil
}

func (c *mountClient) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.done
}

// changes runs until stop: MKDIR, a GUARDED CREATE, a WRITE, a RENAME and a RMDIR, none of which may be done twice.
func (c *mountClient) changes(stop <-chan struct{}) {
	none := make([]byte, 6*4)
	for n := 0; ; n++ {
		select {
		case <-stop:
			return
		default:
		}
		dir, file, last := fmt.Sprintf("d-%s-%d", c.name, n), fmt.Sprintf("n-%s-%d", c.name, n), fmt.Sprintf("f-%s", c.name)
		if c.ask("MKDIR", 9, append(dirop(c.root, dir), none...)) == nil {
			return
		}
		body := c.ask("CREATE", 8, append(be32(dirop(c.root, file), 1), none...))
		if len(body) < 60 {
			return
		}
		data := fmt.Sprintf("round %d of %s", n, c.name)
		args := be32(be32(be32(be32(opaque(nil, body[8:60]), 0), 0), uint32(len(data))), 2)
		if c.ask("WRITE", 7, opaque(args, []byte(data))) == nil || c.ask("RENAME", 14, append(dirop(c.root, file), dirop(c.root, last)...)) == nil ||
			c.ask("RMDIR", 13, dirop(c.root, dir)) == nil {
			return
		}
		c.mu.Lock()
		c.done++
		c.files[last] = data
		c.mu.Unlock()
	}
}

// makes makes a file and returns its handle.
func (c *mountClient) makes(name, data string) []byte {
	c.t.Helper()
	fh := handleAt(c.t, "CREATE", c.ask("CREATE", 8, append(be32(dirop(c.root, name), 1), make([]byte, 6*4)...)))
	c.ask("WRITE", 7, opaque(be32(be32(be32(be32(opaque(nil, fh), 0), 0), uint32(len(data))), 2), []byte(data)))
	return fh
}

// inGeneration is fh as another generation gives it, or, for nil, as a volume without one.
func inGeneration(fh, generation []byte) []byte {
	if generation == nil {
		return append([]byte("HFS\x01"), fh[4:36]...)
	}
	return append(bytes.Clone(fh[:36]), generation...)
}

// isStale: a WRITE to fh is NFS3ERR_STALE.
func (c *mountClient) isStale(what string, fh []byte) {
	c.t.Helper()
	body, err := c.rpc.call(100003, 3, 7, opaque(be32(be32(be32(be32(opaque(nil, fh), 0), 0), 3), 2), []byte("old")))
	if err != nil || len(body) < 4 || binary.BigEndian.Uint32(body) != 70 {
		c.t.Errorf("a WRITE to a handle of %s: %v %x", what, err, body)
	}
}

func (l *wholeLab) mountAt(m int, name string) *mountClient {
	l.t.Helper()
	l.p.await("the export at "+nameOf(m), func() bool { return strings.Contains(l.logs[m].String(), labReady) })
	rpc := dialRPC(l.t, l.configs[m].AllOriginNFSLabListen)
	return &mountClient{t: l.t, rpc: rpc, root: rpc.mountRoot(l.t), name: name, files: map[string]string{}}
}

// dialsAgain is for a client that may have said nothing for some minutes.
func (c *mountClient) dialsAgain() {
	c.t.Helper()
	c.rpc = c.rpc.again(c.t)
	_ = c.rpc.conn.SetDeadline(time.Now().Add(30 * time.Minute))
}

func (c *mountClient) has(files map[string]string) {
	c.t.Helper()
	for name, want := range files {
		if got := string(c.rpc.read(c.t, c.rpc.lookup(c.t, c.root, name), 0, 4096)); got != want {
			c.t.Errorf("%s: %q instead of %q", name, got, want)
		}
	}
}

// newMountLab is three daemons with an export and the key. mute and deaf are of A's network. nameless: removed files
// give their space back.
func newMountLab(t *testing.T, nameless bool, mute, deaf *atomic.Bool) *wholeLab {
	t.Helper()
	return newMountLabWith(t, nameless, mute, deaf, labSteps{})
}

// newMountLabWith is newMountLab with something that a test does while it begins.
func newMountLabWith(t *testing.T, nameless bool, mute, deaf *atomic.Bool, do labSteps) *wholeLab {
	t.Helper()
	testNFSLoopback, testNFSUnreservedPorts = true, true // reserved ports need root
	t.Cleanup(func() { testNFSLoopback, testNFSUnreservedPorts = false, false })
	return newWholeLabBetween(t, func(m int, c *Config) {
		withLabMount(c, "127.0.0.1:"+itoa(testport.Reserve(t)))
		c.AllOriginNFSLabTakeover, c.AllOriginNamelessEnd = true, nameless
		if do.set != nil {
			do.set(m, c)
		}
		if err := os.RemoveAll(filepath.Join(c.ControlDir, "normal-journal")); err != nil { // of the fixture (born)
			t.Fatal(err)
		}
	}, do, func(o *serveOptions) {
		next := 0 // they start in order
		o.network = func(_ Config, below transport.Network) transport.Network {
			m := next
			next++
			if do.first != nil {
				below = do.first(m, below)
			}
			if m == 0 {
				return &silence{below, mute, deaf}
			}
			return &silence{below, &atomic.Bool{}, &atomic.Bool{}}
		}
	})
}

// A mount at C goes on over a takeover: no call gets an error, a change that was under way is done once, and what clients of A and of C
// were told is there. A falls silent while changes are under way: what it says is lost, or what it is told.
func TestAMountGoesOnOverATakeover(t *testing.T) {
	for _, way := range []string{"mute", "deaf"} {
		t.Run(way, func(t *testing.T) {
			var mute, deaf atomic.Bool
			l := newMountLab(t, way == "deaf", &mute, &deaf)
			ofA, one, two := l.mountAt(0, "a"), l.mountAt(2, "one"), l.mountAt(2, "two")
			kept := l.mountAt(2, "kept")
			file := kept.makes("kept", "of before")
			for what, fh := range map[string][]byte{"the root at A": ofA.root, "the root at C": kept.root, "a file": file} {
				if !bytes.HasPrefix(fh, []byte("HFS\x02")) || !bytes.HasSuffix(fh, l.auth.RecoveryGeneration[:]) {
					t.Errorf("%s has the handle %x, without the generation", what, fh)
				}
			}
			stop, stopA := make(chan struct{}), make(chan struct{})
			var clients, clientA sync.WaitGroup
			clients.Go(func() { one.changes(stop) })
			clients.Go(func() { two.changes(stop) })
			clientA.Go(func() { ofA.changes(stopA) })
			l.p.await("changes of all clients", func() bool { return ofA.count() > 2 && one.count() > 2 && two.count() > 2 })
			close(stopA)
			clientA.Wait()
			if way == "mute" {
				mute.Store(true)
			} else {
				deaf.Store(true)
			}
			l.p.await("C sees that A is gone", func() bool { return strings.Contains(l.logs[2].String(), "no session with a leading node") })
			mute.Store(true)
			deaf.Store(true)
			kept.isStale("another generation while all calls wait", inGeneration(file, bytes.Repeat([]byte{0xee}, 16)))
			before := one.count() + two.count()
			l.stopOne(0)
			attempt := l.begins(2)
			l.approves(l.waitsForAPerson(), attempt)
			if c := l.isOver(); c.State != "FINISHED" {
				t.Fatalf("%+v", c)
			}
			l.p.await("changes behind the takeover", func() bool { return one.count()+two.count() > before+6 })
			close(stop)
			clients.Wait()
			t.Logf("one: %d rounds, asked to wait %d times, held %d times; two: %d, %d, %d", one.done, one.waits, one.held, two.done, two.waits, two.held)
			for _, c := range []*mountClient{ofA, one, two} {
				two.has(c.files)
			}
			kept.dialsAgain()
			if got := string(kept.rpc.read(t, file, 0, 4096)); got != "of before" {
				t.Errorf("the handle of before the takeover reads %q", got)
			}
			kept.isStale("no generation", inGeneration(file, nil))
			if way == "mute" { // the other one is with all_origin_nameless_end
				if !labTransactions { // replica-inspect is not beside them
					l.p.sameAt(1, 1, 2)
				}
			}
			if one.waits+two.waits+one.held+two.held == 0 {
				t.Error("no call met the takeover")
			}
		})
	}
}

// A comes back behind the takeover, and then B is lost too. C leads now and takes no client any more, so its mount ends with an error and
// not with a wrong answer. A client mounts at A instead, and has all that was told as done.
func TestAMountOverASecondTakeover(t *testing.T) {
	l := newMountLab(t, true, &atomic.Bool{}, &atomic.Bool{})
	p := l.p
	one, stop := l.mountAt(2, "one"), make(chan struct{})
	var client sync.WaitGroup
	client.Go(func() { one.changes(stop) })
	p.await("changes at C", func() bool { return one.count() > 2 })
	l.stopOne(0)
	attempt := l.begins(2)
	l.approves(l.waitsForAPerson(), attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	before := one.count()
	p.await("changes behind the takeover", func() bool { return one.count() > before+2 })
	r, _, err := l.give(2, "takeover-base", "--volume", l.configs[2].VolumeID)
	if err != nil {
		t.Fatalf("%+v, %v", r, err)
	}
	l.mu.Lock()
	l.rig.Boot(l.node(0), 9, true)
	l.mu.Unlock()
	l.boots(0, l.configs[0].AllOriginTakeoverGuestLaunch)
	_, second, _ := l.serves[2].node.Replication().InstalledAuthority()
	for _, name := range r.Files {
		l.brings(name)
	}
	p.startsOnCopy(0)
	p.await("A under the successor", func() bool { return l.follows(second) })
	before = one.count()
	p.await("changes with A back", func() bool { return one.count() > before+2 })
	close(stop)
	client.Wait()
	for _, m := range []int{1, 2} {
		p.await("the copy of daemon "+itoa(m)+" at A", func() bool { return p.behind(m, 0) == 0 })
	}
	if strings.Contains(l.logs[0].String(), labReady) {
		t.Error("A serves a client while C does")
	}

	l.mu.Lock()
	l.at, l.lost = 0, l.node(1)
	l.mu.Unlock()
	l.stopOne(1)
	r, _, err = l.give(0, "takeover-start", "--volume", l.configs[0].VolumeID, "--lost-node", l.configs[1].NodeID, "--authority", hexHash(second))
	if err != nil || r.Attempt == "" {
		t.Fatalf("%+v, %v", r, err)
	}
	l.approves(l.waitsForAPerson(), r.Attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	_ = one.rpc.conn.SetDeadline(time.Now().Add(time.Minute))
	if body, err := one.rpc.call(100003, 3, 9, append(dirop(one.root, "too-late"), make([]byte, 24)...)); err == nil && (len(body) < 4 || binary.BigEndian.Uint32(body) != 5) {
		t.Errorf("the mount at the node that leads now answers %x", body)
	}
	back, stop := l.mountAt(0, "back"), make(chan struct{})
	back.has(one.files)
	client.Go(func() { back.changes(stop) })
	p.await("changes at A", func() bool { return back.count() > 2 })
	close(stop)
	client.Wait()
	back.has(one.files)
	back.has(back.files)
}

func TestLabTakeoverKey(t *testing.T) {
	pki := newEtcdPKI(t)
	cert, key := pki.identity(t, "controller", false)
	ca, own, ownKey := pki.client(t)
	good := func(c *Config) {
		withLabMount(c, "127.0.0.1:20490")
		c.AllOriginTakeoverEtcdCert, c.AllOriginTakeoverEtcdKey, c.AllOriginEtcdGate = cert, key, true
		c.AllOriginEtcdCA, c.AllOriginEtcdCert, c.AllOriginEtcdKey = ca, own, ownKey
		c.AllOriginTakeoverFenceDir, c.AllOriginTakeoverGuestLaunch = "/c/fence", "/c/guest"
		c.AllOriginNFSLabTakeover = true
	}
	if _, err := loadTakeover(t, good); err != nil {
		t.Fatalf("the whole set: %v", err)
	}
	for name, edit := range map[string]func(*Config){
		"no mount":                func(c *Config) { c.AllOriginNFSLabMount = false },
		"no fence keys":           func(c *Config) { c.AllOriginTakeoverFenceDir, c.AllOriginTakeoverGuestLaunch = "", "" },
		"with a restart":          func(c *Config) { c.AllOriginNFSLabRestart = true },
		"with the larger volume":  func(c *Config) { c.AllOriginNFSLabLarge = true },
		"with a resync":           func(c *Config) { c.AllOriginAdmin, c.AllOriginReplicaResync = true, true },
		"a mount without the key": func(c *Config) { c.AllOriginNFSLabTakeover = false },
	} {
		if _, err := loadTakeover(t, func(c *Config) { good(c); edit(c) }); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
