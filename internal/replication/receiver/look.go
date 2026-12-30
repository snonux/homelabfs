package receiver

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// The copies of a node whose receiver was never opened (task ad5, T9). A node that a takeover stopped
// and that was started again opens none, and has to say all the same what it has.

// LookedCopy is a copy as LookAtCopies found it. Err says why nobody may rest on it, with what can be read
// of it in Source, or nil. Left is how many of its frames were not verified yet when the time was over.
type LookedCopy struct {
	Stream record.OriginStream
	Source *segment.OriginSource
	Err    error
	Left   uint64
}

// maxLooked bounds the copies of one look. More are an error, never left out.
const maxLooked = 4096

var (
	errLookConflict = errors.New("in conflict: the origin sent other bytes at a position that it has")
	errLookResync   = errors.New("a resync put its beginning there, and only an open tells whether that was finished")
)

// LookAtCopies reads every copy of a's one volume at node self and changes nothing: it makes no
// directory, syncs nothing and sets nothing aside. A copy with a cut end is read up to its last whole
// frame, as an open would go on from there. Whether the copies have all that self confirmed is for the
// caller to compare: that is in the own streams and in the closure checkpoint. An error says that there may
// be more copies than these. The caller excludes a receiver on b, as for segment.LookAtOriginSource. looks has what earlier
// calls verified, and takes what this one does.
func LookAtCopies(ctx context.Context, b segment.Backend, a record.NormalAuthority, self record.UUID, limits segment.OriginLimits, looks *segment.OriginLooks) ([]LookedCopy, error) {
	if len(a.Volumes) != 1 {
		return nil, fmt.Errorf("receiver: a look at the copies of %d volumes, not one", len(a.Volumes))
	}
	b = segment.ReadOnly(b)
	v := a.Volumes[0]
	base := record.OriginStream{Cluster: a.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch}
	origins, err := listNames(ctx, b, volumeDirectory(base))
	if err != nil {
		return nil, err
	}
	var out []LookedCopy
	for _, o := range origins {
		dir := volumeDirectory(base) + "/" + o
		origin, err := parseUUID(o)
		if err == nil && (origin == self || !slices.Contains(a.Admitted, origin)) {
			continue // as in Receiver.discover: nobody uses these
		}
		journals, lerr := listNames(ctx, b, dir)
		if err := errors.Join(err, lerr); err != nil {
			return nil, fmt.Errorf("receiver: the copies in %s are not known: %w", dir, err)
		}
		for _, j := range journals {
			s, err := parseStream(base, o, j)
			if err != nil || replicaDirectory(s) != dir+"/"+j {
				return nil, fmt.Errorf("receiver: %s/%s is no copy of a journal", dir, j)
			}
			if len(out) == maxLooked {
				return nil, fmt.Errorf("receiver: more than %d copies: %w", maxLooked, segment.ErrLimit)
			}
			out = append(out, LookedCopy{Stream: s})
		}
	}
	for i := range out {
		out[i].look(ctx, b, limits, looks)
	}
	return out, nil
}

func (c *LookedCopy) look(ctx context.Context, b segment.Backend, limits segment.OriginLimits, looks *segment.OriginLooks) {
	if c.Source, _, c.Err = looks.Look(ctx, replicaBackend{b}, c.Stream, limits); c.Err != nil {
		c.Left = looks.Left(c.Stream)
		return
	}
	if n := c.Source.Anchors(); len(n) > 0 && n[len(n)-1].Basis == segment.AnchorResync {
		c.Err = errLookResync
		return
	}
	kept, err := listNames(ctx, b, quarantineRoot+"/"+streamSuffix(c.Stream))
	if c.Err = err; len(kept) > 0 {
		c.Err = errLookConflict
	}
}

// HasCopy reports whether the exact frame ref is in this node's copy of its stream (segment.HasOriginFrame).
func HasCopy(ctx context.Context, b segment.Backend, ref record.NormalRef) (bool, error) {
	return segment.HasOriginFrame(ctx, replicaBackend{b}, ref)
}

// FindCopyCutEnd is segment.FindOwnCutEnd for the copy of stream at a node whose receiver is not open. It changes nothing.
func FindCopyCutEnd(ctx context.Context, b segment.Backend, stream record.OriginStream, limits segment.OriginLimits) (*segment.OwnCutEnd, error) {
	return segment.FindOwnCutEnd(ctx, replicaBackend{segment.ReadOnly(b)}, stream, limits)
}
