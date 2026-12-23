package daemoncli

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/replication/origin"
)

// After C is gated: does B still write?
func TestR1d5GapThenB(t *testing.T) {
	for _, after := range []time.Duration{-1, 2 * time.Millisecond, 8 * time.Millisecond, 15 * time.Millisecond} {
		for range 3 {
			e := newEvidenceCluster(t, 0)
			e.patience = 700 * time.Millisecond
			ab := e.sessionOf(0, 1)
			done := make(chan bool)
			if after < 0 {
				e.cut(0, 1)
				close(done)
			} else {
				go func() { time.Sleep(after); e.cut(0, 1); close(done) }()
			}
			err := e.link(0, 2, "c", "x")
			<-done
			e.next(0, 1, ab)
			e.await("READY", e.allReady)
			e.patience = 3 * time.Second
			b := e.link(0, 1, "b", "x")
			t.Logf("cut at %v: C applied %v, then B applied %v", after, err == nil, b == nil)
		}
	}
}

// C writes while A loses its session with B: before the write (after < 0) or
// that long after its start. Each outcome is counted; an applied name must not
// be applied again, and a denied one must be free.
func TestR1d5Gap(t *testing.T) {
	for _, after := range []time.Duration{-1, 2 * time.Millisecond, 8 * time.Millisecond, 15 * time.Millisecond, 25 * time.Millisecond} {
		applied, denied, gated := 0, 0, 0
		for run := range 4 {
			e := newEvidenceCluster(t, 0)
			for i := range 4 {
				e.await("READY", e.allReady)
				e.patience = 700 * time.Millisecond
				ab := e.sessionOf(0, 1)
				done := make(chan bool)
				if after < 0 {
					e.cut(0, 1)
					close(done)
				} else {
					go func() { time.Sleep(after); e.cut(0, 1); close(done) }()
				}
				name := fmt.Sprintf("g%d-%d", run, i)
				err := e.link(0, 2, name, "x")
				<-done
				e.next(0, 1, ab)
				e.await("READY", e.allReady)
				e.patience = 20 * time.Second
				if err == nil {
					applied++
					continue
				}
				again := e.link(0, 2, name, "x")
				if errors.Is(again, origin.ErrBlocked) {
					gated++
					break
				}
				if again != nil || !strings.Contains(err.Error(), "State:6") {
					t.Fatalf("first %v\nagain %v", err, again)
				}
				denied++
			}
		}
		t.Logf("PROTO=%q, A-B cut at %v: %d applied, %d denied and applied on the retry, %d gated for good", os.Getenv("PROTO"), after, applied, denied, gated)
	}
}
