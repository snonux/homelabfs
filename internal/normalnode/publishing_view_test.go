package normalnode

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// busyView is the committed view's Publish as the Machine sees it: it
// answers results in turn and records whether the cut was already in A's
// published history when each Publish ran.
type busyView struct {
	sequencer.View
	log      *PublishedLog
	results  []error
	calls    int
	recorded []bool
}

func (v *busyView) Publish(_ context.Context, e logicalview.Evidence) error {
	_, ok := v.log.PublishedAt(e.Selected.Slot.Serial)
	v.recorded = append(v.recorded, ok)
	v.calls++
	if len(v.results) == 0 {
		return nil
	}
	err := v.results[0]
	v.results = v.results[1:]
	return err
}

func publishFixture(t *testing.T, results ...error) (*busyView, publishingView, logicalview.Evidence) {
	t.Helper()
	log, err := NewPublishedLog(nopNetwork{})
	if err != nil {
		t.Fatal(err)
	}
	inner := &busyView{log: log, results: results}
	e := logicalview.Evidence{Selected: record.SelectedRef{Slot: record.OrderedSlot{Serial: 3}, Certificate: record.NormalRef{Sequence: 9, SHA256: record.Hash{7}}}}
	return inner, publishingView{View: inner, log: log}, e
}

// R20-1 and R20-2 (task 6z4): publication waits for in-flight read
// observations (the view refuses BUSY while one is open) instead of failing
// the slot, and the cut is in A's published history before the view makes
// it visible, so a reader that learns it from a READ_REPLY can name it as
// AtLeast.
func TestPublishWaitsForReadsAndRecordsFirst(t *testing.T) {
	inner, v, e := publishFixture(t, fsapi.Busy, fsapi.Busy)
	if err := v.Publish(t.Context(), e); err != nil {
		t.Fatalf("publish behind two open reads: %v", err)
	}
	if inner.calls != 3 {
		t.Fatalf("view publish called %d times, want 3", inner.calls)
	}
	for i, ok := range inner.recorded {
		if !ok {
			t.Fatalf("publish attempt %d ran before the cut was recorded", i)
		}
	}
	if got, ok := v.log.PublishedAt(3); !ok || got != e.Selected {
		t.Fatalf("history after publish: %+v %v", got, ok)
	}
}

// A publication that fails for another reason, or whose context ends while
// reads are open, is not left in A's history.
func TestFailedPublishLeavesNoRecord(t *testing.T) {
	_, v, e := publishFixture(t, fsapi.Stale)
	if err := v.Publish(t.Context(), e); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("publish: %v", err)
	}
	if _, ok := v.log.PublishedAt(3); ok {
		t.Fatal("a failed publication stayed in A's history")
	}
	inner, v, e := publishFixture(t, fsapi.Busy, fsapi.Busy, fsapi.Busy)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := v.Publish(ctx, e); !errors.Is(err, context.Canceled) || inner.calls != 1 {
		t.Fatalf("publish with ended context: %v after %d calls", err, inner.calls)
	}
	if _, ok := v.log.PublishedAt(3); ok {
		t.Fatal("an abandoned publication stayed in A's history")
	}
}

// A cut recorded before (a resend) stays recorded when a later attempt
// fails, and a conflicting certificate at that serial is refused before the
// view is touched.
func TestPublishKeepsEarlierRecordAndRefusesConflict(t *testing.T) {
	inner, v, e := publishFixture(t, fsapi.Stale)
	if err := v.log.Published(t.Context(), record.Launch{}, record.Published{Visible: e.Selected}); err != nil {
		t.Fatal(err)
	}
	if err := v.Publish(t.Context(), e); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("publish: %v", err)
	}
	if _, ok := v.log.PublishedAt(3); !ok {
		t.Fatal("a failed resend removed the earlier record")
	}
	other := e
	other.Selected.Certificate.Sequence++
	if err := v.Publish(t.Context(), other); !errors.Is(err, fsapi.Invalid) || inner.calls != 1 {
		t.Fatalf("conflicting certificate: %v after %d view calls", err, inner.calls)
	}
}

type nopNetwork struct{ sequencer.Network }

func (nopNetwork) Published(context.Context, record.Launch, record.Published) error { return nil }
