package normalnode

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// localD2 supplies the same reservation to the requester and the door.
// An optional change on the second read falls between those two checks.
type localD2 struct {
	*selfEtcd
	reads        atomic.Int32
	changeAtDoor bool
}

func (d *localD2) GetReservation(ctx context.Context, v fsapi.UUID) (coord.ReservationRecord, error) {
	r, err := d.selfEtcd.GetReservation(ctx, v)
	r.Reservation.Cluster = d.h.auth.Cluster
	r.Reservation.Members = []record.UUID{d.h.auth.Volumes[0].Volume}
	if d.reads.Add(1) == 2 && d.changeAtDoor {
		r.Reservation.Attempt = laterAttempt
	}
	return r, err
}

func (d *localD2) GetAttempt(ctx context.Context, k fsapi.UUID) (coord.AttemptRecord, error) {
	r, err := d.selfEtcd.GetAttempt(ctx, k)
	r.Attempt.Cluster = d.h.auth.Cluster
	return r, err
}

// localD3 models one synced controller intent and one final write. Only
// the participant has a disk store in this test. T9 owns the controller log.
type localD3 struct {
	intent participant.AskIntent
	saved  participant.AskNote
	fail   error
}

func (l *localD3) Load(_ context.Context, k transition.Key) (participant.AskIntent, error) {
	if k != l.intent.Request.Key || l.saved.Action != 0 && l.saved.Action != participant.AskAnswered {
		return participant.AskIntent{}, participant.ErrInvalid
	}
	return l.intent, nil
}

func (l *localD3) Highest(_ context.Context, members []record.UUID) (participant.RevisionFloor, error) {
	if !slices.Equal(l.intent.Members, members) {
		return participant.RevisionFloor{}, participant.ErrInvalid
	}
	return participant.RevisionFloor{}, nil
}

func (l *localD3) Sync(_ context.Context, k transition.Key, n participant.AskNote) error {
	if l.fail != nil {
		return l.fail
	}
	if k != l.intent.Request.Key || l.saved.Action != 0 {
		return participant.ErrInvalid
	}
	l.saved = n
	l.intent.Stored = n.Response
	return nil
}

func localGateAsk(t *testing.T, change bool) (*localD2, *localD3, participant.AskConfig) {
	t.Helper()
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	d := &localD2{selfEtcd: &selfEtcd{h: h}, changeAtDoor: change}
	h.cfg.Replication.Takeover.Attempts = d
	h.grants.say(errAway)
	n := h.start()
	r := h.ask(n, participant.StepGate)
	r.Closure = h.auth.Closure
	d.set(r.To, r.Key.Attempt)
	l := &localD3{intent: participant.AskIntent{Controller: r.To, Request: r, Members: []record.UUID{h.auth.Volumes[0].Volume}}}
	return d, l, participant.AskConfig{Cluster: r.Cluster, Self: r.To, Revision: h.auth.RegistryRevision, Log: l, Attempts: d,
		AskSelf: n.AskSelf, Timeout: h.cfg.Transport.Timeout}
}

func localRequester(t *testing.T, c participant.AskConfig) *participant.Asker {
	t.Helper()
	a, err := participant.NewAsker(c)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// The participant recorded D3, but the caller left before the requester
// could check it. Repeat from the original intent and compare both stores.
func TestLocalAskerRepeatAfterLostAnswer(t *testing.T) {
	d, l, c := localGateAsk(t, false)
	ask := c.AskSelf
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var first []byte
	c.AskSelf = func(ctx context.Context, r participant.Request) (participant.Response, error) {
		resp, err := ask(ctx, r)
		if err == nil && first == nil {
			first = bytes.Clone(resp.Answer)
			cancel()
		}
		return resp, err
	}
	a := localRequester(t, c)
	k := l.intent.Request.Key
	if n, err := a.Ask(ctx, k); !errors.Is(err, context.Canceled) || n.Action != 0 || l.saved.Action != 0 || d.h.answers() != 1 || len(first) == 0 {
		t.Fatalf("lost answer: %+v %v, saved %+v", n, err, l.saved)
	}
	got, err := a.Ask(t.Context(), k)
	if err != nil || got.Action != participant.AskAnswered || got.Response.By != c.Self || !bytes.Equal(got.Response.Answer, first) ||
		!bytes.Equal(l.saved.Response.Answer, first) || d.h.answers() != 1 || d.reads.Load() < 3 {
		t.Fatalf("repeat: %+v %v, saved %+v, reads %d", got, err, l.saved, d.reads.Load())
	}
	got.Response.Answer[0] ^= 1
	reads := d.reads.Load()
	again, err := a.Ask(t.Context(), k)
	if err != nil || again.Action != participant.AskAnswered || !bytes.Equal(again.Response.Answer, first) || d.reads.Load() != reads {
		t.Fatalf("controller replay: %+v %v", again, err)
	}
}

func TestLocalAskerReservationMovesAtDoor(t *testing.T) {
	d, l, c := localGateAsk(t, true)
	got, err := localRequester(t, c).Ask(t.Context(), l.intent.Request.Key)
	if err != nil || got.Action != participant.AskSuperseded || l.saved.Action != got.Action ||
		got.Refusal == nil || got.Refusal.Reason != record.StepNeverReserved || d.h.answers() != 0 || d.reads.Load() != 2 {
		t.Fatalf("got %+v %v, saved %+v, reads %d", got, err, l.saved, d.reads.Load())
	}
}

func TestLocalAskerUncertainControllerLog(t *testing.T) {
	d, l, c := localGateAsk(t, false)
	a := localRequester(t, c)
	fail := errors.New("controller log unavailable")
	l.fail = fail
	k := l.intent.Request.Key
	if n, err := a.Ask(t.Context(), k); !errors.Is(err, fail) || n.Action != 0 || l.saved.Action != 0 || d.h.answers() != 1 {
		t.Fatalf("failed log: %+v %v, saved %+v", n, err, l.saved)
	}
	l.fail = nil
	reads := d.reads.Load()
	if n, err := a.Ask(t.Context(), k); !errors.Is(err, fail) || n.Action != 0 || d.reads.Load() != reads {
		t.Fatalf("resumed without reconciling controller log: %+v %v", n, err)
	}
	if err := a.BeforeReserve(t.Context(), l.intent.Members); !errors.Is(err, fail) {
		t.Fatalf("new round: %v", err)
	}
}
