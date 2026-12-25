package daemoncli

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/sockpath"
)

// longControl is a configuration whose control directory, made by node-init,
// is so long that socket has exactly n bytes.
func longControl(t *testing.T, socket string, n int) (Config, string) {
	t.Helper()
	base := shortBase(t)
	fill := n - len(base) - 1 - 1 - len(socket)
	if fill < 1 || fill > 200 {
		t.Fatalf("%s leaves %d bytes for the directory's name", base, fill)
	}
	control := filepath.Join(base, strings.Repeat("c", fill))
	node, err := initNode(t.Context(), control)
	if err != nil {
		t.Fatal(err)
	}
	volume, err := freshID()
	if err != nil {
		t.Fatal(err)
	}
	c := Config{FormatVersion: 1, NodeID: node.NodeID, VolumeID: volume.String(), ControlDir: control, VolumeDir: filepath.Join(base, "volume"), Mountpoint: filepath.Join(base, "mount")}
	if err := os.Mkdir(c.Mountpoint, 0o700); err != nil {
		t.Fatal(err)
	}
	return c, filepath.Join(base, "config.json")
}

// bindable fails unless the kernel takes path as a socket's name.
func bindable(t *testing.T, path string) {
	t.Helper()
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("a path of %d bytes that the configuration admits does not bind: %v", len(path), err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
}

// A control directory whose admin socket has exactly the system's limit loads,
// and the kernel binds that path: no configuration that works is refused.
func TestSocketPathAtTheLimitLoads(t *testing.T) {
	admin := "admin-" + strings.Repeat("1", 36) + ".sock"
	c, name := longControl(t, admin, sockpath.Max)
	writeAllOrigin(t, name, c)
	loaded, err := loadConfig(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	if got := socketPath(loaded); len(got) != sockpath.Max {
		t.Fatalf("the admin socket path has %d bytes, the test wants %d", len(got), sockpath.Max)
	}
	bindable(t, socketPath(loaded))
}

// One byte more is refused by every loader and by volume-init before it makes
// anything, with the key, the length and the limit.
func TestSocketPathOverTheLimitIsRefusedBeforeAnythingIsMade(t *testing.T) {
	admin := "admin-" + strings.Repeat("1", 36) + ".sock"
	c, name := longControl(t, admin, sockpath.Max+1)
	writeAllOrigin(t, name, c)
	want := []string{"control_dir", "too long", fmt.Sprintf(" %d bytes", sockpath.Max+1), fmt.Sprintf("limit on this system is %d", sockpath.Max),
		fmt.Sprintf("at most %d bytes", len(c.ControlDir)-1)}
	for mode := 0; mode <= 3; mode++ {
		_, err := loadConfigMode(t.Context(), name, mode)
		for _, part := range want {
			if err == nil || !strings.Contains(err.Error(), part) {
				t.Fatalf("mode %d: %v, want %q in it", mode, err, part)
			}
		}
	}
	before, err := os.ReadDir(c.ControlDir)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	for _, command := range []string{"volume-init", "nfs-serve", "serve --self-client", "mount --self-client", "status", "nfs-status", "inspect", "metrics --textfile /nowhere", "health"} {
		args := strings.Fields(command)
		args = append(args, "--config", name)
		if !slices.Contains([]string{"metrics", "health", "status", "nfs-status", "inspect"}, args[0]) {
			args = append(args, "--disposable-validation")
		}
		err := Run(t.Context(), args, &out, &out)
		if err == nil || !strings.Contains(err.Error(), "control_dir") || strings.Contains(err.Error(), "invalid argument") {
			t.Fatalf("%s: %v, want the refusal of control_dir", command, err)
		}
	}
	after, err := os.ReadDir(c.ControlDir)
	if err != nil || len(after) != len(before) {
		t.Fatalf("the control directory changed: %v, %v, was %v", after, err, before)
	}
	if _, err := os.Lstat(c.VolumeDir); !os.IsNotExist(err) {
		t.Fatalf("the volume directory was made: %v", err)
	}
}

// The socket that counts is the one that the configuration's daemon binds: with
// all_origin_admin the shorter replication-admin.sock, and none without it.
func TestSocketPathCountsTheSocketsOfTheConfiguration(t *testing.T) {
	set := func(admin bool) func(*Config) {
		return func(c *Config) {
			c.AllOrigin, c.AllOriginAuthority, c.AllOriginAdmin = true, filepath.Join(c.ControlDir, "authority"), admin
		}
	}
	for name, tc := range map[string]struct {
		socket string
		bytes  int
		set    func(*Config)
		ok     bool
	}{
		"replication-admin at the limit":   {serveAdminSocket, sockpath.Max, set(true), true},
		"replication-admin over the limit": {serveAdminSocket, sockpath.Max + 1, set(true), false},
		"all-origin without a socket":      {serveAdminSocket, sockpath.Max + 60, set(false), true},
		"default with that directory":      {serveAdminSocket, sockpath.Max, func(*Config) {}, false},
	} {
		t.Run(name, func(t *testing.T) {
			c, file := longControl(t, tc.socket, tc.bytes)
			tc.set(&c)
			writeAllOrigin(t, file, c)
			loaded, err := loadConfig(t.Context(), file)
			if (err == nil) != tc.ok || err != nil && !strings.Contains(err.Error(), "control_dir: the unix socket path") {
				t.Fatalf("%v, want accepted: %v", err, tc.ok)
			}
			if tc.ok && loaded.AllOriginAdmin {
				bindable(t, filepath.Join(loaded.ControlDir, serveAdminSocket))
			}
		})
	}
}

// configSockets names every socket that the daemon binds in control_dir: the
// names in this package's sources that end in .sock are these two.
func TestConfigSocketsNameEverySocketOfTheDaemon(t *testing.T) {
	c := Config{ControlDir: "/c", VolumeID: strings.Repeat("1", 36)}
	plain := configSockets(c)
	c.AllOrigin, c.AllOriginAdmin = true, true
	admin := configSockets(c)
	c.AllOriginAdmin = false
	if len(plain) != 1 || plain[0] != socketPath(c) || len(admin) != 1 || admin[0] != "/c/"+serveAdminSocket || configSockets(c) != nil {
		t.Fatalf("sockets: %v, %v, %v", plain, admin, configSockets(c))
	}
}
