package participant

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// askingOnDisk is the world of the Asker's tests with the real log, up to the request in it.
func askingOnDisk(t *testing.T) (*askingWorld, *faultFS, *AskStore) {
	t.Helper()
	w, disk := asking(t), newDisk(t, 1, vfs.Lose)
	s := openAsks(t, disk, controller)
	if err := errors.Join(s.Found(t.Context(), id(9), foundHere(t)), s.Reserved(t.Context(), id(9), AskReserved{2, 2, 7}),
		s.Prepare(t.Context(), w.log.intent.Request)); err != nil {
		t.Fatal(err)
	}
	w.config.Log = s
	return w, disk, s
}

func newAsker(t *testing.T, w *askingWorld) *Asker {
	t.Helper()
	a, err := NewAsker(w.config)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// A repeat sends the bytes of the disk; the answer is kept and never asked for again, also by the
// next Asker over a log that was read again.
func TestAskerOverTheLogOnDisk(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, disk, s := askingOnDisk(t)
		r := w.log.intent.Request
		raw := answerTo(t, r)
		w.onDial = func(p *askPeer) {
			p.reply = func(q record.StepAsk) any {
				if len(w.peers) > 5 || !bytes.Equal(q.Closes[0].Promise, r.Closes[0].Promise) {
					t.Fatal("asked again, or with other bytes")
				}
				return retryReplies(t, len(w.peers), q, raw)
			}
		}
		if n, err := newAsker(t, w).Ask(t.Context(), r.Key); err != nil || n.Action != AskAnswered {
			t.Fatal(n, err)
		}
		_ = s.Close()
		disk.Crash()
		s = openAsks(t, disk, controller)
		w.config.Log = s
		n, err := newAsker(t, w).Ask(t.Context(), r.Key)
		if err != nil || n.Action != AskAnswered || !bytes.Equal(n.Response.Answer, raw) || n.FirstNotYet.IsZero() || len(w.peers) != 5 {
			t.Fatal(n, err)
		}
	})
}

// A launch that is over is asked once.
func TestAskerAsksALaunchThatIsGoneOnce(t *testing.T) {
	w, _, _ := askingOnDisk(t)
	w.onDial = func(p *askPeer) {
		p.Peer.Incarnation = id(life2)
		p.reply = func(q record.StepAsk) any { return refusedAsk(q, record.StepOtherLaunch, 0) }
	}
	for range 2 {
		if n, err := newAsker(t, w).Ask(t.Context(), w.log.intent.Request.Key); err != nil || n.Action != AskExclude || len(w.peers) != 1 {
			t.Fatal(n, err, len(w.peers))
		}
	}
}

// The registry revision that a node keeps comes with the end of the attempt, in one record. Each
// operation of its append fails in turn: the Asker stops for asks and for reservations, no other one
// can take its place over the failed log, and after the reconciliation it holds back the next round.
func TestAskerKeptThroughAFailedAppend(t *testing.T) {
	for at := 1; ; at++ {
		w, disk, s := askingOnDisk(t)
		a, members := reviewKept(t, w, func() {}), w.log.intent.Members
		disk.set(func(n int, _, _ string) error {
			if n == at {
				return errCut
			}
			return nil
		})
		n, err := a.Ask(t.Context(), w.log.intent.Request.Key)
		if disk.n < at {
			if err != nil || n.Action != AskSuperseded || at < 8 {
				t.Fatal(at, n, err)
			}
			return
		}
		disk.set(nil)
		if !errors.Is(err, errCut) || n.Action != 0 {
			t.Fatal(at, n, err)
		}
		reserve := func(context.Context) error { t.Fatal("reserved"); return nil }
		for _, x := range []*Asker{a, newAsker(t, w)} {
			_, ask := x.Ask(t.Context(), w.log.intent.Request.Key)
			if err := x.Reserve(t.Context(), members, reserve); !errors.Is(err, ErrAskLogFailed) || !errors.Is(ask, ErrAskLogFailed) {
				t.Fatal(at, err, ask)
			}
		}
		if err := s.Reconcile(t.Context()); err != nil {
			t.Fatal(at, err)
		}
		if err := a.Reserve(t.Context(), members, reserve); !errors.Is(err, ErrAskLogFailed) {
			t.Fatal("the Asker that lost a note went on", err)
		}
		if err := newAsker(t, w).Reserve(t.Context(), members[1:], reserve); !errors.Is(err, ErrRegistryBehind) {
			t.Fatal(at, err)
		}
		if _, err := newAsker(t, w).Ask(t.Context(), w.log.intent.Request.Key); !errors.Is(err, ErrAttemptOver) {
			t.Fatal(at, err)
		}
	}
}

// While something is reserved nobody asks, and the other way round (TestAskerChecksBeforeASecondRound).
func TestAskerReservesAlone(t *testing.T) {
	w, _, _ := askingOnDisk(t)
	a := newAsker(t, w)
	err := a.Reserve(t.Context(), w.log.intent.Members, func(ctx context.Context) error {
		if _, err := a.Ask(ctx, w.log.intent.Request.Key); !errors.Is(err, ErrBusy) {
			t.Fatal(err)
		}
		return errCut
	})
	if !errors.Is(err, errCut) {
		t.Fatal(err)
	}
}
