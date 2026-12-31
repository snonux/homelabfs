//go:build linux

package daemoncli

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/testport"
)

func withLabRestart(c *Config, listen string) {
	withLabMount(c, listen)
	c.AllOriginRetention = false
	c.AllOriginReadiness, c.AllOriginNFSLabRestart = true, true
}

// restartLab is startLabMounts with the restart key, and what C's next start needs.
func restartLab(t *testing.T, more ...func(*Config)) (*labMounts, *coord.Memory, serveOptions) {
	t.Helper()
	testNFSLoopback, testNFSUnreservedPorts = true, true // reserved ports need root
	t.Cleanup(func() { testNFSLoopback, testNFSUnreservedPorts = false, false })
	s, m, o, a := coordinatedMembersWith(t, false, func(c *Config) {
		withLabRestart(c, "127.0.0.1:"+itoa(testport.Reserve(t)))
		for _, change := range more {
			change(c)
		}
	})
	s.published = true
	x := &labMounts{catchUpCluster: &catchUpCluster{serveCluster: s, auth: a}}
	for _, m := range []int{0, 2} {
		x.dial(m)
	}
	return x, m, o
}

func (x *labMounts) dial(m int) {
	x.t.Helper()
	x.await("an export", func() bool { return strings.Contains(x.logs[m].String(), labReady) })
	x.rpc[m] = dialRPC(x.t, x.configs[m].AllOriginNFSLabListen)
	x.root = x.rpc[m].mountRoot(x.t)
}

// back starts node C again after the reboot number boot.
func (x *labMounts) back(m *coord.Memory, o serveOptions, boot int) {
	x.t.Helper()
	d := orderedConnection(x.t, m, coord.Daemon)
	o.grants, o.activations, o.restart = d, d, true
	o.replicaBoot = func() string { return fmt.Sprintf("%032x", boot) }
	x.startOne(2, o)
}

// again repeats a call at A until C answers it. A drops the connection while C is
// away, and a kernel client connects again.
func (x *labMounts) again(what string, call func() bool) {
	x.t.Helper()
	x.await(what, func() bool {
		_ = x.rpc[0].conn.Close() // A takes four at a time
		x.rpc[0] = dialRPC(x.t, x.configs[0].AllOriginNFSLabListen)
		return call()
	})
}

func (x *labMounts) tryRead(m int, file []byte) (string, bool) {
	body, err := x.rpc[m].call(100003, 3, 6, be32(be32(be32(opaque(nil, file), 0), 0), 4096))
	if err != nil || len(body) < 4 {
		return "", false
	}
	if st := binary.BigEndian.Uint32(body); st != 0 {
		x.t.Fatalf("READ at daemon %d: %d", m, st)
	}
	body = body[4+4+84:]
	return string(body[12 : 12+binary.BigEndian.Uint32(body)]), true
}

// C stops and starts again with its data: both ends serve the old files, take new
// writes, and the client's handles stay good.
func TestLabRestartServesTheData(t *testing.T) {
	x, m, o := restartLab(t)
	first, second := x.create(0, "one"), x.create(2, "two")
	for _, w := range []struct {
		m    int
		file []byte
		data string
	}{{0, first, "from A"}, {2, second, "from C"}, {0, first, "again!"}} {
		if st := x.write(w.m, w.file, w.data); st != 0 {
			t.Fatalf("WRITE %q: %d", w.data, st)
		}
	}
	x.rpc[0].setMode(t, x.root, 0o711)
	x.rpc[0].write(t, first, 0, []byte("AGAIN"), 0) // UNSTABLE, and no COMMIT follows
	old := x.serves[2].node.Identity()
	x.stopOne(2)
	x.await("A's word", func() bool { return strings.Contains(x.logs[0].String(), "node C is gone") })
	if _, ok := x.tryRead(0, first); ok {
		t.Fatal("A answered without C")
	}
	x.back(m, o, 8)
	x.await("C's return", x.allReady)
	if x.serves[2].node.Identity().Incarnation == old.Incarnation {
		t.Fatal("the same launch")
	}
	x.again("A's client", func() bool { got, ok := x.tryRead(0, first); return ok && got == "AGAIN!" })
	if st, body := x.nfs(0, 1, opaque(nil, x.root)); st != 0 || binary.BigEndian.Uint32(body[4:])&0o777 != 0o711 {
		t.Fatalf("the root's mode is lost: %d %x", st, body)
	}
	x.rpc[0].commit(t, first)
	x.dial(2)
	if st, got := x.read(2, second); st != 0 || got != "from C" {
		t.Fatalf("READ at C: %d %q", st, got)
	}
	for i, m := range []int{0, 2, 0} {
		want := fmt.Sprintf("after %d", i)
		if st := x.write(m, second, want); st != 0 {
			t.Fatalf("WRITE at daemon %d: %d: %s", m, st, x.logs[2].String())
		}
		for _, r := range []int{0, 2} {
			if st, got := x.read(r, second); st != 0 || got != want {
				t.Fatalf("READ at daemon %d: %d %q", r, st, got)
			}
		}
	}
	x.create(0, "three")
	x.stopOne(2)
	x.back(m, o, 9)
	x.goesOn(first, "AGAIN!")
}

// A lost session costs C's export too, but not the run: C's next launch goes on.
// The room for changes is that of the whole run, and its end is an ordinary error.
func TestLabRestartAfterALostSession(t *testing.T) {
	x, m, o := restartLab(t)
	file := x.create(0, "file")
	if st := x.write(0, file, "kept"); st != 0 {
		t.Fatalf("WRITE: %d", st)
	}
	r := x.serves[0].node.Replication()
	session, ok := r.SessionWith(x.serves[2].node.Identity().Node)
	if !ok {
		t.Fatal("no session between A and C")
	}
	r.CloseSession(session)
	x.await("C's word", func() bool { return strings.Contains(x.logs[2].String(), "The run can go on") })
	if st, _ := x.read(2, file); st != 5 {
		t.Fatalf("READ at C without A: %d", st)
	}
	x.stopOne(2)
	x.back(m, o, 8)
	x.again("A's client", func() bool { got, ok := x.tryRead(0, file); return ok && got == "kept" })
	var st uint32
	written := 0
	for ; st == 0 && written < 100; written++ {
		st = x.write(0, file, fmt.Sprintf("%04d", written))
	}
	if st != 28 || written < 40 { // NFS3ERR_NOSPC
		t.Fatalf("write %d: status %d", written, st)
	}
	if st, got := x.read(0, file); st != 0 || got != fmt.Sprintf("%04d", written-2) {
		t.Fatalf("READ when full: %d %q", st, got)
	}
}

// A client that asks A again and again while C comes back meets each state of the
// new session. None of them may cost the return.
func TestLabRestartUnderAWaitingClient(t *testing.T) {
	x, m, o := restartLab(t)
	file := x.create(0, "file")
	if st := x.write(0, file, "kept"); st != 0 {
		t.Fatalf("WRITE: %d", st)
	}
	x.stopOne(2)
	x.await("A's word", func() bool { return strings.Contains(x.logs[0].String(), "node C is gone") })
	got := make(chan uint32, 1)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			conn, err := net.Dial("tcp4", x.configs[0].AllOriginNFSLabListen)
			if err != nil {
				continue
			}
			body, err := (&rpcClient{conn: conn, r: bufio.NewReader(conn), xid: 0x855000}).call(100003, 3, 1, opaque(nil, file)) // GETATTR
			_ = conn.Close()
			if err == nil && len(body) >= 4 {
				got <- binary.BigEndian.Uint32(body)
				return
			}
		}
	}()
	x.back(m, o, 8)
	select {
	case st := <-got:
		if st != 0 {
			t.Fatalf("the waiting client: %d %v %v\nA: %s\nC: %s", st, x.serves[0].node.Carrier().LastError(), x.serves[2].node.Carrier().LastError(), x.logs[0].String(), x.logs[2].String())
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("no answer\nA: %s\nC: %s", x.logs[0].String(), x.logs[2].String())
	}
	x.dial(2)
	if st, data := x.read(2, file); st != 0 || data != "kept" {
		t.Fatalf("READ at C: %d %q", st, data)
	}
}

// A start that cannot bring C back is refused before it counts, as A takes no launch after
// one that failed.
func TestLabRestartRefusesInTime(t *testing.T) {
	x, m, o := restartLab(t)
	file := x.create(0, "file")
	d := orderedConnection(t, m, coord.Daemon)
	o.grants, o.activations, o.restart, o.timeout = d, d, true, time.Second
	start := func(m, boot int, want string) {
		t.Helper()
		loaded, err := loadConfig(t.Context(), configName(x.configs[m]))
		if err != nil {
			t.Fatal(err)
		}
		o := o
		o.replicaBoot = func() string { return fmt.Sprintf("%032x", boot) }
		serve, err := startReplicationServe(t.Context(), loaded, slog.New(slog.DiscardHandler), o)
		if serve != nil || err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("daemon %d: %v, want %q", m, err, want)
		}
	}
	x.stopOne(1)
	start(1, 8, "only node C can come back")
	x.stopOne(2)
	start(2, 7, "must be rebooted")
	start(2, 0, "no boot ID")
	socket := filepath.Join(x.configs[2].ControlDir, serveAdminSocket)
	if err := os.WriteFile(socket, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	start(2, 8, "remove it")
	if err := os.Remove(socket); err != nil {
		t.Fatal(err)
	}
	port := o.restartPort
	o.restartPort = freePort(t)
	start(2, 8, "A does not answer")
	o.restartPort, o.timeout = port, 4*time.Second
	x.rpc[0] = dialRPC(t, x.configs[0].AllOriginNFSLabListen)
	if _, ok := x.tryRead(0, file); ok {
		t.Fatal("A answered")
	}
	x.back(m, o, 8)
	x.again("A's client", func() bool { _, ok := x.tryRead(0, file); return ok })
	x.stopOne(2)
	start(2, 8, "must be rebooted")

	entries := func() string { // where C's journals are
		t.Helper()
		var dirs []string
		err := filepath.WalkDir(filepath.Join(x.configs[2].ControlDir, "normal-journal"), func(path string, d fs.DirEntry, err error) error {
			if err == nil && strings.HasSuffix(path, ".hfsn") && !slices.Contains(dirs, filepath.Dir(path)) {
				dirs = append(dirs, filepath.Dir(path))
			}
			return err
		})
		if err != nil || len(dirs) != 1 {
			t.Fatalf("C has %d journals, want one for all its launches: %v", len(dirs), err)
		}
		return dirs[0]
	}
	second := filepath.Join(filepath.Dir(entries()), "00112233-4455-4677-8899-aabbccddeeff")
	if err := os.Mkdir(second, 0o700); err != nil {
		t.Fatal(err)
	}
	start(2, 9, "only one can go on")
}

func TestLabRestartKey(t *testing.T) {
	listen := "127.0.0.1:20490"
	refusedConfigs(t, map[string]func(*Config){
		"without the mount": func(c *Config) { withLabRestart(c, listen); c.AllOriginNFSLabMount = false },
		"without readiness": func(c *Config) { withLabRestart(c, listen); c.AllOriginReadiness = false },
		"with copies alone": func(c *Config) { withLabRestart(c, listen); c.AllOriginRetention = true },
		"without copies":    func(c *Config) { withLabRestart(c, listen); withLabRetirement(c) },
		"with a resync": func(c *Config) {
			withLabRestart(c, listen)
			withLabGoesOn(c)
			c.AllOriginReplicaResync = true
		},
		"with a snapshot barrier": func(c *Config) {
			withLabRestart(c, listen)
			withLabGoesOn(c)
			c.AllOriginSnapshotHolder = "holder"
		},
		"with inspection":   func(c *Config) { withLabRestart(c, listen); c.AllOriginReplicaInspect = true },
		"with checkpoints":  func(c *Config) { withLabRestart(c, listen); c.AllOriginCheckpoints = true },
		"readiness, no key": func(c *Config) { withLabMount(c, listen); c.AllOriginReadiness = true },
		"no copies, no key": func(c *Config) { withLabMount(c, listen); c.AllOriginRetention = false },
	})
	c := newServeCluster(t).configs[0]
	withLabRestart(&c, listen)
	o := serveOptions{restartPort: freePort(t)}
	if err := o.checkStart(c); err != nil {
		t.Fatal(err)
	}
	if err := new(serveOptions).checkStart(c); err == nil {
		t.Fatal("no ordered port")
	}
	if l, err := openLabNFS(c, true, true, netip.AddrPort{}); l != nil || err == nil {
		t.Fatal("--restart at the first start")
	}
	if l, err := openLabNFS(c, false, false, netip.AddrPort{}); l != nil || err == nil {
		t.Fatal("a later start without --restart")
	}
	if l, err := openLabNFS(c, false, true, netip.AddrPort{}); l == nil || err != nil {
		t.Fatal(err)
	}
}

// The other tests have short limits. This one starts a daemon with those of the program.
func TestLabRestartStartsWithTheDefaultLimits(t *testing.T) {
	testNFSLoopback, testNFSUnreservedPorts = true, true
	t.Cleanup(func() { testNFSLoopback, testNFSUnreservedPorts = false, false })
	s := newServeCluster(t)
	c := s.configs[0]
	withLabRestart(&c, "127.0.0.1:"+itoa(testport.Reserve(t)))
	writeAllOrigin(t, configName(c), c)
	m, err := coord.NewMemory(uuidN(1))
	if err != nil {
		t.Fatal(err)
	}
	d := orderedConnection(t, m, coord.Daemon)
	o := defaultServeOptions
	o.restartPort, o.formationDir, o.grants, o.activations = freePort(t), freshFormationDir(t), d, d
	t.Cleanup(s.stop)
	s.startOne(0, o)
}
