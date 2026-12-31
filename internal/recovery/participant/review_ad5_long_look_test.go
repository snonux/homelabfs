package participant

// Attacks of the independent review of the long look (task ad5; docs/reviews/REVIEW-ad5-long-look.md). A test that names a finding
// holds what the code does today, and the cure turns it round.

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Finding 2 at the real door: what a work that lasts longer than its ask ends with goes to nobody. A node that fails each time is "at
// work" for its asker for good, and neither the answer nor the status has the reason.
func TestReviewLongLookFailureIsLost(t *testing.T) {
	_, _, door := behindDoor(t, noEmergency)
	door.limit = 60 * time.Millisecond
	self := launch(nodeA, life1)
	var ran atomic.Int32
	fails := func(context.Context, ReportRequest) record.ReportPart {
		time.Sleep(90 * time.Millisecond)
		ran.Add(1)
		return record.ReportPart{State: record.ReportPerson, Detail: "a journal here is damaged"}
	}
	q := ReportRequest{From: controller, Ask: record.ReportAsk{Ask: id(1), Attempt: id(9), To: self, What: record.ReportHolds}}
	for end := time.Now().Add(patience); ran.Load() < 5; time.Sleep(10 * time.Millisecond) {
		if a := door.Report(t.Context(), self, q, fails); a.State != record.ReportBusy || a.Detail != "" {
			t.Fatalf("cured? %+v", a)
		}
		if time.Now().After(end) {
			t.Fatal("too slow")
		}
	}
	if got := door.Asked()[id(9)]; got.Refused != nil {
		t.Fatalf("cured? the status has %+v", got)
	}
}

// Finding 6: BUSY is also the answer of a node that cannot read whose the attempt is, and of one that ends. "Is at work", which the
// status of the controller says of each, is not so there.
func TestReviewLongLookBusyIsMore(t *testing.T) {
	_, _, door := behindDoor(t, noEmergency)
	self := launch(nodeA, life1)
	door.askers.etcd.(*reservedAll).err = coord.ErrUnavailable
	clear(door.askers.known) // as in a node that was started again
	q := ReportRequest{From: controller, Ask: record.ReportAsk{Ask: id(1), Attempt: id(9), To: self, What: record.ReportHolds}}
	nobody := func(context.Context, ReportRequest) record.ReportPart {
		t.Error("it works")
		return aPart()
	}
	if a := door.Report(t.Context(), self, q, nobody); a.State != record.ReportBusy || a.Detail != "" {
		t.Errorf("cured? while etcd is away: %+v", a)
	}
	if err := door.End(); err != nil {
		t.Fatal(err)
	}
	if a := door.Report(t.Context(), self, q, nobody); a.State != record.ReportBusy || a.Detail != "" {
		t.Errorf("cured? behind the end: %+v", a)
	}
}
