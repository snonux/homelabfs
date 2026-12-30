package receiver

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Serials start again with each authority, so they rank the stages of one chain only.
func TestASerialRanksOnlyWithinItsAuthority(t *testing.T) {
	t.Parallel()
	before, now := record.Hash{1}, record.Hash{2}
	for _, c := range []struct {
		name       string
		stage, top record.Hash
		serial     uint64
		want       bool
	}{
		{"an earlier one of the chain", now, now, 1, true},
		{"a later one of the chain", now, now, 3, false},
		{"one of an earlier authority", before, now, 1, true},
		{"the first one of this authority", now, before, 1, false},
		{"two of an earlier authority", before, before, 1, true},
	} {
		got := superseded(record.ReplicaPolicy{Authority: c.stage, Serial: c.serial}, record.ReplicaPolicy{Authority: c.top, Serial: 2}, now)
		if got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}
