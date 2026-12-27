package normalnode

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/vfs"
)

// After registration failed the machine remembers a successful INSTALLING
// intent. The next Step still has to verify the plan before another append.
func TestReviewReplicaPlanMachineRetry(t *testing.T) {
	_, p, n := publishedAttempt(t, 9961)
	m := p.machine(t, n)
	st, err := m.Run(t.Context())
	if !errors.Is(err, errFakeUnwired) || !p.installed || st.Phase != recovery.Installing || st.Readiness().ServingReady {
		t.Fatalf("wanted a failure at registration: %+v %v", st, err)
	}
	p.checkPlan(t, n.formation.control)
	name := filepath.Join(n.formation.control, "restart-install-plan-v1-"+p.proof.attempt.String()+"-"+p.proof.authority.Closure.String()+".json")
	if err := os.Rename(name, name+".saved"); err != nil {
		t.Fatal(err)
	}
	st, err = m.Step(t.Context())
	if !errors.Is(err, os.ErrNotExist) || st.Phase != recovery.Installing || st.Readiness().ServingReady {
		t.Fatalf("retry without the plan: %+v %v", st, err)
	}
	if _, err := os.Stat(name); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("retry replaced the plan: %v", err)
	}
}

// A changed digest has the same length and the file still has the right
// owner and mode. Putting back the exact bytes cannot revive a spent intent.
func TestReviewReplicaPlanChangedDigest(t *testing.T) {
	r, p, name := savedReplicaPlan(t)
	original, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	changed := bytes.Replace(original, []byte(`"seal_digest":"02`), []byte(`"seal_digest":"03`), 1)
	if bytes.Equal(changed, original) {
		t.Fatal("fixture lacks the expected seal digest")
	}
	if err := os.WriteFile(name, changed, 0600); err != nil {
		t.Fatal(err)
	}
	consume := func() error { return r.Intent(t.Context(), r.closure, recovery.Installing) }
	if err := consume(); err == nil || !strings.Contains(err.Error(), "conflicting restart intent") {
		t.Fatalf("consumed a different seal: %v", err)
	}
	if got, err := os.ReadFile(name); err != nil || !bytes.Equal(got, changed) {
		t.Fatalf("changed plan not preserved: %v", err)
	}
	if err := os.WriteFile(name, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := consume(); !errors.Is(err, ErrNotReady) {
		t.Fatalf("failed consumption left the intent pending: %v", err)
	}
	if err := r.save(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	other := p
	other.SealDigest[0]++
	if err := r.save(t.Context(), other); err == nil {
		t.Fatal("accepted a different plan on retry")
	}
	if err := consume(); !errors.Is(err, ErrNotReady) {
		t.Fatalf("failed save left the old intent pending: %v", err)
	}
}

// File sync and close must succeed before the parent sync. A parent
// failure requires another full read and file sync, even for the same bytes.
func TestReviewReplicaPlanReadbackSync(t *testing.T) {
	_, _, path := savedReplicaPlan(t)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	root, err := vfs.NewOS(t.Context(), filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	d := &reviewIntentDisk{FS: root}
	want := []string{"stat", "read", "read-sync", "read-close", "parent"}
	for _, bad := range []string{"read-sync", "read-close", "parent", ""} {
		d.bad, d.log = bad, nil
		err := syncIntent(t.Context(), d, filepath.Base(path), data)
		trace := want
		if bad == "read-sync" || bad == "read-close" {
			trace = want[:4]
		}
		if (err != nil) != (bad != "") || !slices.Equal(d.log, trace) {
			t.Fatalf("fault %q, got %v %v", bad, d.log, err)
		}
	}
}
