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
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"golang.org/x/sys/unix"
)

// The supervisor and the daemons of these tests are processes of their own, so
// that they can be killed. HFS_SUPERVISE_ROLE selects what this binary is.
const (
	roleEnv   = "HFS_SUPERVISE_ROLE"  // supervise, daemon or fake
	childEnv  = "HFS_SUPERVISE_CHILD" // the supervisor's child: daemon or fake
	configEnv = "HFS_SUPERVISE_CONFIG"
	fakeEnv   = "HFS_SUPERVISE_FAKE" // what a fake daemon does wrong
	shortEnv  = "HFS_SUPERVISE_SHORT"
)

func TestSuperviseHelper(t *testing.T) {
	role, config := os.Getenv(roleEnv), os.Getenv(configEnv)
	if role == "" {
		t.Skip("subprocess fixture only")
	}
	withTestLoopback(t)
	csihostapi.AdmitLoopbackForTest(true)
	superviseRetry = 50 * time.Millisecond
	if os.Getenv(shortEnv) != "" {
		superviseReadyTimeout, superviseGrace = time.Second, 500*time.Millisecond
	}
	superviseChild = func(string) (*exec.Cmd, error) {
		cmd := exec.Command(os.Args[0], "-test.run=^TestSuperviseHelper$")
		cmd.Env = append(os.Environ(), roleEnv+"="+os.Getenv(childEnv))
		return cmd, nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM) // as main does
	defer stop()
	command := map[string]string{"supervise": "nfs-supervise", "daemon": "nfs-serve"}[role]
	if role == "fake" {
		os.Exit(fakeDaemon(config, os.Getenv(fakeEnv)))
	}
	if err := Run(ctx, []string{command, "--config", config, "--disposable-validation"}, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "homelabfs:", err)
		os.Exit(1)
	}
	os.Exit(0)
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
	if how == "mute" { // hangs before it listens, and dies only of SIGKILL
		signal.Ignore(syscall.SIGTERM, syscall.SIGQUIT)
		_ = os.WriteFile(filepath.Join(f.Dir, "fake-pid"), []byte(strconv.Itoa(os.Getpid())), 0o600)
		time.Sleep(time.Minute)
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
	raw, _ := json.Marshal(csiReady{nfsReady{Listen: listen, Client: c.NFSClient, VolumeID: c.VolumeID}, "127.0.0.2:1"})
	fmt.Println(string(raw))
	if how == "stuck" { // stops serving, but does not end
		signal.Ignore(syscall.SIGQUIT)
		<-terminated
		_ = l.Close()
		time.Sleep(time.Minute)
	}
	<-terminated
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
				t.Cleanup(func() { _ = syscall.Kill(st.PID, syscall.SIGKILL) })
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

// want waits for the state and returns it; another state fails the test.
func (s *supervised) want(state, reason string) superviseState {
	s.t.Helper()
	select {
	case st := <-s.states:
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

// daemonGone kills the daemon that the admin socket's process is.
func daemonGone(t *testing.T, r *csiRig) {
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
	s.want("waiting", "another daemon")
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
	for how, reason := range map[string]string{"mute": "not ready", "wrong": "another export"} {
		t.Run(how, func(t *testing.T) {
			r := fakeRig(t, true)
			s := supervise(t, r, "fake", fakeEnv+"="+how, shortEnv+"=1")
			s.want("refusing", reason)
			r.wantNFS(how, nfs3StatusIO)
		})
	}
	t.Run("stuck", func(t *testing.T) {
		r := fakeRig(t, true)
		s := supervise(t, r, "fake", fakeEnv+"=stuck", shortEnv+"=1")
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

	if err := os.WriteFile(filepath.Join(r.file.Dir, "records", "records"), []byte("torn"), 0o600); err != nil {
		t.Fatal(err)
	}
	s = supervise(t, r, "fake")
	s.want("serving", "")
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

// TestSuperviseNeedsCSI: without nfs_csi or its directory the command does nothing.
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
	if err := run(r.config, "--disposable-validation"); err == nil || !strings.Contains(err.Error(), "nfs-csi-init") {
		t.Fatal(err)
	}
	for _, extra := range [][]string{nil, {"--disposable-validation", "--refuse-all"}, {"--disposable-validation", "--self-client"}} {
		if err := run(r.config, extra...); err == nil {
			t.Fatal("accepted", extra)
		}
	}
	if _, err := os.Lstat(r.file.Dir); !os.IsNotExist(err) {
		t.Fatal("made the directory:", err)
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
