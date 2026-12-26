package participant

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// The session closes after the refusal has been read and classified. A
// caller may go away at that instant, before the next write to the log.
type askCloseHook struct {
	*askPeer
	onClose func()
}

func (c askCloseHook) Close() error {
	c.onClose()
	return c.askPeer.Close()
}

func reviewKept(t *testing.T, w *askingWorld, end func()) *Asker {
	t.Helper()
	w.onDial = func(p *askPeer) {
		p.reply = func(q record.StepAsk) any {
			f := refusedAsk(q, record.StepNever, record.StepNeverRevision)
			f.Predecessor, f.Epoch, f.Term, f.Kept = q.Closes[1].Predecessor, 4, 5, 37
			if _, err := record.EncodeControl(record.NormalControl{Header: p.header, Payload: f}); err != nil {
				t.Fatal(err)
			}
			return f
		}
	}
	dial := w.config.Dial
	w.config.Dial = func(ctx context.Context, node record.UUID) (Ends, Carrier, error) {
		e, c, err := dial(ctx, node)
		return e, askCloseHook{c.(*askPeer), end}, err
	}
	a, err := NewAsker(w.config)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// Part 12, registry revision, rule 3. Once this controller knows Kept,
// it must not reserve at a lower revision, including on an intersecting
// closure. A failed write here is known to have written nothing.
func TestReviewAskerKeptSurvivesFailedSync(t *testing.T) {
	w := asking(t)
	a := reviewKept(t, w, func() {})
	w.log.err = errCut
	n, err := a.Ask(t.Context(), w.log.intent.Request.Key)
	if !errors.Is(err, errCut) || n.Action != 0 || len(w.log.notes) != 0 {
		t.Fatal("terminal sync failure granted a step", n, err)
	}
	w.log.err = nil
	if err := a.BeforeReserve(t.Context(), w.log.intent.Members[1:]); err == nil {
		t.Fatal("controller learned Kept 37, failed its sync, then allowed a reservation at revision 1")
	}
}

func TestReviewAskerKeptSurvivesCallerCancellation(t *testing.T) {
	w := asking(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a := reviewKept(t, w, cancel)
	n, err := a.Ask(ctx, w.log.intent.Request.Key)
	if err == nil && n.Action != AskSuperseded {
		t.Fatal("wrong outcome after registry refusal", n)
	}
	if err := a.BeforeReserve(t.Context(), w.log.intent.Members); err == nil {
		t.Fatal("controller learned Kept 37, caller left at session close, then reservation passed at revision 1")
	}
}

type askSplitRead struct {
	askAttempts
	round int
}

func (x *askSplitRead) GetReservation(ctx context.Context, v record.UUID) (coord.ReservationRecord, error) {
	if v == id(0x20) {
		x.round++
		if x.round == 2 {
			return coord.ReservationRecord{}, coord.ErrUnavailable
		}
	}
	if v == id(0x30) && x.round == 2 {
		x.owner = map[record.UUID]record.UUID{v: id(90)}
	}
	return x.askAttempts.GetReservation(ctx, v)
}

func TestReviewAskerUnavailableFirstVolumeDoesNotHideSupersession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := asking(t)
		w.config.Attempts = &askSplitRead{askAttempts: askAttempts{w.etcd}}
		w.onDial = func(p *askPeer) {
			if len(w.peers) > 1 {
				t.Fatal("repeat reached the participant after another reservation")
			}
			p.reply = func(q record.StepAsk) any {
				return refusedAsk(q, record.StepNotYet, record.StepNotShown)
			}
		}
		n, err := w.run(t)
		if err != nil || n.Action != AskSuperseded || !w.log.stopped || n.FirstNotYet.IsZero() {
			t.Fatal(n, err)
		}
		if n, err = w.run(t); err == nil || n.Action != 0 || len(w.peers) != 1 {
			t.Fatal("a stopped attempt went on", n, err)
		}
	})
}

func TestReviewAskerGateHandedOnCannotAdvance(t *testing.T) {
	w := asking(t)
	r := under(t, requestTo(t, StepGate, w.log.intent.Request.To))
	w.log.intent.Request = r
	a := Answer{Cluster: r.Cluster, Key: r.Key, Launch: r.To, Request: r.digest()}
	for _, c := range r.Closes {
		a.Results = append(a.Results, Result{Predecessor: c.Predecessor, Outcome: Done})
	}
	raw, err := EncodeAnswer(a)
	if err != nil {
		t.Fatal(err)
	}
	w.onDial = func(p *askPeer) {
		p.Peer.Incarnation = id(life2)
		p.reply = func(q record.StepAsk) any { return record.StepAnswer{Ask: q.Ask, Answer: raw} }
	}
	if n, err := w.run(t); !errors.Is(err, ErrHandedOn) || n.Action != 0 || len(w.log.notes) != 0 {
		t.Fatal("old gate treated as current", n, err)
	}
}

// Two nodes participate at C2. The second is part of the same step, and
// must not be asked for more rights once the first node said CONFLICT.
func TestReviewAskerFailedConflictSyncStopsAnotherNode(t *testing.T) {
	w := asking(t)
	r := w.log.intent.Request
	answer, err := DecodeAnswer(answerTo(t, r))
	if err != nil {
		t.Fatal(err)
	}
	c := r.Closes[1]
	answer.Results[1] = Result{Predecessor: c.Predecessor, Promise: c.Promise,
		Outcome: Conflict, Existing: promiseBytes(t, c.Predecessor, 91, 2)}
	raw, err := EncodeAnswer(answer)
	if err != nil {
		t.Fatal(err)
	}
	w.config.Dial = func(_ context.Context, node record.UUID) (Ends, Carrier, error) {
		if node != r.To.Node {
			t.Fatal("sent another C2 after conflict")
		}
		p := &askPeer{Ends: Ends{Cluster: cluster, Session: id(72), Self: controller, Peer: r.To}}
		p.reply = func(q record.StepAsk) any { return record.StepAnswer{Ask: q.Ask, Answer: raw} }
		return p.Ends, p, nil
	}
	a, err := NewAsker(w.config)
	if err != nil {
		t.Fatal(err)
	}
	w.log.err = errCut
	n, err := a.Ask(t.Context(), r.Key)
	if !errors.Is(err, errCut) || n.Action != 0 {
		t.Fatal(n, err)
	}
	w.log.err = nil
	w.log.intent.Request = under(t, requestTo(t, StepRights, launch(nodeA, life1)))
	n, err = a.Ask(t.Context(), w.log.intent.Request.Key)
	if err == nil && n.Action != AskQuarantined {
		t.Fatal("C2 continued", n)
	}
}

func TestReviewAskerUnknownVerdictCannotBumpRegistryFloor(t *testing.T) {
	w := asking(t)
	w.onDial = func(p *askPeer) {
		p.reply = func(q record.StepAsk) any {
			f := refusedAsk(q, 84, record.StepNeverRevision)
			f.Kept = 68
			return f
		}
	}
	n, err := w.run(t)
	if err != nil || n.Action != AskNeedsOperator || n.Problem != "PERSON(unknown 84.1)" ||
		n.Floor.Revision != 0 || w.log.kept.Revision != 0 || !w.log.stopped {
		t.Fatal(n, err)
	}
}
