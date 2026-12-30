package normalnode

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/storage"
)

// Where a recovery begins (docs/spec/Transactions/12-a-checkpoint-while-a-runs.md, item 16): at the last start
// on which all nodes of its authority agreed, of all the disks that are read. What lies below it may be trimmed.

// errNoStart refuses a recovery over a journal that was trimmed where no start that was handed in covers it.
var errNoStart = fmt.Errorf("WAITING(start): no start that all nodes agreed on covers what was trimmed: %w", fsapi.Unavailable)

// keptStarts are the starts that one node keeps, as keepstore.Starts has them.
type keptStarts interface {
	Agreed() (keepstore.KeptStart, bool)
	LoadDigest(ctx context.Context, digest record.Hash) (*origintxn.Start, []storage.Snapshot, bool, error)
}

// beginAt is the start with that digest from the first node that has it whole, with its images. The digest vouches for
// both, so it does not matter which one that is.
func (e runEvidence) beginAt(ctx context.Context, digest record.Hash) (*origintxn.Start, []storage.Snapshot, error) {
	var bad error
	for _, s := range e.Starts {
		start, images, ok, err := s.LoadDigest(ctx, digest)
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		if ok && err == nil {
			return start, images, nil
		}
		bad = errors.Join(bad, err)
	}
	if bad != nil {
		bad = fmt.Errorf(". One that has it cannot read it: %w", bad)
	} else {
		bad = errors.New(". None has it")
	}
	return nil, nil, fmt.Errorf("WAITING(start): the recovery begins at start %x, and no disk that was handed in gives it: %w%w", digest[:4], fsapi.Unavailable, bad)
}

// agreedStart is the last start on which the nodes agreed, of all that were handed in, and nil for none. One node
// learns of it later than another, and each trims only below the one that it knows, so no journal is trimmed above this one.
// A start that is kept and not agreed is one node's word, and is passed over.
func (e runEvidence) agreedStart(ctx context.Context) (*origintxn.Start, []storage.Snapshot, error) {
	place := map[record.Hash]int{}
	for i, a := range e.Predecessors {
		hash, err := record.NormalAuthorityHash(a)
		if err != nil {
			return nil, nil, err
		}
		place[hash] = i
	}
	var last keepstore.KeptStart
	for i, s := range e.Starts {
		k, ok := s.Agreed()
		if !ok {
			continue
		}
		at, known := place[k.Authority]
		if !known {
			return nil, nil, fmt.Errorf("store %d of the starts has one of authority %x, which the control root does not name: %w", i, k.Authority[:4], fsapi.Stale)
		}
		switch {
		case last.Digest == (record.Hash{}), at > place[last.Authority], at == place[last.Authority] && k.Serial > last.Serial:
			last = k
		case at == place[last.Authority] && k.Serial == last.Serial && k.Digest != last.Digest:
			return nil, nil, fmt.Errorf("two nodes agreed on two starts at slot %d of authority %x: %w", k.Serial, k.Authority[:4], fsapi.Stale)
		}
	}
	if last.Digest == (record.Hash{}) {
		return nil, nil, nil
	}
	return e.beginAt(ctx, last.Digest)
}

// raiseTo takes in what the start says of the serials of frames that no journal has any more.
func raiseTo(highest map[record.Hash]uint64, start *origintxn.Start) {
	if start == nil {
		return
	}
	for _, h := range start.Checkpoint.Mixed.Highest {
		highest[h.Authority] = max(highest[h.Authority], h.Serial)
	}
}

// startsBefore reports whether a journal of stream that begins at frame first is whole for a recovery from start: the
// frame at the cut stays at every trim, so it has to be there.
func startsBefore(start *origintxn.Start, stream record.OriginStream, first uint64) bool {
	if first == 1 || start == nil {
		return first == 1
	}
	i := slices.IndexFunc(start.Checkpoint.Manifest.Sources, func(c record.SourceCut) bool { return c.Stream == stream })
	return i >= 0 && first <= start.Checkpoint.Manifest.Sources[i].Through
}
