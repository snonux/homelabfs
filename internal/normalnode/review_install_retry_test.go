package normalnode

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

func reviewInstallPass(t *testing.T) (*recovery.Machine, string) {
	t.Helper()
	a := restartAuthority()
	n := proofNode(t, a)
	_, c := orderedDiscovery(t, a, n)
	old, known, err := n.PreviousLaunch(t.Context())
	if err != nil || !known {
		t.Fatalf("previous launch %v %v", known, err)
	}
	c.Sequencer = planningPeer{a, func(recovery.Submission, []byte) {}}
	self := n.Identity()
	m, err := n.restartMachine(t.Context(), c, a, old, record.Launch{Node: self.Node, Incarnation: self.Incarnation})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		st, err := m.Run(t.Context())
		if st.Phase != recovery.Installing || st.Readiness().ServingReady || err == nil || !strings.Contains(err.Error(), "unsupported restart intent") {
			t.Fatalf("expected separate install refusal on identical plan: %+v %v", st, err)
		}
	}
	return m, n.formation.control
}

func TestReviewInstallRetryRejectsChangedBytes(t *testing.T) {
	for _, prefix := range []string{"restart-proof-", "restart-excluding-", "restart-reconciling-", "restart-install-plan-"} {
		t.Run(prefix, func(t *testing.T) {
			m, root := reviewInstallPass(t)
			files, err := filepath.Glob(filepath.Join(root, prefix+"*"))
			if err != nil || len(files) != 1 {
				t.Fatalf("files %v %v", files, err)
			}
			b, err := os.ReadFile(files[0])
			if err != nil || len(b) == 0 {
				t.Fatalf("evidence %v", err)
			}
			b[len(b)/2] ^= 1
			if err := os.WriteFile(files[0], b, 0600); err != nil {
				t.Fatal(err)
			}
			st, err := m.Step(t.Context())
			if st.Phase != recovery.Installing || st.Readiness().ServingReady || err == nil || !strings.Contains(err.Error(), "conflicting restart intent") {
				t.Fatalf("retry passed changed plan or prior evidence: %+v %v", st, err)
			}
			if got, err := os.ReadFile(files[0]); err != nil || !bytes.Equal(b, got) {
				t.Fatalf("changed file replaced: %v", err)
			}
		})
	}
}
