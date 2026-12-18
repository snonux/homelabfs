package storagecrash

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// progressSteps are the states a kill inside apply's progress publication
// (apply.publish: image create, write+sync, APPLIED.tmp create, write+sync,
// rename) leaves in a retained progress root (task g65). The last two steps
// (APPLIED renamed, directory synced) are apply.after_rename and
// apply.applied_durable, delegated: only SuspendRestart publishes.
var progressSteps = []string{"image-empty", "image-written", "applied-tmp-empty", "applied-tmp-written"}

// plantProgress puts the leftover of one progress publication step of the
// previous workspace (id) into the progress root of the workspace at ws.
func plantProgress(ws, step string, id fsapi.UUID) error {
	dir := filepath.Join(ws, "progress")
	image := fmt.Sprintf("image-%s-%020d.json", id.String(), 0)
	tmp := fmt.Sprintf("APPLIED.tmp-%s-%020d", id.String(), 0)
	written := bytes.Repeat([]byte{0x5a}, 242)
	switch step {
	case "image-empty":
		return os.WriteFile(filepath.Join(dir, image), nil, 0o600)
	case "image-written":
		return os.WriteFile(filepath.Join(dir, image), []byte("{\"leftover image of a killed publication\"}\n"), 0o600)
	case "applied-tmp-empty":
		return os.WriteFile(filepath.Join(dir, tmp), nil, 0o600)
	case "applied-tmp-written":
		return os.WriteFile(filepath.Join(dir, tmp), written, 0o600)
	case "applied-garbage":
		// Not a crash state (APPLIED only appears by renaming a synced
		// temp): the negative control of TestProgressPlantReachesOpen.
		return os.WriteFile(filepath.Join(dir, "APPLIED"), written, 0o600)
	}
	return fmt.Errorf("unknown progress step %q", step)
}

// TestProgressPlantReachesOpen is the negative control of the progress
// leftovers: the same plant with a damaged APPLIED (no crash leaves one) must
// refuse the reopen, so the leftover cases do reach the open's progress root.
func TestProgressPlantReachesOpen(t *testing.T) {
	r := runCase(t, crashCase{Hook: failpoint.ApplyAfterApply, Nth: 3, Arm: armLive, Seed: 1, Ops: 60, Progress: "applied-garbage"}, false)
	// The replay checks APPLIED before it formats the data root, so the
	// refusal comes before the index reset point.
	if r.outcome != outFailed || r.err == nil || !strings.Contains(r.err.Error(), "not reached at start: INVALID") {
		t.Fatalf("damaged APPLIED: outcome %q (%v), want a refused reopen", r.outcome, r.err)
	}
	t.Logf("damaged APPLIED refused: %v", r.err)
}
