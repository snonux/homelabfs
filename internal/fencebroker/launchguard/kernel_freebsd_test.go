//go:build amd64 || arm64

package launchguard

import (
	"os/exec"
	"strings"
	"testing"
)

// The system's own tools show the same three values, and ReadKernel makes its word of them.
func TestTheKernelsWordIsThatOfTheTools(t *testing.T) {
	firmware, system, boot, err := readKernel()
	if err != nil {
		t.Fatal(err)
	}
	shown := func(tool string, args ...string) string {
		out, err := exec.CommandContext(t.Context(), tool, args...).Output()
		if err != nil {
			t.Error(tool, args, err)
		}
		return string(out)
	}
	if want := strings.TrimSpace(shown("kenv", "-q", "smbios.system.uuid")); firmware != want {
		t.Errorf("firmware %q, want %q", firmware, want)
	}
	if want := strings.TrimSpace(shown("sysctl", "-n", "kern.hostuuid")); system != want {
		t.Errorf("system %q, want %q", system, want)
	}
	if want := shown("sysctl", "-b", "kern.boot_id"); string(boot) != want {
		t.Errorf("boot %x, want %x", boot, want)
	}
	k, err := ReadKernel()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("machine %x, boot %v", k.Host[:8], k.Boot)
}
