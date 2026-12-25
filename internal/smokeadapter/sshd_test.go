package smokeadapter

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/labrunner"
	"git.buetow.org/homelabfs/internal/testport"
)

// requireOpenSSH, set to 1, turns the skip of TestRealSSHD into a failure. A skip
// says that nothing was tested against a real sshd; it is not a pass.
const requireOpenSSH = "HFS_REQUIRE_OPENSSH"

func missing(t *testing.T, what string) {
	t.Helper()
	text := "NOT TESTED against a real sshd: " + what
	if os.Getenv(requireOpenSSH) == "1" {
		t.Fatal(text)
	}
	t.Skip(text + " (a skip is not a pass; " + requireOpenSSH + "=1 makes it a failure)")
}

// sshd is a real server on loopback with its own keys, run by the test's user.
type sshd struct {
	dir, agent, known string
	port              int
	login             string
}

func startSSHD(t *testing.T) sshd {
	t.Helper()
	for _, path := range []string{sshProgram, "/usr/sbin/sshd", "/usr/bin/ssh-keygen", "/usr/bin/ssh-agent", "/usr/bin/ssh-add"} {
		if _, err := os.Stat(path); err != nil {
			missing(t, "no OpenSSH: "+err.Error())
		}
	}
	if os.Getuid() == 0 {
		missing(t, "it must run as an ordinary user, not as root")
	}
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "hfs-sshd-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	s := sshd{dir: dir, agent: filepath.Join(dir, "agent"), port: testport.Reserve(t), login: me.Username}
	for _, key := range []string{"host", "other", "login"} {
		s.must(t, "/usr/bin/ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "test", "-f", filepath.Join(dir, key))
	}
	s.known = s.read(t, "host.pub")
	config := fmt.Sprintf("Port %d\nListenAddress 127.0.0.1\nHostKey %s/host\nAuthorizedKeysFile %s/login.pub\nPidFile none\nStrictModes no\nUsePAM no\nPasswordAuthentication no\nKbdInteractiveAuthentication no\n", s.port, dir, dir)
	if err := os.WriteFile(filepath.Join(dir, "config"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	s.background(t, "/usr/bin/ssh-agent", "-D", "-a", s.agent)
	s.background(t, "/usr/sbin/sshd", "-D", "-e", "-f", filepath.Join(dir, "config"))
	s.wait(t, "the agent", func() bool { _, err := os.Stat(s.agent); return err == nil })
	s.wait(t, "sshd", func() bool {
		c, err := net.Dial("tcp", s.address())
		if err == nil {
			_ = c.Close()
		}
		return err == nil
	})
	return s
}

func (s sshd) address() string { return fmt.Sprintf("127.0.0.1:%d", s.port) }

func (s sshd) read(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(s.dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func (s sshd) must(t *testing.T, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Env = append(os.Environ(), "SSH_AUTH_SOCK="+s.agent)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", name, err, out)
	}
}

func (s sshd) background(t *testing.T, name string, args ...string) {
	t.Helper()
	var out bytes.Buffer
	cmd := exec.Command(name, args...)
	cmd.Stdout, cmd.Stderr, cmd.WaitDelay = &out, &out, time.Second
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if t.Failed() {
			t.Logf("%s: %s", name, out.String())
		}
	})
}

func (s sshd) wait(t *testing.T, what string, done func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !done(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("waited 10 s for %s", what)
		}
	}
}

// transport reaches the server at port, which must show the host key in known.
func (s sshd) transport(t *testing.T, port int, known string) *Transport {
	t.Helper()
	e := labrunner.SmokeSSH{Address: "127.0.0.1", Port: port, User: s.login, HostKeyAlias: "lab"}
	probe := `import json,sys
r = json.loads(sys.stdin.buffer.read())
print(json.dumps({"probe": "hfs-rocky-smoke-v2", "uncertain_children": [], "root": r["root_file_id"]}))`
	tr, err := open(sshProgram, s.agent, []byte("lab "+known), []byte(probe), map[Machine]labrunner.SmokeSSH{Guest: e, Host: e}, testRequest(t, "L02"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	tr.checked[Guest] = true // what a wrong login or key does also without the look
	return tr
}

// touch is a command that shows in the file name whether it ran.
func (s sshd) touch(name, before string) command {
	return command{name: name, line: fmt.Sprintf("sh -c '%s touch %s/%s'", before, s.dir, name), ends: []int{0}, effects: true}
}

func (s sshd) ran(name string) bool {
	_, err := os.Stat(filepath.Join(s.dir, name))
	return err == nil
}

// TestRealSSHD needs OpenSSH, no root and no fixed port. Run it by itself with
// HFS_REQUIRE_OPENSSH=1, so that it cannot be skipped.
func TestRealSSHD(t *testing.T) {
	s := startSSHD(t)
	t.Run("no key in the agent", func(t *testing.T) {
		_, err := s.transport(t, s.port, s.known).run(within(t, time.Minute), Guest, s.touch("nokey", ""), nil)
		wantUncertain(t, err, "Permission denied")
		if s.ran("nokey") {
			t.Error("the command ran")
		}
	})
	s.must(t, "/usr/bin/ssh-add", "-q", filepath.Join(s.dir, "login"))
	t.Run("another host key", func(t *testing.T) {
		_, err := s.transport(t, s.port, s.read(t, "other.pub")).run(within(t, time.Minute), Guest, s.touch("wrongkey", ""), nil)
		wantUncertain(t, err, "Host key verification failed")
		if s.ran("wrongkey") {
			t.Error("the command ran")
		}
		tr := s.transport(t, s.port, s.read(t, "other.pub"))
		wantUncertain(t, tr.CheckSystem(within(t, time.Minute), Guest), "Host key verification failed")
		_, err = tr.run(within(t, time.Minute), Guest, s.touch("wrongkey", ""), nil)
		wantRefused(t, err, "has not passed the look")
	})
	t.Run("system", func(t *testing.T) {
		tr := s.transport(t, s.port, s.known)
		same, other := Guest, Host
		if runtime.GOOS == "freebsd" {
			same, other = Host, Guest
		}
		if err := tr.CheckSystem(within(t, time.Minute), same); err != nil {
			t.Fatal(err)
		}
		wantRefused(t, tr.CheckSystem(within(t, time.Minute), other), "says that it is")
		if same == Guest {
			found, err := tr.guestMounts(within(t, time.Minute), labrunner.SmokeVolume{GuestMount: "/"})
			if err != nil || len(found) == 0 {
				t.Errorf("the mount table has no root: %v, %v", found, err)
			}
		}
	})
	t.Run("probe", func(t *testing.T) {
		if _, err := exec.LookPath("python3"); err != nil {
			missing(t, err.Error())
		}
		r, err := s.transport(t, s.port, s.known).RunProbe(within(t, time.Minute), 7)
		if err != nil || !strings.Contains(string(r.Stdout), `"root": 7`) {
			t.Fatalf("%s, %v", r.Stdout, err)
		}
	})
	t.Run("names", func(t *testing.T) {
		if runtime.GOOS != "linux" {
			t.Skip("the guest's script")
		}
		root := filepath.Join(s.dir, "root")
		if err := errors.Join(os.MkdirAll(root+"/step", 0o700), os.WriteFile(root+"/step/a b,c", []byte("xy"), 0o600)); err != nil {
			t.Fatal(err)
		}
		out, err := s.transport(t, s.port, s.known).script(within(t, time.Minute), Guest, script{name: "names", body: namesBody, args: []string{root}})
		if err != nil {
			t.Fatal(err)
		}
		list, err := readNames(out)
		slices.SortFunc(list, func(a, b name) int { return strings.Compare(a.Path, b.Path) })
		if err != nil || len(list) != 2 || list[0].Path != "step" || !list[0].Dir || list[1] != (name{"step/a b,c", false, 2}) {
			t.Errorf("%+v, %v", list, err)
		}
		_, err = s.transport(t, s.port, s.known).script(within(t, time.Minute), Guest, script{name: "names", body: namesBody, args: []string{root + "/none"}})
		wantRefused(t, err, "mounted root")
	})
	t.Run("the remote limit ends the command", func(t *testing.T) { s.outlastLimit(t) })
	t.Run("lost connection", func(t *testing.T) { s.loseConnection(t) })
}

// outlastLimit sends a command that takes longer than its remote time limit.
func (s sshd) outlastLimit(t *testing.T) {
	tr := s.transport(t, s.port, s.known)
	start := time.Now()
	_, err := tr.run(within(t, (reserveSeconds+2)*time.Second), Guest, s.touch("slow", "sleep 6;"), nil)
	wantUncertain(t, err, "status 124")
	if time.Since(start) > 6*time.Second {
		t.Error("it was not the remote limit")
	}
	time.Sleep(time.Until(start.Add(8 * time.Second)))
	if s.ran("slow") {
		t.Error("the command went on after its limit")
	}
}

// loseConnection cuts the connection while a command runs. The command goes on
// remotely, which is why its end is unknown and nothing may follow it.
func (s sshd) loseConnection(t *testing.T) {
	port, cut := s.proxy(t)
	tr := s.transport(t, port, s.known)
	c := s.touch("begun", "")
	c.line = fmt.Sprintf("sh -c 'touch %s/begun; sleep 2; touch %s/finished'", s.dir, s.dir)
	done := make(chan error, 1)
	ctx := within(t, time.Minute)
	go func() { _, err := tr.run(ctx, Guest, c, nil); done <- err }()
	s.wait(t, "the command", func() bool { return s.ran("begun") })
	cut()
	wantUncertain(t, <-done, "status 255")
	s.wait(t, "the end of the command that nobody hears of", func() bool { return s.ran("finished") })
	_, err := tr.run(ctx, Guest, s.touch("next", ""), nil)
	wantUncertain(t, err, "earlier command is unknown")
	if s.ran("next") {
		t.Error("a command followed one with an unknown end")
	}
}

// proxy forwards to the server until cut closes every connection.
func (s sshd) proxy(t *testing.T) (int, func()) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			in, err := l.Accept()
			if err != nil {
				return
			}
			out, err := net.Dial("tcp", s.address())
			if err != nil {
				_ = in.Close()
				continue
			}
			context.AfterFunc(ctx, func() { _, _ = in.Close(), out.Close() })
			wg.Go(func() { _, _ = io.Copy(in, out) })
			wg.Go(func() { _, _ = io.Copy(out, in) })
		}
	})
	cut := func() { cancel(); _ = l.Close() }
	t.Cleanup(func() { cut(); wg.Wait() })
	return l.Addr().(*net.TCPAddr).Port, cut
}
