//go:build linux

package csidriver

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const module = "git.buetow.org/homelabfs/"

// goList runs go list for one system and returns its lines.
func goList(t *testing.T, system string, args ...string) []string {
	t.Helper()
	cmd := exec.Command("go", append([]string{"list"}, args...)...)
	cmd.Env = append(cmd.Environ(), "GOOS="+system, "CGO_ENABLED=0")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	return strings.Fields(string(out))
}

// Only homelabfs-csi (task sb5) links the driver and the mount library, so no
// other command can start them. The daemon does link the host's side, which
// nfs_csi turns on (task sa5, off by default).
func TestNoCommandLinksTheDriver(t *testing.T) {
	const own = module + "cmd/homelabfs-csi"
	for _, system := range []string{"linux", "freebsd"} {
		commands := goList(t, system, "../../cmd/...")
		if slices.Contains(commands, own) != (system == "linux") {
			t.Errorf("%s: commands %v", system, commands)
		}
		commands = slices.DeleteFunc(commands, func(c string) bool { return c == own })
		deps := goList(t, system, append([]string{"-deps"}, commands...)...)
		if len(deps) < 100 {
			t.Fatalf("only %d packages", len(deps))
		}
		for _, d := range deps {
			switch strings.TrimPrefix(d, module+"internal/") {
			case "csihost", "csihostapi", "csirecord":
				continue
			}
			for _, part := range []string{"/internal/csi", "/internal/nodemount", "container-storage-interface"} {
				if strings.Contains(d, part) {
					t.Errorf("%s: a command links %s", system, d)
				}
			}
		}
	}
	// The other way round: the driver's command has nothing of the daemon.
	for _, d := range goList(t, "linux", "-deps", own) {
		switch strings.TrimPrefix(d, module+"internal/") {
		case "csihost", "daemoncli", "nfsfront", "storage", "fsservice":
			t.Errorf("homelabfs-csi links %s", d)
		}
	}
}
