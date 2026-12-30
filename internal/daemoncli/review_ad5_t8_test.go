package daemoncli

// Independent review of T8a (docs/reviews/REVIEW-ad5-t8.md), finding F4: it fails until that is cured.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A node that sealed a report has takeover-report-v1 in its control directory. The plan of such a node, and each report
// that a cut end makes UNKNOWN, send the operator to journal-repair-tail, and that tells him to move the seal away.
func TestReviewT8TheRepairDoesNotKnowTheSealF4(t *testing.T) {
	s, stream := tornAlone(t)
	dir := filepath.Join(s.configs[1].ControlDir, "takeover-report-v1", uuidN(60).String())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, uuidN(61).String()+".seal"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := s.command(1, "journal-repair-tail", "--journal", stream.Journal.String())
	if said := out + errText(err); strings.Contains(said, "does not know the name") {
		t.Errorf("%s", said)
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
