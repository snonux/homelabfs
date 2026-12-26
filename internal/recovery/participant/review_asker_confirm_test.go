package participant

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"git.buetow.org/homelabfs/internal/recovery/transition"
)

type askConfirmLog struct {
	*askingLog
	beforeWrite func(context.Context, AskNote) error
}

func (l askConfirmLog) Sync(ctx context.Context, k transition.Key, n AskNote) error {
	if err := l.beforeWrite(ctx, n); err != nil {
		return err
	}
	return l.askingLog.Sync(ctx, k, n)
}

// A context-aware log must still get its own full timeout, even when
// the caller cancels during Close and the original deadline passes.
func TestAskConfirmDetachedRevisionWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := asking(t)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		w.config.Log = askConfirmLog{w.log, func(write context.Context, n AskNote) error {
			end, ok := write.Deadline()
			if !ok || time.Until(end) != w.config.Timeout || ctx.Err() == nil || n.Floor.Revision != 37 {
				t.Fatal("wrong deadline or note", end, ctx.Err(), n)
			}
			time.Sleep(2 * time.Second)
			return write.Err()
		}}
		a := reviewKept(t, w, cancel)
		n, err := a.Ask(ctx, w.log.intent.Request.Key)
		if !errors.Is(err, context.Canceled) || n.Action != 0 || !w.log.stopped || w.log.kept.Revision != 37 {
			t.Fatal(n, err, w.log.kept)
		}
		if err := a.BeforeReserve(t.Context(), w.log.intent.Members); !errors.Is(err, ErrRegistryBehind) {
			t.Fatal("lost registry floor after cancellation", err)
		}
	})
}

// A write that times out owns the asker's only turn until it ends.
// Afterwards a healthy log cannot unstop this particular asker.
func TestAskConfirmTimeoutRetiresAsker(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := asking(t)
		var a *Asker
		w.config.Log = askConfirmLog{w.log, func(write context.Context, n AskNote) error {
			if err := a.BeforeReserve(t.Context(), w.log.intent.Members); !errors.Is(err, ErrBusy) {
				t.Fatal("reservation alongside a pending write", err)
			}
			select {
			case <-time.After(2 * w.config.Timeout):
				t.Fatal("no write deadline")
			case <-write.Done():
			}
			return write.Err()
		}}
		a = reviewKept(t, w, func() {})
		start := time.Now()
		k := w.log.intent.Request.Key
		n, err := a.Ask(t.Context(), k)
		if !errors.Is(err, context.DeadlineExceeded) || n.Action != 0 || time.Since(start) != w.config.Timeout {
			t.Fatal(n, err, time.Since(start))
		}
		if err := a.BeforeReserve(t.Context(), w.log.intent.Members); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal("reservation after timed-out sync", err)
		}
		if n, err := a.Ask(t.Context(), k); !errors.Is(err, context.DeadlineExceeded) || n.Action != 0 || len(w.peers) != 1 {
			t.Fatal("repeat after timed-out sync", n, err)
		}
	})
}
