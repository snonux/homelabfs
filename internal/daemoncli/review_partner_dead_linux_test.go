//go:build linux

package daemoncli

import (
	"encoding/binary"
	"sync"
	"testing"
	"time"
)

// C is cut off within a write, and stays away. The clients at A and B wait, but for one call of A's client in doubt, and reads at A have answers
// (docs/design/Lab-mount-without-C.md, "When everybody still waits").
func TestReviewPartnerCStaysAwayWithTheSlot(t *testing.T) {
	l := newPartnerLab(t, true)
	all := []*mountClient{l.mountAt(0, "a"), l.mountAt(1, "b"), l.mountAt(2, "c")}
	reader := l.mountAt(0, "reader")
	l.bindsTo(1)
	stop := make(chan struct{})
	var runs sync.WaitGroup
	goOn(&runs, stop, all...)
	defer func() { l.nets[2].off.Store(false); close(stop); runs.Wait() }()
	l.p.await("changes", more(3, all...))
	a := 0
	for try := 0; ; try++ {
		l.nets[2].off.Store(true)
		l.nets[2].now()
		time.Sleep(time.Second)
		a = all[0].count()
		b := all[1].count()
		time.Sleep(3 * time.Second)
		if all[0].count() == a && all[1].count() == b {
			break
		}
		if try == 8 {
			t.Skip("C never held the slot")
		}
		l.nets[2].off.Store(false)
		l.p.await("changes with C back", more(1, all...))
	}
	before := all[0].unknown
	answered := 0
	for range 12 {
		began := time.Now()
		_ = reader.rpc.conn.SetDeadline(time.Now().Add(65 * time.Second))
		body, err := reader.rpc.call(100003, 3, 1, opaque(nil, reader.root)) // GETATTR of the root
		took := time.Since(began).Round(time.Millisecond)
		if err != nil || len(body) < 4 || binary.BigEndian.Uint32(body) != 0 {
			t.Logf("a GETATTR at A, whose calls go to B: %v %x, after %v", err, body, took)
			answered = 0
			reader.hard = l.configs[0].AllOriginNFSLabListen
			reader.connects()
		} else {
			t.Logf("a GETATTR at A: answered after %v", took)
			answered++
		}
		time.Sleep(5 * time.Second)
	}
	all[0].mu.Lock()
	defer all[0].mu.Unlock()
	t.Logf("A's client: %d got IO, %d asked to wait", all[0].unknown-before, all[0].waits)
	if all[0].unknown > before+1 {
		t.Error("A's client is told IO again and again and not to wait")
	}
	if answered < 6 {
		t.Errorf("only the last %d reads at A had an answer", answered)
	}
}
