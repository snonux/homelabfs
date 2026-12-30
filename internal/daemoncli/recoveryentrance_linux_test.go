package daemoncli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/admin/emergencyadmin"
)

// asUser runs f on a thread of its own with another user and group. The thread ends with it.
func asUser(t *testing.T, uid, gid int, f func()) {
	t.Helper()
	done := make(chan error)
	go func() {
		runtime.LockOSThread() // and never unlocked
		for _, call := range [][4]uintptr{{unix.SYS_SETGROUPS, 0, 0, 0}, {unix.SYS_SETRESGID, uintptr(gid), uintptr(gid), uintptr(gid)}, {unix.SYS_SETRESUID, uintptr(uid), uintptr(uid), uintptr(uid)}} {
			if _, _, e := unix.RawSyscall(call[0], call[1], call[2], call[3]); e != 0 {
				done <- e
				return
			}
		}
		f()
		done <- nil
	}()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

const recoveryGID = 40010

// recoveryDir makes the entrance's directory where every user can get to it.
func recoveryDir(t *testing.T) string {
	t.Helper()
	top, err := os.MkdirTemp("/tmp", "hfr-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(top) })
	dir := filepath.Join(top, "e")
	if err := errors.Join(os.Chmod(top, 0o755), os.Mkdir(dir, 0o750), os.Chmod(dir, 0o750)); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() == 0 {
		if err := os.Chown(dir, -1, recoveryGID); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestRecoveryDirKey(t *testing.T) {
	policy := writePolicy(t, ew1Policy(), 0o600)
	for name, v := range map[string]struct {
		set  func(*Config)
		want string
	}{
		"without a policy":     {func(c *Config) { c.AllOriginAdmin, c.AllOriginAdminRecoveryDir = true, "/e" }, "requires all_origin_admin_policy"},
		"relative":             {func(c *Config) { c.AllOriginAdminRecoveryDir = "e" }, "must be clean, absolute"},
		"in control_dir":       {func(c *Config) { c.AllOriginAdminRecoveryDir = filepath.Join(c.ControlDir, "e") }, "overlaps control_dir"},
		"above control_dir":    {func(c *Config) { c.AllOriginAdminRecoveryDir = filepath.Dir(c.ControlDir) }, "overlaps"},
		"too long":             {func(c *Config) { c.AllOriginAdminRecoveryDir = "/" + strings.Repeat("e", 100) }, "too long"},
		"nothing wrong at all": {func(c *Config) { c.AllOriginAdminRecoveryDir = "/e" }, ""},
	} {
		s := newServeCluster(t)
		c := s.configs[0]
		if name != "without a policy" {
			c.AllOriginAdmin, c.AllOriginAdminPolicy = true, policy
		}
		v.set(&c)
		writeAllOrigin(t, configName(c), c)
		_, err := loadConfig(t.Context(), configName(c))
		if (err == nil) != (v.want == "") || err != nil && !strings.Contains(err.Error(), v.want) {
			t.Errorf("%s: %v, want %q", name, err, v.want)
		}
	}
}

// The recovery administrator reaches the emergency command of a real daemon with the shipped
// client, as a user of their own: the refusal is that of the missing registry and no more that of
// the socket, and the audit names the user. A user of the group whom nobody listed is in the
// security log.
func TestRecoveryCommand(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("other users need root")
	}
	const recovery, stranger = 40001, 40003
	p := ew1Policy()
	p.Read, p.Recovery = []uint32{0, recovery}, []uint32{recovery}
	s := newServeCluster(t)
	s.logs[0] = &syncBuffer{}
	dir := recoveryDir(t)
	policy := writePolicy(t, p, 0o600)
	opts := serveOptions{timeout: 5 * time.Second, tick: 20 * time.Millisecond, maxBackoff: 100 * time.Millisecond, etcdTimeout: time.Second}
	_, stop := runSolo(t, s, 0, opts, func(c *Config) {
		c.AllOriginAdmin, c.AllOriginEmergency, c.AllOriginSecurityLog = true, true, true
		c.AllOriginAdminPolicy, c.AllOriginAdminRecoveryDir = policy, dir
	})
	resume, err := emergencyadmin.EncodeEmergencyRequest(emergencyadmin.EmergencyRequest{Version: 1, Operation: emergencyadmin.OpEmergencyResume, Transition: ew1Realm})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(filepath.Dir(dir), "resume.json")
	if err := os.WriteFile(file, append(resume, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0o644); err != nil {
		t.Fatal(err)
	}
	ask := func(uid int, args ...string) (string, error) {
		var out bytes.Buffer
		var err error
		asUser(t, uid, recoveryGID, func() {
			err = runRecovery(t.Context(), append([]string{"--socket", filepath.Join(dir, admin.RecoverySocket), "--daemon-uid", "0"}, args...), &out, &out)
		})
		return out.String(), err
	}
	if out, err := ask(recovery, "--status"); err != nil || !strings.Contains(out, s.configs[0].NodeID) {
		t.Errorf("status: %q %v", out, err)
	}
	if out, err := ask(recovery, "--request", file); err == nil || err.Error() != errNoEmergencyRegistry.Error() {
		t.Errorf("resume: %q %v", out, err)
	}
	if out, err := ask(stranger, "--status"); err == nil || err.Error() != "permission denied" {
		t.Errorf("a stranger: %q %v", out, err)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	audit, err := os.ReadFile(filepath.Join(s.configs[0].ControlDir, serveAdminAudit))
	if err != nil || strings.Count(string(audit), "\n") != 1 || !strings.Contains(string(audit), `"uid":40001`) || !strings.Contains(string(audit), emergencyadmin.OpEmergencyResume) {
		t.Errorf("audit: %s %v", audit, err)
	}
	if said := s.logs[0].String(); !strings.Contains(said, "reason=admin-peer-refused") || !strings.Contains(said, "uid=40003") {
		t.Errorf("log: %s", said)
	}
	if left, err := os.ReadDir(dir); err != nil || len(left) != 1 || left[0].Name() != "replication-recovery.lock" {
		t.Errorf("left: %v %v", left, err)
	}
}

func TestRecoveryCommandArguments(t *testing.T) {
	bad := filepath.Join(t.TempDir(), "r.json")
	if err := os.WriteFile(bad, []byte(`{"version":1,"operation":"emergency-apply","plna":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for want, args := range map[string][]string{
		"requires --socket":  {"--daemon-uid", "0", "--status"},
		"--daemon-uid N":     {"--socket", "/s", "--status"},
		"exactly one":        {"--socket", "/s", "--daemon-uid", "0"},
		"r.json: ":           {"--socket", "/s", "--daemon-uid", "0", "--request", bad},
		"too long":           {"--socket", "/" + strings.Repeat("s", 200), "--daemon-uid", "0", "--status"},
		"clean and absolute": {"--socket", "s", "--daemon-uid", "0", "--status"},
	} {
		var out bytes.Buffer
		if err := Run(t.Context(), append([]string{"recovery"}, args...), &out, &out); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", want, err)
		}
	}
}
