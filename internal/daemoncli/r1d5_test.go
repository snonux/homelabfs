package daemoncli

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/replication/origin"
)

// Tests of the 1d5 review (REVIEW-1d5.md). Those of A without B (finding F1)
// record what happens today and only log it: WithoutB, IdleTrace, OnlyCWrites,
// Gap and GapThenB. Turn them into requirements when F1 is cured.

// C writes while A has no session with B, which happens at every idle timeout
// of A-B. Nothing is wrong with C or its session.
func TestR1d5WithoutB(t *testing.T) {
	e := newEvidenceCluster(t, 0)
	e.write()
	e.patience = 2 * time.Second
	hit := 0
	for i := range 10 {
		b := e.sessionOf(0, 1)
		e.cut(0, 1)
		err := e.link(0, 2, fmt.Sprint("w", i), "x")
		if err == nil {
			e.next(0, 1, b)
			e.await("READY", e.allReady)
			continue
		}
		hit++
		e.await("READY", e.allReady)
		time.Sleep(200 * time.Millisecond)
		again := e.link(0, 2, "again", "x")
		t.Logf("try %d: %v", i, strings.SplitN(err.Error(), "\n", 2)[0])
		t.Logf("all READY again, the next write of C: %v", again)
		if !errors.Is(again, origin.ErrBlocked) {
			t.Fatal("not gated")
		}
		break
	}
	t.Log("hit", hit)
	if err := e.link(0, 1, "b-goes-on", "x"); err != nil {
		t.Log("B:", err)
	}
}

// The author's idle case for C with a trace of the sessions around each write.
func TestR1d5IdleTrace(t *testing.T) {
	e := newEvidenceCluster(t, 0, shortIdle)
	e.patience = time.Second
	session := e.sessionOf(2, 0)
	for i := range 6 {
		e.next(2, 0, session)
		session = e.sessionOf(2, 0)
		ab, start := e.sessionOf(0, 1), time.Now()
		stop, done := make(chan bool), make(chan string)
		go func() {
			var s strings.Builder
			fmt.Fprintf(&s, "A-B up at the start: %v", ab.Valid())
			b, c := ab, session
			for {
				select {
				case <-stop:
					done <- s.String()
					return
				case <-time.After(200 * time.Microsecond):
				}
				if n := e.sessionOf(0, 1); n != b {
					fmt.Fprintf(&s, "; A-B up=%v at %v", n.Valid(), time.Since(start).Round(100*time.Microsecond))
					b = n
				}
				if n := e.sessionOf(2, 0); n != c {
					fmt.Fprintf(&s, "; C-A up=%v at %v", n.Valid(), time.Since(start).Round(100*time.Microsecond))
					c = n
				}
			}
		}()
		err := e.link(0, 2, fmt.Sprint("n", i), "x")
		took := time.Since(start)
		close(stop)
		t.Logf("write %d ok=%v after %v: %s", i, err == nil, took.Round(100*time.Microsecond), <-done)
		if err != nil {
			return
		}
	}
}

// Only C writes, steadily, so its own session never idles; that of A and B does.
func TestR1d5OnlyCWrites(t *testing.T) {
	e := newEvidenceCluster(t, 0, shortIdle)
	e.patience = 2 * time.Second
	start := time.Now()
	for i := range 19 {
		if err := e.link(0, 2, fmt.Sprint("n", i), "x"); err != nil {
			e.await("READY", e.allReady)
			t.Logf("write %d, after %v: %v", i+1, time.Since(start).Round(time.Millisecond), strings.SplitN(err.Error(), "context", 2)[0])
			t.Logf("later: %v", e.link(0, 2, "later", "x"))
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Log("19 written")
}

// The control: as many writes on sessions that nobody ends.
func TestR1d5NoCuts(t *testing.T) {
	e := newEvidenceCluster(t, 0)
	e.patience = 3 * time.Second
	for i := range 30 {
		if err := e.link(0, 1+i%2, fmt.Sprint("n", i), "x"); err != nil {
			t.Logf("write %d of daemon %d: %v", i+1, 1+i%2, err)
			return
		}
	}
	t.Log("30 written")
}

// Nothing is lost or doubled over many ended sessions while B and C write.
func TestR1d5ManyCuts(t *testing.T) {
	e := newEvidenceCluster(t, 0)
	n := 0
	for i := range 9 { // A's view holds about 21 writes
		for m := 1; m <= 2; m++ {
			at := time.Now().UTC()
			if err := e.link(0, m, fmt.Sprintf("n%d-%d", m, i), "x"); err != nil {
				for k := range 3 {
					l := strings.Split(strings.TrimSpace(e.logs[k].String()), "\n")
					t.Logf("daemon %d:\n%s", k, strings.Join(l[max(0, len(l)-8):], "\n"))
				}
				t.Fatalf("round %d, daemon %d at %v: %v", i, m, at, err)
			}
			n++
			s := e.sessionOf(m, 0)
			if i%2 == 0 {
				e.cut(m, 0)
			} else {
				e.cut(0, m)
			}
			e.next(m, 0, s)
			e.await("READY", e.allReady)
		}
	}
	t.Log("written", n)
}
