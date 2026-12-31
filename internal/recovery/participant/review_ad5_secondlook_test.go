package participant

// The second look of the independent review of the long look (task ad5; docs/reviews/REVIEW-ad5-long-look.md).

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Work that fails right at the end of the time of its ask: each failure is heard once, by the one who asked for it, before the same work begins
// again, whoever else asks in between. For -race too.
func TestReviewSecondLookNoFailureIsLost(t *testing.T) {
	_, _, door := behindDoor(t, noEmergency)
	door.limit = 10 * time.Millisecond
	self := launch(nodeA, life1)
	var ran, heard atomic.Int32
	fails := func(context.Context, ReportRequest) record.ReportPart {
		if n := ran.Load(); n != heard.Load() {
			t.Errorf("work begins again, and %d of %d were heard", heard.Load(), n)
		}
		time.Sleep(9500*time.Microsecond + time.Duration(ran.Load()%10)*100*time.Microsecond)
		return record.ReportPart{State: record.ReportNotSaid, Detail: fmt.Sprint(ran.Add(1))}
	}
	q := ReportRequest{From: controller, Ask: record.ReportAsk{Attempt: id(9), To: self, What: record.ReportHolds}}
	stop := make(chan struct{})
	var others sync.WaitGroup
	o := q
	o.Ask.What = record.ReportSeal
	others.Go(func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(3 * time.Millisecond):
			}
			o.Ask.Ask = id(2)
			if a := door.Report(t.Context(), self, o, func(context.Context, ReportRequest) record.ReportPart { return aPart() }); a.State != record.ReportTold && a.State != record.ReportBusy {
				t.Errorf("another ask hears %+v", a)
			}
		}
	})
	behind := 0
	for end := time.Now().Add(patience); heard.Load() < 150 && time.Now().Before(end); {
		q.Ask.Ask = id(1)
		a := door.Report(t.Context(), self, q, fails)
		if a.State == record.ReportBusy {
			behind++
			continue
		}
		if want := fmt.Sprint(heard.Add(1)); a.State != record.ReportNotSaid || a.Detail != want {
			t.Fatalf("%+v, not %s", a, want)
		}
	}
	close(stop)
	others.Wait()
	t.Logf("%d failures, %d times BUSY", heard.Load(), behind)
	if heard.Load() < 20 || behind == 0 {
		t.Fatal("too few to say anything")
	}
}
