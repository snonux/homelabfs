package daemoncli

import (
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"
)

// The review's test of task 9d5, slice 6c4 (REVIEW-9d5-6c.md, "6c4"). A daemon reads its
// keys only when it starts. So all_origin_retirement can only go missing over a restart,
// and then A refuses its authority for the data on its disk before the producer runs: no
// file changes, and log and status name the key (finding Y3). The nodes that have no such
// checkpoint say nothing of it, and with the key A does not either.
func TestR9d56c4KeyGoneAfterARestart(t *testing.T) {
	s := newCheckpointCluster(t)
	s.retirement(true)
	s.run(everyFourSlots())
	for n := range 6 {
		s.must(1+n%2, createCommand(s.root(1+n%2), fmt.Sprint("file ", n)))
	}
	s.await("a checkpoint", func() bool { o := s.checkpoints(0); return o.Published > 0 && o.Err == nil })
	s.stop()
	s.reboot(func(int, string) {})
	s.retirement(false)
	before := s.journalFiles(0)
	s.start(everyFourSlots())
	s.install(0, 1)
	s.refuses(0, "origin-v3", "closure-v3")
	s.refuses(1, "origin-v3")
	time.Sleep(200 * time.Millisecond) // ten looks of the producer
	if l := s.ledger(0); l == nil || l.State != "MISSING(all_origin_retirement)" {
		t.Errorf("the status of A: %+v", l)
	}
	for m, names := range []bool{true, false} {
		if strings.Contains(s.logs[m].String(), "all_origin_retirement is missing") != names {
			t.Errorf("daemon %d: the log names the key, not %v:\n%s", m, names, s.logs[m])
		}
	}
	s.stop()
	if !maps.Equal(before, s.journalFiles(0)) {
		t.Fatal("the restarted A changed its files")
	}
	s.retirement(true)
	s.start(everyFourSlots())
	s.refuses(0, "origin-v3", "closure-v3")
	if strings.Contains(s.logs[0].String(), "all_origin_retirement") {
		t.Errorf("A names a key that is set:\n%s", s.logs[0])
	}
}

// retirement sets or removes the key in every configuration.
func (s *catchUpCluster) retirement(on bool) {
	s.t.Helper()
	for m := range s.configs {
		s.configs[m].AllOriginRetirement = on
		writeAllOrigin(s.t, configName(s.configs[m]), s.configs[m])
	}
}
