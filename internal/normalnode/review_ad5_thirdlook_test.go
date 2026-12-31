package normalnode

// The third look of the independent review of the long look (task ad5; docs/reviews/REVIEW-ad5-long-look.md): names that stay behind an ask without an answer,
// and plans that wait. A test with Shows in its name passes while the finding is there.

import (
	"context"
	"errors"
	"math/rand/v2"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// nextFrameAt has node i get the first frame of A that it lacks, as an old right for it that waited at a slow disk does.
func (z *activating) nextFrameAt(i int) {
	z.t.Helper()
	ingest, err := z.at(i).copies(z.t.Context())
	if err != nil {
		z.t.Fatal(err)
	}
	frames := newReported(z.t, z.w.authority, z.w.journals[roleA], z.w.nodes[roleA].launch).frames()
	slices.Reverse(frames)
	for _, raw := range frames {
		ref, err := record.NormalReference(raw)
		if err != nil {
			z.t.Fatal(err)
		}
		if got, err := ingest(z.t.Context(), ref.Stream.Origin, raw); err != nil {
			z.t.Fatal(err)
		} else if got.Action == receiver.Appended {
			return
		}
	}
	z.t.Fatal("it lacks nothing")
}

// Shows: the last look of I4 at a node, right before there is no way back, can be of any age. The node looked, the session ended, and nobody could reach it for as long
// as you like. The next try hears that look, by the name that stayed. What came to that disk since is met behind the commit only: I5 ends there, at each
// command. No write is lost and nobody serves two histories. Before the change only a node that said BUSY for a whole try had such a name.
func TestReviewThirdLookShowsI4TakesAnOldLook(t *testing.T) {
	z := behindI4(t, 950)
	z.looks = takeover.Looks{}
	look := func() error {
		_, err := z.courier().Install(t.Context(), record.ReportStored, z.self(z.nodes[1]), z.q.Install)
		return err
	}
	z.after = func(record.ReportAsk, *record.ReportPart) error { return errors.New("the session ended") }
	if err := look(); takeover.WaitReason(err) == "" {
		t.Fatal(err)
	}
	z.after = nil
	z.nextFrameAt(1)
	if err := look(); err != nil {
		t.Fatalf("cured: %v", err)
	}
	if err := look(); takeover.EndName(err) == "" && takeover.WaitReason(err) == "" {
		t.Fatalf("a look of now: %v", err)
	} else {
		t.Log("a look of now:", err)
	}
	for range 2 {
		_, err := z.active(record.ReportActivated, 1)
		if err == nil {
			t.Fatal("I5 takes it")
		}
		t.Log("I5:", err)
	}
	if len(z.servers[1].calls) != 0 || z.kept(1) != nil {
		t.Fatal("it serves, or keeps the activation")
	}
}

// Sessions end at random behind the work of the nodes, from I5 to V1, and the servers stop and come back. A word that a node serves is always of the ask that
// hears it: whenever the controller hears it, that server serves now.
func TestReviewThirdLookServesIsAlwaysOfNow(t *testing.T) {
	z := behindI4(t, 950)
	z.looks = takeover.Looks{}
	rng, heard, not := rand.New(rand.NewPCG(3, 4)), 0, 0
	z.after = func(q record.ReportAsk, part *record.ReportPart) error {
		switch rng.IntN(4) {
		case 0:
			return errors.New("the session ended")
		case 1:
			*part = record.ReportPart{Ask: q.Ask, By: part.By, State: record.ReportBusy}
		}
		return nil
	}
	for range 150 {
		i := rng.IntN(2)
		z.servers[i].err = nil
		if rng.IntN(2) == 0 {
			z.servers[i].err = errors.New("it does not serve now")
		}
		if _, err := z.active(record.ReportServe, i); err == nil {
			if heard++; z.servers[i].err != nil {
				t.Fatal("it was told that a node serves that does not")
			}
		} else if not++; takeover.EndName(err) != "" {
			t.Fatal(err)
		}
	}
	if heard < 20 || not < 20 {
		t.Fatal(heard, not)
	}
}

// Many plans and looks of a takeover meet, and the daemon ends among them. One look runs at a time, no plan stays behind its time or behind the end, and nothing
// begins after it. A look of a takeover never waits: it hears at once that another one runs.
func TestReviewThirdLookPlansThatWaitEnd(t *testing.T) {
	var p planLooks
	var runs, most atomic.Int32
	look := func() planDisk {
		if n := runs.Add(1); n > 1 {
			most.Store(n)
		}
		time.Sleep(time.Millisecond)
		runs.Add(-1)
		return planDisk{}
	}
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Go(func() {
			for range 10 {
				ctx, cancel := context.WithTimeout(t.Context(), time.Duration(5+i)*time.Millisecond)
				began := time.Now()
				if i%4 == 0 {
					_, err := p.begin(nil, look)
					if d := time.Since(began); err != nil && d > time.Second {
						t.Errorf("a look of a takeover waited %s", d)
					}
				} else if out, err := p.beginBehind(ctx, look); err == nil {
					<-out
				}
				cancel()
			}
		})
	}
	time.Sleep(30 * time.Millisecond)
	if err := p.end(time.Now().Add(5 * time.Second)); err != nil {
		t.Error(err)
	}
	if n := runs.Load(); n != 0 {
		t.Error(n, "looks run behind the end")
	}
	if _, err := p.beginBehind(t.Context(), look); err == nil || errors.Is(err, ErrPlanHangs) {
		t.Error("behind the end:", err)
	}
	wg.Wait()
	if most.Load() != 0 {
		t.Error(most.Load(), "looks at once")
	}
}
