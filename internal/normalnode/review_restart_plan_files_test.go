package normalnode

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

func reviewPlanPass(t *testing.T, sent *int) (*recovery.Machine, string) {
	t.Helper()
	a := restartAuthority()
	n := proofNode(t, a)
	_, c := orderedDiscovery(t, a, n)
	old, known, err := n.PreviousLaunch(t.Context())
	if err != nil || !known {
		t.Fatalf("previous launch %v %v", known, err)
	}
	c.Sequencer = submissionCheck(func(recovery.Submission) { *sent++ })
	self := n.Identity()
	next := record.Launch{Node: self.Node, Incarnation: self.Incarnation}
	m, err := n.restartMachine(t.Context(), c, a, old, next)
	if err != nil {
		t.Fatal(err)
	}
	if st, err := m.Run(t.Context()); !errors.Is(err, errCheckedSubmission) || st.Phase != recovery.Reconciling || *sent != 1 {
		t.Fatalf("first pass %+v %v submissions %d", st, err, *sent)
	}
	return m, n.formation.control
}

func TestReviewPlanRetryRechecksAllFiles(t *testing.T) {
	for _, prefix := range []string{"restart-proof-", "restart-excluding-", "restart-reconciling-"} {
		t.Run(prefix, func(t *testing.T) {
			sent := 0
			m, root := reviewPlanPass(t, &sent)
			files, err := filepath.Glob(filepath.Join(root, prefix+"*"))
			if err != nil || len(files) != 1 {
				t.Fatalf("files %v %v", files, err)
			}
			b, err := os.ReadFile(files[0])
			if err != nil || len(b) == 0 {
				t.Fatalf("read %d bytes %v", len(b), err)
			}
			b[len(b)/2] ^= 1
			if err := os.WriteFile(files[0], b, 0600); err != nil {
				t.Fatal(err)
			}
			st, err := m.Step(t.Context())
			if err == nil || sent != 1 || st.Phase != recovery.Reconciling || st.Readiness().ServingReady {
				t.Fatalf("retry %+v %v submissions %d", st, err, sent)
			}
			if got, err := os.ReadFile(files[0]); err != nil || !bytes.Equal(b, got) {
				t.Fatalf("did not preserve differing file %v", err)
			}
		})
	}
}
