package normalnode

// What a node keeps of a choice for a controller that comes back (task ad5, review of T11, H1).

import (
	"context"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/storage"
)

// counted counts how often B makes a view, which is the end of each choice that it makes.
func counted(x *choosing) *int {
	n, b := new(int), x.at(0)
	empty := b.settings.empty
	b.settings.empty = func(ctx context.Context, a record.NormalAuthority) (storage.Snapshot, error) {
		*n++
		return empty(ctx, a)
	}
	return n
}

// tooLate is a door in front of B whose controller hears BUSY for a whole try: the node works meanwhile, and what it answers then
// comes too late.
func tooLate(x *choosing) takeover.Courier {
	way, asked := x.courier(), 0
	ask := way.Ask
	way.Ask = func(ctx context.Context, q takeover.ReportCall) (record.ReportPart, error) {
		part, err := ask(ctx, q)
		if asked++; asked <= 40 && err == nil {
			part = record.ReportPart{Ask: q.Ask.Ask, By: part.By, State: record.ReportBusy}
		}
		return part, err
	}
	return way
}

// A choice that ends behind the try of its controller is there for the next one, and is not made again. So is an end.
func TestAChoiceThatCameTooLateIsKept(t *testing.T) {
	for _, ends := range []bool{false, true} {
		x := aWorld(t, 961)
		made := counted(x)
		if ends {
			inner := x.at(0).settings.empty
			x.at(0).settings.empty = func(ctx context.Context, a record.NormalAuthority) (storage.Snapshot, error) {
				_, _ = inner(ctx, a)
				return storage.Snapshot{}, context.DeadlineExceeded
			}
		}
		way := tooLate(x)
		if _, err := way.Choice(t.Context(), record.ReportSelect, x.self(x.nodes[0]), x.q); err == nil || !strings.Contains(err.Error(), "at work") {
			t.Fatalf("the first try: %v", err)
		}
		says, err := way.Choice(t.Context(), record.ReportSelect, x.self(x.nodes[0]), x.q)
		if ends != (err != nil) || ends && !strings.HasPrefix(says.Ends, "no-view") || !ends && says.Through == 0 {
			t.Fatalf("the second try: %+v %v", says, err)
		}
		if *made != 1 {
			t.Fatalf("it was made %d times", *made)
		}
	}
}

// What is kept is for the same question of the same controller in the same attempt, and only as long as the disk is that of S5.
func TestAKeptChoiceIsForOneQuestion(t *testing.T) {
	x := aWorld(t, 962)
	made, b := counted(x), x.at(0)
	want := func(n int) {
		t.Helper()
		if *made != n {
			t.Fatalf("it was made %d times, and not %d", *made, n)
		}
	}
	ask := func() record.ReportChosen {
		t.Helper()
		says, err := x.says(record.ReportSelect, 0)
		if err != nil {
			t.Fatal(err)
		}
		return says
	}
	first := ask()
	if ask() != first {
		t.Fatal("the kept one is another one")
	}
	want(1)
	b.asker = x.self(x.nodes[1])
	ask()
	want(2)
	had := x.q.Successor
	x.q.Successor.Volumes = slices.Clone(had.Volumes)
	x.q.Successor.Volumes[0].Configuration = id(223)
	if ask().Recovery == first.Recovery {
		t.Fatal("the answer to another question")
	}
	want(3)
	x.q.Successor = had
	ask()
	want(4)
	x.q.Agreed = &first
	if _, err := x.says(record.ReportRecover, 0); err != nil { // the node makes it again before it writes
		t.Fatal(err)
	}
	want(5)
	p := b.promise
	b.promise.Transition = id(99)
	b.forgetsOther()
	if b.promise = p; b.memory().choice != nil {
		t.Fatal("it outlives its attempt")
	}

	// The disk of B changes: nothing that was made of the old one is said any more, also not under the same name.
	x.q.Agreed = nil
	ask()
	x.lateFrame()
	if says, err := x.says(record.ReportSelect, 0); err == nil || !strings.HasPrefix(says.Ends, "survey-changed") {
		t.Fatalf("behind another disk: %v", err)
	}
}
