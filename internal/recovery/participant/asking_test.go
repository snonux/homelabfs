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
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// askingLog models the sync boundary. A second answer, or a request
// after the attempt ended, is a test failure even if its bytes match.
type askingLog struct {
	intent  AskIntent
	stopped bool
	kept    RevisionFloor
	err     error
	notes   []AskNote
}

func (l *askingLog) Load(context.Context, transition.Key) (AskIntent, error) {
	if l.stopped {
		return AskIntent{}, errCut
	}
	return l.intent, nil
}

func (l *askingLog) Highest(context.Context, []record.UUID) (RevisionFloor, error) {
	return l.kept, nil
}

func (l *askingLog) Sync(_ context.Context, k transition.Key, n AskNote) error {
	if l.err != nil {
		return l.err
	}
	if l.stopped || k != l.intent.Request.Key || len(l.intent.Stored.Answer) != 0 {
		return ErrInvalid
	}
	l.notes = append(l.notes, n)
	l.intent.Stored = n.Response
	l.intent.FirstNotYet = n.FirstNotYet
	if n.Floor.Revision > l.kept.Revision {
		l.kept = n.Floor
	}
	l.stopped = n.Action == AskSuperseded || n.Action == AskQuarantined || n.Action == AskNeedsOperator
	return nil
}

type askPeer struct {
	Ends
	sendErr error
	ask     record.StepAsk
	header  record.ControlHeader
	reply   func(record.StepAsk) any
	closed  int
}

func (p *askPeer) Send(_ context.Context, a record.Hash, c record.UUID, q any) error {
	p.ask = q.(record.StepAsk)
	p.header = record.ControlHeader{Authority: a, Closure: c, Session: p.Session, Sender: p.Peer, Receiver: p.Self}
	return p.sendErr
}

func (p *askPeer) Receive(context.Context) (record.NormalControl, error) {
	r := p.reply(p.ask)
	if r == nil {
		return record.NormalControl{}, errCut
	}
	return record.NormalControl{Header: p.header, Payload: r}, nil
}
func (p *askPeer) Close() error          { p.closed++; return nil }
func (p *askPeer) Done() <-chan struct{} { return nil }

type askingWorld struct {
	log    *askingLog
	etcd   *reservedAll
	config AskConfig
	peers  []*askPeer
	onDial func(*askPeer)
}

type askAttempts struct{ *reservedAll }

func (e askAttempts) GetReservation(ctx context.Context, v record.UUID) (coord.ReservationRecord, error) {
	r, err := e.reservedAll.GetReservation(ctx, v)
	r.Reservation.Cluster = cluster
	r.Reservation.Members = []record.UUID{id(0x20), id(0x30)}
	return r, err
}

func (e askAttempts) GetAttempt(ctx context.Context, k record.UUID) (coord.AttemptRecord, error) {
	r, err := e.reservedAll.GetAttempt(ctx, k)
	r.Attempt.Cluster = cluster
	return r, err
}

func asking(t *testing.T) *askingWorld {
	t.Helper()
	r := under(t, rightsRequest(t))
	l := &askingLog{intent: AskIntent{Controller: controller, Request: r, Members: []record.UUID{id(0x20), id(0x30)}}}
	w := &askingWorld{log: l, etcd: &reservedAll{attempt: r.Key.Attempt}}
	w.config = AskConfig{Self: controller, Cluster: cluster, Log: l, Attempts: askAttempts{w.etcd}, Revision: 1, Timeout: 30 * time.Second}
	w.config.Dial = func(_ context.Context, node record.UUID) (Ends, Carrier, error) {
		if node != r.To.Node {
			t.Fatalf("dial %v", node)
		}
		p := &askPeer{Ends: Ends{Cluster: cluster, Session: id(byte(101 + len(w.peers))), Self: controller, Peer: r.To}}
		w.peers = append(w.peers, p)
		w.onDial(p)
		return p.Ends, p, nil
	}
	return w
}

func (w *askingWorld) run(t *testing.T) (AskNote, error) {
	t.Helper()
	a, err := NewAsker(w.config)
	if err != nil {
		t.Fatal(err)
	}
	return a.Ask(t.Context(), w.log.intent.Request.Key)
}

func refusedAsk(q record.StepAsk, v uint8, r uint16) record.StepRefusal {
	return record.StepRefusal{Ask: q.Ask, Attempt: q.Attempt, Step: q.Step, Verdict: v, Reason: r}
}

func TestAskerRetriesFromStoredBytes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := asking(t)
		raw := answerTo(t, w.log.intent.Request)
		w.onDial = func(p *askPeer) {
			p.reply = func(q record.StepAsk) any { return retryReplies(t, len(w.peers), q, raw) }
		}
		start := time.Now()
		n, err := w.run(t)
		if err != nil || n.Action != AskAnswered || len(w.peers) != 5 || !bytes.Equal(w.log.intent.Stored.Answer, raw) {
			t.Fatal(n.Action, err)
		}
		if time.Since(start) < 15*time.Second || len(w.log.notes) != 2 || w.log.intent.FirstNotYet.IsZero() {
			t.Fatal(time.Since(start), w.log.notes)
		}
		seen := map[record.UUID]bool{}
		for i, p := range w.peers {
			if seen[p.ask.Ask] || !p.ask.Ask.Valid() || p.closed != 1 {
				t.Fatal(i, p.ask.Ask, p.closed)
			}
			seen[p.ask.Ask] = true
			if i > 0 && !bytes.Equal(p.ask.Closes[0].Promise, w.log.intent.Request.Closes[0].Promise) {
				t.Fatal("the previous message changed the next one")
			}
		}
		n.Response.Answer[0] ^= 1
		if n, err = w.run(t); err != nil || n.Action != AskAnswered || len(w.peers) != 5 {
			t.Fatal(n.Action, err)
		}
	})
}

func retryReplies(t *testing.T, i int, q record.StepAsk, raw []byte) any {
	switch i {
	case 1:
		q.Closes[0].Promise[0] ^= 1
		return nil
	case 2:
		return refusedAsk(q, record.StepBusy, 0)
	case 3, 4:
		return refusedAsk(q, record.StepNotYet, record.StepWaitsWork)
	case 5:
		return record.StepAnswer{Ask: q.Ask, Answer: raw}
	default:
		t.Fatal("asked after the answer")
		return nil
	}
}

func TestAskerStopsAtAnotherReservation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := asking(t)
		w.onDial = func(p *askPeer) {
			if len(w.peers) > 1 {
				t.Fatal("asked again after losing the second volume")
			}
			p.reply = func(record.StepAsk) any {
				w.etcd.owner = map[record.UUID]record.UUID{id(0x30): id(89)}
				return nil
			}
		}
		n, err := w.run(t)
		if err != nil || n.Action != AskSuperseded || len(w.peers) != 1 || !w.log.stopped {
			t.Fatal(n, err)
		}
	})
}

func TestAskerRevisionStopsAnotherRound(t *testing.T) {
	w := asking(t)
	w.onDial = func(p *askPeer) {
		p.reply = func(q record.StepAsk) any {
			f := refusedAsk(q, record.StepNever, record.StepNeverRevision)
			f.Predecessor, f.Epoch, f.Term, f.Kept = q.Closes[0].Predecessor, 3, 4, 7
			return f
		}
	}
	n, err := w.run(t)
	if err != nil || n.Action != AskSuperseded || w.log.kept.Node != id(nodeC) || w.log.kept.Revision != 7 {
		t.Fatal(n, err)
	}
	a, err := NewAsker(w.config)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.BeforeReserve(t.Context(), w.log.intent.Members); !errors.Is(err, ErrRegistryBehind) {
		t.Fatal(err)
	}
	w.config.Revision = 7
	a, err = NewAsker(w.config)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.BeforeReserve(t.Context(), w.log.intent.Members); err != nil {
		t.Fatal(err)
	}
}

func TestAskerWaitsWhileCoordinationIsAway(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := asking(t)
		w.onDial = func(p *askPeer) {
			p.reply = func(q record.StepAsk) any {
				if len(w.peers) == 1 {
					w.etcd.err = coord.ErrUnavailable
					return nil
				}
				return refusedAsk(q, record.StepPerson, record.StepPersonDamage)
			}
		}
		n, err := w.run(t)
		if err != nil || n.Action != AskNeedsOperator || len(w.peers) != 2 {
			t.Fatal(n, err)
		}
	})
}
