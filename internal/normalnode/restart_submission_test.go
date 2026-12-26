package normalnode

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/recovery"
)

type submissionCheck func(recovery.Submission)

var errCheckedSubmission = errors.New("stop at first submission")

func (f submissionCheck) Reconcile(_ context.Context, s recovery.Submission) (recovery.Sealed, error) {
	f(s)
	return recovery.Sealed{}, errCheckedSubmission
}

func TestRestartSubmissionRecorded(t *testing.T) {
	a := restartAuthority()
	n := proofNode(t, a)
	peer, c := orderedDiscovery(t, a, n)
	second := peer.streams[0]
	second.Journal = id(51)
	peer.streams = append(peer.streams, second)
	c.Sequencer = submissionCheck(func(s recovery.Submission) {
		if len(s.Reports) != 2 {
			t.Fatalf("got %d reports", len(s.Reports))
		}
		path := filepath.Join(n.formation.control, "restart-reconciling-v1-"+s.Attempt.String()+"-"+a.Closure.String()+".json")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]string
		if err := json.Unmarshal(data, &fields); err != nil {
			t.Fatal(err)
		}
		h := sha256.New()
		for _, r := range s.Reports {
			sum := sha256.Sum256(r.Raw)
			h.Write(sum[:])
		}
		if fields["phase"] != "RECONCILING" || fields["reports"] != "2" || fields["digest"] != hex.EncodeToString(h.Sum(nil)) ||
			fields["proof"] != hex.EncodeToString(s.Exclusion[:]) || fields["attempt"] != s.Attempt.String() || fields["previous"] != s.Old.Incarnation.String() || fields["successor"] != s.Successor.Incarnation.String() {
			t.Fatalf("unbound intent: %s", data)
		}
	})
	st, err := n.RunRestart(t.Context(), c)
	if !errors.Is(err, errCheckedSubmission) || st.Phase != recovery.Reconciling || st.Readiness().ServingReady {
		t.Fatalf("status %+v err %v", st, err)
	}
}
