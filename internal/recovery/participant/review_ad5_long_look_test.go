package participant

// Attacks of the independent review of the long look (task ad5; docs/reviews/REVIEW-ad5-long-look.md). The tests of the
// findings were turned round with their cures.

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// Finding 2 at the real door: what a work that lasts longer than its ask ends with goes to the next ask, once, and to the log. Then the node
// works again. Before the cure its asker heard BUSY for good.
func TestReviewLongLookFailureIsLost(t *testing.T) {
	_, _, door := behindDoor(t, noEmergency)
	_, log := sessionsOf(t, door)
	door.limit = 60 * time.Millisecond
	self := launch(nodeA, life1)
	var ran atomic.Int32
	fails := func(context.Context, ReportRequest) record.ReportPart {
		time.Sleep(90 * time.Millisecond)
		ran.Add(1)
		return record.ReportPart{State: record.ReportPerson, Detail: "a journal here is damaged"}
	}
	q := ReportRequest{From: controller, Ask: record.ReportAsk{Ask: id(1), Attempt: id(9), To: self, What: record.ReportHolds}}
	heard := int32(0)
	for end := time.Now().Add(patience); heard < 3; time.Sleep(10 * time.Millisecond) {
		q.Ask.Ask[15]++
		switch a := door.Report(t.Context(), self, q, fails); {
		case a.Ask != q.Ask.Ask:
			t.Fatalf("the answer to another ask: %+v", a)
		case a.State == record.ReportPerson && a.Detail == "a journal here is damaged":
			if heard++; heard != ran.Load() {
				t.Fatalf("heard %d times of %d", heard, ran.Load())
			}
		case a.State != record.ReportBusy || a.Detail == "":
			t.Fatalf("%+v", a)
		}
		if time.Now().After(end) {
			t.Fatal("too slow")
		}
	}
	if l := log.lines(); len(l) != 1 || !strings.Contains(l[0], "a journal here is damaged") {
		t.Fatalf("the log, once a minute: %q", l)
	}
}

// What failed is for the repeat of that ask alone. One that is heard in time is not kept, and neither is a success, which the node keeps
// itself.
func TestAFailureIsForItsRepeat(t *testing.T) {
	_, _, door := behindDoor(t, noEmergency)
	door.limit = 60 * time.Millisecond
	self := launch(nodeA, life1)
	hold := 90 * time.Millisecond
	says := record.ReportPart{State: record.ReportNotSaid, Detail: "too many frames"}
	work := func(context.Context, ReportRequest) record.ReportPart { time.Sleep(hold); return says }
	base := ReportRequest{From: controller, Ask: record.ReportAsk{Ask: id(1), Attempt: id(9), To: self, What: record.ReportSurvey, Digest: record.Hash{1}, Total: 1, Bytes: []byte("a")}}
	fresh := func(context.Context, ReportRequest) record.ReportPart { return aPart() }
	settled := func(q ReportRequest) {
		t.Helper()
		if a := door.Report(t.Context(), self, q, work); a.State != record.ReportBusy {
			t.Fatalf("%+v", a)
		}
		for end := time.Now().Add(patience); ; time.Sleep(time.Millisecond) {
			if leave, err := door.place.enter(transitionKey(q)); err == nil {
				leave()
				return
			}
			if time.Now().After(end) {
				t.Fatal("too slow")
			}
		}
	}
	for name, edit := range map[string]func(*ReportRequest){
		"another look":       func(q *ReportRequest) { q.Ask.Digest[0]++ },
		"another ask":        func(q *ReportRequest) { q.Ask.What = record.ReportSelect },
		"another promise":    func(q *ReportRequest) { q.Ask.Promise[0]++ },
		"another authority":  func(q *ReportRequest) { q.Authority[0]++ },
		"another controller": func(q *ReportRequest) { q.From.Incarnation = id(0x66) },
	} {
		settled(base)
		other := base
		edit(&other)
		if _, ok := door.failedBefore(other); ok {
			t.Errorf("%s: it hears of the failure", name)
		}
		if a := door.Report(t.Context(), self, base, fresh); a.State != says.State || a.Detail != says.Detail {
			t.Errorf("%s: the repeat hears %+v", name, a)
		}
		if a := door.Report(t.Context(), self, base, fresh); a.State != record.ReportTold {
			t.Errorf("%s: the one behind it hears %+v", name, a)
		}
	}
	settled(base)
	late := base
	late.Ask.Attempt = id(10)
	if _, ok := door.failedBefore(late); ok || door.unheard != nil {
		t.Error("it outlives its attempt")
	}
	hold = 0
	if a := door.Report(t.Context(), self, base, work); a.State != says.State || door.unheard != nil {
		t.Errorf("one that was heard is kept: %+v", a)
	}
	hold, says = 90*time.Millisecond, aPart()
	if settled(base); door.unheard != nil {
		t.Error("a success is kept here")
	}
}

func transitionKey(q ReportRequest) transition.Key {
	return transition.Key{Attempt: q.Ask.Attempt, Code: stepOf(q.Ask), Instance: q.Ask.To.Node}
}

// Finding 6: BUSY is also the answer of a node that cannot read whose the attempt is, of one that installs, and of one that ends. Each says
// which it is, in words that fit the status.
func TestReviewLongLookBusyIsMore(t *testing.T) {
	_, _, door := behindDoor(t, noEmergency)
	self := launch(nodeA, life1)
	q := ReportRequest{From: controller, Ask: record.ReportAsk{Ask: id(1), Attempt: id(9), To: self, What: record.ReportHolds}}
	nobody := func(context.Context, ReportRequest) record.ReportPart {
		t.Error("it works")
		return aPart()
	}
	busy := func(what, want string) {
		t.Helper()
		if a := door.Report(t.Context(), self, q, nobody); a.State != record.ReportBusy || !strings.Contains(a.Detail, want) || len(a.Detail) > 128-len("node  is busy: ")-36 {
			t.Errorf("%s: %+v", what, a)
		}
	}
	done, err := door.Shut(record.Hash{1})
	if err != nil {
		t.Fatal(err)
	}
	door.Report(t.Context(), self, q, nobody) // so that the controller is known
	busy("beside an install", "installs an authority")
	done(false)
	leave, err := door.place.enter(transitionKey(q))
	if err != nil {
		t.Fatal(err)
	}
	busy("beside a step", "another ask or step")
	leave()
	door.askers.etcd.(*reservedAll).err = coord.ErrUnavailable
	clear(door.askers.known) // as in a node that was started again
	busy("while etcd is away", "etcd")
	if err := door.End(); err != nil {
		t.Fatal(err)
	}
	busy("behind the end", "daemon ends")
}
