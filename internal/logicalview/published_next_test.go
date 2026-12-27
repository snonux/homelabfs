package logicalview

import (
	"context"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/storage"
)

// A suffix has its claims or a way to build them, never both, and the number
// of claims must reach exactly from the cut to the frontier.
func TestPublishedSuffixLength(t *testing.T) {
	next := func(context.Context, int, storage.Image) (Claim, error) { return Claim{}, nil }
	at := func(n uint64) record.SelectedRef { return record.SelectedRef{Slot: record.OrderedSlot{Serial: n}} }
	for name, c := range map[string]struct {
		suffix PublishedSuffix
		want   int
		ok     bool
	}{
		"claims":        {PublishedSuffix{Through: at(5), Claims: make([]Claim, 2)}, 2, true},
		"too few":       {PublishedSuffix{Through: at(5), Claims: make([]Claim, 1)}, 0, false},
		"next":          {PublishedSuffix{Through: at(5), Next: next}, 2, true},
		"both":          {PublishedSuffix{Through: at(5), Claims: make([]Claim, 2), Next: next}, 0, false},
		"empty":         {PublishedSuffix{Through: at(3), Next: next}, 0, true},
		"behind":        {PublishedSuffix{Through: at(2), Next: next}, 0, false},
		"no way to get": {PublishedSuffix{Through: at(5)}, 0, false},
	} {
		if n, ok := c.suffix.length(at(3).Slot); n != c.want || ok != c.ok {
			t.Errorf("%s: %d, %v", name, n, ok)
		}
	}
}
