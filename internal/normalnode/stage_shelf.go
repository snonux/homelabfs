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
// artifact (receiver.StageFiles). A checkpoint gets here only while CURRENT, the
// installed pointer or an outstanding request (stage_requested.go) names it. From then
// on its transfer goes on without that, as long as the files are there: a new checkpoint
// comes more often than a large transfer ends.

const (
	// maxShelf is how many checkpoints are kept: two replicas may be at different ones.
	// The one that nobody asked for longest goes first. Those that a request names are kept
	// beside them, one for each other replica at most: replicas that fetch different ones
	// must not displace each other's tables.
	maxShelf = 2
	// shelfIdle is after how many idle limits of a connection without a request they are
	// all dropped, 5 minutes in the daemon. A fetcher that gave up and comes again finds
	// what was already read.
	shelfIdle = 10
	// shelfScan is how many times longer a checkpoint is kept whose scan has not ended, 50
	// minutes in the daemon: a replica reads all that it has before it asks again. Such a
	// scan takes no more room than a finished one (receiver.StageFiles.Unfinished), but a
	// half-read baseline of the same checkpoint stays with it.
	shelfScan = 10
	// maxDamaged bounds what is remembered of damage: a peer may ask for any name. A
	// failure beyond it is reported each time.
	maxDamaged = 64
)

// stageShelf is guarded by the transport's staging slot. The zero value is ready.
type stageShelf struct {
	held  []*heldStage  // the last used one first
	named []record.Hash // what requests name, as of the last look for a checkpoint
	timer *time.Timer
	idle  time.Duration // what the timer was set to last (keepShelf)
	late  bool          // it ran out once, and only unfinished scans are left
	// damaged is what was asked for, not held and reported (tellDamage), by the key of
	// damagedPart. It outlives the checkpoints: whoever forgot it could not say that it
	// ended.
	damaged map[receiver.StageRequest]bool
}

type heldStage struct {
	authority record.Hash
	files     *receiver.StageFiles
	// previous is the file of the manifest that the checkpoint names as its predecessor.
	// Empty if this node does not serve that one.
	previous string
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

// add keeps h, which goes on with what the others have read of the same artifacts.
func (s *stageShelf) add(h *heldStage) {
	for _, o := range slices.Backward(s.held) { // the last used one has the last word
		h.files.Share(o.files)
	}
	s.held = slices.Insert(s.held, 0, h)
	s.bound()
}

// bound drops what is too many, the last used ones last.
func (s *stageShelf) bound() {
	room := maxShelf
	s.held = slices.DeleteFunc(s.held, func(h *heldStage) bool {
		if slices.Contains(s.named, h.files.Checkpoint()) {
			return false
		}
		room--
		return room < 0
	})
}

// holds reports whether checkpoint d itself is kept.
func (s *stageShelf) holds(authority, d record.Hash) bool {
	return slices.ContainsFunc(s.held, func(h *heldStage) bool { return h.authority == authority && h.files.Checkpoint() == d })
}

// keepShelf drops the shelf after idle without a call, and checkpoints with an unfinished
// scan after shelfScan times that. The caller has the slot.
func (t *catchUpTransport) keepShelf(idle time.Duration) {
	t.shelf.idle, t.shelf.late = idle, false
	if t.shelf.timer != nil {
		t.shelf.timer.Reset(idle)
		return
	}
	t.shelf.timer = time.AfterFunc(idle, func() {
		select {
		case t.staging <- struct{}{}:
			t.shelf.age()
			<-t.staging
		default: // a request has the slot and sets the timer again
		}
	})
}

// age is for the timer, which ran out.
func (s *stageShelf) age() {
	if s.late {
		s.held = nil
		return
	}
	s.held = slices.DeleteFunc(s.held, func(h *heldStage) bool { return !h.files.Unfinished() })
	if s.late = len(s.held) > 0; s.late {
		s.timer.Reset((shelfScan - 1) * s.idle)
	} else {
		s.held = nil
	}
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

// stageFor returns the checkpoint that serves d, nil if there is none here. Only one that is
// asked for is kept, here or by a policy, so a wrong digest displaces nothing. named are the
// checkpoints that requests name. One of them comes first: the current one may serve it as
// its predecessor, which is only the manifest.
func (t *catchUpTransport) stageFor(ctx context.Context, b segment.Backend, a record.NormalAuthority, authority, d record.Hash, named []record.Hash) *heldStage {
	t.shelf.named = named
	t.shelf.bound()
	if slices.Contains(named, d) {
		t.openRequested(ctx, b, a, authority, []record.Hash{d})
	}
	if h := t.shelf.find(authority, d); h != nil {
		return h
	}
	h, err := selectedStage(ctx, b, a)
	if ctx.Err() == nil {
		t.tell("stage checkpoint", err)
	}
	if err != nil || h == nil || h.files.Checkpoint() != d && !h.precedes(d) {
		t.openRequested(ctx, b, a, authority, named) // d may be the predecessor of one
		return t.shelf.find(authority, d)
	}
	h.authority = authority
	t.shelf.add(h)
	return h
}

// damagedPart is req for the memory of damage. An artifact is named by its hash, so a
// part of it is the same one under every checkpoint. The manifest of a predecessor is
// one part here, whichever it is: nobody may ask again for the one that was damaged. With
// two requests there may be two at a time, and then the end can be told too early.
func damagedPart(req receiver.StageRequest) receiver.StageRequest {
	req.Checkpoint, req.Count = record.Hash{}, 0
	return req
}

// tellDamage reports once each part that is not held though it should be, and the end of
// it once all of them were served again. It says nothing about parts that nobody asks
// for. So damage of an artifact that no newer checkpoint names never ends here, which is
// what is known of it.
func (t *catchUpTransport) tellDamage(req receiver.StageRequest, served bool, err error) {
	damaged := t.shelf.damaged
	req = damagedPart(req)
	switch {
	case err != nil && !damaged[req]:
		if damaged == nil {
			damaged = map[receiver.StageRequest]bool{}
			t.shelf.damaged = damaged
		}
		if len(damaged) < maxDamaged {
			damaged[req] = true
		}
		t.tell("stage files", err)
	case served && damaged[req]:
		if delete(damaged, req); len(damaged) == 0 {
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
	return storeStage(b, a, c.Digest, c.Object)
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
