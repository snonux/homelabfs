package normalnode

import (
	"context"
	"fmt"
	"slices"
	"sync/atomic"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// The checkpoints that outstanding requests name (RoleConfig.Resync). A daemon publishes a newer
// one every minute or so, and a replica may take longer than that until it asks. So A serves
// such a checkpoint, and the manifest of its predecessor, also when CURRENT has moved on: as long
// as the newest policy of a replica asks for it.
//
// Whoever scans A's journal notes them here. A request of a peer reads only this note, never the
// journal, and opens at most one manifest for each other replica.

// requestedStages is the note. The writers hold resyncMemory.mu.
type requestedStages struct{ now atomic.Pointer[requestedNow] }

type requestedNow struct {
	generation uint64 // the install whose authority the policies are of
	d          []record.Hash
	stale      bool // a policy was appended since, or that was tried
}

// note is what the journal says in the round of that generation. A late word of an earlier
// round changes nothing.
func (s *requestedStages) note(generation uint64, d []record.Hash) {
	if old := s.now.Load(); old == nil || old.generation <= generation {
		s.now.Store(&requestedNow{generation: generation, d: d})
	}
}

// behind says that a policy is being appended: a replica may ask for its checkpoint before the
// next note.
func (s *requestedStages) behind() {
	if old := s.now.Load(); old != nil {
		s.now.Store(&requestedNow{generation: old.generation, d: old.d, stale: true})
	}
}

// under returns the note for the install of that generation. all is false if there may be more:
// the next run of completeResyncs tells.
func (s *requestedStages) under(generation uint64) (d []record.Hash, all bool) {
	now := s.now.Load()
	if now == nil || now.generation != generation {
		return nil, false
	}
	return now.d, !now.stale
}

// requestsOf are the checkpoints that the newest policies of a's replicas ask for, each once.
func requestsOf(latest map[record.UUID]policyAt, a record.NormalAuthority, hash record.Hash) (out []record.Hash) {
	for _, replica := range a.Volumes[0].Replicas {
		at, ok := latest[replica]
		if !ok || at.checkRequested(a, hash) != nil || at.p.Policy != record.PolicyBaselineRequired {
			continue
		}
		if d := *at.p.Checkpoint; !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out
}

// openRequested puts the checkpoints ds, which requests name, on the shelf if they are not there.
func (t *catchUpTransport) openRequested(ctx context.Context, b segment.Backend, a record.NormalAuthority, authority record.Hash, ds []record.Hash) {
	for _, d := range ds {
		if t.shelf.holds(authority, d) {
			continue
		}
		h, err := requestedStage(ctx, b, a, d)
		if ctx.Err() != nil {
			return
		}
		t.tell("requested checkpoint", err)
		if err == nil {
			h.authority = authority
			t.shelf.add(h)
		}
	}
}

// requestedStage is checkpoint d of A's store, whatever CURRENT names.
func requestedStage(ctx context.Context, b segment.Backend, a record.NormalAuthority, d record.Hash) (*heldStage, error) {
	raw, err := readDiskFile(ctx, b, storeFile(a, "manifest", d), record.MaxFrame)
	if err != nil {
		return nil, fmt.Errorf("the manifest of checkpoint %x, which a replica was told to fetch: %w", d[:8], err)
	}
	return storeStage(b, a, d, raw)
}

// storeStage serves checkpoint d of A's store, whose manifest is raw.
func storeStage(b segment.Backend, a record.NormalAuthority, d record.Hash, raw []byte) (*heldStage, error) {
	files, err := receiver.NewStageFiles(b, d, raw, func(ref record.ArtifactRef) string {
		return storeFile(a, "artifact", ref.SHA256)
	})
	if err != nil {
		return nil, err
	}
	h := &heldStage{files: files}
	if p := files.Predecessor(); p != nil {
		h.previous = storeFile(a, "manifest", *p)
	}
	return h, nil
}
