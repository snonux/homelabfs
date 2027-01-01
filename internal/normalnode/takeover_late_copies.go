package normalnode

// A stopped node takes no more of A's stream than its report has room for (task ad5; docs/spec/Takeover/13-building-the-messages.md, "How far the copies
// of A can be behind"). A can live behind D3 and go on to send what its copies are behind, which nothing bounds. D5 leaves record.ReportWorkUnderWay for
// that. What is above would end the attempt with REPORT_TOO_LARGE behind C1, and then nobody serves the volume any more. A frame that is refused
// is for the takeover what a loss of A's power a moment earlier is: a write of A needs the word of a node that is not stopped, and behind D3 of both there
// is none. If only one is stopped, the other one confirms it, has the frame, and brings it with S2.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"sync"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

var errLateFull = errors.New("normalnode: a takeover stopped this node, and it takes no more of the old authority's stream than a report has room for")

// lateCopies counts what came behind the stop. A node that is started again installs that authority no more, so it has no receiver for it then.
// It counts for the authority and not for an attempt: a later one may find less room here than its D5 left, and never more.
type lateCopies struct {
	mu        sync.Mutex
	authority record.Hash
	took      int64 // record.WorkOf of the frames
	most      int64 // zero is record.ReportWorkUnderWay
	full      bool  // a frame was refused, so each one behind it is too
}

// isLate is whether stream is the one of the sequencer under a, and a step of a takeover stopped this node there.
func (c *CatchUp) isLate(a record.NormalAuthority, hash record.Hash, stream record.OriginStream) bool {
	return stream.Origin == a.Sequencer.Node && c.isStopped(hash)
}

func (c *CatchUp) isStopped(hash record.Hash) bool {
	return c.takeover != nil && c.takeover.answers != nil && errors.Is(c.takeover.answers.Held(hash), participant.ErrGatesStopped)
}

// ingestLate is Ingest of the receiver of r, but a late frame that does not fit any more is Blocked, and stays owed. What S2 brings does not
// come here. A frame that was under way at the stop is not counted: one of at most 1 MiB for each connection. The caller holds c.mu shared.
func (c *CatchUp) ingestLate(ctx context.Context, r *catchUpRound, from record.UUID, frame []byte) (receiver.Reply, error) {
	if r.late == nil || !c.isStopped(r.hash) { // every frame of a node without a takeover comes here
		return r.receiver.Ingest(ctx, from, frame)
	}
	ref, err := record.NormalReference(frame)
	if err != nil || !r.late(ref.Stream) {
		return r.receiver.Ingest(ctx, from, frame) // it says what is wrong with the frame
	}
	has := r.receiver.Status(ref.Stream).Through
	if ref.Sequence <= has {
		return r.receiver.Ingest(ctx, from, frame)
	}
	work := record.WorkOf(frame)
	fits, first := c.lateCopies.takes(r.hash, work)
	if first {
		c.o.Report("late frames refused", record.UUID{}, fmt.Errorf("%w: %d MiB", errLateFull, record.ReportWorkUnderWay>>20))
	}
	if !fits {
		return receiver.Reply{Stream: ref.Stream, Action: receiver.Blocked, Through: has}, nil
	}
	out, err := r.receiver.Ingest(ctx, from, frame)
	nothing := errors.Is(err, receiver.ErrRejected) || errors.Is(err, receiver.ErrReleased) // behind any other error some of it can be on the disk
	if nothing || err == nil && out.Action != receiver.Appended {
		c.lateCopies.gives(r.hash, work)
	}
	return out, err
}

// takes counts work, if it fits. It comes before the write, so that two connections do not both take the last room. first is true for the
// first refusal under an authority.
func (l *lateCopies) takes(hash record.Hash, work int64) (fits, first bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.authority != hash {
		l.authority, l.took, l.full = hash, 0, false
	}
	if l.full || l.took+work > cmp.Or(l.most, record.ReportWorkUnderWay) {
		first, l.full = !l.full, true
		return false, first
	}
	l.took += work
	return true, false
}

// gives takes back what takes counted for a frame that was not written.
func (l *lateCopies) gives(hash record.Hash, work int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.authority == hash {
		l.took -= work
	}
}

func (l *lateCopies) isFull(hash record.Hash) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.authority == hash && l.full
}
