package normalnode

// The promises that this node's own journals carry (P3, task ad5, T8; docs/spec/Takeover/13-building-the-messages.md,
// "The node's own stream promises"). A report names the promise that it was sealed under, and the promise was in the
// control directory before. So a journal that knows of a later one than the directory says that the directory was put
// back, and the store quarantines the floor (promise.Store.Startup).

import (
	"context"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// streamPromises are those that close reports of this node under a carry, read once in a launch: what this launch
// writes itself it has promised itself. A journal that cannot be read is an error, as nobody knows then what is in it.
// A cut end is none: the frame there was not whole, and those before it are read.
func (n *Node) streamPromises(ctx context.Context, a record.NormalAuthority) ([]record.TransitionPromise, error) {
	hash, err := record.NormalAuthorityHash(a)
	if err != nil || n.journal == nil {
		return nil, err
	}
	t := n.takeover
	if out, ok := t.promisesOf(hash); ok {
		return out, nil
	}
	backend := segment.ReadOnly(n.journal)
	streams, err := EarlierStreams(ctx, backend, a, n.lifetime.Identity().Node, record.UUID{})
	if err != nil {
		return nil, err
	}
	var out []record.TransitionPromise
	for _, stream := range streams {
		more, err := promisesIn(ctx, backend, stream, hash)
		if err != nil {
			return nil, fmt.Errorf("own journal %s, which may name a promise: %w", stream.Journal, err)
		}
		out = append(out, more...)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.streams == nil {
		t.streams = map[record.Hash][]record.TransitionPromise{}
	}
	t.streams[hash] = out
	return out, nil
}

func (t *takeoverStart) promisesOf(hash record.Hash) (out []record.TransitionPromise, ok bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	out, ok = t.streams[hash]
	return slices.Clone(out), ok
}

func promisesIn(ctx context.Context, backend segment.Backend, stream record.OriginStream, hash record.Hash) (out []record.TransitionPromise, err error) {
	src, _, err := segment.LookAtOriginSource(ctx, backend, stream, segment.OriginLimits{})
	if err != nil {
		return nil, err
	}
	_, err = src.EachBack(ctx, func(raw []byte, ref record.NormalRef) (bool, error) {
		if ref.Kind != record.NormalCloseKind {
			return true, nil
		}
		r, err := record.DecodeNormal(raw)
		if err != nil {
			return false, err
		}
		if c, ok := r.Payload.(record.OriginCloseReport); ok && c.Promise.PredecessorAuthority == hash {
			out = append(out, c.Promise)
		}
		return true, nil
	})
	return out, err
}
