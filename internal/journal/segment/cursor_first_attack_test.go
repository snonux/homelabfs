package segment

import (
	"context"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// Attacks of the review of the prefix check beside a trim (REVIEW-prefix-check-trim.md).

func firsts(t *testing.T, c *Cursor) (all []uint64) {
	t.Helper()
	for i := range c.VerifiedSegments() {
		v, _ := c.Verified(i)
		same, ok := c.VerifiedFrom(v.First)
		if !ok || same != v {
			t.Fatalf("segment %d: %+v, from its first %+v", i, v, same)
		}
		all = append(all, v.First)
	}
	return all
}

// First is unique and stays: for a segment that holds nothing but its OPEN, over its SEAL, over the writer's
// next segment, and over a floor in the middle of a segment or behind the last one.
func TestFirstIsUniqueAndStays(t *testing.T) {
	ctx := context.Background()
	s := testStream(1)
	sim := simulator(t, vfs.Config{}, s)
	w := mustWriter(t, sim, s, testOptions(s))
	c := NewCursor(sim, s, RecoveryOptions{})
	none := func(Entry) error { return nil }
	if err := c.Refresh(ctx, func() {}, none); err != nil {
		t.Fatal(err)
	}
	if got := firsts(t, c); !slices.Equal(got, []uint64{1}) {
		t.Fatalf("an empty open segment: %v", got)
	}
	want := []uint64{1}
	for n := range 5 { // the first one is sealed without a record
		if n > 0 {
			mustAppend(t, w, s)
		}
		if err := w.Seal(ctx); err != nil {
			t.Fatal(err)
		}
		next, _ := w.End()
		want = append(want, next+1)
		mustAppend(t, w, s)
		if err := c.Extend(ctx, none); err != nil {
			t.Fatal(err)
		}
		if got := firsts(t, c); !slices.Equal(got, want) || !slices.IsSorted(got) || len(slices.Compact(slices.Clone(got))) != len(got) {
			t.Fatalf("round %d: %v, want %v", n, got, want)
		}
	}
	r, err := Recover(ctx, sim, s, RecoveryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	inside := *r.Segments[2].Seal
	inside.Position.Sequence-- // in the middle of the third segment
	c.DropThrough(inside)
	if got := firsts(t, c); !slices.Equal(got, want[2:]) {
		t.Errorf("a floor inside a segment: %v, want %v", got, want[2:])
	}
	behind := *r.Segments[4].Seal
	behind.Position.Sequence += 100
	c.DropThrough(behind)
	if got := firsts(t, c); !slices.Equal(got, want[5:]) {
		t.Errorf("a floor behind everything: %v, want %v", got, want[5:])
	}
	for _, first := range want[:5] {
		if _, ok := c.VerifiedFrom(first); ok {
			t.Errorf("%d was dropped and is there", first)
		}
	}
	c.Invalidate()
	if _, ok := c.VerifiedFrom(want[5]); ok {
		t.Error("an invalid cursor has a segment")
	}
}
