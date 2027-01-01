package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// The users of these tests. The daemon is the process of the test.
const (
	recoveryUID  = 40001 // listed for read and recovery
	readerUID    = 40002 // listed for read
	strangerUID  = 40003 // in the group, not listed
	entranceGID  = 40010
	outsiderUID  = 40004 // listed for recovery, not in the group
	entranceHelp = "HFS_TEST_ENTRANCE"
)

func entrancePolicy() Policy {
	d := uint32(os.Geteuid())
	return Policy{Schema: PolicySchema, DaemonUID: d, Realm: "0b1e2d3c-4f5a-4b6c-8d7e-9f0a1b2c3d4e", Read: []uint32{d, recoveryUID, readerUID, outsiderUID}, Control: []uint32{d}, Recovery: []uint32{recoveryUID, outsiderUID}}
}

// entranceDirFor makes a directory below / that every user can reach.
func entranceDirFor(t *testing.T) string {
	t.Helper()
	top, err := os.MkdirTemp("/tmp", "hfe-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(top) })
	dir := filepath.Join(top, "e")
	if err := errors.Join(os.Chmod(top, 0o755), os.Mkdir(dir, 0o750), os.Chmod(dir, 0o750)); err != nil {
		t.Fatal(err)
	}
	return dir
}

type refusedUIDs struct {
	mu  sync.Mutex
	all []uint32
}

func (r *refusedUIDs) add(uid uint32) { r.mu.Lock(); r.all = append(r.all, uid); r.mu.Unlock() }

// withEntrance is a server with an entrance for the group of these tests.
func withEntrance(t *testing.T, c Config) (Config, string, *refusedUIDs) {
	t.Helper()
	dir, refused := entranceDirFor(t), &refusedUIDs{}
	if os.Geteuid() == 0 {
		if err := os.Chown(dir, -1, entranceGID); err != nil {
			t.Fatal(err)
		}
	}
	p := entrancePolicy()
	c.Authorize = p.Authorize()
	c.Recovery = &RecoveryEntrance{Dir: dir, Policy: p, Refused: refused.add}
	testServer(t, c)
	return c, filepath.Join(dir, RecoverySocket), refused
}

// TestEntranceHelper is the client process of another user.
func TestEntranceHelper(t *testing.T) {
	arg := os.Getenv(entranceHelp)
	if arg == "" {
		t.Skip("only as a helper")
	}
	path, frame, _ := strings.Cut(arg, "\x01")
	reply, err := CallRecovery(t.Context(), path, 0, []byte(frame))
	out, _ := json.Marshal([]string{string(reply), errorText(err)})
	_, _ = os.Stdout.Write(append([]byte("ANSWER "), append(out, '\n')...))
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// callAs sends frame as another user with the groups given, by a copy of this test program.
func callAs(t *testing.T, uid, gid uint32, path, frame string) (reply, failure string) {
	t.Helper()
	exe := filepath.Join(filepath.Dir(filepath.Dir(path)), "client")
	if _, err := os.Stat(exe); err != nil {
		self, err := os.ReadFile("/proc/self/exe")
		if err == nil {
			err = errors.Join(os.WriteFile(exe, self, 0o755), os.Chmod(exe, 0o755)) // whatever the umask
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestEntranceHelper$", "-test.v")
	cmd.Dir, cmd.Env = "/", []string{entranceHelp + "=" + path + "\x01" + frame}
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uid, Gid: gid}}
	out, err := cmd.CombinedOutput()
	_, line, ok := strings.Cut(string(out), "ANSWER ")
	var got []string
	if err != nil || !ok || json.NewDecoder(strings.NewReader(line)).Decode(&got) != nil || len(got) != 2 {
		t.Fatalf("the client of uid %d: %v\n%s", uid, err, out)
	}
	return got[0], got[1]
}

func needsRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("other users need root")
	}
	if _, err := os.Stat("/proc/self/exe"); err != nil {
		t.Skip("no /proc")
	}
}

// Real processes of other users: the group lets one knock, the policy decides, and the
// kernel's UID is what counts. The daemon's own socket stays closed to all of them.
func TestEntranceLevelsByKernelUser(t *testing.T) {
	needsRoot(t)
	c := testConfig(t)
	var mu sync.Mutex
	var events []Event
	c.Audit = func(_ context.Context, e Event) error {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, e)
		return nil
	}
	c.EnableTestHooks, c.ToggleFault = true, func(context.Context, string, bool) error { t.Error("a control ran"); return nil }
	c.Loss = func(_ context.Context, p Peer, r LossRequest) (LossReply, error) {
		level, _ := LossOperationLevel(r.Operation)
		if !entrancePolicy().Allows(p, level) {
			return LossReply{}, errors.New("loss denied")
		}
		return LossReply{}, errors.New("loss reached at the level of uid " + ApproverSubject(p.UID))
	}
	c, path, refused := withEntrance(t, c)
	status := `{"version":1,"operation":"status"}`
	fault := `{"version":1,"operation":"test-fault","fault":"x","enabled":true}`
	loss, err := EncodeLossRequest(LossRequest{Version: 1, Operation: OpAcceptLoss, Plan: []byte("{}"), Approval: []byte("{}")})
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []struct {
		name        string
		uid, gid    uint32
		frame, want string
	}{
		{"recovery reads", recoveryUID, entranceGID, status, ""},
		{"recovery recovers", recoveryUID, entranceGID, string(loss), "loss reached at the level of uid uid:40001"},
		{"recovery controls nothing", recoveryUID, entranceGID, fault, "control denied or unsupported"},
		{"an unknown name", recoveryUID, entranceGID, `{"version":1,"operation":"emergency-activate"}`, "control denied or unsupported"},
		{"a reader reads", readerUID, entranceGID, status, ""},
		{"a reader recovers nothing", readerUID, entranceGID, string(loss), "permission denied"},
		{"in the group only", strangerUID, entranceGID, status, "permission denied"},
		{"listed only", outsiderUID, 40011, status, "permission denied"}, // from the file system
	} {
		reply, failure := callAs(t, v.uid, v.gid, path, v.frame)
		if (v.want == "") != (failure == "") || !strings.Contains(failure, v.want) || v.want == "" && !strings.Contains(reply, `"node_id":"node"`) {
			t.Errorf("%s: %q, %q, want %q", v.name, reply, failure, v.want)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) != 2 || events[0].Peer.UID != recoveryUID || events[0].Outcome != "denied" || events[1].Outcome != "denied" {
		t.Errorf("audit: %+v", events)
	}
	refused.mu.Lock()
	defer refused.mu.Unlock()
	if !slices.Equal(refused.all, []uint32{readerUID, strangerUID}) {
		t.Errorf("refused: %v", refused.all)
	}
	if st, err := os.Stat(c.SocketPath); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("the daemon's socket: %v %v", st, err)
	}
}

// A user who is not listed holds no place of the daemon's owner and gets no parser.
func TestEntranceHasItsOwnPlaces(t *testing.T) {
	c, path, _ := withEntrance(t, testConfig(t))
	for range maxConnections + 4 { // the daemon's own user is listed for read: these are held
		conn, err := net.Dial("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
	}
	if r, err := call(t, c, Request{Operation: "status"}); err != nil || r.Status == nil {
		t.Fatalf("%+v %v", r, err)
	}
}

// Whatever is wrong with the directory or the policy ends the start, and leaves neither socket.
func TestEntranceRefusesTheStart(t *testing.T) {
	for name, edit := range map[string]func(t *testing.T, r *RecoveryEntrance){
		"open to all":     func(t *testing.T, r *RecoveryEntrance) { must(t, os.Chmod(r.Dir, 0o755)) },
		"group may write": func(t *testing.T, r *RecoveryEntrance) { must(t, os.Chmod(r.Dir, 0o770)) },
		"private":         func(t *testing.T, r *RecoveryEntrance) { must(t, os.Chmod(r.Dir, 0o700)) },
		"missing":         func(t *testing.T, r *RecoveryEntrance) { must(t, os.Remove(r.Dir)) },
		"relative":        func(_ *testing.T, r *RecoveryEntrance) { r.Dir = "e" },
		"a link": func(t *testing.T, r *RecoveryEntrance) {
			link := r.Dir + "-link"
			must(t, os.Symlink(r.Dir, link))
			r.Dir = link
		},
		"too long": func(_ *testing.T, r *RecoveryEntrance) { r.Dir += "/" + strings.Repeat("x", 120) },
		"an old socket": func(t *testing.T, r *RecoveryEntrance) {
			must(t, os.WriteFile(filepath.Join(r.Dir, RecoverySocket), nil, 0o600))
		},
		"nobody for recovery": func(_ *testing.T, r *RecoveryEntrance) { r.Policy.Recovery = nil },
		"an invalid policy":   func(_ *testing.T, r *RecoveryEntrance) { r.Policy.Recovery = []uint32{r.Policy.DaemonUID} },
	} {
		t.Run(name, func(t *testing.T) {
			c := testConfig(t)
			c.Recovery = &RecoveryEntrance{Dir: entranceDirFor(t), Policy: entrancePolicy()}
			edit(t, c.Recovery)
			if s, err := Listen(t.Context(), c); err == nil {
				_ = s.Close()
				t.Fatal("started")
			}
			if _, err := os.Lstat(c.SocketPath); !os.IsNotExist(err) {
				t.Fatalf("the daemon's socket stays: %v", err)
			}
			if st, err := os.Lstat(filepath.Join(c.Recovery.Dir, RecoverySocket)); err == nil && (name != "an old socket" || !st.Mode().IsRegular()) {
				t.Fatalf("a recovery socket stays: %v", st.Mode())
			}
		})
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// The client asks nobody but the daemon it was told, behind a directory that only that daemon's
// user can write. The end takes the socket away, but not one that somebody put in its place.
func TestEntranceClientAndEnd(t *testing.T) {
	c := testConfig(t)
	dir := entranceDirFor(t)
	path, me := filepath.Join(dir, RecoverySocket), uint32(os.Geteuid())
	c.Recovery = &RecoveryEntrance{Dir: dir, Policy: entrancePolicy()}
	s, err := Listen(t.Context(), c)
	must(t, err)
	status := []byte(`{"version":1,"operation":"status"}`)
	if reply, err := CallRecovery(t.Context(), path, me, status); err != nil || !strings.Contains(string(reply), `"node_id":"node"`) {
		t.Fatalf("%s %v", reply, err)
	}
	if _, err := CallRecovery(t.Context(), path, me+1, status); err == nil || !strings.Contains(err.Error(), "owned by the daemon's user") {
		t.Fatalf("another daemon user: %v", err)
	}
	if _, err := CallRecovery(t.Context(), path, me, []byte("{}\n{}")); err == nil {
		t.Fatal("two lines")
	}
	if _, err := CallRecovery(t.Context(), path, me, []byte("{}")); err == nil || errors.Is(err, ErrNoAnswer) {
		t.Fatalf("an answered refusal: %v", err)
	}
	must(t, os.Chmod(path, 0o666))
	if _, err := CallRecovery(t.Context(), path, me, status); err == nil {
		t.Fatal("a socket for everybody")
	}
	must(t, os.Chmod(path, 0o660))
	must(t, os.Chmod(dir, 0o770))
	if _, err := CallRecovery(t.Context(), path, me, status); err == nil {
		t.Fatal("a directory that the group writes")
	}
	must(t, os.Chmod(dir, 0o750))
	must(t, s.Close())
	if left, err := os.ReadDir(dir); err != nil || len(left) != 1 || left[0].Name() != recoveryLock {
		t.Fatalf("%v %v", left, err)
	}
	s, err = Listen(t.Context(), c)
	must(t, err)
	must(t, os.Remove(path))
	must(t, os.WriteFile(path, []byte("mine"), 0o600))
	if err := s.Close(); err == nil {
		t.Fatal("a replaced socket is no fault")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "mine" {
		t.Fatalf("%q %v", b, err)
	}
}

// Without an entrance nobody but the daemon's user reads, whatever the policy lists.
func TestNoEntranceNoReader(t *testing.T) {
	c := testConfig(t)
	c.Authorize = entrancePolicy().Authorize()
	s := testServer(t, c)
	if s.authorized(Peer{UID: recoveryUID}, Read) {
		t.Fatal("a reader without an entrance")
	}
	var st unix.Stat_t
	if err := unix.Lstat(filepath.Join(filepath.Dir(c.SocketPath), RecoverySocket), &st); err == nil {
		t.Fatal("a recovery socket")
	}
}

// What stands above the entrance belongs to root or the daemon's user, and nobody else writes
// there, but in a directory like /tmp.
func TestEntranceBelowTrustedDirectories(t *testing.T) {
	needsRoot(t)
	dir := entranceDirFor(t)
	top := filepath.Dir(dir)
	path := filepath.Join(dir, RecoverySocket)
	for _, v := range []struct {
		name  string
		uid   int
		mode  os.FileMode
		owner uint32
		ok    bool
	}{
		{"root's", 0, 0o755, 0, true},
		{"root's above another daemon", 0, 0o755, readerUID, true},
		{"the daemon's", readerUID, 0o755, readerUID, true},
		{"like /tmp", 0, 0o777 | os.ModeSticky, 0, true},
		{"of another user", strangerUID, 0o755, 0, false},
		{"for a group to write", 0, 0o775, 0, false},
		{"for all to write", 0, 0o757, 0, false},
	} {
		must(t, errors.Join(os.Chown(dir, int(v.owner), -1), os.Chown(top, v.uid, -1), os.Chmod(top, v.mode)))
		if _, err := entranceDir(path, v.owner); (err == nil) != v.ok {
			t.Errorf("%s: %v", v.name, err)
		}
	}
}

// Readers who keep every place they can get take none of those who may recover, and one more
// hears that nothing was done.
func TestEntranceKeepsPlacesForRecovery(t *testing.T) {
	needsRoot(t)
	_, path, _ := withEntrance(t, testConfig(t))
	status := []byte(`{"version":1,"operation":"status"}`)
	for range maxConnections / 2 { // the daemon's user is a reader here
		c, err := net.Dial("unix", path)
		must(t, err)
		defer func() { _ = c.Close() }()
	}
	if _, err := CallRecovery(t.Context(), path, 0, status); err == nil || errors.Is(err, ErrNoAnswer) || !strings.Contains(err.Error(), "busy") {
		t.Errorf("one more reader: %v", err)
	}
	if _, failure := callAs(t, recoveryUID, entranceGID, path, string(status)); failure != "" {
		t.Errorf("the recovery administrator: %s", failure)
	}
}
