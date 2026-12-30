//go:build linux

package daemoncli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"github.com/hanwen/go-fuse/v2/fuse"
	"golang.org/x/sys/unix"
)

// The supervisor and the daemons of these tests are processes of their own, so
// that they can be killed. HFS_SUPERVISE_ROLE selects what this binary is.
const (
	roleEnv     = "HFS_SUPERVISE_ROLE"  // supervise, daemon or fake
	childEnv    = "HFS_SUPERVISE_CHILD" // the supervisor's child: daemon or fake
	configEnv   = "HFS_SUPERVISE_CONFIG"
	fakeEnv     = "HFS_SUPERVISE_FAKE"     // what a fake daemon does wrong
	hangEnv     = "HFS_SUPERVISE_HANG"     // a path whose lookup hangs
	shortEnv    = "HFS_SUPERVISE_SHORT"    // which of the supervisor's limits are short: ready, grace, check
	textfileEnv = "HFS_SUPERVISE_TEXTFILE" // the supervisor's --textfile
	probeEnv    = "HFS_SUPERVISE_PROBE"    // the time between two questions to the daemon
	poolEnv     = "HFS_SUPERVISE_POOL"     // the failmode of the pool that the volume is said to be on
	restartEnv  = "HFS_SUPERVISE_RESTART"  // the time that an automatic restart has
	holdEnv     = "HFS_SUPERVISE_HOLD"     // a file: while it exists, claim stores opened before do not close
)

// holdClaims makes the end of the refusing host API hang while the file name exists. A
// claim store that is opened meanwhile, as by the checks before a start, closes at once.
func holdClaims(name string) {
	exists := func() bool { _, err := os.Lstat(name); return err == nil }
	open := openCSIClaims
	openCSIClaims = func(ctx context.Context, f csiFile, cluster csirecord.ID) (csirecord.ClaimStore, func() error, error) {
		late := exists()
		claims, end, err := open(ctx, f, cluster)
		return claims, func() error {
			for !late && exists() {
				time.Sleep(10 * time.Millisecond)
			}
			return end()
		}, err
	}
}

func TestSuperviseHelper(t *testing.T) {
	role, config := os.Getenv(roleEnv), os.Getenv(configEnv)
	if role == "" {
		t.Skip("subprocess fixture only")
	}
	withTestLoopback(t)
	csihostapi.AdmitLoopbackForTest(true)
	superviseRetry, superviseReminder = 50*time.Millisecond, 200*time.Millisecond
	// A test names only the limits that its fault runs into. The others stay: under load a -race
	// process can need more than a second until it is ready, or to exit.
	for _, limit := range strings.Fields(os.Getenv(shortEnv)) {
		switch limit {
		case "ready":
			superviseReadyTimeout = time.Second
		case "grace":
			superviseGrace = 1500 * time.Millisecond
		case "check":
			superviseCheck = 2 * time.Second
		default:
			fmt.Fprintln(os.Stderr, "no such limit:", limit)
			os.Exit(2)
		}
	}
	if d, err := time.ParseDuration(os.Getenv(probeEnv)); err == nil {
		superviseProbe, superviseAnswer = d, time.Second
	}
	if d, err := time.ParseDuration(os.Getenv(restartEnv)); err == nil {
		superviseRestart = d
	}
	if mode := os.Getenv(poolEnv); mode != "" {
		supervisePool = func(context.Context, string) (string, string, error) { return "lab", mode, nil }
	}
	if name := os.Getenv(holdEnv); name != "" && role == "supervise" {
		holdClaims(name)
	}
	if role == "daemon" && os.Getenv(hangEnv) != "" {
		go func() { _, _ = os.Lstat(os.Getenv(hangEnv)) }() // a thread that SIGKILL does not end
	}
	superviseChild = func(string) (*exec.Cmd, error) {
		cmd := exec.Command(os.Args[0], "-test.run=^TestSuperviseHelper$")
		cmd.Env = append(os.Environ(), roleEnv+"="+os.Getenv(childEnv))
		return cmd, nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM) // as main does
	defer stop()
	command := map[string]string{"supervise": "nfs-supervise", "daemon": "nfs-serve"}[role]
	if os.Getenv(fakeEnv) == "elsewhere" && role == "daemon" {
		if err := elsewhere(config); err != nil {
			fmt.Fprintln(os.Stderr, "elsewhere:", err)
			os.Exit(2)
		}
	}
	if role == "fake" {
		os.Exit(fakeDaemon(config, os.Getenv(fakeEnv)))
	}
	args := []string{command, "--config", config, "--disposable-validation"}
	if dir := os.Getenv(textfileEnv); dir != "" && role == "supervise" {
		superviseReport = 100 * time.Millisecond
		args = append(args, "--textfile", dir)
	}
	if err := Run(ctx, args, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "homelabfs:", err)
		os.Exit(1)
	}
	os.Exit(0)
}

// elsewhere puts NAME.next in the place of the nfs_csi file or of its directory,
// whichever the test has made.
func elsewhere(config string) error {
	c, err := loadConfig(context.Background(), config)
	if err != nil {
		return err
	}
	f, _, err := loadCSI(c)
	if err != nil {
		return err
	}
	for _, name := range []string{c.NFSCSI, f.Dir} {
		if _, err := os.Lstat(name + ".next"); err == nil {
			return errors.Join(os.Rename(name, name+".old"), os.Rename(name+".next", name))
		}
	}
	return nil
}

// fakeDaemon holds what a daemon under nfs_csi holds, the records' lock and the
// port, and exits with 3 or 4 if somebody else has one of them.
func fakeDaemon(config, how string) int {
	terminated := make(chan os.Signal, 4)
	signal.Notify(terminated, syscall.SIGTERM)
	c, err := loadConfig(context.Background(), config)
	if err != nil {
		return 2
	}
	f, _, err := loadCSI(c)
	if err != nil {
		return 2
	}
	dir, err := os.Open(f.Dir)
	if err != nil || unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return 3
	}
	if how == "later-silent" { // the first one serves
		if _, err := os.Lstat(filepath.Join(f.Dir, "printed")); err == nil {
			how = "silent"
		}
	}
	if how == "mute" { // hangs before it listens, and dies only of SIGKILL
		signal.Ignore(syscall.SIGTERM, syscall.SIGQUIT)
		_ = os.WriteFile(filepath.Join(f.Dir, "fake-pid"), []byte(strconv.Itoa(os.Getpid())), 0o600)
		time.Sleep(time.Minute)
	}
	if how == "silent" { // never listens, and SIGQUIT ends it
		time.Sleep(time.Minute)
	}
	if how == "slow" { // starts when the test says so
		_ = os.WriteFile(filepath.Join(f.Dir, "fake-pid"), []byte(strconv.Itoa(os.Getpid())), 0o600)
		for _, err := os.Lstat(filepath.Join(f.Dir, "go")); err != nil; _, err = os.Lstat(filepath.Join(f.Dir, "go")) {
			time.Sleep(10 * time.Millisecond)
		}
	}
	l, err := net.Listen("tcp", c.NFSListen)
	if err != nil {
		return 4
	}
	defer func() { _ = l.Close() }()
	listen := c.NFSListen
	if how == "wrong" {
		listen = "127.0.0.3:20490"
	}
	id, err := dirID(dir)
	if err != nil {
		return 2
	}
	digest, err := checkedDigest(c, f)
	if err != nil {
		return 2
	}
	raw, _ := json.Marshal(csiReady{nfsReady: nfsReady{Listen: listen, Client: c.NFSClient, VolumeID: c.VolumeID}, CSIListen: "127.0.0.2:1", CSIDir: id, TellsNoRestart: c.NFSRestartAfterKill, Checked: digest})
	fmt.Println(string(raw))
	if how == "told" { // says why not, and is killed at once
		fmt.Println(`{"no_restart":"synthetic"}`)
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
	}
	if how == "heir" { // leaves a process that has its standard output
		heir := exec.Command("sleep", "40") // longer than the test allows the supervisor to wait
		heir.Stdout = os.Stdout
		if heir.Start() != nil {
			return 2
		}
	}
	_ = os.WriteFile(filepath.Join(f.Dir, "printed"), nil, 0o600)
	if how == "stuck" { // stops serving, but does not end
		signal.Ignore(syscall.SIGQUIT)
		<-terminated
		_ = l.Close()
		time.Sleep(time.Minute)
	}
	<-terminated
	if how == "swap" { // the configuration changes after the look at it
		_ = os.Rename(config+".next", config)
	}
	if how == "blocked" { // hangs in the kernel, where SIGKILL has no effect
		_, _ = os.Lstat(os.Getenv(hangEnv))
	}
	if how == "late" { // a Stage that was under way when the stop came
		_ = os.Rename(filepath.Join(f.Dir, "late"), filepath.Join(f.Dir, "records", "records"))
	}
	if how == "unclean" {
		return 1
	}
	return 0
}

// supervised is a running supervisor process.
type supervised struct {
	t      *testing.T
	r      *csiRig
	cmd    *exec.Cmd
	states chan superviseState
	exited chan error
	log    string
}

func supervise(t *testing.T, r *csiRig, child string, env ...string) *supervised {
	t.Helper()
	s := &supervised{t: t, r: r, states: make(chan superviseState, 256), exited: make(chan error, 1)}
	log, err := os.CreateTemp(filepath.Dir(r.config), "supervise-log-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	s.log = log.Name()
	s.cmd = exec.Command(os.Args[0], "-test.run=^TestSuperviseHelper$")
	s.cmd.Env = append(append(os.Environ(), roleEnv+"=supervise", childEnv+"="+child, configEnv+"="+r.config), env...)
	s.cmd.Stderr = log
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	s.cmd.Stdout = pw
	if err := errors.Join(s.cmd.Start(), pw.Close()); err != nil {
		t.Fatal(err)
	}
	go func() {
		defer func() { _ = pr.Close() }()
		for d := json.NewDecoder(pr); ; {
			var st superviseState
			if d.Decode(&st) != nil {
				return
			}
			if st.PID != 0 {
				t.Cleanup(func() { endOurs(r.config, st.PID) })
			}
			s.states <- st
		}
	}()
	go func() { s.exited <- s.cmd.Wait() }()
	t.Cleanup(func() {
		_ = s.cmd.Process.Kill()
		if t.Failed() {
			raw, _ := os.ReadFile(s.log)
			t.Logf("supervisor log:\n%s", raw)
		}
	})
	return s
}

// want waits for the state and returns it; another state fails the test. The two
// passing states, starting and ending, are skipped unless they are asked for.
func (s *supervised) want(state, reason string) superviseState {
	s.t.Helper()
	select {
	case st := <-s.states:
		if (st.Supervisor == "starting" || st.Supervisor == "ending") && st.Supervisor != state {
			return s.want(state, reason)
		}
		if st.Supervisor != state || !strings.Contains(st.Reason, reason) || st.Listen != s.r.c.NFSListen {
			s.t.Fatalf("state %+v, want %s because of %q", st, state, reason)
		}
		return st
	case err := <-s.exited:
		s.t.Fatalf("the supervisor ended (%v), want %s", err, state)
	case <-time.After(60 * time.Second):
		s.t.Fatalf("no state, want %s", state)
	}
	return superviseState{}
}

// endOurs kills pid if it is a process of this configuration still. A cleanup runs long after
// most of its daemons have ended, and the kernel gives their numbers to other processes: a
// bare kill ended the supervisor of another test. The handle is taken before the look, so
// that what is looked at is what is killed.
func endOurs(config string, pid int) {
	p, err := os.FindProcess(pid)
	if err != nil {
		return
	}
	defer func() { _ = p.Release() }()
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
	if err == nil && strings.Contains("\x00"+string(raw), "\x00"+configEnv+"="+config+"\x00") {
		_ = p.Kill()
	}
}

func (s *supervised) signal(sig syscall.Signal) {
	s.t.Helper()
	if err := s.cmd.Process.Signal(sig); err != nil {
		s.t.Fatal(err)
	}
}

// logged waits until the log holds text n times.
func (s *supervised) logged(text string, n int) {
	s.t.Helper()
	for deadline := time.Now().Add(60 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		raw, err := os.ReadFile(s.log)
		if err != nil {
			s.t.Fatal(err)
		}
		if strings.Count(string(raw), text) >= n {
			return
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("never logged %q", text)
		}
	}
}

func (s *supervised) ends() error {
	s.t.Helper()
	select {
	case err := <-s.exited:
		return err
	case <-time.After(60 * time.Second):
		s.t.Fatal("the supervisor does not end")
		return nil
	}
}

func (s *supervised) runs() {
	s.t.Helper()
	select {
	case err := <-s.exited:
		s.t.Fatal("the supervisor ended:", err)
	case <-time.After(200 * time.Millisecond):
	}
}

// etcdRig is a csiRig whose claims are in a real etcd, for daemons in other
// processes.
func etcdRig(t *testing.T) *csiRig {
	t.Helper()
	etcd := openCSIClaims
	r := newCSIRig(t)
	openCSIClaims = etcd
	r.file.EtcdEndpoints = []string{startEmbeddedEtcd(t, r.pki)}
	r.save()
	r.init()
	claims, closeClaims, err := openCSIClaims(t.Context(), r.file, csiTestCluster)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeClaims() })
	if err := csirecord.ProvisionClaim(t.Context(), claims, r.volume); err != nil {
		t.Fatal(err)
	}
	return r
}

// fakeRig is a csiRig whose records hold a stage if staged, for fake daemons.
func fakeRig(t *testing.T, staged bool) *csiRig {
	t.Helper()
	r := newCSIRig(t)
	r.init()
	if staged {
		_, stop := startNFSServe(t, r.config)
		r.stage()
		if err := stop(); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// guest calls FSSTAT as a hard mount does, on one connection that it keeps.
type guest struct {
	*retryingClient
	root []byte
}

func (r *csiRig) guest() *guest {
	c := dialRPC(r.t, r.c.NFSListen)
	return &guest{&retryingClient{t: r.t, addr: r.c.NFSListen, c: c}, c.mountRoot(r.t)}
}

func (g *guest) want(what string, status uint32) {
	g.t.Helper()
	if got := g.status(18, opaque(nil, g.root), 30*time.Second); got != status {
		g.t.Fatalf("%s: the export answers %d, want %d", what, got, status)
	}
}

func kill(t *testing.T, pid int) {
	t.Helper()
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
}

// killGone also waits until the process has ended. Until then it has its locks and its port: on
// a loaded machine the memory of a -race process alone takes a while to go, and a supervisor
// that starts meanwhile rightly says that another daemon uses the records.
func killGone(t *testing.T, pid int) {
	t.Helper()
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unix.Close(fd) }()
	kill(t, pid)
	for deadline := time.Now().Add(time.Minute); ; {
		n, err := unix.Poll([]unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}, 1000)
		if n == 1 {
			return
		}
		if err != nil && !errors.Is(err, unix.EINTR) || time.Now().After(deadline) {
			t.Fatalf("process %d does not end after SIGKILL: %v", pid, err)
		}
	}
}

// TestSuperviseKilledDaemon: a real daemon is killed under a stage. The hard mount
// gets NFS3ERR_IO from the same address, nothing else can take the export or the
// records, and a stop is refused until the stage has ended.
func TestSuperviseKilledDaemon(t *testing.T) {
	r := etcdRig(t)
	s := supervise(t, r, "daemon")
	daemon := s.want("serving", "")
	staged := r.stage()
	g := r.guest()
	g.want("staged", 0)
	s.signal(syscall.SIGTERM)
	s.logged("stop refused", 1)
	g.want("a refused stop", 0)

	kill(t, daemon.PID)
	g.want("daemon killed", nfs3StatusIO)
	everyProcIO(t, g.retryingClient, g.root)
	s.want("refusing", "killed")
	if _, err := os.Lstat(socketPath(r.c)); err != nil {
		t.Fatal("the socket was removed before anybody asked for the daemon:", err)
	}
	if err := Run(t.Context(), []string{"nfs-serve", "--config", r.config, "--disposable-validation"}, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "another daemon uses") {
		t.Fatal("a second daemon beside refuse-all:", err)
	}
	if err := Run(t.Context(), []string{"nfs-supervise", "--config", r.config, "--disposable-validation"}, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "another supervisor") {
		t.Fatal("a second supervisor:", err)
	}
	s.signal(syscall.SIGTERM)
	s.logged("stop refused", 2)
	for _, sig := range []syscall.Signal{syscall.SIGUSR1, syscall.SIGUSR2, syscall.SIGPIPE} {
		s.signal(sig)
	}
	s.runs()
	g.want("a refused stop", nfs3StatusIO)

	s.signal(syscall.SIGHUP)
	again := s.want("serving", "")
	if st := r.ready(); again.PID == daemon.PID || st.Stop != csihostapi.StopKilled || st.Stage == nil || st.Stage.Generation != staged.Stage {
		t.Fatalf("pid %d, status %+v", again.PID, st)
	}
	g.want("the operator's restart", 0)
	r.unstage(staged.Stage)
	s.signal(syscall.SIGTERM)
	if err := s.ends(); err != nil {
		t.Fatal(err)
	}
	if conn, err := net.Dial("tcp", r.c.NFSListen); err == nil {
		_ = conn.Close()
		t.Fatal("something still listens")
	}
}

// TestSupervisePlannedRestart: SIGHUP restarts a serving daemon. The guest waits; it
// never sees an error.
func TestSupervisePlannedRestart(t *testing.T) {
	r := etcdRig(t)
	s := supervise(t, r, "daemon")
	first := s.want("serving", "")
	staged := r.stage()
	g := r.guest()
	s.signal(syscall.SIGHUP)
	g.want("restart", 0)
	if st := s.want("ending", "restart"); st.PID != first.PID {
		t.Fatalf("%+v", st)
	}
	s.want("starting", "")
	second := s.want("serving", "")
	g.want("restarted", 0)
	if st := r.ready(); second.PID == first.PID || st.Stop != csihostapi.StopClean || st.Stage.Generation != staged.Stage {
		t.Fatalf("pid %d, status %+v", second.PID, st)
	}
	s.signal(syscall.SIGUSR1) // the daemon's: fail for good
	for deadline := time.Now().Add(30 * time.Second); r.status().Reason != csihostapi.ReasonBlocked; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("SIGUSR1 did not reach the daemon")
		}
	}
	g.want("failed for good", nfs3StatusIO)
}

// TestSuperviseKilledWhileRefusing: the locks and the port of a killed supervisor are
// free. The next one starts the daemon, which is told that the last server was killed.
func TestSuperviseKilledWhileRefusing(t *testing.T) {
	r := etcdRig(t)
	s := supervise(t, r, "daemon")
	if err := syscall.Kill(s.want("serving", "").PID, syscall.SIGTERM); err != nil { // a clean end
		t.Fatal(err)
	}
	s.want("refusing", "exited")
	for deadline := time.Now().Add(30 * time.Second); readStop(r.file.Dir) != csihostapi.StopKilled; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the stop file still says", readStop(r.file.Dir))
		}
	}
	s.signal(syscall.SIGKILL)
	_ = s.ends()
	s = supervise(t, r, "daemon")
	s.want("serving", "")
	if st := r.ready(); st.Stop == csihostapi.StopClean {
		t.Fatalf("status %+v", st)
	}
}

// TestSuperviseKilledWhileStarting: a daemon that does not listen yet, and has lost its
// supervisor, still keeps the next one from answering in its place.
func TestSuperviseKilledWhileStarting(t *testing.T) {
	r := fakeRig(t, true)
	s := supervise(t, r, "fake", fakeEnv+"=mute")
	var pid int
	for deadline := time.Now().Add(30 * time.Second); pid == 0; time.Sleep(10 * time.Millisecond) {
		raw, _ := os.ReadFile(filepath.Join(r.file.Dir, "fake-pid"))
		pid, _ = strconv.Atoi(string(raw))
		if time.Now().After(deadline) {
			t.Fatal("no daemon")
		}
	}
	s.signal(syscall.SIGKILL)
	_ = s.ends()
	s = supervise(t, r, "fake")
	s.want("waiting", "another daemon")
	s.signal(syscall.SIGPIPE) // its line would raise the next one if the log reader is dead
	s.signal(syscall.SIGUSR2)
	s.logged("user defined signal 2", 1)
	if strings.Contains(string(get(t, s.log)), "broken pipe") {
		t.Fatal("SIGPIPE was logged")
	}
	kill(t, pid)
	s.want("refusing", "has ended")
	r.wantNFS("taken over", nfs3StatusIO)
}

// TestSuperviseUnopenableVolume: from the first start on, the export refuses while the
// volume cannot be opened, and serves once an operator has repaired it.
func TestSuperviseUnopenableVolume(t *testing.T) {
	r := etcdRig(t)
	s := supervise(t, r, "daemon")
	s.want("serving", "")
	r.stage()
	g := r.guest()
	kill(t, s.cmd.Process.Pid) // the host lost both
	_ = s.ends()
	daemonGone(t, r)
	manifest := filepath.Join(r.c.VolumeDir, "volume.json")
	if err := os.Rename(manifest, manifest+".away"); err != nil {
		t.Fatal(err)
	}
	s = supervise(t, r, "daemon")
	s.want("refusing", "cannot be opened")
	g.want("no volume", nfs3StatusIO)
	s.signal(syscall.SIGHUP) // still broken: refuse-all does not even pause
	s.logged("keeps refusing", 1)
	g.want("no volume", nfs3StatusIO)
	if err := os.Rename(manifest+".away", manifest); err != nil {
		t.Fatal(err)
	}
	s.signal(syscall.SIGHUP)
	s.want("serving", "")
	g.want("repaired", 0)
}

// daemonGone kills the daemon that the admin socket's process is, and waits until the records'
// lock is free. Not beside a supervisor that waits for that lock: it may take it first, and
// then the lock is not free any more. There killDaemon, and the supervisor says what it found.
func daemonGone(t *testing.T, r *csiRig) {
	t.Helper()
	killDaemon(t, r)
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		f, err := os.Open(r.file.Dir)
		if err != nil {
			t.Fatal(err)
		}
		err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		_ = f.Close()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the daemon keeps its lock:", err)
		}
	}
}

// killDaemon kills the daemon that the admin socket's process is.
func killDaemon(t *testing.T, r *csiRig) {
	t.Helper()
	conn, err := net.Dial("unix", socketPath(r.c))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := conn.(*net.UnixConn).SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var peer *unix.Ucred
	if err := raw.Control(func(fd uintptr) { peer, err = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED) }); err != nil || peer == nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	kill(t, int(peer.Pid))
}

// TestSuperviseSupervisorKilled: the daemon goes on without its supervisor. The next
// one starts no second server; it takes over when that daemon has ended.
func TestSuperviseSupervisorKilled(t *testing.T) {
	r := etcdRig(t)
	s := supervise(t, r, "daemon")
	daemon := s.want("serving", "")
	r.stage()
	g := r.guest()
	kill(t, s.cmd.Process.Pid)
	_ = s.ends()
	g.want("no supervisor", 0)
	s = supervise(t, r, "daemon")
	if st := s.want("waiting", "another daemon"); st.PID != daemon.PID {
		t.Fatalf("%+v, want the PID %d", st, daemon.PID)
	}
	g.want("the first daemon", 0)
	s.signal(syscall.SIGHUP)
	s.signal(syscall.SIGTERM)
	s.logged("stop refused", 1)
	s.runs()
	g.want("the first daemon", 0)
	kill(t, daemon.PID)
	g.want("the first daemon killed", nfs3StatusIO)
	s.want("refusing", "has ended")
}

// TestSuperviseLateStage: a stage is recorded while the daemon stops, after the look
// that allowed the stop. The export must come back.
func TestSuperviseLateStage(t *testing.T) {
	r := fakeRig(t, true)
	records := filepath.Join(r.file.Dir, "records", "records")
	if err := os.Rename(records, filepath.Join(r.file.Dir, "late")); err != nil {
		t.Fatal(err)
	}
	cluster := r.file.ClusterID
	empty := newRecords(t, cluster)
	if err := os.WriteFile(records, empty, 0o600); err != nil {
		t.Fatal(err)
	}
	s := supervise(t, r, "fake", fakeEnv+"=late")
	first := s.want("serving", "")
	s.signal(syscall.SIGTERM)
	if second := s.want("serving", ""); second.PID == first.PID {
		t.Fatal("not restarted")
	}
	s.logged("stop refused", 1)
	s.runs()
}

// newRecords is an empty record file of the test's worker.
func newRecords(t *testing.T, cluster string) []byte {
	t.Helper()
	r := newCSIRig(t)
	if r.file.ClusterID != cluster {
		t.Fatal("another cluster")
	}
	r.init()
	raw, err := os.ReadFile(filepath.Join(r.file.Dir, "records", "records"))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// TestSuperviseBadDaemons: a daemon that never answers, answers elsewhere or does not
// stop cleanly is ended, and only then the refuse-all server starts.
func TestSuperviseBadDaemons(t *testing.T) {
	for how, c := range map[string]struct{ reason, short string }{"mute": {"not ready", "ready grace"}, "wrong": {"another export", ""}} {
		t.Run(how, func(t *testing.T) {
			r := fakeRig(t, true)
			s := supervise(t, r, "fake", fakeEnv+"="+how, shortEnv+"="+c.short)
			s.want("refusing", c.reason)
			r.wantNFS(how, nfs3StatusIO)
		})
	}
	t.Run("stuck", func(t *testing.T) {
		r := fakeRig(t, true)
		s := supervise(t, r, "fake", fakeEnv+"=stuck", shortEnv+"=grace")
		s.want("serving", "")
		s.signal(syscall.SIGHUP)
		s.want("refusing", "killed")
		s.logged("the daemon does not end", 2)
		r.wantNFS("stuck restart", nfs3StatusIO)
	})
	t.Run("unclean", func(t *testing.T) {
		r := fakeRig(t, true)
		s := supervise(t, r, "fake", fakeEnv+"=unclean")
		s.want("serving", "")
		s.signal(syscall.SIGHUP)
		s.want("refusing", "exit status 1")
		r.wantNFS("unclean restart", nfs3StatusIO)
	})
	t.Run("clean but unasked", func(t *testing.T) {
		r := fakeRig(t, true)
		s := supervise(t, r, "fake")
		if err := syscall.Kill(s.want("serving", "").PID, syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		s.want("refusing", "exited")
		r.wantNFS("unasked exit", nfs3StatusIO)
	})
}

// TestSupervisePortTaken: while something else has the export's port there is no
// second server; the refuse-all one comes up when the port is free.
func TestSupervisePortTaken(t *testing.T) {
	r := fakeRig(t, true)
	taken, err := net.Listen("tcp", r.c.NFSListen)
	if err != nil {
		t.Fatal(err)
	}
	s := supervise(t, r, "fake")
	s.want("unanswered", "address already in use")
	s.signal(syscall.SIGTERM)
	s.logged("stop refused", 1)
	if err := taken.Close(); err != nil {
		t.Fatal(err)
	}
	s.want("refusing", "exit status 4")
	r.wantNFS("port free", nfs3StatusIO)
}

// TestSuperviseStop: without a stage record a stop is a stop in every state; records
// that cannot be read count as a stage.
func TestSuperviseStop(t *testing.T) {
	r := fakeRig(t, false)
	s := supervise(t, r, "fake")
	s.want("serving", "")
	s.signal(syscall.SIGTERM)
	if err := s.ends(); err != nil {
		t.Fatal("serving:", err)
	}
	s = supervise(t, r, "fake")
	kill(t, s.want("serving", "").PID)
	s.want("refusing", "killed")
	s.signal(syscall.SIGTERM)
	if err := s.ends(); err != nil {
		t.Fatal("refusing:", err)
	}

	dir, err := os.Open(r.file.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	if err := unix.Flock(int(dir.Fd()), unix.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	s = supervise(t, r, "fake")
	s.want("waiting", "another daemon")
	s.signal(syscall.SIGTERM)
	if err := s.ends(); err != nil {
		t.Fatal("waiting:", err)
	}
	_ = dir.Close()

	s = supervise(t, r, "fake")
	s.want("serving", "")
	put(t, filepath.Join(r.file.Dir, "records", "records"), []byte("torn"))
	s.signal(syscall.SIGTERM)
	s.logged("stop refused", 1)
	s.runs()
}

// TestSuperviseChangedConfig: a changed configuration must not move the export away
// from the address that the guest has mounted.
func TestSuperviseChangedConfig(t *testing.T) {
	r := fakeRig(t, true)
	s := supervise(t, r, "fake")
	kill(t, s.want("serving", "").PID)
	s.want("refusing", "killed")
	changed := r.c
	changed.NFSListen = net.JoinHostPort("127.0.0.2", itoa(freePort(t)))
	if err := os.Remove(r.config); err != nil {
		t.Fatal(err)
	}
	writeAllOrigin(t, r.config, changed)
	s.signal(syscall.SIGHUP)
	s.logged("names another export", 1)
	s.runs()
	r.wantNFS("changed configuration", nfs3StatusIO)
}

// TestSuperviseNeedsCSI: without nfs_csi the command does nothing; without its
// directory it refuses and makes none.
func TestSuperviseNeedsCSI(t *testing.T) {
	withTestLoopback(t)
	run := func(config string, extra ...string) error {
		return Run(t.Context(), append([]string{"nfs-supervise", "--config", config}, extra...), io.Discard, io.Discard)
	}
	_, plain := nfsFixture(t, loopbackNFS(t, "127.0.0.1"))
	if err := run(plain, "--disposable-validation"); err == nil || !strings.Contains(err.Error(), "nfs_csi") {
		t.Fatal(err)
	}
	r := newCSIRig(t)
	for _, extra := range [][]string{nil, {"--disposable-validation", "--refuse-all"}, {"--disposable-validation", "--self-client"}} {
		if err := run(r.config, extra...); err == nil {
			t.Fatal("accepted", extra)
		}
	}
	s := supervise(t, r, "fake")
	s.want("refusing", "nfs-csi-init") // the directory may be lost while a guest has a mount
	if _, err := os.Lstat(r.file.Dir); !os.IsNotExist(err) {
		t.Fatal("made the directory:", err)
	}
}

// TestWithin: work that hangs costs its bound once, blocks its slot until it has ended,
// and gives back what it then got.
func TestWithin(t *testing.T) {
	old := superviseCheck
	superviseCheck = 50 * time.Millisecond
	t.Cleanup(func() { superviseCheck = old })
	var s slot
	hung, dropped := make(chan struct{}), make(chan int, 1)
	if v, err := within(&s, "x", func() (int, error) { <-hung; return 7, nil }, func(v int) { dropped <- v }); v != 0 || err == nil || !strings.Contains(err.Error(), "did not finish") {
		t.Fatal(v, err)
	}
	quick := func() (int, error) {
		return within(&s, "x", func() (int, error) { return 8, nil }, func(int) { t.Error("dropped a result in time") })
	}
	if v, err := quick(); v != 0 || err == nil || !strings.Contains(err.Error(), "still hangs") {
		t.Fatal(v, err)
	}
	close(hung)
	if v := <-dropped; v != 7 {
		t.Fatal(v)
	}
	superviseCheck = time.Minute // from here on nothing hangs, and what is quick can still be late
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		v, err := quick()
		if err == nil && v == 8 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the slot stays taken:", v, err)
		}
	}
	if v, err := quick(); v != 8 || err != nil {
		t.Fatal(v, err)
	}
}

// TestOutbox: a reader that hangs delays no writer; one that reads gets everything in order.
func TestOutbox(t *testing.T) {
	r, w := io.Pipe()
	o := newOutbox(w)
	done := make(chan struct{})
	go func() {
		for i := range 2000 {
			_, _ = fmt.Fprintf(o, "%d\n", i)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("a writer waits for the reader")
	}
	go func() { o.flush(); _ = w.Close() }()
	raw, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Fields(string(raw)); len(lines) < 1024 || lines[0] != "0" || lines[1000] != "1000" {
		t.Fatal(len(lines), "lines")
	}
}

// TestRemoveStaleSocket: only a socket without a listener, of a volume that nobody
// has open, is removed.
func TestRemoveStaleSocket(t *testing.T) {
	c, _ := nfsFixture(t, loopbackNFS(t, "127.0.0.1"))
	name := socketPath(c)
	stays := func(what, text string) {
		t.Helper()
		if err := removeStaleSocket(c); err == nil || !strings.Contains(err.Error(), text) {
			t.Errorf("%s: %v, want %q", what, err, text)
		}
		if _, err := os.Lstat(name); err != nil {
			t.Errorf("%s: %v", what, err)
		}
	}
	if err := removeStaleSocket(c); err != nil {
		t.Fatal("no socket:", err)
	}
	if err := os.WriteFile(name, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	stays("a file", "not a socket")
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: name, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	l.SetUnlinkOnClose(false)
	stays("a listener with another mode", "with mode 0600")
	if err := os.Chmod(name, 0o600); err != nil {
		t.Fatal(err)
	}
	stays("a listener", "answers")
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	local, err := openLocal(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	stays("an open volume", "in use")
	if err := local.close(); err != nil {
		t.Fatal(err)
	}
	if err := removeStaleSocket(c); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(name); !os.IsNotExist(err) {
		t.Fatal("the stale socket stays:", err)
	}
}

// put replaces a private file.
func put(t *testing.T, name string, raw []byte) {
	t.Helper()
	if err := errors.Join(os.WriteFile(name+".new", raw, 0o600), os.Rename(name+".new", name)); err != nil {
		t.Fatal(err)
	}
}

func get(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// with is the main configuration after a change.
func (r *csiRig) with(change func(*Config)) []byte {
	r.t.Helper()
	c := r.c
	change(&c)
	raw, err := json.Marshal(c)
	if err != nil {
		r.t.Fatal(err)
	}
	return raw
}

// TestSuperviseBadConfigKeepsDaemon (review 1, B1): a planned restart that could not
// start the daemon again leaves the healthy one alone.
func TestSuperviseBadConfigKeepsDaemon(t *testing.T) {
	r := etcdRig(t)
	s := supervise(t, r, "daemon")
	first := s.want("serving", "")
	r.stage()
	g := r.guest()
	mainFile, csi := get(t, r.config), get(t, r.c.NFSCSI)
	csiWith := func(change func(*csiFile)) []byte {
		f := r.file
		change(&f)
		raw, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	gone := filepath.Join(filepath.Dir(r.config), "gone")
	refused := 0
	for _, x := range []struct {
		what, file string
		raw        []byte
	}{
		{"a typo", r.config, []byte("{y")},
		{"another address", r.config, r.with(func(c *Config) { c.NFSListen = net.JoinHostPort("127.0.0.2", itoa(freePort(t))) })},
		{"no mount point", r.config, r.with(func(c *Config) { c.Mountpoint = filepath.Join(gone, "mount") })},
		{"a typo in nfs_csi", r.c.NFSCSI, []byte("{y")},
		{"no certificate", r.c.NFSCSI, csiWith(func(f *csiFile) { f.APICert = gone })},
		{"the key of another certificate", r.c.NFSCSI, csiWith(func(f *csiFile) { f.APIKey = f.EtcdKey })},
		{"the worker's certificate", r.c.NFSCSI, csiWith(func(f *csiFile) { f.APICert, f.APIKey = f.EtcdCert, f.EtcdKey })},
		{"no claim store CA", r.c.NFSCSI, csiWith(func(f *csiFile) { f.EtcdCA = f.EtcdKey })},
		{"the other kind of view", r.c.NFSCSI, csiWith(func(f *csiFile) { f.ReadOnly = true })},
		{"guest_vm, refused until cc5", r.c.NFSCSI, csiWith(func(f *csiFile) { f.GuestVM = "rocky" })},
	} {
		put(t, x.file, x.raw)
		s.signal(syscall.SIGHUP)
		refused++
		s.logged("goes on serving", refused)
		g.want(x.what, 0)
		put(t, r.config, mainFile)
		put(t, r.c.NFSCSI, csi)
	}
	s.signal(syscall.SIGHUP)
	s.want("ending", "restart") // the first change of state since
	if again := s.want("serving", ""); again.PID == first.PID {
		t.Fatal("not restarted")
	}
	g.want("the repaired configuration", 0)
}

// TestSuperviseConfigChangesWhileStopping: between the look and the start the file
// becomes a bad one. Nobody serves then but refuse-all.
func TestSuperviseConfigChangesWhileStopping(t *testing.T) {
	r := fakeRig(t, true)
	put(t, r.config+".next", []byte("{y"))
	s := supervise(t, r, "fake", fakeEnv+"=swap")
	s.want("serving", "")
	s.signal(syscall.SIGHUP)
	s.want("refusing", "configuration")
	r.wantNFS("changed", nfs3StatusIO)
}

// TestSuperviseMissingParts (review 1, B2 and 9): whatever is missing at the start but
// the main file, the export refuses, a stop is refused, and SIGHUP serves after the repair.
func TestSuperviseMissingParts(t *testing.T) {
	for what, x := range map[string]struct {
		of     func(*csiRig) string // moved into a directory of its own
		reason string
	}{
		"volume_dir":  {func(r *csiRig) string { return r.c.VolumeDir }, "pool"},
		"control_dir": {func(r *csiRig) string { return r.c.ControlDir }, "pool"},
		"mountpoint":  {func(r *csiRig) string { return r.c.Mountpoint }, "pool"},
		"dir":         {func(r *csiRig) string { return r.file.Dir }, "pool"},
		"nfs_csi":     {func(r *csiRig) string { return r.c.NFSCSI }, "pool"},
	} {
		t.Run(what, func(t *testing.T) {
			r := fakeRig(t, true)
			old := x.of(r)
			pool := filepath.Join(filepath.Dir(old), "pool")
			if err := errors.Join(os.Mkdir(pool, 0o700), os.Rename(old, filepath.Join(pool, filepath.Base(old)))); err != nil {
				t.Fatal(err)
			}
			for _, name := range []*string{&r.c.VolumeDir, &r.c.ControlDir, &r.c.Mountpoint, &r.c.NFSCSI, &r.file.Dir} {
				if *name == old {
					*name = filepath.Join(pool, filepath.Base(old))
				}
			}
			r.save()
			put(t, r.config, r.with(func(*Config) {}))
			if err := os.Rename(pool, pool+"-unmounted"); err != nil {
				t.Fatal(err)
			}
			s := supervise(t, r, "fake")
			s.want("refusing", x.reason)
			r.wantNFS("missing", nfs3StatusIO)
			s.signal(syscall.SIGTERM)
			s.logged("stop refused", 1)
			s.signal(syscall.SIGHUP)
			s.logged("keeps refusing", 1)
			r.wantNFS("still missing", nfs3StatusIO)
			if err := os.Rename(pool+"-unmounted", pool); err != nil {
				t.Fatal(err)
			}
			s.signal(syscall.SIGHUP)
			s.want("serving", "")
			if got := readStop(r.file.Dir); got != csihostapi.StopKilled {
				t.Fatal("the daemon is told that the last server stopped:", got)
			}
		})
	}
	t.Run("a broken nfs_csi", func(t *testing.T) {
		r := fakeRig(t, true)
		put(t, r.c.NFSCSI, []byte("{y"))
		s := supervise(t, r, "fake")
		s.want("refusing", "nfs_csi")
		r.wantNFS("broken", nfs3StatusIO)
		r.save()
		// The repaired file, but with a main file of another export: nothing is locked.
		good := get(t, r.config)
		put(t, r.config, r.with(func(c *Config) { c.NFSListen = net.JoinHostPort("127.0.0.2", itoa(freePort(t))) }))
		s.signal(syscall.SIGHUP)
		s.logged("names another export", 1)
		if _, err := os.Lstat(filepath.Join(r.file.Dir, superviseLock)); !os.IsNotExist(err) {
			t.Fatal("took the directory for another export:", err)
		}
		put(t, r.config, good)
		s.signal(syscall.SIGHUP)
		s.want("serving", "")
	})
}

// TestSuperviseVolumeInUse: without the nfs_csi file the records' lock is unknown. The
// volume's own lock still says that a daemon lives, and nothing answers beside it.
func TestSuperviseVolumeInUse(t *testing.T) {
	r := etcdRig(t)
	s := supervise(t, r, "daemon")
	daemon := s.want("serving", "")
	r.stage()
	g := r.guest()
	kill(t, s.cmd.Process.Pid)
	_ = s.ends()
	put(t, r.c.NFSCSI, []byte("{y"))
	s = supervise(t, r, "daemon")
	if st := s.want("waiting", "volume"); st.PID != daemon.PID {
		t.Fatalf("%+v, want the PID %d", st, daemon.PID)
	}
	g.want("the daemon", 0)
	kill(t, daemon.PID)
	s.want("refusing", "nfs_csi")
	g.want("the daemon killed", nfs3StatusIO)
	r.save()
	s.signal(syscall.SIGHUP)
	s.want("serving", "")
	g.want("repaired", 0)
}

// TestSuperviseReadyLimit: the limit comes from the configuration as it is at the
// start of the daemon, and the log repeats that nothing answers.
func TestSuperviseReadyLimit(t *testing.T) {
	r := fakeRig(t, true)
	put(t, r.config, r.with(func(c *Config) { c.NFSReadyTimeoutMS = 1500 }))
	s := supervise(t, r, "fake", fakeEnv+"=silent")
	s.want("starting", "")
	if st := s.want("starting", ""); st.PID == 0 {
		t.Fatalf("no PID: %+v", st)
	}
	s.logged("nothing may answer the export", 2)
	s.want("ending", "not ready within 1.5s")
	s.want("refusing", "not ready within 1.5s")
	put(t, r.config, r.with(func(c *Config) { c.NFSReadyTimeoutMS = 2500 }))
	s.signal(syscall.SIGHUP)
	s.want("refusing", "not ready within 2.5s")
}

// TestSuperviseKilledDuringStart (review 1, item 2): the daemon prints its ready line
// although nobody reads it any more, and goes on.
func TestSuperviseKilledDuringStart(t *testing.T) {
	r := fakeRig(t, true)
	s := supervise(t, r, "fake", fakeEnv+"=slow")
	pidFile := filepath.Join(r.file.Dir, "fake-pid")
	appears(t, pidFile)
	s.signal(syscall.SIGKILL)
	_ = s.ends()
	pid, err := strconv.Atoi(string(get(t, pidFile)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { endOurs(r.config, pid) })
	put(t, filepath.Join(r.file.Dir, "go"), nil)
	appears(t, filepath.Join(r.file.Dir, "printed"))
}

func appears(t *testing.T, name string) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if raw, err := os.ReadFile(name); err == nil && (len(raw) > 0 || filepath.Base(name) == "printed") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("never made:", name)
		}
	}
}

// hangingFS answers for its root only; every lookup in it hangs until released.
type hangingFS struct {
	fuse.RawFileSystem
	release chan struct{}
	asked   chan struct{}
}

func (h *hangingFS) GetAttr(_ <-chan struct{}, _ *fuse.GetAttrIn, out *fuse.AttrOut) fuse.Status {
	out.Ino, out.Mode, out.Nlink = 1, syscall.S_IFDIR|0o755, 2
	return fuse.OK
}

func (h *hangingFS) Lookup(<-chan struct{}, *fuse.InHeader, string, *fuse.EntryOut) fuse.Status {
	select {
	case h.asked <- struct{}{}:
	default:
	}
	<-h.release
	return fuse.ENOENT
}

// hang mounts a file system like a suspended pool. It returns a path in it and the
// function that ends the hanging.
func hang(t *testing.T) (path string, h *hangingFS, release func()) {
	t.Helper()
	if os.Getenv("HOMELABFS_FUSE_INTEGRATION") != "1" {
		t.Skip("requires explicit HOMELABFS_FUSE_INTEGRATION=1 run authorization")
	}
	dir := shortBase(t)
	h = &hangingFS{fuse.NewDefaultRawFileSystem(), make(chan struct{}), make(chan struct{}, 1)}
	server, err := fuse.NewServer(h, dir, &fuse.MountOptions{DirectMount: true, Name: "hfs-hang"})
	if err != nil {
		t.Skip("no FUSE mount:", err)
	}
	go server.Serve()
	if err := server.WaitMount(); err != nil {
		t.Fatal(err)
	}
	release = sync.OnceFunc(func() { close(h.release) })
	t.Cleanup(func() {
		release()
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			err := server.Unmount()
			if err == nil {
				return
			}
			if time.Now().After(deadline) {
				t.Error("unmount:", err)
				return
			}
		}
	})
	return filepath.Join(dir, "x"), h, release
}

// TestSuperviseHungDisk (review 1, B3): a disk that does not answer bounds neither the
// time without an answer nor silences the supervisor.
func TestSuperviseHungDisk(t *testing.T) {
	t.Run("start", func(t *testing.T) {
		path, _, release := hang(t)
		r := fakeRig(t, true)
		put(t, r.config, r.with(func(c *Config) { c.VolumeDir = path }))
		s := supervise(t, r, "fake", shortEnv+"=ready grace check")
		s.want("starting", "")
		s.want("refusing", "did not finish within")
		r.wantNFS("hung", nfs3StatusIO)
		s.signal(syscall.SIGHUP)
		s.logged("keeps refusing", 1)
		s.logged("still hangs", 1)
		s.signal(syscall.SIGTERM) // the records are on another disk
		s.logged("a stage is recorded", 1)
		r.wantNFS("hung", nfs3StatusIO)
		release()
	})
	t.Run("nfs_csi", func(t *testing.T) {
		path, _, _ := hang(t)
		r := fakeRig(t, true)
		put(t, r.config, r.with(func(c *Config) { c.NFSCSI = path }))
		s := supervise(t, r, "fake", shortEnv+"=ready grace check")
		s.want("refusing", "did not finish within")
		r.wantNFS("hung", nfs3StatusIO)
		s.signal(syscall.SIGTERM)
		s.logged("stop refused", 1)
	})
	t.Run("restart", func(t *testing.T) {
		path, _, _ := hang(t)
		r := fakeRig(t, true)
		good, bad := get(t, r.config), r.with(func(c *Config) { c.Mountpoint = path })
		put(t, r.config+".next", bad)
		s := supervise(t, r, "fake", shortEnv+"=ready grace check", fakeEnv+"=swap")
		s.want("serving", "")
		s.signal(syscall.SIGHUP)
		s.want("refusing", "did not finish within")
		r.wantNFS("hung after the stop", nfs3StatusIO)
		put(t, r.config, good)
	})
	t.Run("restart asked for", func(t *testing.T) {
		path, _, _ := hang(t)
		r := fakeRig(t, true)
		s := supervise(t, r, "fake", shortEnv+"=ready grace check")
		first := s.want("serving", "")
		good := get(t, r.config)
		put(t, r.config, r.with(func(c *Config) { c.Mountpoint = path }))
		s.signal(syscall.SIGHUP)
		s.logged("goes on serving", 1)
		put(t, r.config, good)
		kill(t, first.PID)
		s.want("refusing", "killed")
		r.wantNFS("the look still hangs", nfs3StatusIO)
	})
	t.Run("survives SIGKILL", func(t *testing.T) {
		path, h, release := hang(t)
		r := fakeRig(t, true)
		s := supervise(t, r, "fake", shortEnv+"=ready grace check", fakeEnv+"=blocked", hangEnv+"="+path)
		daemon := s.want("serving", "")
		s.signal(syscall.SIGHUP)
		<-h.asked
		s.want("ending", "restart")
		if st := s.want("unanswered", "SIGKILL"); st.PID != daemon.PID {
			t.Fatalf("%+v, want the PID %d", st, daemon.PID)
		}
		s.logged("survives SIGKILL", 3)
		raw := string(get(t, s.log))
		if !strings.Contains(raw[strings.LastIndex(raw, "survives SIGKILL"):], strconv.Itoa(daemon.PID)) {
			t.Fatal("no PID in the reminder")
		}
		s.signal(syscall.SIGHUP)
		s.signal(syscall.SIGTERM)
		s.logged("stop refused", 1)
		select {
		case st := <-s.states:
			t.Fatalf("a second server beside the daemon? %+v", st)
		case <-time.After(500 * time.Millisecond):
		}
		dir, err := os.Open(r.file.Dir)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = dir.Close() }()
		if err := unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB); !errors.Is(err, unix.EWOULDBLOCK) {
			t.Fatal("the daemon's lock:", err)
		}
		release()
		s.want("refusing", "the daemon exited") // of SIGQUIT or SIGKILL, whichever came through
		r.wantNFS("gone at last", nfs3StatusIO)
	})
}

// TestSuperviseOtherRecords (review 2, N1): the daemon read another records directory
// than the one whose lock the supervisor knows, by another name or behind the same one.
// A stage there would be unknown here, so the daemon is ended.
func TestSuperviseOtherRecords(t *testing.T) {
	for _, what := range []string{"another name", "the same name"} {
		t.Run(what, func(t *testing.T) {
			r := etcdRig(t)
			dir, csi := r.file.Dir, get(t, r.c.NFSCSI)
			r.file.Dir = dir + ".next"
			if what == "another name" {
				r.file.Dir = dir + "-other"
			}
			r.save()
			r.init()
			if what == "another name" {
				put(t, r.c.NFSCSI+".next", get(t, r.c.NFSCSI))
			}
			r.file.Dir = dir
			put(t, r.c.NFSCSI, csi)
			s := supervise(t, r, "daemon", fakeEnv+"=elsewhere")
			s.want("refusing", "another records directory")
			r.wantNFS(what, nfs3StatusIO)
			s.signal(syscall.SIGTERM) // a stage there may have a mount
			s.logged("stop refused", 1)
			s.runs()
			put(t, r.c.NFSCSI, csi)
			if what == "the same name" {
				if err := errors.Join(os.Rename(dir, dir+"-was"), os.Rename(dir+".old", dir)); err != nil {
					t.Fatal(err)
				}
			}
			s.signal(syscall.SIGHUP)
			s.want("serving", "")
			s.signal(syscall.SIGTERM)
			if err := s.ends(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestSuperviseDamageKeepsDaemon (review 2, N2): damage outside the configuration that
// would refuse the next start is seen before the healthy daemon is stopped.
func TestSuperviseDamageKeepsDaemon(t *testing.T) {
	r := etcdRig(t)
	s := supervise(t, r, "daemon")
	first := s.want("serving", "")
	r.stage()
	g := r.guest()
	node, volume := filepath.Join(r.c.ControlDir, "node.json"), filepath.Join(r.c.VolumeDir, "volume.json")
	records := filepath.Join(r.file.Dir, "records", "records")
	good := get(t, records)
	move := func(from, to string) func() error { return func() error { return os.Rename(from, to) } }
	mode := func(name string, m os.FileMode) func() error { return func() error { return os.Chmod(name, m) } }
	write := func(raw []byte) func() error { return func() error { put(t, records, raw); return nil } }
	for i, x := range []struct {
		what         string
		damage, mend func() error
	}{
		{"no node.json", move(node, node+".away"), move(node+".away", node)},
		{"volume.json with mode 0644", mode(volume, 0o644), mode(volume, 0o600)},
		{"torn records", write(good[:len(good)/2]), write(good)},
		{"records open to others", mode(filepath.Dir(records), 0o755), mode(filepath.Dir(records), 0o700)},
		{"volume_dir renamed", move(r.c.VolumeDir, r.c.VolumeDir+".away"), move(r.c.VolumeDir+".away", r.c.VolumeDir)},
	} {
		if err := x.damage(); err != nil {
			t.Fatal(x.what, err)
		}
		s.signal(syscall.SIGHUP)
		s.logged("goes on serving", i+1)
		g.want(x.what, 0)
		if err := x.mend(); err != nil {
			t.Fatal(x.what, err)
		}
	}
	s.signal(syscall.SIGHUP)
	s.want("ending", "restart") // the first change of state since
	if again := s.want("serving", ""); again.PID == first.PID {
		t.Fatal("not restarted")
	}
	g.want("all repaired", 0)
}

// TestSuperviseSignals (review 2, N5): a flood of other signals while nobody looks loses
// no SIGTERM and no SIGHUP, and SIGPIPE is never delivered.
func TestSuperviseSignals(t *testing.T) {
	sigs, stop := superviseSignals()
	defer stop()
	send := func(sig syscall.Signal) {
		if err := syscall.Kill(os.Getpid(), sig); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond) // or the kernel makes one of many
	}
	for range 40 {
		send(syscall.SIGUSR2)
		send(syscall.SIGPIPE)
	}
	send(syscall.SIGHUP)
	send(syscall.SIGTERM)
	for got := map[os.Signal]bool{}; !got[syscall.SIGHUP] || !got[syscall.SIGTERM]; {
		select {
		case sig := <-sigs:
			if sig == syscall.SIGPIPE {
				t.Fatal("SIGPIPE delivered")
			}
			got[sig] = true
		case <-time.After(5 * time.Second):
			t.Fatal("lost; got only", got)
		}
	}
}

// TestSuperviseRefusedIsNotClean (review 2, N7): a supervisor that refused without a
// usable nfs_csi file could not say so in the stop file. The next one does it.
func TestSuperviseRefusedIsNotClean(t *testing.T) {
	r := fakeRig(t, true)
	clean := func() {
		t.Helper()
		if got := readStop(r.file.Dir); got != csihostapi.StopClean {
			t.Fatal("stop file:", got)
		}
	}
	clean()
	put(t, r.c.NFSCSI, []byte("{y"))
	s := supervise(t, r, "fake")
	s.want("refusing", "nfs_csi")
	s.signal(syscall.SIGKILL)
	_ = s.ends()
	r.save()
	clean()
	s = supervise(t, r, "fake")
	s.want("serving", "")
	if got := readStop(r.file.Dir); got != csihostapi.StopKilled {
		t.Error("after a blind supervisor the next daemon is told:", got)
	}
	kill(t, s.cmd.Process.Pid)
	_ = s.ends()

	// The directory is found again, but the daemon still cannot start.
	r = fakeRig(t, true)
	put(t, r.c.NFSCSI, []byte("{y"))
	s = supervise(t, r, "fake")
	s.want("refusing", "nfs_csi")
	r.save()
	put(t, socketPath(r.c), nil) // not a socket, so it stays and refuses a start
	s.signal(syscall.SIGHUP)
	s.logged("keeps refusing", 1)
	if got := readStop(r.file.Dir); got != csihostapi.StopKilled {
		t.Error("the directory is usable, and the stop file says:", got)
	}
}
