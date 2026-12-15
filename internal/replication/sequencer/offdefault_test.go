package sequencer_test

import (
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const module = "git.buetow.org/homelabfs/internal/"

// The R10 first cut and the R11 wiring are off by default. Since R11 the
// daemon links the sequencer and the normal-role authorizer, but only through
// internal/normalnode, and normalnode only through daemoncli, which builds
// the replication wiring solely when the off-by-default all_origin
// configuration key is set (daemoncli's TestDefaultDaemonBuildsNoReplication
// Service pins the default). No command links the origin package or the
// all-origin fsservice adapter (R10 part 2).
func TestR10FirstCutIsLinkedOnlyBehindOffByDefaultConfig(t *testing.T) {
	gomod, err := exec.Command("go", "env", "GOMOD").Output()
	if err != nil {
		t.Skipf("go toolchain unavailable: %v", err)
	}
	cmd := exec.Command("go", "list", "-deps", "-f", `{{.ImportPath}} {{join .Imports " "}}`, "./cmd/...")
	cmd.Dir = filepath.Dir(strings.TrimSpace(string(gomod)))
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	// allowed importers of each gated package among the commands' deps.
	allowed := map[string][]string{
		module + "replication/sequencer": {module + "normalnode"},
		module + "replication/authz":     {module + "normalnode"},
		module + "normalnode":            {module + "daemoncli"},
		module + "replication/origin":    nil,
		module + "replication/allorigin": nil,
	}
	linked := false
	for line := range strings.Lines(string(out)) {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if _, gated := allowed[fields[0]]; gated && allowed[fields[0]] == nil {
			t.Fatalf("a command links %s: it is no longer off by default", fields[0])
		}
		for _, dep := range fields[1:] {
			importers, gated := allowed[dep]
			if gated && !slices.Contains(importers, fields[0]) {
				t.Fatalf("%s imports %s outside the off-by-default wiring", fields[0], dep)
			}
			linked = linked || dep == module+"normalnode"
		}
	}
	if !linked {
		t.Fatal("no command links normalnode: update this test to the new truth")
	}
}
