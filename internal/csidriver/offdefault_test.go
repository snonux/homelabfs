//go:build linux

package csidriver

import (
	"os/exec"
	"strings"
	"testing"
)

// No command links the driver or its libraries, so nothing can start it and the
// storage daemon is the same program as before. Its packaging changes this test
// for its own command only.
func TestNoCommandLinksTheDriver(t *testing.T) {
	for _, system := range []string{"linux", "freebsd"} {
		cmd := exec.Command("go", "list", "-deps", "../../cmd/...")
		cmd.Env = append(cmd.Environ(), "GOOS="+system, "CGO_ENABLED=0")
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("go list: %v", err)
		}
		deps := strings.Fields(string(out))
		if len(deps) < 100 {
			t.Fatalf("only %d packages", len(deps))
		}
		for _, d := range deps {
			for _, part := range []string{"/internal/csi", "/internal/nodemount", "container-storage-interface"} {
				if strings.Contains(d, part) {
					t.Errorf("%s: a command links %s", system, d)
				}
			}
		}
	}
}
