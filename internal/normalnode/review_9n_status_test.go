package normalnode

import (
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/transport"
)

// Somebody asks for the status while a late sync ends. SlotWait takes no lock, so what it reads may not be what clear writes.
func TestReview9nTheStatusWhileALateSyncEnds(t *testing.T) {
	r := syncWorld9m(t, 9141)
	c := r.nodes[roleC].launch
	a := r.nodes[roleA].r
	stop := make(chan struct{})
	var asks sync.WaitGroup
	for range 2 {
		asks.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				if err := a.SlotWait(); err != nil && !strings.Contains(err.Error(), c.Node.String()) {
					t.Errorf("the status names nobody: %v", err)
					return
				}
			}
		})
	}
	for range 20 {
		r.net.lose.set(func(f transport.Frame) bool { return f.Source == c.Node && f.Kind == transport.Data })
		id := r.sync9m()
		now := time.Now()
		for n := range 2 {
			r.looks9m(now.Add(time.Duration(n) * slotHolderWait))
		}
		if a.SlotWait() == nil {
			t.Fatal("the late sync has no word")
		}
		r.net.lose.set(nil)
		cl := r.closure()
		if err := cl.serial.quiet(func() error { cl.endSync(c, id); return nil }); err != nil {
			t.Fatal(err)
		}
		if err := a.SlotWait(); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	asks.Wait()
	if out := answered(r, r.rename(1, "one", "two")); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
}
