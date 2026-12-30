package keepstore

import (
	"bytes"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// What a store keeps under its limit can be given to another store with the same limit.
func TestReview6e4WhatIsKeptCanBeTaken(t *testing.T) {
	all := longChain(t)
	big := newKeeper(t, disk(t, 1, vfs.Lose))
	keepAll(t, big.starts, all[0])
	_, parts, err := big.starts.partsFor(t.Context(), all[0].Digest)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range parts {
		t.Log(p.name[:12], len(p.raw))
	}
	limit := big.starts.bytes
	t.Logf("%d files, %d bytes with the note, %d by the count", len(parts), limit, len(parts)*fileCost)
	d := disk(t, 2, vfs.Lose)
	a := keeper{openStarts(t, d, StartLimits{Limits: Limits{Bytes: limit}}), openTakeovers(t, d, Limits{})}
	keepAll(t, a.starts, all[0])
	agree(t, a.starts, all[0])
	raw := a.give(t, 1)
	e := disk(t, 3, vfs.Lose)
	b := keeper{openStarts(t, e, StartLimits{Limits: Limits{Bytes: limit}}), openTakeovers(t, e, Limits{})}
	if err := Take(t.Context(), bytes.NewReader(raw), hashOf(t, authority(1)), b.takeovers, b.starts); errors.Is(err, ErrFull) {
		t.Errorf("a store of %d bytes keeps the start, and another one with that limit refuses it: %v", limit, err)
	}
}
