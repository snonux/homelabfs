// Package startproof makes the start of a recovery inside an authority that still runs, from what a node
// has durably itself (docs/spec/Transactions/12-a-checkpoint-while-a-runs.md, item 14).
package startproof

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/storage"
)

// ErrNoPlace says that no start can be made at a slot, and that one at another slot can.
var ErrNoPlace = errors.New("no start can be made at this slot")

// Make makes the start at slot serial of the authority in.Evidence.Successor, which still
// runs, with its images. in is that of fsservice.RecoverTransactionPrefix: what the authority began from, or
// the last start that this node proved with the images of that one, and the authority's own frames as
// they are durable here. Frames behind the slot, and those below a start, may be among them.
//
// All of the start comes from the slots up to there and from what in begins at. So each node that
// begins at the same makes the same start, with the same digest, whenever it does and whatever else
// it has by then (docs/spec/Transactions/12-a-checkpoint-while-a-runs.md, item 14).
//
// The start names the one that in begins at as its predecessor, also one in an earlier authority.
// ErrNoPlace: the history is right, but a transaction is open there, the closure's affinity is not
// whole, or a volume has no slot yet. Any other error is one of the evidence.
func Make(ctx context.Context, in fsservice.TransactionRecovery, serial uint64) (*origintxn.Start, []storage.Snapshot, error) {
	from := in.Evidence.Start
	p, err := origintxn.PrefixAt(in.Evidence.Successor, from, in.Evidence.Journals, serial)
	if err != nil {
		return nil, nil, class(err)
	}
	if in.Evidence.Journals, err = p.Within(in.Evidence.Successor, in.Evidence.Journals); err != nil {
		return nil, nil, class(err)
	}
	prefix, err := fsservice.RecoverTransactionPrefix(ctx, in, p)
	if err != nil {
		return nil, nil, noPlace(err)
	}
	facts, err := prefix.StartFacts()
	if err != nil {
		return nil, nil, noPlace(err)
	}
	v := closure.View{Authority: in.Evidence.Successor, Cut: p.Cut}
	for _, s := range p.Sources {
		stream := closure.Stream{Stream: s.Stream, Anchor: s.Anchor}
		if stream.Frames, err = framesOf(in.Evidence.Journals, s); err != nil {
			return nil, nil, err
		}
		v.Streams = append(v.Streams, stream)
	}
	meta := startMeta(p.Cut, facts)
	inside := from != nil && from.Checkpoint.Manifest.Authority == p.Cut.Slot.Authority
	if inside {
		meta.Start = &from.Checkpoint
	}
	cp, err := closure.CaptureMixed(v, meta, facts)
	if errors.Is(err, closure.ErrNoCut) {
		return nil, nil, fmt.Errorf("%w: %w", ErrNoPlace, err)
	}
	if err != nil {
		return nil, nil, err
	}
	if from != nil && !inside {
		cp.Manifest.Predecessor = &from.Digest // the capture knows no start of another authority
	}
	s, err := prefix.StartInside(cp)
	if err != nil {
		return nil, nil, err
	}
	return s, prefix.Images(), nil
}

// class gives an error of the evidence the class that fsservice gives it.
func class(err error) error {
	if errors.Is(err, origintxn.ErrWaiting) {
		return fmt.Errorf("%w: %w", fsapi.Unavailable, err)
	}
	return fmt.Errorf("%w: %w", fsapi.Stale, err)
}

// noPlace marks what a prefix refuses for the slot alone.
func noPlace(err error) error {
	if errors.Is(err, fsapi.Unsupported) {
		return fmt.Errorf("%w: %w", ErrNoPlace, err)
	}
	return err
}

// framesOf are the frames of one stream within its cut, in their order. The prefix found each of them.
func framesOf(journals []origintxn.Journal, s record.SourceCut) ([][]byte, error) {
	out := make([][]byte, s.Through-s.Anchor+1)
	for _, j := range journals {
		for _, raw := range j.Frames {
			ref, err := record.NormalReference(raw)
			if err != nil {
				return nil, err
			}
			if ref.Stream == s.Stream {
				out[ref.Sequence-s.Anchor] = raw
			}
		}
	}
	return out, nil
}

// startMeta fills what a manifest must have and nobody reads of a start: it names its images and
// operations itself (record.MixedStart). It is the same on each node, since the digest has it too.
// The artifact that Baseline names is the list of the images' digests, and is stored nowhere.
func startMeta(cut record.SelectedRef, facts record.MixedChain) closure.Meta {
	var list bytes.Buffer
	for _, x := range facts.Start.Images {
		list.Write(x.Volume[:])
		list.Write(x.SHA256[:])
	}
	sum := sha256.Sum256(list.Bytes())
	name := func(what string) record.Hash {
		return sha256.Sum256(slices.Concat([]byte("HFS start "+what), cut.Slot.Authority[:], fmt.Append(nil, cut.Slot.Serial), sum[:], facts.Start.Operations.SHA256[:]))
	}
	id := name("checkpoint")
	return closure.Meta{Checkpoint: record.UUID(id[:16]), Catalog: name("catalog"), Payload: name("payload"), Ledgers: name("ledgers"),
		Baseline: record.ArtifactRef{Name: "start-images", Length: uint64(list.Len()), SHA256: sum, ChunkSize: record.ClosureChunkSize, ChunkRoot: sha256.Sum256(sum[:])}}
}
