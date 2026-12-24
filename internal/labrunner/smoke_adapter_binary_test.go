package labrunner

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The built adapter, started as the driver starts it, fails every step of a valid
// plan with a terminal receipt: nothing is sent and nothing passes.
func TestBuiltAdapterRefusesEveryStep(t *testing.T) {
	p, _, _ := liveFixture(t)
	path := filepath.Join(t.TempDir(), "adapter")
	if out, err := exec.Command("go", "build", "-o", path, "../../cmd/hfs-smoke-adapter").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := range p.Artifacts {
		if p.Artifacts[i].ID == p.Live.Adapter {
			p.Artifacts[i].Path, p.Artifacts[i].SHA256 = path, fmt.Sprintf("%x", sha256.Sum256(raw))
		}
	}
	// An agent that must not be used: the file is no socket.
	t.Setenv("SSH_AUTH_SOCK", path)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, s := range p.Steps {
		// Not smokeRequest: it wants the checkpoint that an earlier step left.
		parts := strings.Split(s.Contract, ":")
		req := SmokeRequest{Protocol: smokeProtocol, PlanHash: mustHash(p), Plan: p, Step: s, Operation: parts[1], Volume: parts[2]}
		want := "is not built"
		if contains([]string{"preflight", "create", "L01", "L10"}, req.Operation) {
			want = "not proven" // the fixture has no authorization, and there is no agent
		}
		r, err := (ProcessSmokeAdapter{}).Invoke(ctx, req)
		if err != nil || !r.Terminal || r.Success || r.Protocol != req.Protocol || r.PlanHash != req.PlanHash || r.Step != s.ID || r.Volume != req.Volume || !strings.Contains(r.Message, want) {
			t.Errorf("%s: %+v, %v", s.ID, r, err)
		}
	}
	cmd := exec.CommandContext(ctx, path)
	cmd.Stdin = strings.NewReader("{}")
	if out, err := cmd.Output(); err == nil || len(out) != 0 {
		t.Errorf("an invalid request got %q, %v", out, err)
	}
}
