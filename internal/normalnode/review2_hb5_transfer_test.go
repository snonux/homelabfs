package normalnode

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// Second look at the transfer from files (02da98de9), my own attacks. Two tests
// failed on that commit and each showed a finding: EndOfDamageWhenTheCheckpointMoved and
// RoleChangeDuringABusyHolder. Both are fixed since.

// Two holders of a baseline that names claim artifacts, one taking over from the other at
// each point of its scan, asked in turns. Both list and serve the claim artifacts.
func TestReview2SharedBaselineStillNamesItsClaims(t *testing.T) {
	disk, d, manifest, files, path := largeBaseline(t, 4580)
	for at := range 6 {
		var hs []*receiver.StageFiles
		for range 2 {
			h, err := receiver.NewStageFiles(disk, d, manifest, path)
			if err != nil {
				t.Fatal(err)
			}
			hs = append(hs, h)
		}
		ask := func(h *receiver.StageFiles, name string) receiver.StageCode {
			c, err := h.Piece(t.Context(), receiver.StageRequest{Checkpoint: d, Part: receiver.PartChunk, Artifact: name, Count: 1}, func() bool { return false })
			if err != nil || c.Code == receiver.StageOK && !bytes.Equal(c.Data, files[name][:min(len(files[name]), 4<<20)]) {
				t.Fatalf("shared after %d requests, %q: %v, code %d", at, name, err, c.Code)
			}
			return c.Code
		}
		var names []string
		for name := range files {
			names = append(names, name)
		}
		for i := range at {
			ask(hs[0], names[i%len(names)])
		}
		hs[1].Share(hs[0])
		for _, name := range names {
			for tries := 0; ; tries++ {
				a, b := ask(hs[0], name), ask(hs[1], name)
				if a == receiver.StageOK && b == receiver.StageOK {
					break
				}
				if tries > 8 {
					t.Fatalf("shared after %d requests, %q: codes %d, %d", at, name, a, b)
				}
			}
		}
	}
}

// A shelf with an unfinished scan is kept longer but not for ever, whenever the timer runs
// out beside requests, and nothing is left behind the end.
func TestReview2UnfinishedShelfEnds(t *testing.T) {
	b := newBigHolderNet(t)
	d := b.slow(0)
	a := b.tr[roleA]
	c := a.catchUp
	ask := func(more bool) receiver.StageCode {
		a.staging <- struct{}{}
		defer func() { a.keepShelf(20 * time.Millisecond); <-a.staging }()
		return a.holdPiece(t.Context(), receiver.StageRequest{Checkpoint: b.d, Part: receiver.PartTable, Artifact: b.ref.Name, Count: 1}, func() bool { return more }).Code
	}
	kept := func() int { a.staging <- struct{}{}; defer func() { <-a.staging }(); return len(a.shelf.held) }
	if ask(false) != receiver.StageBusy {
		t.Fatal("no scan")
	}
	time.Sleep(80 * time.Millisecond)
	if kept() != 1 {
		t.Fatal("an unfinished scan went after the short time")
	}
	b.await("the end of the unfinished one", func() bool { return kept() == 0 })
	for i := range 60 { // the timer runs out about when a request comes
		ask(i%3 == 0)
		time.Sleep(time.Duration(17+i%7) * time.Millisecond)
	}
	b.await("the end after many requests", func() bool { return kept() == 0 })
	ask(false)
	a.close()
	if kept() != 0 || c == nil {
		t.Fatal("kept behind the end")
	}
	time.Sleep(50 * time.Millisecond)
	if n, _ := d.read(); n == 0 || kept() != 0 {
		t.Fatal(n)
	}
}

// S1. A damaged artifact is asked for under each new checkpoint that names it. When it is
// mended, the newest checkpoint is served and the old ones are not asked for again: the
// end of the damage is never reported.
func TestReview2EndOfDamageWhenTheCheckpointMoved(t *testing.T) {
	b := newBigHolderNet(t)
	b.slow(0)
	a := b.tr[roleA]
	ended := 0
	report := a.report
	a.report = func(op string, peer record.UUID, err error) {
		if op == "stage files" && err == nil {
			ended++
		}
		report(op, peer, err)
	}
	ask := func() receiver.StageCode {
		a.staging <- struct{}{}
		defer func() { <-a.staging }()
		return a.holdPiece(t.Context(), receiver.StageRequest{Checkpoint: b.d, Part: receiver.PartTable, Artifact: b.ref.Name, Count: 1}, func() bool { return true }).Code
	}
	name := "artifact-" + hexOf(b.ref.SHA256)
	was := b.change(t, name, 7, b.baseline[7]^1)
	for range 3 {
		if c := ask(); c != receiver.StageNotHeld {
			t.Fatal(c)
		}
		b.next(t)
	}
	b.change(t, name, 7, was)
	if c := ask(); c != receiver.StageOK {
		t.Fatal(c)
	}
	if ended != 1 {
		t.Fatalf("the mended artifact is served, and its end was reported %d times; %d parts still count as damaged", ended, len(a.shelf.damaged))
	}
}

// S2. The holder is busy, and B's authority is replaced meanwhile. The fetch, and with it
// the only goroutine that would end the old round (CatchUp.step), waits on.
func TestReview2RoleChangeDuringABusyHolder(t *testing.T) {
	limits := stageLimitsOf(time.Second)
	h := newOddHolder(t, limits, func(ctx context.Context, h *oddHolder, corr record.UUID, _ record.StageRequest) {
		c := oddPiece(0, 0)
		c.Code = uint16(receiver.StageBusy)
		h.send(ctx, corr, c)
	})
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(t.Context())
	go func() { done <- h.fetch(ctx) }()
	<-h.asked
	r := h.b.repl
	r.mu.Lock()
	r.hash, r.generation = record.Hash{0xab}, r.generation+1
	r.mu.Unlock()
	select {
	case err := <-done:
		if !errors.Is(err, errStageRole) {
			t.Fatal(err)
		}
	case <-time.After(5 * limits.silence):
		t.Fatalf("the fetch goes on under a replaced authority, for up to %v", limits.busy)
	}
	for len(h.asked) > 0 {
		<-h.asked
	}
	go func() { done <- h.fetch(ctx) }()
	<-h.asked
	cancel() // the end of the service ends one too
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, ErrNotReady) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ctx does not end a fetch of a busy holder")
	}
}
