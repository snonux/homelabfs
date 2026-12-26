package normalnode

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// Only the participant has the first answer. A new D2 reservation before
// the retry must stop the requester even before it asks the door for it.
func TestReviewAD5LocalSupersededAfterParticipantAnswer(t *testing.T) {
	d, l, c := localGateAsk(t, false)
	ask := c.AskSelf
	resp, err := ask(t.Context(), l.intent.Request)
	if err != nil || len(resp.Answer) == 0 || resp.By != c.Self || d.h.answers() != 1 || l.saved.Action != 0 {
		t.Fatalf("first participant answer: %+v %v", resp, err)
	}

	d.set(c.Self, laterAttempt)
	reads := d.reads.Load()
	calls := 0
	c.AskSelf = func(ctx context.Context, r participant.Request) (participant.Response, error) {
		calls++
		return ask(ctx, r)
	}
	got, err := localRequester(t, c).Ask(t.Context(), l.intent.Request.Key)
	if err != nil || got.Action != participant.AskSuperseded || got.Refusal != nil || got.Response.Answer != nil ||
		l.saved.Action != got.Action || l.saved.Response.Answer != nil || l.saved.Refusal != nil {
		t.Fatalf("retry: %+v %v, saved %+v", got, err, l.saved)
	}
	if calls != 0 || d.reads.Load() != reads+1 || d.h.answers() != 1 {
		t.Fatalf("door calls %d, reservation reads %d, answers %d", calls, d.reads.Load()-reads, d.h.answers())
	}
}

type reviewAD5Sync struct {
	*localD3
	cancel context.CancelFunc
}

func (l *reviewAD5Sync) Sync(ctx context.Context, k transition.Key, n participant.AskNote) error {
	l.cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	return l.localD3.Sync(ctx, k, n)
}

// Cancellation after checking the reply leaves a complete controller note.
// A fresh requester can read it without sending the ask a second time.
func TestReviewAD5LocalCancellationDuringSync(t *testing.T) {
	d, l, c := localGateAsk(t, false)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c.Log = &reviewAD5Sync{l, cancel}
	k := l.intent.Request.Key
	got, err := localRequester(t, c).Ask(ctx, k)
	if !errors.Is(err, context.Canceled) || got.Action != 0 || got.Response.Answer != nil {
		t.Fatalf("cancelled caller: %+v %v", got, err)
	}
	saved := l.saved.Response
	if l.saved.Action != participant.AskAnswered || saved.By != c.Self || len(saved.Answer) == 0 || d.h.answers() != 1 {
		t.Fatalf("missing checked answer: %+v", l.saved)
	}
	reads := d.reads.Load()
	again, err := localRequester(t, c).Ask(t.Context(), k)
	if err != nil || again.Action != participant.AskAnswered || again.Response.By != saved.By ||
		!bytes.Equal(again.Response.Answer, saved.Answer) || d.reads.Load() != reads || d.h.answers() != 1 {
		t.Fatalf("fresh requester: %+v %v, extra reads %d", again, err, d.reads.Load()-reads)
	}
}
