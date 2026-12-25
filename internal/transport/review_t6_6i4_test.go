package transport_test

// Review of T6 slice 6i-4 (be944be7): participant.Sessions over a real session of this package, as slice 6j will
// have it. See REVIEW-ad5-t6-5.md, part 19.

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/secevent"
	"git.buetow.org/homelabfs/internal/transport"
)

const patience = 60 * time.Second // for what has to come, on a machine under load

func id(n byte) fsapi.UUID { return fsapi.UUID{6: 0x40, 8: 0x80, 15: n} }

// oneController is an etcd in which every attempt is of one launch. It says nothing of attempt 42.
type oneController record.Launch

func (c oneController) GetAttempt(ctx context.Context, a fsapi.UUID) (coord.AttemptRecord, error) {
	if a == id(42) {
		<-ctx.Done()
		return coord.AttemptRecord{}, ctx.Err()
	}
	return coord.AttemptRecord{Attempt: coord.Attempt{Attempt: a, Controller: coord.Launch{Node: c.Node, Incarnation: c.Incarnation}}}, nil
}

func (oneController) GetReservation(context.Context, fsapi.UUID) (coord.ReservationRecord, error) {
	return coord.ReservationRecord{}, coord.ErrNotFound
}

type served struct {
	mine   *transport.TakeoverSession // of the asker
	asker  record.Launch
	over   chan error // of Serve
	mu     sync.Mutex
	events []secevent.Reason // of the transport and of Serve
}

func (v *served) hear(e secevent.Event) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.events = append(v.events, e.Reason)
}

func (v *served) told() []secevent.Reason { v.mu.Lock(); defer v.mu.Unlock(); return v.events }

// serve has a node without steps behind the session, so a controller is told PERSON(other).
func serve(t *testing.T) *served {
	t.Helper()
	v := &served{over: make(chan error, 1)}
	mine, theirs := transport.ReviewPair(t, v.hear)
	from, to := theirs.Info(), mine.Info()
	peer := record.Launch{Node: from.Peer, Incarnation: from.Incarnation}
	v.mine, v.asker = mine, peer
	door, err := participant.NewDoor(func() error { return nil }, oneController(peer), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	s, err := participant.NewSessions(door, slog.New(slog.DiscardHandler), v.hear)
	if err != nil {
		t.Fatal(err)
	}
	e := participant.Ends{Cluster: id(1), Session: from.Session, Self: record.Launch{Node: to.Peer, Incarnation: to.Incarnation}, Peer: peer}
	go func() { v.over <- s.Serve(t.Context(), e, theirs) }()
	return v
}

func (v *served) ask(name byte) record.StepAsk {
	i := v.mine.Info()
	return record.StepAsk{Ask: id(name), Attempt: id(41), Step: participant.StepGate, To: record.Launch{Node: i.Peer, Incarnation: i.Incarnation}, Trigger: 1,
		Closes: []record.StepClose{{Predecessor: record.Hash{1}}}}
}

func (v *served) answered(t *testing.T, name byte) {
	t.Helper()
	ctx, stop := context.WithTimeout(t.Context(), patience)
	defer stop()
	if err := v.mine.Send(ctx, record.Hash{1}, id(20), v.ask(name)); err != nil {
		t.Fatal(err)
	}
	back, err := v.mine.Receive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if body, ok := back.Payload.(record.StepRefusal); !ok || body.Name() != "PERSON(other)" || body.Ask != id(name) {
		t.Fatalf("%+v", back.Payload)
	}
}

func (v *served) end(t *testing.T) error {
	t.Helper()
	select {
	case err := <-v.over:
		return err
	case <-time.After(patience):
		t.Fatal("Serve does not end")
	}
	return nil
}

// Finding 81, cured (C82). What the transport itself refuses never comes to Serve, which hears of a session that
// has ended. So the transport tells of it, once. The session does end each time, whatever comes. Half a message
// ends it with the read timeout and is no bad one: a connection that breaks looks the same.
func TestReviewT66i4TheTransportTellsWhatItRefuses(t *testing.T) {
	other := serve(t)
	other.answered(t, 1)
	encoded := func(t *testing.T, v *served) []byte {
		t.Helper()
		me, i := other.mine.Info(), v.mine.Info()
		b, err := record.EncodeControl(record.NormalControl{Header: record.ControlHeader{Authority: record.Hash{1}, Closure: id(20), Session: me.Session,
			Sender: v.asker, Receiver: record.Launch{Node: i.Peer, Incarnation: i.Incarnation}}, Payload: v.ask(9)})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	for name, bytes := range map[string]func(*testing.T, *served) []byte{
		"a body that does not decode": func(t *testing.T, v *served) []byte { return transport.ReviewFrame(t, v.mine, []byte("HFSNCTL")) },
		"half a message": func(t *testing.T, v *served) []byte {
			b := transport.ReviewFrame(t, v.mine, make([]byte, 100))
			return b[:len(b)/2]
		},
		"one that is too large":            func(t *testing.T, v *served) []byte { return transport.ReviewFrame(t, v.mine, make([]byte, 1<<20)) },
		"a header of another session":      func(t *testing.T, v *served) []byte { return transport.ReviewFrame(t, v.mine, encoded(t, v)) },
		"a whole frame of another session": func(t *testing.T, _ *served) []byte { return transport.ReviewFrame(t, other.mine, []byte("late")) },
		// This one decodes, header and all: only the look at the identities of the frame tells it from an ask of v.
		"a good ask in the frame of another session": func(t *testing.T, v *served) []byte { return transport.ReviewFrame(t, other.mine, encoded(t, v)) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			v := serve(t)
			v.answered(t, 1)
			_ = transport.ReviewWrite(v.mine, bytes(t, v)) // the other end may close in the middle of it
			if err := v.end(t); err != nil {
				t.Fatal(err)
			}
			if name == "half a message" {
				if len(v.told()) != 0 {
					t.Fatal(v.told())
				}
				return
			}
			if told := v.told(); len(told) != 1 || told[0] != secevent.TransportStreamDenied {
				t.Fatalf("events %v", told)
			}
		})
	}
}

// The transport does tell of a reply that goes the way of an ask, by its own event and not by that of Serve; and
// what only Serve can see is told by Serve.
func TestReviewT66i4WhatIsToldOverARealSession(t *testing.T) {
	v := serve(t)
	i := v.mine.Info()
	b, err := record.EncodeControl(record.NormalControl{Header: record.ControlHeader{Authority: record.Hash{1}, Closure: id(20), Session: i.Session,
		Sender: v.asker, Receiver: record.Launch{Node: i.Peer, Incarnation: i.Incarnation}},
		Payload: record.StepRefusal{Ask: id(1), Attempt: id(41), Step: participant.StepGate, Verdict: record.StepBusy}})
	if err != nil {
		t.Fatal(err)
	}
	if err := transport.ReviewWrite(v.mine, transport.ReviewFrame(t, v.mine, b)); err != nil {
		t.Fatal(err)
	}
	if err := v.end(t); err != nil || len(v.told()) != 1 || v.told()[0] != secevent.TransportStreamDenied {
		t.Fatalf("%v, %v", err, v.told())
	}
	v = serve(t)
	v.answered(t, 1)
	ask := v.ask(2)
	ask.Attempt = id(42)
	for range 2 { // the second comes while the first has no reply
		if err := v.mine.Send(t.Context(), record.Hash{1}, id(20), ask); err != nil {
			t.Fatal(err)
		}
	}
	if err := v.end(t); !errors.Is(err, participant.ErrProtocol) || len(v.told()) != 1 || v.told()[0] != secevent.TakeoverAskRefused {
		t.Fatalf("%v, %v", err, v.told())
	}
}
