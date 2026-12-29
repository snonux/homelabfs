package participant

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

func TestAskerRefusals(t *testing.T) {
	for _, tt := range []struct {
		verdict uint8
		reason  uint16
		want    AskAction
	}{
		{record.StepNever, record.StepNeverConflict, AskQuarantined},
		{record.StepNever, record.StepNeverReserved, AskSuperseded},
		{record.StepNever, record.StepNeverRetired, AskNeedsOperator},
		{record.StepNever, 102, AskNeedsOperator},
		{record.StepNotYet, 102, AskNeedsOperator},
		{100, record.StepNeverReserved, AskNeedsOperator},
		{100, record.StepPersonRefused, AskNeedsOperator},
		{record.StepOtherLaunch, 0, AskExclude},
		{record.StepPerson, record.StepPersonEmergency, AskNeedsOperator},
		{record.StepPerson, record.StepPersonRefused, AskLeave},
	} {
		w := asking(t)
		w.etcd.edit = func(a *coord.Attempt) { a.Controller.Node = id(90) }
		w.onDial = func(p *askPeer) {
			if len(w.peers) > 1 {
				t.Fatalf("repeated %+v", tt)
			}
			p.Peer.Incarnation = id(life2)
			p.reply = func(q record.StepAsk) any {
				f := refusedAsk(q, tt.verdict, tt.reason)
				if f.Verdict == record.StepNever {
					f.Predecessor = q.Closes[0].Predecessor
				}
				return f
			}
		}
		n, err := w.run(t)
		if err != nil || n.Action != tt.want || n.Response.Answer != nil || n.Refusal == nil || w.log.kept.Revision != 0 {
			t.Fatal(tt, n, err)
		}
		if (len(w.log.notes) == 0) != (tt.want == AskLeave) {
			t.Fatal(tt, w.log.notes)
		}
	}
}

func TestAskerEndsOldSessionAndDiscardsLateReplies(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := asking(t)
		raw := answerTo(t, w.log.intent.Request)
		w.onDial = func(p *askPeer) {
			if len(w.peers) == 1 {
				p.sendErr = transport.ErrOldSession
			}
			if len(w.peers) == 6 {
				p.Peer.Incarnation = id(life2)
			}
			p.reply = func(q record.StepAsk) any {
				switch len(w.peers) {
				case 2:
					time.Sleep(w.config.Timeout + time.Second)
				case 3:
					return record.StepAnswer{Ask: w.peers[1].ask.Ask, Answer: raw}
				case 4:
					return refusedAsk(q, record.StepOtherLaunch, 0)
				case 5:
					p.header.Session = id(0x74)
				case 6: // a restarted peer hands on the C2 answer
				default:
					t.Fatal("unexpected session")
				}
				return record.StepAnswer{Ask: q.Ask, Answer: raw}
			}
		}
		n, err := w.run(t)
		if err != nil || n.Action != AskAnswered || len(w.peers) != 6 || len(w.log.notes) != 1 {
			t.Fatal(n.Action, len(w.peers), err)
		}
		for i, p := range w.peers {
			if p.closed != 1 {
				t.Fatal(i, p.closed)
			}
		}
		if n.Response.By.Incarnation != id(life2) {
			t.Fatal(n.Response.By)
		}
	})
}

// C18. Dialling can take time. A fresh session still gets a full turn.
func TestAskerDialDoesNotSpendTheReadTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := asking(t)
		w.onDial = func(p *askPeer) {
			if len(w.peers) > 1 {
				t.Fatal("timely reply lost")
			}
			time.Sleep(20 * time.Second)
			p.reply = func(q record.StepAsk) any {
				time.Sleep(18 * time.Second)
				return record.StepAnswer{Ask: q.Ask, Answer: answerTo(t, w.log.intent.Request)}
			}
		}
		if n, err := w.run(t); err != nil || n.Action != AskAnswered {
			t.Fatal(n, err)
		}
	})
}

func TestAskerChecksBeforeASecondRound(t *testing.T) {
	w := asking(t)
	a, err := NewAsker(w.config)
	if err != nil {
		t.Fatal(err)
	}
	w.onDial = func(p *askPeer) {
		p.reply = func(q record.StepAsk) any {
			if err := a.BeforeReserve(t.Context(), w.log.intent.Members); !errors.Is(err, ErrBusy) {
				t.Fatal("another round could reserve before Kept was synced", err)
			}
			return refusedAsk(q, record.StepPerson, record.StepPersonDamage)
		}
	}
	if _, err := a.Ask(t.Context(), w.log.intent.Request.Key); err != nil {
		t.Fatal(err)
	}
}

func TestAskerDoesNotTrustAnIncompleteReservation(t *testing.T) {
	w := asking(t)
	w.log.intent.Members = w.log.intent.Members[:1]
	if n, err := w.run(t); err != nil || n.Action != AskNeedsOperator || len(w.peers) != 0 {
		t.Fatal(n, err)
	}
}

func TestAskerCannotResumeAnotherControllersAttempt(t *testing.T) {
	w := asking(t)
	w.etcd.edit = func(a *coord.Attempt) { a.Controller.Incarnation = id(life2) }
	w.onDial = func(p *askPeer) {
		p.reply = func(q record.StepAsk) any {
			return refusedAsk(q, record.StepPerson, record.StepPersonRefused)
		}
	}
	n, err := w.run(t)
	if err != nil || n.Action != AskNeedsOperator || n.Problem != "controller-restarted" || len(w.peers) != 1 {
		t.Fatal(n, err)
	}
}

func TestAskerSyncFailureGivesNothing(t *testing.T) {
	for _, answer := range []bool{false, true} {
		w := asking(t)
		w.log.err = errCut
		w.onDial = func(p *askPeer) {
			p.reply = func(q record.StepAsk) any {
				if answer {
					return record.StepAnswer{Ask: q.Ask, Answer: answerTo(t, w.log.intent.Request)}
				}
				return refusedAsk(q, record.StepNotYet, record.StepWaitsRoom)
			}
		}
		n, err := w.run(t)
		if !errors.Is(err, errCut) || n.Action != 0 || n.Response.Answer != nil || len(w.peers) != 1 {
			t.Fatal(n, err)
		}
	}
}

func TestAskerRejectsAnotherRequest(t *testing.T) {
	w := asking(t)
	r := w.log.intent.Request
	r.To.Incarnation = id(life2)
	w.onDial = func(p *askPeer) {
		p.reply = func(q record.StepAsk) any { return record.StepAnswer{Ask: q.Ask, Answer: answerTo(t, r)} }
	}
	if n, err := w.run(t); !errors.Is(err, ErrInvalid) || n.Action != 0 || len(w.log.notes) != 0 {
		t.Fatal(n, err)
	}
}

func TestAskerLocalAndStoredAnswers(t *testing.T) {
	w := asking(t)
	w.config.Self = w.log.intent.Request.To
	w.log.intent.Controller = w.config.Self
	w.config.AskSelf = func(_ context.Context, r Request) (Response, error) {
		if r.digest() != w.log.intent.Request.digest() {
			t.Fatal("not the stored request")
		}
		return Response{By: w.config.Self, Answer: answerTo(t, r)}, nil
	}
	n, err := w.run(t)
	if err != nil || n.Action != AskAnswered || len(w.peers) != 0 || len(w.log.notes) != 1 {
		t.Fatal(n, err)
	}
	w.log.intent.Stored.Answer[0] ^= 1
	if _, err := w.run(t); !errors.Is(err, ErrCorrupt) {
		t.Fatal(err)
	}
	w.log.intent.Controller.Incarnation = id(life2)
	if _, err := w.run(t); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

func TestAskerAnswerOutcomes(t *testing.T) {
	w := asking(t)
	r := w.log.intent.Request
	a, err := DecodeAnswer(answerTo(t, r))
	if err != nil {
		t.Fatal(err)
	}
	a.Results[0] = Result{Predecessor: r.Closes[0].Predecessor, Promise: r.Closes[0].Promise, Outcome: Superseded, Epoch: 3, Term: 3}
	for _, want := range []AskAction{AskSuperseded, AskQuarantined} {
		if want == AskQuarantined {
			c := r.Closes[1]
			a.Results[1] = Result{Predecessor: c.Predecessor, Promise: c.Promise, Outcome: Conflict, Existing: promiseBytes(t, c.Predecessor, 99, 2)}
		}
		raw, err := EncodeAnswer(a)
		if err != nil {
			t.Fatal(err)
		}
		n, err := answerNote(r, Response{By: launch(nodeC, life2), Answer: raw})
		if err != nil || n.Action != want || len(n.Response.Answer) == 0 {
			t.Fatal(want, n, err)
		}
	}
}

// An end that an answer made has its reason in the log, and says that another attempt has the volume
// only if etcd says so after the answer.
func TestAskerSaysWhyAnAnswerEndsTheAttempt(t *testing.T) {
	for name, x := range map[string]struct {
		conflict bool
		after    func(*reservedAll) // the answer was made
		want     string
	}{
		"a floor above":                       {false, func(*reservedAll) {}, "floor-above:7:8"},
		"a floor above, by another attempt":   {false, func(e *reservedAll) { e.owner = map[record.UUID]record.UUID{id(0x30): id(89)} }, AskReservedElse},
		"a floor above, and etcd is away":     {false, func(e *reservedAll) { e.err = coord.ErrUnavailable }, "floor-above:7:8"},
		"a floor above, and etcd is restored": {false, func(e *reservedAll) { e.owner = map[record.UUID]record.UUID{id(0x20): {}} }, "floor-above:7:8"},
		"a conflict":                          {true, func(*reservedAll) {}, "conflict-with:" + id(99).String()},
		"a conflict, and another reserved":    {true, func(e *reservedAll) { e.owner = map[record.UUID]record.UUID{id(0x20): id(89)} }, "conflict-with:" + id(99).String()},
	} {
		w, _, s := askingOnDisk(t)
		r := w.log.intent.Request
		a, err := DecodeAnswer(answerTo(t, r))
		if err != nil {
			t.Fatal(err)
		}
		c := r.Closes[0]
		a.Results[0] = Result{Predecessor: c.Predecessor, Promise: c.Promise, Outcome: Superseded, Epoch: 7, Term: 8}
		if x.conflict {
			a.Results[0] = Result{Predecessor: c.Predecessor, Promise: c.Promise, Outcome: Conflict, Existing: promiseBytes(t, c.Predecessor, 99, 2)}
		}
		raw, err := EncodeAnswer(a)
		if err != nil {
			t.Fatal(err)
		}
		w.onDial = func(p *askPeer) {
			p.reply = func(q record.StepAsk) any { x.after(w.etcd); return record.StepAnswer{Ask: q.Ask, Answer: raw} }
		}
		n, err := newAsker(t, w).Ask(t.Context(), r.Key)
		all, listed := s.Attempts()
		if err != nil || listed != nil || n.Problem != x.want || all[0].End == nil || all[0].End.Problem != x.want || !bytes.Equal(all[0].End.Response.Answer, raw) {
			t.Errorf("%s: %q %v, %+v %v", name, n.Problem, err, all, listed)
		}
	}
}
