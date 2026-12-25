package normalnode

import (
	"runtime"
	"strings"
	"testing"
	"time"
)

// goroutineMark knows the goroutines of one moment. What it counts later are those
// that were started since and still live. The count of the whole process is no proof
// here: some 200 goroutines of earlier tests wait beside a test, and one of them may
// end just then (202 -> 202 -> 201 around a node that started one and ended it, full
// suite of 2026-12-25).
type goroutineMark map[string]bool

func markGoroutines() goroutineMark {
	m := goroutineMark{}
	for id := range goroutines() {
		m[id] = true
	}
	return m
}

// goroutines returns the stack of every goroutine by its number.
func goroutines() map[string]string {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	all := map[string]string{}
	for _, stack := range strings.Split(string(buf), "\n\n") {
		id, _, _ := strings.Cut(strings.TrimPrefix(stack, "goroutine "), " ")
		all[id] = stack
	}
	return all
}

func (m goroutineMark) since() []string {
	var out []string
	for id, stack := range goroutines() {
		if !m[id] {
			out = append(out, stack)
		}
	}
	return out
}

// settled counts those started since the mark, once two readings 2 ms apart agree.
func (m goroutineMark) settled() int {
	n := len(m.since())
	for range 50 {
		time.Sleep(2 * time.Millisecond)
		k := len(m.since())
		if k == n {
			break
		}
		n = k
	}
	return n
}

// want fails the test unless exactly n goroutines started since the mark live, and
// names those that do. An ending one gets 5 s.
func (m goroutineMark) want(t *testing.T, n int, when string) {
	t.Helper()
	live := m.since()
	for end := time.Now().Add(5 * time.Second); len(live) != n && time.Now().Before(end); live = m.since() {
		time.Sleep(2 * time.Millisecond)
	}
	if len(live) != n {
		t.Fatalf("%s: %d goroutines since the mark, want %d:\n%s", when, len(live), n, strings.Join(live, "\n\n"))
	}
}

// TestGoroutineMark: one that ends beside it changes nothing, one that stays counts.
func TestGoroutineMark(t *testing.T) {
	old, stop, ended := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() { <-old; close(ended) }()
	m := markGoroutines()
	m.want(t, 0, "nothing started")
	go func() { <-stop }()
	close(old)
	<-ended
	m.want(t, 1, "one started, an older one ended")
	if n := m.settled(); n != 1 {
		t.Fatalf("settled: %d", n)
	}
	close(stop)
	m.want(t, 0, "both ended")
}
