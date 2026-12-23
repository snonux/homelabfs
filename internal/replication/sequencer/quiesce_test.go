package sequencer_test

import (
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// Work that is only queued keeps the Machine from being quiescent, a grant
// and a barrier outstanding do too, and nothing does once all of it is done.
func TestQuiescent(t *testing.T) {
	f := newFixture(t)
	want := func(state string, quiescent bool) {
		t.Helper()
		if f.machine.Quiescent() != quiescent {
			t.Fatalf("%s: quiescent %v", state, !quiescent)
		}
	}
	want("fresh", true)
	f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 3})
	want("queued request", false)
	f.step(sequencer.Granted)
	want("outstanding grant", false)
	f.origin(launchO1).complete(true)
	want("published", true)
	op := f.submitBarrier(launchO1, 2)
	want("queued barrier", false)
	if _, err := f.machine.Step(t.Context()); err != nil {
		t.Fatal(err)
	}
	want("outstanding barrier", false)
	if err := f.machine.CompleteBarrier(t.Context(), f.origin(launchO1).barrier(op)); err != nil {
		t.Fatal(err)
	}
	want("barrier done", true)
}
