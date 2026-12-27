package closure

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The serials of earlier authorities come from the recovered history, those of the view's
// own from its frames, whatever the history says of it.
func TestHighestSerialsOfEarlierAuthorities(t *testing.T) {
	own, before, after := record.AuthoritySerial{Authority: record.Hash{5}, Serial: 7}, record.AuthoritySerial{Authority: record.Hash{1}, Serial: 3}, record.AuthoritySerial{Authority: record.Hash{9}, Serial: 2}
	seen := []record.AuthoritySerial{own}
	higher := own
	higher.Serial++
	for _, facts := range [][]record.AuthoritySerial{{after, before}, {after, own, before}, {before, after, higher}} {
		if got := withEarlier(seen, facts); !slices.Equal(got, []record.AuthoritySerial{before, own, after}) {
			t.Fatalf("%+v: %+v", facts, got)
		}
	}
	if got := withEarlier(seen, nil); !slices.Equal(got, seen) {
		t.Fatalf("without facts: %+v", got)
	}
}
