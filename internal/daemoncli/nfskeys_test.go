package daemoncli

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
)

// nfsKeyNames are the task 855 (NFS5) configuration keys.
var nfsKeyNames = []string{"nfs_listen", "nfs_client", "nfs_logical_bytes", "nfs_max_connections", "nfs_csi", "nfs_views", "nfs_ready_timeout_ms", "nfs_restart_after_kill", "nfs_unpinned_reads"}

// shortBase is a private directory with a short path: the admin socket in
// the control directory must fit a Unix socket address.
func shortBase(t *testing.T) string {
	t.Helper()
	base, err := os.MkdirTemp("", "hfn-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(base); err != nil {
			t.Error(err)
		}
	})
	return base
}

// nfsFixture is fixtureConfig in a short base with an initialized volume;
// set is applied and the file written with mode 0600.
func nfsFixture(t *testing.T, set func(*Config)) (Config, string) {
	t.Helper()
	base := shortBase(t)
	n, err := initNode(t.Context(), filepath.Join(base, "control"))
	if err != nil {
		t.Fatal(err)
	}
	volume, err := freshID()
	if err != nil {
		t.Fatal(err)
	}
	c := Config{FormatVersion: 1, NodeID: n.NodeID, VolumeID: volume.String(), ControlDir: filepath.Join(base, "control"), VolumeDir: filepath.Join(base, "volume"), Mountpoint: filepath.Join(base, "mount")}
	if err := os.Mkdir(c.Mountpoint, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := initVolume(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	set(&c)
	name := filepath.Join(base, "config.json")
	writeAllOrigin(t, name, c)
	return c, name
}

// validNFS sets a complete, valid key set on a private network.
func validNFS(c *Config) {
	c.NFSListen, c.NFSClient, c.NFSLogicalBytes = "192.168.250.1:20490", "192.168.250.2", 64<<20
}

// loopbackNFS sets a complete key set listening on 127.0.0.2 with a free
// port (a local client connects from 127.0.0.1); only valid while
// testNFSLoopback is set.
func loopbackNFS(t *testing.T, client string) func(*Config) {
	t.Helper()
	port := freePort(t)
	return func(c *Config) {
		c.NFSListen, c.NFSClient, c.NFSLogicalBytes = net.JoinHostPort("127.0.0.2", itoa(port)), client, 64<<20
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// withTestLoopback admits loopback addresses and unreserved client ports
// for one test (in-process clients run unprivileged on loopback).
func withTestLoopback(t *testing.T) {
	t.Helper()
	testNFSLoopback, testNFSUnreservedPorts = true, true
	t.Cleanup(func() { testNFSLoopback, testNFSUnreservedPorts = false, false })
}

// Every key is refused in a set that is not exactly one private listen
// address, one allowed client and an explicit reviewed budget.
func TestNFSKeysRefused(t *testing.T) {
	cases := map[string]func(*Config){
		"listen only":            func(c *Config) { c.NFSListen = "192.168.250.1:20490" },
		"client only":            func(c *Config) { c.NFSClient = "192.168.250.2" },
		"budget only":            func(c *Config) { c.NFSLogicalBytes = 64 << 20 },
		"connections only":       func(c *Config) { c.NFSMaxConnections = 2 },
		"ready limit only":       func(c *Config) { c.NFSReadyTimeoutMS = 5000 },
		"unpinned reads only":    func(c *Config) { c.NFSUnpinnedReads = true },
		"old workspaces only":    func(c *Config) { c.RemoveOldWorkspaces = true },
		"old workspaces, trim":   func(c *Config) { validNFS(c); c.RemoveOldWorkspaces, c.Trim = true, true },
		"restart only":           func(c *Config) { c.NFSRestartAfterKill = true },
		"restart without CSI":    func(c *Config) { validNFS(c); c.NFSRestartAfterKill = true },
		"ready limit 999 ms":     func(c *Config) { validNFS(c); c.NFSReadyTimeoutMS = 999 },
		"ready limit over a day": func(c *Config) { validNFS(c); c.NFSReadyTimeoutMS = 24*3600*1000 + 1 },
		"ready limit negative":   func(c *Config) { validNFS(c); c.NFSReadyTimeoutMS = -1 },
		"no budget":              func(c *Config) { validNFS(c); c.NFSLogicalBytes = 0 },
		"budget below 4 MiB":     func(c *Config) { validNFS(c); c.NFSLogicalBytes = 2 << 20 },
		"budget above 128 MiB":   func(c *Config) { validNFS(c); c.NFSLogicalBytes = 256 << 20 },
		"budget not whole MiB":   func(c *Config) { validNFS(c); c.NFSLogicalBytes = 64<<20 + 1 },
		"negative budget":        func(c *Config) { validNFS(c); c.NFSLogicalBytes = -1 },
		"no client":              func(c *Config) { validNFS(c); c.NFSClient = "" },
		"no listen":              func(c *Config) { validNFS(c); c.NFSListen = "" },
		"listen 0.0.0.0":         func(c *Config) { validNFS(c); c.NFSListen = "0.0.0.0:20490" },
		"listen ::":              func(c *Config) { validNFS(c); c.NFSListen, c.NFSClient = "[::]:20490", "fd00::2" },
		"listen loopback":        func(c *Config) { validNFS(c); c.NFSListen = "127.0.0.1:20490" },
		"listen ::1":             func(c *Config) { validNFS(c); c.NFSListen, c.NFSClient = "[::1]:20490", "fd00::2" },
		"listen mapped loopback": func(c *Config) { validNFS(c); c.NFSListen = "[::ffff:127.0.0.1]:20490" },
		"listen mapped any":      func(c *Config) { validNFS(c); c.NFSListen = "[::ffff:0.0.0.0]:20490" },
		"listen public":          func(c *Config) { validNFS(c); c.NFSListen = "8.8.8.8:20490" },
		"listen link-local":      func(c *Config) { validNFS(c); c.NFSListen, c.NFSClient = "169.254.1.1:20490", "169.254.1.2" },
		"listen multicast":       func(c *Config) { validNFS(c); c.NFSListen = "224.0.0.1:20490" },
		"listen broadcast":       func(c *Config) { validNFS(c); c.NFSListen = "255.255.255.255:20490" },
		"listen zone":            func(c *Config) { validNFS(c); c.NFSListen, c.NFSClient = "[fd00::1%eth0]:20490", "fd00::2" },
		"listen host name":       func(c *Config) { validNFS(c); c.NFSListen = "f3.lan:20490" },
		"listen no port":         func(c *Config) { validNFS(c); c.NFSListen = "192.168.250.1" },
		"listen port 0":          func(c *Config) { validNFS(c); c.NFSListen = "192.168.250.1:0" },
		"listen port 111":        func(c *Config) { validNFS(c); c.NFSListen = "192.168.250.1:111" },
		"listen port 1023":       func(c *Config) { validNFS(c); c.NFSListen = "192.168.250.1:1023" },
		"listen port 2049":       func(c *Config) { validNFS(c); c.NFSListen = "192.168.250.1:2049" },
		"listen port 65536":      func(c *Config) { validNFS(c); c.NFSListen = "192.168.250.1:65536" },
		"client 0.0.0.0":         func(c *Config) { validNFS(c); c.NFSClient = "0.0.0.0" },
		"client loopback":        func(c *Config) { validNFS(c); c.NFSClient = "127.0.0.1" },
		"client public":          func(c *Config) { validNFS(c); c.NFSClient = "8.8.4.4" },
		"client with port":       func(c *Config) { validNFS(c); c.NFSClient = "192.168.250.2:700" },
		"client list":            func(c *Config) { validNFS(c); c.NFSClient = "192.168.250.2,192.168.250.3" },
		"client prefix":          func(c *Config) { validNFS(c); c.NFSClient = "192.168.250.0/24" },
		"client is listen":       func(c *Config) { validNFS(c); c.NFSClient = "192.168.250.1" },
		"client other family":    func(c *Config) { validNFS(c); c.NFSClient = "fd00::2" },
		"client mapped":          func(c *Config) { validNFS(c); c.NFSClient = "::ffff:192.168.250.2" },
		"connections negative":   func(c *Config) { validNFS(c); c.NFSMaxConnections = -1 },
		"connections 17":         func(c *Config) { validNFS(c); c.NFSMaxConnections = 17 },
		"with all_origin": func(c *Config) {
			validNFS(c)
			c.AllOrigin, c.AllOriginAuthority = true, filepath.Join(c.ControlDir, "authority")
		},
	}
	for name, set := range cases {
		t.Run(name, func(t *testing.T) {
			c, file := fixtureConfig(t)
			set(&c)
			writeAllOrigin(t, file, c)
			if _, err := loadConfig(t.Context(), file); err == nil {
				t.Fatal("accepted")
			}
			if _, err := loadStatusConfig(t.Context(), file); err == nil {
				t.Fatal("status admission accepted")
			}
		})
	}
	// The test-only loopback admission still refuses the wildcard, a public
	// address and a missing budget.
	withTestLoopback(t)
	for name, set := range map[string]func(*Config){
		"listen 0.0.0.0": cases["listen 0.0.0.0"], "listen public": cases["listen public"], "no budget": cases["no budget"],
	} {
		t.Run("test loopback/"+name, func(t *testing.T) {
			c, file := fixtureConfig(t)
			set(&c)
			writeAllOrigin(t, file, c)
			if _, err := loadConfig(t.Context(), file); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}

// A complete private key set is accepted; the defaults are the ones stated
// in docs/NFS-guest-path.md (NFS5 configuration).
func TestNFSKeysAccepted(t *testing.T) {
	for name, set := range map[string]func(*Config){
		"ipv4": validNFS,
		"ipv6 ula": func(c *Config) {
			c.NFSListen, c.NFSClient, c.NFSLogicalBytes = "[fd00:250::1]:20490", "fd00:250::2", 4<<20
		},
		"10/8 at max": func(c *Config) {
			c.NFSListen, c.NFSClient, c.NFSLogicalBytes, c.NFSMaxConnections = "10.0.0.1:1024", "10.0.0.2", 128<<20, 16
		},
	} {
		t.Run(name, func(t *testing.T) {
			c, file := fixtureConfig(t)
			set(&c)
			writeAllOrigin(t, file, c)
			loaded, err := loadConfig(t.Context(), file)
			if err != nil {
				t.Fatal(err)
			}
			n, err := nfsSettingsOf(loaded)
			if err != nil || n == nil {
				t.Fatalf("settings %+v %v", n, err)
			}
			if c.NFSMaxConnections == 0 && n.maxConnections != defaultNFSMaxConnections {
				t.Fatalf("default connection limit %d", n.maxConnections)
			}
			if n.budget.LogicalBytes != c.NFSLogicalBytes {
				t.Fatalf("budget %d", n.budget.LogicalBytes)
			}
		})
	}
	if defaultNFSMaxConnections != 4 {
		t.Fatalf("default connection limit changed: %d", defaultNFSMaxConnections)
	}
}

// nfs_unpinned_reads reaches the front end, and only when it is set.
func TestNFSUnpinnedReadsKey(t *testing.T) {
	for _, want := range []bool{false, true} {
		_, file := nfsFixture(t, func(c *Config) { validNFS(c); c.NFSUnpinnedReads = want })
		loaded, err := loadConfig(t.Context(), file)
		if err != nil {
			t.Fatal(err)
		}
		n, err := nfsSettingsOf(loaded)
		if err != nil {
			t.Fatal(err)
		}
		local, err := openLocalWith(t.Context(), loaded, func(v volumeIdentity) (fsservice.Config, error) { return nfsServiceConfig(v, n.budget) })
		if err != nil {
			t.Fatal(err)
		}
		got := nfsFrontConfig(local, n, nil).UnpinnedReads
		if err := local.close(); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("the front end reads without pins: %v, want %v", got, want)
		}
	}
}

// The keys are case-sensitive like every other configuration key.
func TestNFSKeysCaseSensitive(t *testing.T) {
	c, file := fixtureConfig(t)
	raw := `{"format_version":1,"node_id":"` + c.NodeID + `","volume_id":"` + c.VolumeID + `","control_dir":"` + c.ControlDir + `","volume_dir":"` + c.VolumeDir +
		`","mountpoint":"` + c.Mountpoint + `","nfs_listen":"192.168.250.1:20490","nfs_client":"192.168.250.2","NFS_Logical_Bytes":67108864}`
	if err := os.WriteFile(file, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(t.Context(), file); err == nil {
		t.Fatal("a differently cased NFS key was accepted")
	}
}

// serve and mount read no NFS key: with one set they refuse before the
// volume is opened (no workspace), and nfs-serve refuses a configuration
// without the keys the same way. nfs-serve takes --disposable-validation
// and no other flag.
func TestNFSServeCommandSeparation(t *testing.T) {
	workspaces := func(c Config) int {
		entries, _ := os.ReadDir(filepath.Join(c.VolumeDir, "workspaces"))
		return len(entries)
	}
	c, file := nfsFixture(t, validNFS)
	for _, args := range [][]string{
		{"serve", "--config", file, "--disposable-validation", "--self-client"},
		{"mount", "--config", file, "--disposable-validation", "--self-client"},
	} {
		if err := Run(t.Context(), args, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "nfs-serve") {
			t.Fatalf("%v: %v", args, err)
		}
	}
	plain, plainFile := nfsFixture(t, func(*Config) {})
	if err := Run(t.Context(), []string{"nfs-serve", "--config", plainFile, "--disposable-validation"}, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "nfs_listen") {
		t.Fatalf("nfs-serve without keys: %v", err)
	}
	for _, args := range [][]string{
		{"nfs-serve", "--config", file},
		{"nfs-serve", "--config", file, "--disposable-validation", "--self-client"},
		{"nfs-serve", "--config", file, "--disposable-validation", "--self-test"},
		{"nfs-status", "--config", file, "--disposable-validation"},
	} {
		if err := Run(t.Context(), args, io.Discard, io.Discard); err == nil {
			t.Fatalf("%v accepted", args)
		}
	}
	if workspaces(c) != 0 || workspaces(plain) != 0 {
		t.Fatal("a refused command opened the volume")
	}
}

// rpcClient is a minimal ONC RPC client over one TCP connection: AUTH_SYS
// as the daemon's own uid and gid, record marking, one call at a time.
type rpcClient struct {
	conn net.Conn
	r    *bufio.Reader
	xid  uint32
	as   *fsapi.Cred // the user of each call; nil is the one of this process
}

func dialRPC(t *testing.T, addr string) *rpcClient {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	return &rpcClient{conn: conn, r: bufio.NewReader(conn), xid: 0x855000}
}

// again is a new connection for c with the numbers of its calls going on. An export closes a connection that is idle for
// nfsfront.DefaultIdleTimeout, and the kernel of a client connects again.
func (c *rpcClient) again(t *testing.T) *rpcClient {
	t.Helper()
	_ = c.conn.Close()
	n := dialRPC(t, c.conn.RemoteAddr().String())
	n.xid, n.as = c.xid, c.as
	return n
}

func be32(b []byte, v uint32) []byte { return binary.BigEndian.AppendUint32(b, v) }

func opaque(b, v []byte) []byte {
	b = be32(b, uint32(len(v)))
	b = append(b, v...)
	return append(b, make([]byte, (4-len(v)%4)%4)...)
}

// call sends one call and returns the reply body after the accepted-reply
// header; an error reports a transport failure or a non-success reply.
func (c *rpcClient) call(prog, vers, proc uint32, args []byte) ([]byte, error) {
	c.xid++
	cred := be32(nil, 0)                         // stamp
	cred = opaque(cred, []byte("hfs-nfs5-test")) // machine name
	as := fsapi.Cred{UID: uint32(os.Geteuid()), GID: uint32(os.Getegid())}
	if c.as != nil {
		as = *c.as
	}
	cred = be32(cred, as.UID)
	cred = be32(cred, as.GID)
	cred = be32(cred, 0) // no groups
	msg := be32(nil, c.xid)
	msg = be32(msg, 0) // CALL
	msg = be32(msg, 2) // RPC version
	msg = be32(be32(be32(msg, prog), vers), proc)
	msg = be32(msg, 1) // AUTH_SYS
	msg = opaque(msg, cred)
	msg = be32(be32(msg, 0), 0) // AUTH_NONE verifier
	msg = append(msg, args...)
	if _, err := c.conn.Write(be32(nil, 0x80000000|uint32(len(msg)))); err != nil {
		return nil, err
	}
	if _, err := c.conn.Write(msg); err != nil {
		return nil, err
	}
	var mark [4]byte
	if _, err := io.ReadFull(c.r, mark[:]); err != nil {
		return nil, err
	}
	reply := make([]byte, binary.BigEndian.Uint32(mark[:])&0x7fffffff)
	if _, err := io.ReadFull(c.r, reply); err != nil {
		return nil, err
	}
	// xid, REPLY, MSG_ACCEPTED, verifier (flavor, empty body), SUCCESS
	if len(reply) < 24 || binary.BigEndian.Uint32(reply) != c.xid || binary.BigEndian.Uint32(reply[8:]) != 0 || binary.BigEndian.Uint32(reply[20:]) != 0 {
		return nil, errors.New("RPC call not accepted")
	}
	return reply[24:], nil
}

// mountRoot returns the root file handle of export "/".
func (c *rpcClient) mountRoot(t *testing.T) []byte {
	t.Helper()
	body, err := c.call(100005, 3, 1, opaque(nil, []byte("/")))
	if err != nil || len(body) < 8 || binary.BigEndian.Uint32(body) != 0 {
		t.Fatalf("MNT: %v %x", err, body)
	}
	n := binary.BigEndian.Uint32(body[4:])
	return body[8 : 8+n]
}

// fsstatBytes returns FSSTAT's total bytes: the volume's logical budget.
func (c *rpcClient) fsstatBytes(t *testing.T, root []byte) uint64 {
	t.Helper()
	body, err := c.call(100003, 3, 18, opaque(nil, root))
	if err != nil || len(body) < 8 || binary.BigEndian.Uint32(body) != 0 {
		t.Fatalf("FSSTAT: %v %x", err, body)
	}
	off := 8
	if binary.BigEndian.Uint32(body[4:]) == 1 {
		off += 84 // fattr3
	}
	return binary.BigEndian.Uint64(body[off:])
}

// startNFSServe runs nfs-serve through Run with the configuration file and
// returns the ready line and a stop function returning Run's error.
func startNFSServe(t *testing.T, file string) (map[string]any, func() error) {
	t.Helper()
	return startNFSServeLogged(t, file, io.Discard)
}

func startNFSServeLogged(t *testing.T, file string, stderr io.Writer) (map[string]any, func() error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := Run(ctx, []string{"nfs-serve", "--config", file, "--disposable-validation"}, pw, stderr)
		_ = pw.CloseWithError(io.EOF)
		done <- err
	}()
	var ready map[string]any
	if err := json.NewDecoder(pr).Decode(&ready); err != nil {
		cancel()
		t.Fatal("no ready line:", err, <-done)
	}
	go func() { _, _ = io.Copy(io.Discard, pr) }()
	stopped := false
	var runErr error
	stop := func() error {
		if !stopped {
			stopped = true
			cancel()
			runErr = <-done
		}
		return runErr
	}
	t.Cleanup(func() { _ = stop() })
	return ready, stop
}

func readNFS(t *testing.T, c Config) *admin.NFS {
	t.Helper()
	r, err := admin.Call(t.Context(), socketPath(c), admin.Request{Version: 1, Operation: "nfs"})
	if err != nil || r.NFS == nil {
		t.Fatalf("nfs observation: %+v %v", r, err)
	}
	return r.NFS
}

// nfs-serve serves the volume over NFS on the one configured address with
// the configured budget: the ready line names the listener, a client
// mounts the root and FSSTAT reports the explicit budget (64 MiB, not the
// 4 MiB serve profile). The admin socket keeps main's status and answers
// the read-only nfs observation. A peer that is not the allowed client is
// refused and counted. Stopping ends the client's connection with a FIN,
// closes the listener, revokes the authority (domain closed) and releases
// the volume, so a second start serves again.
func TestNFSServeEndToEnd(t *testing.T) {
	withTestLoopback(t)
	c, file := nfsFixture(t, loopbackNFS(t, "127.0.0.1"))
	ready, stop := startNFSServe(t, file)
	if ready["listen"] != c.NFSListen || ready["volume_id"] != c.VolumeID || ready["logical_bytes"] != float64(64<<20) || ready["profile"] != validationName {
		t.Fatalf("ready line %v", ready)
	}
	client := dialRPC(t, c.NFSListen)
	if _, err := client.call(100003, 3, 0, nil); err != nil {
		t.Fatal("NULL:", err)
	}
	root := client.mountRoot(t)
	if got := client.fsstatBytes(t, root); got != 64<<20 {
		t.Fatalf("FSSTAT total bytes %d, want the 64 MiB budget", got)
	}
	status, err := admin.Call(t.Context(), socketPath(c), admin.Request{Version: 1, Operation: "status"})
	if err != nil || status.Status == nil || len(status.Status.Volumes) != 1 || status.Status.Volumes[0].State != "SERVING" || status.NFS != nil {
		t.Fatalf("status: %+v %v", status, err)
	}
	n := readNFS(t, c)
	if !n.Enabled || !n.Serving || n.DomainClosed || n.Epoch != 1 || n.Listen != c.NFSListen || n.Client != "127.0.0.1" ||
		n.MaxConnections != 4 || n.LogicalBytes != 64<<20 || n.Open != 1 || n.Accepted != 1 || n.Calls != 3 || n.Refused != 0 {
		t.Fatalf("nfs observation %+v", n)
	}
	checkRootAndBinary(t, c, client, root)
	var out strings.Builder
	if err := Run(t.Context(), []string{"nfs-status", "--config", file}, &out, io.Discard); err != nil || !strings.Contains(out.String(), `"serving":true`) {
		t.Fatalf("nfs-status: %v %s", err, out.String())
	}
	// The client answers the server's FIN with its own, as a kernel client
	// does, so the clean close completes without a reset.
	ended := make(chan error, 1)
	go func() { _, err := client.r.ReadByte(); _ = client.conn.Close(); ended <- err }()
	if err := stop(); err != nil {
		t.Fatal("stop:", err)
	}
	if err := <-ended; !errors.Is(err, io.EOF) {
		t.Fatal("connection must end with FIN (EOF), got", err)
	}
	if conn, err := net.DialTimeout("tcp", c.NFSListen, time.Second); err == nil {
		_ = conn.Close()
		t.Fatal("listener left open")
	}
	if _, err := os.Lstat(socketPath(c)); !os.IsNotExist(err) {
		t.Fatalf("admin socket left: %v", err)
	}
	// The volume was released: a second lifetime serves again.
	_, stop = startNFSServe(t, file)
	again := dialRPC(t, c.NFSListen)
	again.mountRoot(t)
	go func() { _, _ = again.r.ReadByte(); _ = again.conn.Close() }()
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// A peer that is not the one allowed client never reaches a call; it is
// refused and counted in the observation.
func TestNFSServeRefusesOtherPeer(t *testing.T) {
	withTestLoopback(t)
	c, file := nfsFixture(t, loopbackNFS(t, "127.0.0.3"))
	_, stop := startNFSServe(t, file)
	client := dialRPC(t, c.NFSListen)
	if _, err := client.call(100003, 3, 0, nil); err == nil {
		t.Fatal("a peer other than the allowed client was answered")
	}
	deadline := time.Now().Add(10 * time.Second)
	for n := readNFS(t, c); n.Refused != 1 || n.Accepted != 0 || n.Calls != 0; n = readNFS(t, c) {
		if time.Now().After(deadline) {
			t.Fatalf("nfs observation %+v", n)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// nfsSwitchesAtInit holds the test admissions as declared, read during
// package initialization before any test runs or resets them, so the
// fail-closed check below does not depend on test order (review 855
// round 2).
var nfsSwitchesAtInit = [2]bool{testNFSLoopback, testNFSUnreservedPorts}

// Reserved source ports fail closed (review 855 round 1): at rest neither
// test admission is set, a valid production key set requires reserved
// ports, and the unreserved-port switch alone (without the loopback test
// admission) does not relax it.
func TestNFSReservedPortsFailClosed(t *testing.T) {
	if nfsSwitchesAtInit != [2]bool{} {
		t.Fatalf("test admissions as declared: loopback %v, unreserved ports %v; both must default to false", nfsSwitchesAtInit[0], nfsSwitchesAtInit[1])
	}
	if testNFSLoopback || testNFSUnreservedPorts {
		t.Fatalf("test admissions at rest: loopback %v, unreserved ports %v; a test did not reset them", testNFSLoopback, testNFSUnreservedPorts)
	}
	c, file := fixtureConfig(t)
	validNFS(&c)
	writeAllOrigin(t, file, c)
	loaded, err := loadConfig(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	check := func(what string) {
		t.Helper()
		n, err := nfsSettingsOf(loaded)
		if err != nil || n == nil {
			t.Fatalf("%s: settings %+v %v", what, n, err)
		}
		if n.unreservedPorts {
			t.Fatalf("%s: unreserved client ports admitted", what)
		}
	}
	check("production")
	testNFSUnreservedPorts = true
	t.Cleanup(func() { testNFSUnreservedPorts = false })
	check("unreserved-port switch without loopback admission")
}

// Without the test-only loopback admission a client port of 1024 or above
// is refused: the daemon requires reserved source ports.
func TestNFSServeRequiresReservedPorts(t *testing.T) {
	withTestLoopback(t)
	c, file := nfsFixture(t, loopbackNFS(t, "127.0.0.1"))
	testNFSUnreservedPorts = false
	_, stop := startNFSServe(t, file)
	client := dialRPC(t, c.NFSListen)
	if _, err := client.call(100003, 3, 0, nil); err == nil {
		t.Fatal("an unreserved source port was answered")
	}
	if n := readNFS(t, c); n.Accepted != 0 || n.Calls != 0 {
		t.Fatalf("nfs observation %+v", n)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// Default-path proof (task 855, as z45 and 155): with every NFS key absent
// the configuration file names none of them, loadConfig yields no NFS
// settings, and the serve path's body without the FUSE mount (openLocal and
// startAdmin, as serve runs them) builds what main built: the 4 MiB serve
// budget, no TCP listener, the same goroutines and open files, main's
// control-directory listing, and an admin socket whose status reply has
// exactly main's keys and whose "nfs" operation is an unknown name, denied
// and audited as on main. The goroutines and open files are not pinned as
// constants (main's counts change as main grows, review 855 round 1): the
// test first measures main's default path at run time in the same process,
// main's unchanged service configuration (serviceConfig) through the
// volume lifecycle and startAdmin without an nfs hook, and requires the
// serve path's body to match it while started and both to return to the
// same files after close.
func TestNFSKeysAbsentChangeNothing(t *testing.T) {
	if !ownProcess(t) {
		return
	}
	_, file := nfsFixture(t, func(*Config) {})
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range nfsKeyNames {
		if strings.Contains(string(raw), key) {
			t.Fatalf("default configuration names %s: %s", key, raw)
		}
	}
	fields, err := jsonFields(&Config{})
	if err != nil {
		t.Fatal(err)
	}
	mainFields := []string{"format_version", "node_id", "volume_id", "control_dir", "volume_dir", "mountpoint", "enable_test_hooks", "all_origin", "all_origin_authority", "all_origin_cluster", "all_origin_port",
		"all_origin_readiness", "all_origin_promises", "all_origin_promise_generation", "all_origin_etcd_endpoints", "all_origin_etcd_ca", "all_origin_etcd_cert", "all_origin_etcd_key", "all_origin_admin", "all_origin_transition", "all_origin_accept_loss", "all_origin_admin_policy", "all_origin_admin_recovery_dir", "all_origin_emergency", "all_origin_emergency_control", "all_origin_emergency_boot_gate", "all_origin_emergency_launch_id", "all_origin_emergency_apply", "all_origin_placement", "all_origin_snapshot_holder", "all_origin_snapshot_signer", "all_origin_snapshot_checkpoints", "all_origin_retention", "all_origin_client_io", "all_origin_nfs_lab", "all_origin_nfs_lab_mount", "all_origin_nfs_lab_restart", "all_origin_nfs_lab_takeover", "all_origin_nfs_lab_partner", "all_origin_nfs_lab_large", "all_origin_nfs_lab_listen", "all_origin_nfs_lab_client", "all_origin_nfs_lab_second_client", "all_origin_checkpoints", "all_origin_retirement", "all_origin_nameless_end", "all_origin_etcd_watch", "all_origin_replica_inspect", "all_origin_replica_resync", "all_origin_replication_interface", "all_origin_security_log", "all_origin_takeover", "all_origin_takeover_etcd_cert", "all_origin_takeover_etcd_key", "all_origin_etcd_gate", "all_origin_restored", "all_origin_transactions", "all_origin_takeover_fence_dir", "all_origin_takeover_guest_launch", "pass_period_ms"}
	if !slices.Equal(fields, append(append(slices.Clone(mainFields), nfsKeyNames...), "metrics", "trim", "remove_old_workspaces")) {
		t.Fatalf("configuration keys %v", fields)
	}
	loaded, err := loadConfig(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	if hasNFSKey(loaded) {
		t.Fatal("NFS keys read from a configuration without them")
	}
	if n, err := nfsSettingsOf(loaded); n != nil || err != nil {
		t.Fatalf("NFS settings without keys: %+v %v", n, err)
	}

	g0, f0 := stableGoroutines(), stableFDs(t)
	// Reference: main's default path, measured now.
	ref, err := openLocalWith(t.Context(), loaded, serviceConfig)
	if err != nil {
		t.Fatal(err)
	}
	refAdmin, err := startAdmin(t.Context(), loaded, ref, nil)
	if err != nil {
		t.Fatal(err)
	}
	gMain, fMain := stableGoroutines(), stableFDs(t)
	if err := errors.Join(refAdmin.close(), ref.close()); err != nil {
		t.Fatal(err)
	}
	if g, f := settledGoroutines(g0), stableFDs(t); g != g0 || !slices.Equal(f, f0) {
		t.Fatalf("main's default path did not return: goroutines %d -> %d, files %d -> %d", g0, g, len(f0), len(f))
	}
	if gMain <= g0 || len(fMain) <= len(f0) {
		t.Fatalf("reference measured nothing: goroutines %d -> %d, files %d -> %d", g0, gMain, len(f0), len(fMain))
	}

	local, err := openLocal(t.Context(), loaded)
	if err != nil {
		t.Fatal(err)
	}
	administration, err := startAdmin(t.Context(), loaded, local, nil)
	if err != nil {
		t.Fatal(err)
	}
	g1, f1 := settledGoroutines(gMain), stableFDs(t)
	if tcp := slices.DeleteFunc(slices.Clone(f1), func(s string) bool { return !strings.Contains(s, "socket:") }); len(tcp) != 1 {
		t.Fatalf("sockets while started (want only the admin socket): %v", tcp)
	}
	if info := local.service.FrontendInfo(); info.IOBytes != 64<<10 {
		t.Fatalf("serve profile changed: %+v", info)
	}
	if got := statfsBytes(t, local); got != 4<<20 {
		t.Fatalf("serve budget %d, want main's 4 MiB", got)
	}
	status, err := admin.Call(t.Context(), socketPath(loaded), admin.Request{Version: 1, Operation: "status"})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(status)
	if err != nil {
		t.Fatal(err)
	}
	var reply struct{ Status map[string]any }
	if err := json.Unmarshal(encoded, &reply); err != nil {
		t.Fatal(err)
	}
	gotKeys := slices.Sorted(func(yield func(string) bool) {
		for k := range reply.Status {
			if !yield(k) {
				return
			}
		}
	})
	if !slices.Equal(gotKeys, []string{"enabled_faults", "node_id", "test_hooks_enabled", "volumes"}) || strings.Contains(string(encoded), "nfs") {
		t.Fatalf("status reply %s", encoded)
	}
	if r, err := admin.Call(t.Context(), socketPath(loaded), admin.Request{Version: 1, Operation: "nfs"}); err == nil || !strings.Contains(err.Error(), "control denied or unsupported") || r.NFS != nil {
		t.Fatalf("nfs operation answered without the keys: %+v %v", r, err)
	}
	audit, err := os.ReadFile(filepath.Join(loaded.ControlDir, "admin-"+loaded.VolumeID+".audit.jsonl"))
	if err != nil || !strings.Contains(string(audit), `"operation":"nfs","enabled":false,"outcome":"denied"`) {
		t.Fatalf("audit: %v %s", err, audit)
	}
	wantListing := []string{"admin-" + loaded.VolumeID + ".audit.jsonl", "admin-" + loaded.VolumeID + ".sock", "node.json"}
	if got := listing(t, loaded.ControlDir); !slices.Equal(got, wantListing) {
		t.Fatalf("control directory %v, want %v", got, wantListing)
	}
	if err := errors.Join(administration.close(), local.close()); err != nil {
		t.Fatal(err)
	}
	g2, f2 := settledGoroutines(g0), stableFDs(t)
	if g1 != gMain || len(f1) != len(fMain) || g2 != g0 || !slices.Equal(f2, f0) {
		t.Fatalf("goroutines %d -> %d (main %d) -> %d, files %d -> %d (main %d) -> %d", g0, g1, gMain, g2, len(f0), len(f1), len(fMain), len(f2))
	}
}

// ownProcess reports whether this process runs t alone, and else runs t in one that does.
// Open files and goroutines are counted for the whole process: what the tests before left
// behind (an embedded etcd, its connections) goes away while t counts.
func ownProcess(t *testing.T) bool {
	t.Helper()
	const alone = "HFS_TEST_ALONE"
	if os.Getenv(alone) == t.Name() {
		return true
	}
	c := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v", "-test.count=1")
	c.Env = append(os.Environ(), alone+"="+t.Name())
	out, err := c.CombinedOutput()
	t.Logf("%s", out)
	switch said := string(out); {
	case err == nil && strings.Contains(said, "--- SKIP: "+t.Name()):
		t.Skip("in a process of its own")
	case err != nil || !strings.Contains(said, "--- PASS: "+t.Name()):
		t.Errorf("in a process of its own: %v", err)
	}
	return false
}

// prefixChecksRest reports whether every background prefix check of this process waits
// for its next read. Before that it has yet to start a goroutine and to open its files,
// at a time of its own: on a loaded machine later than any quiet time that a count waits.
func prefixChecksRest() bool {
	for _, stack := range goroutines() {
		if strings.Contains(stack, "created by git.buetow.org/homelabfs/internal/fsservice.(*Service).startPrefixCheck") && !strings.Contains(stack, "fsservice.sleepUntil(") {
			return false
		}
	}
	return true
}

// stableFDs returns the open-file list once every prefix check rests and it has not
// changed for 300 ms (at most a minute). Main's background prefix check (fsservice
// startPrefixCheck) opens a journal segment and the owner directory shortly
// after the service starts and holds them while it paces its reads, so a
// single snapshot raced with it (review 855 round 2: about 1 in 20 runs).
// A leaked file stays open and so is still counted.
func stableFDs(t *testing.T) []string {
	t.Helper()
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// A daemon reads its own program once for its hash (ownbinary.go), which takes longer
	// than the quiet time with -race beside load. That file is never one that stays.
	hashes := func(fds []string) bool {
		return slices.ContainsFunc(fds, func(s string) bool { return strings.HasSuffix(s, "="+program) })
	}
	f, since := openFDs(t), time.Now()
	for deadline := time.Now().Add(time.Minute); time.Since(since) < 300*time.Millisecond; {
		if time.Now().After(deadline) {
			t.Fatalf("open files kept changing for a minute, prefix checks at rest %v, own program open %v: %v", prefixChecksRest(), hashes(f), f)
		}
		time.Sleep(10 * time.Millisecond)
		if rest, g := prefixChecksRest(), openFDs(t); !rest || hashes(g) || !slices.Equal(g, f) {
			f, since = g, time.Now()
		}
	}
	return f
}

// stableGoroutines returns the goroutine count once every prefix check rests and it has
// not changed for 200 ms (at most a minute), for a reference without a known target.
func stableGoroutines() int {
	n, since := runtime.NumGoroutine(), time.Now()
	for deadline := time.Now().Add(time.Minute); time.Since(since) < 200*time.Millisecond && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
		if rest, m := prefixChecksRest(), runtime.NumGoroutine(); !rest || m != n {
			n, since = m, time.Now()
		}
	}
	return n
}

// openFDs lists this process's open files with their targets.
func openFDs(t *testing.T) []string {
	t.Helper()
	dir := "/proc/self/fd"
	if _, err := os.Stat(dir); err != nil {
		dir = "/dev/fd"
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Skip("no fd listing:", err)
	}
	var out []string
	for _, e := range entries {
		target, err := os.Readlink(filepath.Join(dir, e.Name()))
		if err != nil {
			continue // the directory being read
		}
		out = append(out, e.Name()+"="+target)
	}
	return out
}

// statfsBytes asks the opened service for its logical budget.
func statfsBytes(t *testing.T, l *localService) uint64 {
	t.Helper()
	info := l.service.FrontendInfo()
	r := fsapi.NewRequest(fsapi.Cred{UID: uint32(os.Geteuid()), GID: uint32(os.Getegid())})
	if err := l.service.Dispatch(t.Context(), r, fsapi.Command{Operation: fsapi.Statfs, Mount: info.Volume, Object: info.Root}); err != nil {
		t.Fatal(err)
	}
	res, err := r.Completion().Wait(t.Context())
	if err != nil || res.Code != fsapi.OK || res.Capacity == nil {
		t.Fatalf("statfs: %+v %v", res, err)
	}
	return res.Capacity.Bytes
}

// nfs_max_connections bounds the connections served at once: with 1, a
// second connection is refused and counted while the first is open.
func TestNFSServeConnectionLimit(t *testing.T) {
	withTestLoopback(t)
	c, file := nfsFixture(t, func(c *Config) { loopbackNFS(t, "127.0.0.1")(c); c.NFSMaxConnections = 1 })
	_, stop := startNFSServe(t, file)
	first := dialRPC(t, c.NFSListen)
	if _, err := first.call(100003, 3, 0, nil); err != nil {
		t.Fatal(err)
	}
	second := dialRPC(t, c.NFSListen)
	if _, err := second.call(100003, 3, 0, nil); err == nil {
		t.Fatal("a connection above the limit was answered")
	}
	if n := readNFS(t, c); n.MaxConnections != 1 || n.Limited != 1 || n.Accepted != 1 || n.Open != 1 {
		t.Fatalf("nfs observation %+v", n)
	}
	go func() { _, _ = first.r.ReadByte(); _ = first.conn.Close() }()
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}
