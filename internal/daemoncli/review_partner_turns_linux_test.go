//go:build linux

package daemoncli

import (
	"bytes"
	"runtime/pprof"
	"strings"
	"sync"
	"testing"
	"time"
)

// reviewBLeads loses A while four clients at B and one at C write, and starts the takeover. Behind it B leads.
func reviewBLeads(t *testing.T) (l *partnerLab, atB []*mountClient, atC *mountClient, stop chan struct{}, all *sync.WaitGroup) {
	t.Helper()
	l = newPartnerLab(t, true)
	for _, name := range []string{"b0", "b1", "b2", "b3"} {
		atB = append(atB, l.mountAt(1, name))
	}
	atC = l.mountAt(2, "c")
	stop, all = make(chan struct{}), &sync.WaitGroup{}
	goOn(all, stop, append([]*mountClient{atC}, atB...)...)
	l.p.await("changes", more(2, append([]*mountClient{atC}, atB...)...))
	l.stopOne(0)
	attempt := l.begins(2)
	l.approves(l.waitsForAPerson(), attempt)
	return l, atB, atC, stop, all
}

// No client of B is told anything but a true answer, IO or "ask again" while B becomes the leader (mountClient fails on any other status).
func TestReviewPartnerWhatClientsOfBHearWhenBLeads(t *testing.T) {
	l, atB, atC, stop, all := reviewBLeads(t)
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	if !t.Failed() {
		l.p.await("changes behind the takeover", more(2, append([]*mountClient{atC}, atB...)...))
	}
	close(stop)
	all.Wait()
	l.inDoubt(2, append([]*mountClient{atC}, atB...)...)
}

// The daemon of B is stopped in the moment in which its export turns.
func TestReviewPartnerStopWhileTheExportTurns(t *testing.T) {
	l, _, _, stop, _ := reviewBLeads(t)
	defer close(stop)
	for end := time.Now().Add(3 * time.Minute); !strings.Contains(l.logs[1].String(), "this node leads now"); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("B never leads")
		}
	}
	l.cancels[1]()
	select {
	case err := <-l.done[1]:
		if err != nil {
			t.Errorf("B stopped: %v", err)
		}
		l.done[1] = nil
	case <-time.After(45 * time.Second):
		var b bytes.Buffer
		_ = pprof.Lookup("goroutine").WriteTo(&b, 2)
		for _, g := range strings.Split(b.String(), "\n\n") {
			if strings.Contains(g, "labNFS") || strings.Contains(g, "replicationServe).run(") {
				t.Log(g)
			}
		}
		t.Fatal("the daemon of B does not stop")
	}
}
