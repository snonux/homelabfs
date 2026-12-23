package daemoncli

import (
	"os"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Only C writes, one WRITE every 150 ms; B is up and idle. The transport ends a
// session that is silent for opts.timeout, here 2 s instead of 30 s.
func TestR9d5OnlyCWrites(t *testing.T) {
	tally := map[string]int{}
	for range r9Trials(t, 6) {
		s := newClientCluster(t)
		if os.Getenv("R9READINESS") != "" {
			for m := range s.configs {
				s.configs[m].AllOriginReadiness = true
				writeAllOrigin(t, configName(s.configs[m]), s.configs[m])
			}
		}
		opts := retentionServeOptions
		opts.timeout = 2 * time.Second
		s.run(opts)
		file := s.must(2, createCommand(s.root(2), "file")).Attr.Object
		began, code, n := time.Now(), "ok", 0
		for ; n < 58 && code == "ok"; n++ {
			time.Sleep(150 * time.Millisecond)
			code = s.r9Write(2, file, 5*time.Second)
		}
		time.Sleep(3 * time.Second) // time for every session to come back
		again := s.r9Write(2, file, 5*time.Second)
		if code != "ok" {
			t.Logf("write %d after %v: %s; 3 s later: %s; A: %v", n, time.Since(began).Round(time.Millisecond), code, again, s.serves[0].node.Carrier().LastError())
		}
		tally[code+", then "+again]++
		s.stop()
	}
	t.Logf("%v", tally)
}

// Every node is idle for a while, then C writes.
func TestR9d5AllIdleThenC(t *testing.T) {
	s := newClientCluster(t)
	opts := retentionServeOptions
	opts.timeout = 2 * time.Second
	s.run(opts)
	file := s.must(2, createCommand(s.root(2), "file")).Attr.Object
	time.Sleep(5 * time.Second)
	s.await("READY again", s.allReady)
	t.Logf("after an idle time: %s", s.r9Write(2, file, 5*time.Second))
	_, err := s.call(2, clientRoot, fsapi.Command{Operation: fsapi.Getattr, Object: file})
	t.Logf("a read: %v", err)
}
