package sequencer_test

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The R10 first cut is off by default: no command, and so neither the
// single-node daemon zq3 tests nor its tools, links the sequencer (shared
// stream allocator, read server), the origin package or the all-origin
// fsservice adapter (R10 part 2). Only an explicit later wiring change can
// turn them on.
func TestR10FirstCutIsNotLinkedIntoAnyCommand(t *testing.T) {
	gomod, err := exec.Command("go", "env", "GOMOD").Output()
	if err != nil {
		t.Skipf("go toolchain unavailable: %v", err)
	}
	cmd := exec.Command("go", "list", "-deps", "./cmd/...")
	cmd.Dir = filepath.Dir(strings.TrimSpace(string(gomod)))
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	for _, dep := range strings.Fields(string(out)) {
		if strings.HasSuffix(dep, "/internal/replication/sequencer") || strings.HasSuffix(dep, "/internal/replication/origin") || strings.HasSuffix(dep, "/internal/replication/allorigin") {
			t.Fatalf("a command links %s: the R10 first cut is no longer off by default", dep)
		}
	}
}
