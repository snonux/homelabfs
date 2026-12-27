package normalnode

import (
	"context"
	"encoding/hex"
	"fmt"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// The checkpoints that this node serves to replicas. A transfer is many requests, so
// what they share stays here between them: the manifest and the chunk tables, but no
// artifact (receiver.StageFiles). A checkpoint gets here only while CURRENT or the
// installed pointer names it. From then on its transfer goes on without the pointer,
// as long as the files are there: a new checkpoint comes more often than a large
// transfer ends.

const (
	// maxShelf is how many checkpoints are kept: two replicas may be at different ones.
	// The one that nobody asked for longest goes first.
	maxShelf = 2
	// shelfIdle is after how many idle limits of a connection without a request they are
	// all dropped, 5 minutes in the daemon. A fetcher that gave up and comes again finds
	// what was already read.
	shelfIdle = 10
	// maxDamaged bounds what is remembered of a damaged checkpoint: a peer may ask for
	// any name.
	maxDamaged = 64
)

// stageShelf is guarded by the transport's staging slot. The zero value is ready.
type stageShelf struct {
	held  []*heldStage // the last used one first
	timer *time.Timer
}

type heldStage struct {
	authority record.Hash
	files     *receiver.StageFiles
	// previous is the file of the manifest that the checkpoint names as its predecessor.
	// Empty if this node does not serve that one.
	previous string
	damaged  map[receiver.StageRequest]bool // what was asked for and reported (tellDamage)
}

// find returns the kept checkpoint d of the authority, or one whose predecessor is d.
func (s *stageShelf) find(authority, d record.Hash) *heldStage {
	i := slices.IndexFunc(s.held, func(h *heldStage) bool { return h.authority == authority && h.files.Checkpoint() == d })
	if i < 0 {
		i = slices.IndexFunc(s.held, func(h *heldStage) bool { return h.authority == authority && h.precedes(d) })
	}
	if i < 0 {
		return nil
	}
	h := s.held[i]
	s.held = slices.Insert(slices.Delete(s.held, i, i+1), 0, h)
	return h
}

// precedes reports whether h serves d as the predecessor of its checkpoint.
func (h *heldStage) precedes(d record.Hash) bool {
	p := h.files.Predecessor()
	return h.previous != "" && p != nil && *p == d
}

func (s *stageShelf) add(h *heldStage) {
	s.held = slices.Insert(s.held, 0, h)
	if len(s.held) > maxShelf {
		s.held = slices.Delete(s.held, maxShelf, len(s.held))
	}
}

// keepShelf drops the shelf after idle without a call. The caller has the slot.
func (t *catchUpTransport) keepShelf(idle time.Duration) {
	if t.shelf.timer != nil {
		t.shelf.timer.Reset(idle)
		return
	}
	t.shelf.timer = time.AfterFunc(idle, func() {
		select {
		case t.staging <- struct{}{}:
			t.shelf.held = nil
			<-t.staging
		default: // a request has the slot and sets the timer again
		}
	})
}

// dropShelf is for the end of the service, when no request runs any more, but perhaps
// the timer.
func (t *catchUpTransport) dropShelf() {
	t.staging <- struct{}{}
	defer func() { <-t.staging }()
	if t.shelf.timer != nil {
		t.shelf.timer.Stop()
	}
	t.shelf.held = nil
}

// stageFor returns the checkpoint that serves d, nil if there is none here. Only one
// that is asked for is kept, so a wrong digest displaces nothing.
func (t *catchUpTransport) stageFor(ctx context.Context, b segment.Backend, a record.NormalAuthority, authority, d record.Hash) *heldStage {
	if h := t.shelf.find(authority, d); h != nil {
		return h
	}
	h, err := selectedStage(ctx, b, a)
	if ctx.Err() == nil {
		t.tell("stage checkpoint", err)
	}
	if err != nil || h == nil || h.files.Checkpoint() != d && !h.precedes(d) {
		return nil
	}
	h.authority, h.damaged = authority, map[receiver.StageRequest]bool{}
	t.shelf.add(h)
	return h
}

// tellDamage reports each part of h that is not held though it should be once, and the
// end of it once all of them were served again. It says nothing about parts that nobody
// asks for, nor about more than maxDamaged.
func (t *catchUpTransport) tellDamage(h *heldStage, req receiver.StageRequest, served bool, err error) {
	switch {
	case err != nil && !h.damaged[req] && len(h.damaged) < maxDamaged:
		h.damaged[req] = true
		t.tell("stage files", err)
	case served && h.damaged[req]:
		if delete(h.damaged, req); len(h.damaged) == 0 {
			t.tell("stage files", nil)
		}
	}
}

// tell reports a failure of this node's disk, which is about no peer.
func (t *catchUpTransport) tell(op string, err error) {
	if t.report != nil {
		t.report(op, record.UUID{}, err)
	}
}

// selectedStage is localHolder for a transfer: the checkpoint that CURRENT names, else
// the one that the installed pointer names. It reads the pointer and the manifest and
// checks that they belong together. The artifacts are checked when they are served.
func selectedStage(ctx context.Context, b segment.Backend, a record.NormalAuthority) (*heldStage, error) {
	c, ok, err := closurestore.ReadCurrentManifest(ctx, b, a.Cluster, a.Closure)
	if err != nil {
		return nil, err
	}
	if !ok {
		files, err := receiver.InstalledFiles(ctx, b, a)
		if err != nil || files == nil {
			return nil, err
		}
		return &heldStage{files: files}, nil
	}
	files, err := receiver.NewStageFiles(b, c.Digest, c.Object, func(ref record.ArtifactRef) string {
		return storeFile(a, "artifact", ref.SHA256)
	})
	if err != nil {
		return nil, err
	}
	h := &heldStage{files: files}
	if p := c.Manifest.Predecessor; p != nil {
		h.previous = storeFile(a, "manifest", *p)
	}
	return h, nil
}

// storeFile is the path of a file of the closure store that is named by its hash.
func storeFile(a record.NormalAuthority, kind string, hash record.Hash) string {
	return closurestore.Root + "/" + a.Cluster.String() + "/" + a.Closure.String() + "/" + kind + "-" + hex.EncodeToString(hash[:])
}

// piece answers one request of h. The store keeps the manifest of the predecessor for a
// replica that missed that checkpoint, and nothing else of it is served. It is read for
// each request; if it is gone or damaged, the checkpoint is served all the same.
func (h *heldStage) piece(ctx context.Context, b segment.Backend, req receiver.StageRequest, more func() bool) (receiver.StageChunk, error) {
	if req.Checkpoint == h.files.Checkpoint() {
		return h.files.Piece(ctx, req, more)
	}
	if req.Part != receiver.PartManifest {
		return stageAnswer(req, receiver.StageNotHeld), nil
	}
	raw, err := readDiskFile(ctx, b, h.previous, record.MaxFrame)
	if err == nil {
		var files *receiver.StageFiles
		if files, err = receiver.NewStageFiles(b, req.Checkpoint, raw, nil); err == nil {
			return files.Piece(ctx, req, more)
		}
	}
	return stageAnswer(req, receiver.StageNotHeld), fmt.Errorf("manifest of the predecessor: %w", err)
}

// stageAnswer is the answer without data to a request for one chunk.
func stageAnswer(req receiver.StageRequest, code receiver.StageCode) receiver.StageChunk {
	return receiver.StageChunk{Checkpoint: req.Checkpoint, Part: req.Part, Artifact: req.Artifact, Index: req.Index, Code: code}
}
