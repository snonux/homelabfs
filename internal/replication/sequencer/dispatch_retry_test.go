package sequencer_test

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

func TestWaitingOnRetryStopsAtStaging(t *testing.T) {
	f := newFixture(t)
	view := &fullView{View: f.view, err: fsapi.IO}
	f.stages = view
	f.rebuildMachine(f.ledger)
	first := f.ledger.Next()
	op := f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 3})
	_, err := f.machine.Step(t.Context())
	want := sequencer.Event{Kind: sequencer.Waiting, Operation: op}
	if got, ok := sequencer.WaitingOnRetry(err); !ok || got != want || !errors.Is(err, fsapi.IO) {
		t.Fatalf("stage failed with %v, waiting event %+v", err, got)
	}
	if f.ledger.Next() != first || f.net.count("grant") != 0 {
		t.Fatal("already issued")
	}
	if _, ok := sequencer.WaitingOnRetry(errors.Join(err, sequencer.ErrPoisoned)); ok {
		t.Fatal("ignored a second failure")
	}
	view.err = nil
	f.ledger.fail = true
	_, err = f.machine.Step(t.Context())
	if _, ok := sequencer.WaitingOnRetry(err); ok || !errors.Is(err, sequencer.ErrPoisoned) {
		t.Fatal("ledger error must propagate", err)
	}
}
