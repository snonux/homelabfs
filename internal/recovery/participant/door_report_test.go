package participant

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func (c *fakeCarrier) report(what uint8) record.NormalControl {
	c.asks++
	q := record.ReportAsk{Ask: id(c.asks), Attempt: id(9), Promise: record.Hash{1}, To: c.Self, What: what}
	return record.NormalControl{Header: record.ControlHeader{Authority: record.Hash{1}, Closure: id(3), Sender: c.Peer, Receiver: c.Self, Session: c.Session}, Payload: q}
}

func (c *fakeCarrier) part(t testing.TB, q record.NormalControl) record.ReportPart {
	t.Helper()
	c.in <- q
	select {
	case back := <-c.out:
		a, err := record.CheckReport(q, back)
		if err != nil {
			t.Fatalf("%v: %+v", err, back)
		}
		if _, err := record.EncodeControl(back); err != nil {
			t.Fatalf("the codec does not take it: %v", err)
		}
		return a
	case err := <-c.ended:
		t.Fatalf("the session ended: %v", err)
	case <-time.After(patience):
		t.Fatal("no reply")
	}
	return record.ReportPart{}
}

func aPart() record.ReportPart {
	return record.ReportPart{State: record.ReportTold, Digest: record.Hash{7}, Total: 3, Bytes: []byte("abc")}
}

// Only the controller of the attempt gets a report, and hears why there is none. Nobody else makes this node work.
func TestWhoGetsAReport(t *testing.T) {
	bad := errors.New("denied")
	var barred error
	_, _, door := behindDoor(t, func() error { return barred })
	s, _ := sessionsOf(t, door)
	c := dialled(t, s, controller)
	if a := c.part(t, c.report(record.ReportSeal)); a.State != record.ReportNotSaid || a.Detail == "" {
		t.Fatalf("without a reporter: %+v", a)
	}
	worked := 0
	s, _ = sessionsOf(t, door)
	s.Reports(func(_ context.Context, q ReportRequest) record.ReportPart {
		worked++
		if q.From != controller || q.Closure != id(3) || q.Authority != (record.Hash{1}) {
			t.Errorf("asked as %+v", q)
		}
		return aPart()
	})
	c = dialled(t, s, controller)
	if a := c.part(t, c.report(record.ReportSeal)); a.State != record.ReportTold || string(a.Bytes) != "abc" || worked != 1 {
		t.Fatalf("%+v, %d", a, worked)
	}
	for _, other := range []record.Launch{{Node: id(0x77), Incarnation: id(0x66)}, {Node: controller.Node, Incarnation: id(0x66)}} {
		o := dialled(t, s, other)
		if a := o.part(t, o.report(record.ReportSeal)); a.State != record.ReportRefused && a.State != record.ReportBusy || a.Detail != "" {
			t.Errorf("%v is told %+v", other, a)
		}
	}
	barred = bad
	if a := c.part(t, c.report(record.ReportSeal)); a.State != record.ReportNotSaid || worked != 1 {
		t.Fatalf("in an emergency: %+v, %d", a, worked)
	}
}

// The asks of L1 to V1 make nobody work who is not the controller of the attempt, as those before them, and the status shows each by
// its step.
func TestWhoGetsAChoice(t *testing.T) {
	stranger := record.Launch{Node: id(0x77), Incarnation: id(0x66)}
	for what, step := range map[uint8]uint16{record.ReportSelect: codeL1, record.ReportRecover: codeM2, record.ReportView: codeM4, record.ReportManifest: codeI2, record.ReportStored: codeI3,
		record.ReportActivated: codeI5, record.ReportServe: codeV1} {
		for _, who := range []record.Launch{controller, stranger} {
			_, _, door := behindDoor(t, noEmergency)
			s, _ := sessionsOf(t, door)
			worked := 0
			s.Reports(func(context.Context, ReportRequest) record.ReportPart { worked++; return aPart() })
			c := dialled(t, s, who)
			m := c.report(what)
			q := m.Payload.(record.ReportAsk)
			q.Bytes, q.Total, q.Digest = []byte("x"), 1, record.Hash{7}
			m.Payload = q
			a := c.part(t, m)
			if who == controller && (a.State != record.ReportTold || worked != 1) || who == stranger && (a.State != record.ReportRefused || worked != 0) {
				t.Errorf("ask %d of %v: %+v, %d", what, who, a, worked)
			}
		}
		if got := stepOf(record.ReportAsk{What: what}); got != step {
			t.Errorf("ask %d is shown as step %d", what, got)
		}
	}
}

// A report that takes longer than an ask goes on without its asker. Until it is done no step and no second report runs
// beside it, and the end of the daemon waits for it.
func TestAReportOutlivesItsAsk(t *testing.T) {
	_, _, door := behindDoor(t, noEmergency)
	door.limit = 200 * time.Millisecond
	self := launch(nodeA, life1)
	begun, leave := make(chan bool, 1), make(chan bool)
	q := ReportRequest{From: controller, Ask: record.ReportAsk{Ask: id(1), Attempt: id(9), To: self, What: record.ReportSeal}}
	slow := func(ctx context.Context, _ ReportRequest) record.ReportPart {
		begun <- true
		select {
		case <-leave:
		case <-ctx.Done():
		}
		return aPart()
	}
	if a := door.Report(t.Context(), self, q, slow); a.State != record.ReportBusy || a.By != self || a.Ask != id(1) {
		t.Fatalf("%+v", a)
	}
	<-begun
	if a := door.Report(t.Context(), self, q, slow); a.State != record.ReportBusy || len(begun) != 0 {
		t.Fatalf("a second one beside it: %+v", a)
	}
	if _, err := askDoor(t, door, requestTo(t, StepGate, self)); !errors.Is(err, ErrBusy) {
		t.Fatalf("a step beside it: %v", err)
	}
	leave <- true
	for deadline := time.Now().Add(patience); ; time.Sleep(time.Millisecond) {
		if a := door.Report(t.Context(), self, q, func(context.Context, ReportRequest) record.ReportPart { return aPart() }); a.State == record.ReportTold {
			break
		} else if time.Now().After(deadline) {
			t.Fatalf("behind it: %+v", a)
		}
	}
	door.Report(t.Context(), self, q, slow)
	<-begun
	if err := door.End(); err != nil { // which its ctx heard
		t.Fatal(err)
	}
	if a := door.Report(t.Context(), self, q, slow); a.State != record.ReportBusy || len(begun) != 0 {
		t.Fatalf("behind the end: %+v", a)
	}
}

// A report at a disk that hangs is a step that hangs: nothing of the daemon may be closed.
func TestAReportThatHangsHoldsTheEnd(t *testing.T) {
	_, _, door := behindDoor(t, noEmergency)
	door.limit = 50 * time.Millisecond
	self, leave := launch(nodeA, life1), make(chan bool)
	defer close(leave)
	q := ReportRequest{From: controller, Ask: record.ReportAsk{Ask: id(1), Attempt: id(9), To: self, What: record.ReportSeal}}
	door.Report(t.Context(), self, q, func(context.Context, ReportRequest) record.ReportPart { <-leave; return aPart() })
	if err := door.End(); !errors.Is(err, ErrHangs) {
		t.Fatalf("%v", err)
	}
}

// A refused ask is in the log with its asker, as a refused step is, and a report that runs is among what the status shows.
// A controller that is told BUSY while its report runs fills no log.
func TestAReportIsNoticed(t *testing.T) {
	_, _, door := behindDoor(t, noEmergency)
	door.limit = 200 * time.Millisecond
	s, w := sessionsOf(t, door)
	leave := make(chan bool)
	s.Reports(func(context.Context, ReportRequest) record.ReportPart { <-leave; return aPart() })
	steps := door.Asked()
	stranger := record.Launch{Node: id(0x77), Incarnation: id(0x66)}
	o := dialled(t, s, stranger)
	if a := o.part(t, o.report(record.ReportStore)); a.State != record.ReportRefused {
		t.Fatalf("%+v", a)
	}
	if said := strings.Join(w.lines(), "\n"); !strings.Contains(said, "an ask is refused") || !strings.Contains(said, stranger.Node.String()) || !strings.Contains(said, "step=50") {
		t.Fatalf("the log has %q", said)
	}
	if got := door.Asked(); !reflect.DeepEqual(got, steps) {
		t.Fatalf("a stranger left a trace in the status: %+v", got)
	}
	before := strings.Join(w.lines(), "\n")
	c := dialled(t, s, controller)
	q := c.report(record.ReportSeal)
	for range 2 {
		if a := c.part(t, q); a.State != record.ReportBusy {
			t.Fatalf("%+v", a)
		}
	}
	attempt := q.Payload.(record.ReportAsk).Attempt
	if got, ok := door.Asked()[attempt]; !ok || got.Refused != nil || !got.Last.After(steps[attempt].Last) {
		t.Fatalf("while it runs the status has %+v, %t", got, ok)
	}
	if said := strings.Join(w.lines(), "\n"); said != before {
		t.Fatalf("BUSY is in the log: %q", strings.TrimPrefix(said, before))
	}
	leave <- true
}
