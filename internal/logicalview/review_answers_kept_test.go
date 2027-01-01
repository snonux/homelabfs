package logicalview_test

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// What A keeps bounds the view: it goes on once answers went, also while a transaction is reserved, prepared or dropped, and it never counts
// less than A keeps.
func TestReviewAnswersBoundTheView(t *testing.T) {
	c, root, file := bothConfig(t)
	c.Limits.Ledger, c.Limits.Versions = 4, 64
	v, err := logicalview.New(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	f := &viewFixture{config: c, view: v, root: root, file: file}
	kept, serial := 0, uint64(0) // A's table
	counts := func(when string, want int) {
		t.Helper()
		if use := v.Ledger(); use.IDs != max(want, 1) && use.IDs != want || use.IDs < kept {
			t.Fatalf("%s: A keeps %d answers, and the view says %+v, want %d", when, kept, use, want)
		}
	}
	commit := func(id byte, between func()) {
		t.Helper()
		r := prepared(t, f, id)
		between()
		<-r.Gate()
		serial++
		if err := r.Publish(t.Context(), txnPublication(f, serial)); err != nil {
			t.Fatal(err)
		}
		kept++
		between()
		if err := r.Release(); err != nil {
			t.Fatal(err)
		}
	}
	for id := byte(100); kept < 4; id++ {
		commit(id, func() {})
	}
	counts("full", 4)
	if err := v.RoomForTransaction(); !errors.Is(err, fsapi.NoSpace) {
		t.Fatalf("full: %v", err)
	}
	if err := v.AskLedger(uid(200)); !errors.Is(err, fsapi.NoSpace) {
		t.Fatalf("full: %v", err)
	}
	kept = 1
	v.Answers(kept)
	counts("three went", 1)
	commit(110, func() { v.Answers(kept) }) // the open one counts, whether A has its answer yet or not
	if kept != 2 || v.Ledger().IDs < 2 {
		t.Fatalf("%d, %+v", kept, v.Ledger())
	}
	v.Answers(kept)
	counts("at rest", 2)
	for id := byte(120); id < 122; id++ { // aborted: A keeps nothing of them
		r := prepared(t, f, id)
		r.Discard()
		if err := r.Release(); err != nil {
			t.Fatal(err)
		}
	}
	counts("two were aborted", 4)
	if err := v.RoomForTransaction(); !errors.Is(err, fsapi.NoSpace) {
		t.Fatalf("an aborted one counts until the next answers go: %v", err)
	}
	v.Answers(kept)
	if err := v.RoomForTransaction(); err != nil {
		t.Errorf("behind that: %v", err)
	}
}
