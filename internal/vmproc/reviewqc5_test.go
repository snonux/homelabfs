package vmproc

import (
	"strings"
	"testing"
)

// TestReviewWatchWithoutATap shows a finding of REVIEW-qc5.md: the watch passes if no tap ever
// named the VM's PID, so it then says nothing about condition 5.
func TestReviewWatchWithoutATap(t *testing.T) {
	said, err := watched(t, false, func(m *machine, n *network) map[int]func() {
		n.links = strings.ReplaceAll(n.links, "\t"+oldPID+"\n", "")
		return map[int]func(){7: func() { m.end(6387) }}
	})
	if err != nil {
		t.Fatal("the gap is closed:", err, said)
	}
	if strings.Contains(said, ":6387") {
		t.Fatal(said)
	}
}
