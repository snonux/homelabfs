package normalnode

import (
	"context"
	"fmt"
	"maps"
	"sync"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/retention"
)

// This file is A's journals as the Machine's row of certificates needs them (r15 slice
// 4d-4; docs/spec/Transactions/06-one-order-joining.md, item 4). No daemon uses it.

// JournalCertificates reads certificates back from A's own open journals. It implements
// sequencer.CertificateReader.
type JournalCertificates struct {
	// Journal is the open journal of one of A's streams, or nil.
	Journal func(record.OriginStream) *segment.OriginSource
}

// Certificate implements sequencer.CertificateReader. Only what lies below the trim, or
// another whole frame in its place, is gone for good; every other failure may pass.
func (j JournalCertificates) Certificate(ref record.NormalRef) ([]byte, error) {
	src := j.Journal(ref.Stream)
	if src == nil {
		return nil, fmt.Errorf("normalnode: A's journal of volume %v is not open", ref.Stream.Volume)
	}
	raw, err := src.Read(context.Background(), ref)
	if err != nil && src.Lacks(ref, err) {
		return nil, fmt.Errorf("%w: %w", sequencer.ErrCertificateGone, err)
	}
	return raw, err
}

// CertificateStop is what the trim of A's streams must leave for B: the Machine sets it
// (sequencer.RunInputs.Stop), and each trim of an own stream asks for its pin. The zero
// value lets everything go.
//
// A pass asks once, before it decides. What the Machine adds later is newer than every
// frame that pass knows, and what it has does not go up without B's answer.
type CertificateStop struct {
	mu   sync.Mutex
	from map[record.OriginStream]uint64
}

// Stop returns the function for the Machine whose streams of each volume stream gives. A
// later Machine of another authority has other streams and does not end these. release drops
// what the Machine left, when its role is released; nothing it says afterwards counts.
func (c *CertificateStop) Stop(stream func(volume record.UUID) record.OriginStream) (set func(map[record.UUID]uint64), release func()) {
	mine, released := map[record.OriginStream]uint64{}, false
	drop := func() {
		for s := range mine {
			delete(c.from, s)
		}
		clear(mine)
	}
	set = func(first map[record.UUID]uint64) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if released {
			return
		}
		if c.from == nil {
			c.from = map[record.OriginStream]uint64{}
		}
		drop()
		for v, n := range first {
			mine[stream(v)] = n
		}
		maps.Copy(c.from, mine)
	}
	return set, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		drop() // in one step with the mark
		released = true
	}
}

// pins are those of stream. B's order is what they recover, so the floor is RECOVERY's.
func (c *CertificateStop) pins(stream record.OriginStream) []retention.Pin {
	c.mu.Lock()
	defer c.mu.Unlock()
	n, ok := c.from[stream]
	if !ok {
		return nil
	}
	return []retention.Pin{{Category: retention.CategoryRecovery, Stream: stream, From: n, ID: "certificates that B lacks"}}
}
