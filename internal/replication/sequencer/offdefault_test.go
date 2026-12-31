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
// daemon links the sequencer, the normal-role authorizer and (since task
// x25, which constructs the Machine and the origin in normalnode) the origin
// state machine, but only through internal/normalnode, and normalnode only
// through daemoncli, which builds the replication wiring solely when the
// off-by-default all_origin configuration key is set (daemoncli's
// TestDefaultDaemonBuildsNoReplicationService and normalnode's
// TestDefaultStartBuildsNoRoleState pin the default). The all-origin
// fsservice adapter (R10 part 2) is linked the same way since task 9d5:
// normalnode builds one only for the client path, which needs the key
// all_origin_client_io (daemoncli's TestClientIOKeyAbsentChangesNothing).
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
		module + "replication/sequencer": {module + "normalnode", module + "replication/allorigin"},
		module + "replication/authz":     {module + "normalnode"},
		module + "normalnode":            {module + "daemoncli", module + "nativesuite", module + "recovery/rollback/olddir", module + "recovery/diskfill"},
		module + "replication/origin":    {module + "normalnode", module + "replication/allorigin"},
		module + "replication/allorigin": {module + "normalnode"},
		// Two offline commands read the files of a stopped node with it (rollback-state, disk-fill). They build no node, and only daemoncli has them.
		module + "recovery/rollback/olddir": {module + "daemoncli"},
		module + "recovery/diskfill":        {module + "daemoncli"},
		// The test tool of the native suite writes journals with normalnode; no daemon links it.
		module + "nativesuite": {strings.TrimSuffix(module, "internal/") + "cmd/hfs-native"},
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
