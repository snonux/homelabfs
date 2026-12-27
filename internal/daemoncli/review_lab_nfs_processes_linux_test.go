package daemoncli

import (
	"strings"
	"testing"
	"time"
)

// Three real programs with their real time limits, and a client that is not
// started within half a minute.
func TestReviewLabNFSProcessesWaitForTheClient(t *testing.T) {
	p := startLabProcesses(t)
	p.form()
	for _, m := range []int{0, 2} {
		p.await("an export", func() bool { return strings.Contains(p.logs[m].String(), labReady) })
	}
	began := time.Now()
	for time.Since(began) < 45*time.Second {
		if strings.Contains(p.logs[2].String(), labOver) {
			t.Errorf("C says that the run is over %v after both exports were ready, before any client came; A says so: %v",
				time.Since(began).Round(time.Second), strings.Contains(p.logs[0].String(), labOver))
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	for m := range p.daemons {
		p.term(m)
	}
}
