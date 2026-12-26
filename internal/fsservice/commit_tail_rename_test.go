package fsservice

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/segment"
)

// TestPrefixCheckWaitsForSealRename (m55): a commit's append can seal the
// open segment and rename it before the commit reads the new frames back
// and moves the cursor to the sealed name. A background recheck of that
// segment in between finds the old name missing. It must wait for the
// commit and recheck under the sealed name, not fail closed on a journal
// nobody damaged (found by the full suite after A6: TestCommitTailDamageFound
// failed with "op 6: UNAVAILABLE ... 00000000000000000001-open.hfj missing").
func TestPrefixCheckWaitsForSealRename(t *testing.T) {
	x := newTailFixture(t, PrefixCheck{Pass: time.Hour})
	tail := &x.service.tail
	tail.mu.Lock()
	first, ok := tail.cursor.Verified(0)
	tail.mu.Unlock()
	if !ok || first.Sealed {
		t.Fatalf("first segment %+v (verified %t), want it open", first, ok)
	}
	result := make(chan error, 1)
	triggered := false
	tail.stage = func(stage string) error {
		if stage != "appended" || triggered {
			return nil
		}
		f, err := x.c.Source.Open(t.Context(), first.Name, os.O_RDONLY, 0)
		if err == nil {
			_ = f.Close()
			return nil
		}
		// The append sealed and renamed the first segment; the cursor
		// still names it open until this commit's advance.
		triggered = true
		go func() { result <- x.service.checkSegment(context.Background(), first.First, noWait) }()
		select {
		case err := <-result:
			result <- err // decided before the commit's advance
		case <-time.After(200 * time.Millisecond):
		}
		return nil
	}
	for i := 1; i <= 400 && !triggered; i++ {
		x.writeCommit(x.handle, i)
	}
	if !triggered {
		t.Fatal("no commit sealed the first segment in 400 commits")
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("recheck of a segment sealed by a commit in flight: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("recheck did not finish after the commit")
	}
	tail.stage = nil
	tail.mu.Lock()
	sealed, _ := tail.cursor.Verified(0)
	tail.mu.Unlock()
	if !sealed.Sealed || sealed.Name == first.Name {
		t.Fatalf("cursor after the commit: %+v, want the sealed name", sealed)
	}
	if err := x.service.checkSegment(t.Context(), first.First, noWait); err != nil {
		t.Fatalf("recheck of the sealed segment: %v", err)
	}
}

func noWait(context.Context) error { return nil }

// TestPrefixCheckRemovedSegmentStillBlocks (m55 review round 2): the
// wait for a commit in flight must not excuse a file that is really gone.
// A sealed verified segment removed behind the service, with no commit in
// flight and the cursor unchanged, fails the recheck with ErrPrefixChanged.
func TestPrefixCheckRemovedSegmentStillBlocks(t *testing.T) {
	x := newTailFixture(t, PrefixCheck{Pass: time.Hour})
	tail := &x.service.tail
	verified := func() segment.VerifiedSegment {
		tail.mu.Lock()
		defer tail.mu.Unlock()
		v, _ := tail.cursor.Verified(0)
		return v
	}
	for i := 1; i <= 400 && !verified().Sealed; i++ {
		x.writeCommit(x.handle, i)
	}
	first := verified()
	if !first.Sealed {
		t.Fatal("no commit sealed the first segment in 400 commits")
	}
	if err := x.checkSegmentNow(first.First); err != nil {
		t.Fatalf("recheck of the intact sealed segment: %v", err)
	}
	if err := x.sim.Unlink(t.Context(), first.Name); err != nil {
		t.Fatal(err)
	}
	if err := x.checkSegmentNow(first.First); !errors.Is(err, segment.ErrPrefixChanged) {
		t.Fatalf("recheck of a removed sealed segment: %v, want ErrPrefixChanged", err)
	}
}

func (x *tailFixture) checkSegmentNow(first uint64) error {
	return x.service.checkSegment(x.t.Context(), first, noWait)
}
