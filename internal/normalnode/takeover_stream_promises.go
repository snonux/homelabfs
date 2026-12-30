package normalnode

// The promises that this node's own journals carry (P3, task ad5, T8; docs/spec/Takeover/13-building-the-messages.md,
// "The node's own stream promises"). A report names the promise that it was sealed under, and the promise was in the
// control directory before. So a journal that knows of a later one than the directory says that the directory was put
// back, and the store quarantines the floor (promise.Store.Startup).

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/promise"
)

// unreadStreams is a look that did not read every own journal. It is made again after the pauses of a look for earlier
// data, and of damage only at the next start: each reads all of them.
type unreadStreams struct {
	earlierFinding
	found []record.TransitionPromise // what the others say
	holds bool                       // etcd has an attempt whose promise can be in what was not read
}

// ownStreams is what the own journals say to the floor. asked is why etcd did not say whether an attempt can have had a
// promise that only an unread journal knows, and sent when it was asked. unread is that journal if one can.
type ownStreams struct {
	promises []record.TransitionPromise
	asked    error
	sent     time.Time
	unread   error
}

// readOwnStreams is streamPromises for the floor. A journal that does not read must not keep the node out for good, as a
// power cut can leave one: who promises an attempt was asked under its reservation, so if etcd has none above the
// authority there was no promise. Coordination.md has the reservation outlive its attempt.
func (n *Node) readOwnStreams(ctx context.Context, a record.NormalAuthority) (out ownStreams, err error) {
	promises, bad := n.streamPromises(ctx, a)
	out.promises = promises
	if bad == nil {
		return out, nil
	}
	if ctx.Err() != nil {
		return out, bad
	}
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return out, err
	}
	out.sent = time.Now()
	may, err := n.mayHavePromised(ctx, a)
	switch {
	case err != nil:
		out.asked = fmt.Errorf("the reservations, as an own journal cannot be read (%w): %w", bad, err)
	case may:
		out.unread = bad
	}
	t := n.takeover
	t.mu.Lock()
	defer t.mu.Unlock()
	if err == nil && t.unread.hash == hash {
		t.unread.holds = may
	}
	if err == nil && !may { // no later attempt has a promise in what an earlier launch wrote
		t.keepStreams(hash, promises)
	}
	return out, nil
}

// mayHavePromised asks etcd whether an attempt ever reserved a volume above a, other than the one whose promise the
// control directory has. Each reservation of a volume is above those before it, and none is taken away.
func (n *Node) mayHavePromised(ctx context.Context, a record.NormalAuthority) (bool, error) {
	for _, v := range a.Volumes {
		rec, err := n.takeover.attempts.GetReservation(ctx, v.Volume)
		if errors.Is(err, coord.ErrNotFound) {
			continue
		}
		if err != nil {
			return false, err
		}
		h := rec.Reservation.History
		if h.Generation == v.Generation && h.Epoch <= v.Epoch {
			continue
		}
		f, err := n.promises.Floor(promise.Lineage{Cluster: a.Cluster, Generation: a.RecoveryGeneration, Volume: v.Volume})
		epoch, term := f.Effective()
		if err != nil || f.Promise == nil || f.Promise.Transition != rec.Reservation.Attempt || f.Promise.Epoch != epoch || f.Promise.Term != term ||
			epoch != h.Epoch || term != h.CoordinatorTerm {
			return true, nil
		}
	}
	return false, nil
}

// ownJournalHolds reports whether the last look at a found a journal that holds the floor.
func (t *takeoverStart) ownJournalHolds(a record.NormalAuthority) bool {
	hash, err := record.NormalAuthorityHash(a)
	t.mu.Lock()
	defer t.mu.Unlock()
	return err == nil && t.unread.hash == hash && t.unread.holds
}

// streamPromises are those that close reports of this node under a carry, read once in a launch: what this launch
// writes itself it has promised itself. With an error a journal could not be read, and nobody knows what is in it; the
// promises are those of the others. A cut end is none: the frame there was not whole, and those before it are read.
func (n *Node) streamPromises(ctx context.Context, a record.NormalAuthority) ([]record.TransitionPromise, error) {
	hash, err := record.NormalAuthorityHash(a)
	if err != nil || n.journal == nil {
		return nil, err
	}
	t := n.takeover
	if out, ok, err := t.promisesOf(hash); ok {
		return out, err
	}
	out, err := promisesOnDisk(ctx, segment.ReadOnly(n.journal), a, hash, n.lifetime.Identity().Node)
	if err != nil && ctx.Err() != nil {
		return out, err // the look did not end, which says nothing of a journal
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if err == nil {
		t.keepStreams(hash, out)
		return out, nil
	}
	if t.unread.hash != hash {
		t.unread = unreadStreams{}
	}
	t.unread.keep(hash, err, !errors.Is(err, segment.ErrCorrupt))
	t.unread.found = out
	return out, t.unread.err
}

// keepStreams is under mu.
func (t *takeoverStart) keepStreams(hash record.Hash, promises []record.TransitionPromise) {
	if t.streams == nil {
		t.streams = map[record.Hash][]record.TransitionPromise{}
	}
	t.streams[hash], t.unread = promises, unreadStreams{}
}

func (t *takeoverStart) promisesOf(hash record.Hash) (out []record.TransitionPromise, ok bool, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if out, ok = t.streams[hash]; !ok && !t.unread.due(hash) {
		return slices.Clone(t.unread.found), true, t.unread.err
	}
	return slices.Clone(out), ok, nil
}

// promisesOnDisk reads every own journal, also behind one that does not read. Its error names the first of those.
func promisesOnDisk(ctx context.Context, disk segment.Backend, a record.NormalAuthority, hash record.Hash, self record.UUID) (out []record.TransitionPromise, bad error) {
	streams, err := EarlierStreams(ctx, disk, a, self, record.UUID{})
	if err != nil {
		return nil, fmt.Errorf("own journals, which may name a promise: %w", err)
	}
	for _, stream := range streams {
		more, err := promisesIn(ctx, disk, stream, hash)
		out = append(out, more...)
		if err != nil && bad == nil {
			bad = fmt.Errorf("own journal %s, which may name a promise: %w", stream.Journal, err)
		}
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
	}
	return out, bad
}

// failedGrants stands in for the grants while etcd did not answer what comes before them.
type failedGrants struct{ err error }

func (f failedGrants) GetGrant(context.Context, fsapi.UUID) (coord.Allocation, error) {
	return coord.Allocation{}, f.err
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
