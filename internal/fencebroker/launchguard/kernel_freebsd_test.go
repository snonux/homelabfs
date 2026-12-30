//go:build amd64 || arm64

package launchguard

import (
	"os/exec"
	"strings"
	"testing"
)

// The system's own tools show the same three values.
func TestTheKernelsWordIsThatOfTheTools(t *testing.T) {
	firmware, system, boot, err := readKernel()
	if err != nil {
		t.Fatal(err)
	}
	for got, tool := range map[string][]string{firmware: {"kenv", "-n", "smbios.system.uuid"}, system: {"sysctl", "-n", "kern.hostuuid"}, string(boot): {"sysctl", "-b", "kern.boot_id"}} {
		out, err := exec.CommandContext(t.Context(), tool[0], tool[1:]...).Output()
		if want := strings.TrimSuffix(string(out), "\n"); err != nil || tool[1] != "-b" && got != want || tool[1] == "-b" && got != string(out) {
			t.Errorf("%v: %x, here %x: %v", tool, out, got, err)
		}
	}
}
