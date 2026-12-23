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

// progressLeftover is the file one progress publication step of the
// workspace id leaves, and its content.
func progressLeftover(step string, id fsapi.UUID) (name string, content []byte, err error) {
	image := fmt.Sprintf("image-%s-%020d.json", id.String(), 0)
	tmp := fmt.Sprintf("APPLIED.tmp-%s-%020d", id.String(), 0)
	written := bytes.Repeat([]byte{0x5a}, 242)
	switch step {
	case "image-empty":
		return image, nil, nil
	case "image-written":
		return image, []byte("{\"leftover image of a killed publication\"}\n"), nil
	case "applied-tmp-empty":
		return tmp, nil, nil
	case "applied-tmp-written":
		return tmp, written, nil
	case "applied-garbage":
		// Not a crash state (APPLIED only appears by renaming a synced
		// temp): the negative control of TestProgressPlantReachesOpen.
		return "APPLIED", written, nil
	}
	return "", nil, fmt.Errorf("unknown progress step %q", step)
}

// plantProgress puts the leftover of one progress publication step of the
// workspace id into the progress root of the workspace at ws.
func plantProgress(ws, step string, id fsapi.UUID) error {
	name, content, err := progressLeftover(step, id)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(ws, "progress", name), content, 0o600)
}

// checkPlanted requires, after the open, the planted leftover in the
// progress root the open was given, byte for byte: the open had it before it
// and left it alone (task j65). Without it a plant that plants nothing
// passes every progress case.
func checkPlanted(ws, step string, id fsapi.UUID) error {
	name, want, err := progressLeftover(step, id)
	if err != nil {
		return err
	}
	got, err := os.ReadFile(filepath.Join(ws, "progress", name))
	if err != nil {
		return fmt.Errorf("progress leftover %s not in the reopened progress root: %w", step, err)
	}
	if !bytes.Equal(got, want) {
		return fmt.Errorf("progress leftover %s: %d bytes after the reopen, planted %d", step, len(got), len(want))
	}
	return nil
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
