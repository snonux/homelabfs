package restore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"strconv"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// verifyHistory verifies the closure checkpoint against the CUT digest and
// authority, then every source stream through its cut in the restored
// journals, and the checkpoint's slot mapping against those frames. A
// journal that holds a stream must verify it; at least one restored
// journal must hold each stream through its source cut.
func verifyHistory(ctx context.Context, in Input, nodes []record.UUID) (record.ClosureCheckpoint, error) {
	auth, err := record.NormalAuthorityHash(in.CheckpointInputs.Authority)
	if err != nil || auth != in.Cut.Authority {
		return record.ClosureCheckpoint{}, refuse(ReasonCheckpoint, "capture authority is not the CUT record's")
	}
	m, err := closure.VerifyObject(in.Checkpoint, *in.Cut.Checkpoint, in.CheckpointInputs)
	if err != nil {
		return record.ClosureCheckpoint{}, refuse(ReasonCheckpoint, "%v", err)
	}
	frames := map[record.NormalRef][]byte{}
	for _, sc := range m.Sources {
		held := sc.Through == 0 // an empty source cut needs no frame
		for _, n := range nodes {
			ok, err := readStream(ctx, in, n, sc, frames)
			if err != nil {
				return record.ClosureCheckpoint{}, err
			}
			held = held || ok
		}
		if !held {
			return record.ClosureCheckpoint{}, refuse(ReasonStream, "no restored journal holds stream %s through %d", sc.Stream.Origin, sc.Through)
		}
	}
	if err := closure.VerifyFrames(m, frames, in.CheckpointInputs.Predecessor); err != nil {
		return record.ClosureCheckpoint{}, refuse(ReasonCheckpoint, "%v", err)
	}
	return m, nil
}

// readStream reads one source stream from node n's restored journal and
// adds its frames through the cut. It reports whether the journal holds the
// stream from the cut's anchor through the cut. A node with no journal
// component (a control-only member outside R) holds nothing; classify
// already required every component of every restored node.
func readStream(ctx context.Context, in Input, n record.UUID, sc record.SourceCut, frames map[record.NormalRef][]byte) (bool, error) {
	backend, ok := in.Journals[n]
	if !ok {
		return false, nil
	}
	local, err := segment.ReadOriginLocal(ctx, backend, sc.Stream, in.Limits)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, refuse(ReasonStream, "node %s stream %s: %v", n, sc.Stream.Origin, err)
	}
	last := local.First + uint64(len(local.Frames)) - 1
	if len(local.Frames) == 0 || local.First > max(sc.Anchor, 1) || last < sc.Through {
		return false, nil
	}
	for i, raw := range local.Frames {
		seq := local.First + uint64(i)
		if seq > sc.Through {
			break
		}
		ref, err := record.NormalReference(raw)
		if err != nil || ref.Stream != sc.Stream || ref.Sequence != seq {
			return false, refuse(ReasonStream, "node %s stream %s frame %d does not decode in place", n, sc.Stream.Origin, seq)
		}
		frames[ref] = raw
	}
	return true, nil
}

// verifyCoordination binds the restored coordination export.
func verifyCoordination(in Input, f setFacts) error {
	d := sha256.Sum256(in.Coordination)
	c := f.manifest.Coordination
	if hex.EncodeToString(d[:]) != c.SHA256 || strconv.Itoa(len(in.Coordination)) != c.Length {
		return refuse(ReasonCoordination, "coordination export differs from the manifest")
	}
	return nil
}
