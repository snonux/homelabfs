package normalnode

// A stopped node takes no more of A's stream than its report has room for (task ad5; docs/spec/Takeover/13-building-the-messages.md, "How far the copies
// of A can be behind"). A can live behind D3 and go on to send what its copies are behind, which nothing bounds. D5 leaves record.ReportWorkUnderWay for
// that. What is above would end the attempt with REPORT_TOO_LARGE behind C1, and then nobody serves the volume any more. A frame that is refused
// is for the takeover what a loss of A's power a moment earlier is: a write of A needs the word of a node that is not stopped, and behind D3 of both there
// is none. If only one is stopped, the other one confirms it, has the frame, and brings it with S2.

import (
	"cmp"
	"errors"
	"fmt"
	"sync"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
)

var errLateFull = errors.New("normalnode: a takeover stopped this node, and it takes no more of the old authority's stream than a report has room for")

// lateCopies counts what came behind the stop. A node that is started again installs that authority no more, so it has no receiver for it then.
type lateCopies struct {
	mu        sync.Mutex
	authority record.Hash
	took      int64 // record.WorkOf of the frames
	most      int64 // zero is record.ReportWorkUnderWay
	full      bool  // it was reported
}

// isLate is whether stream is the one of the sequencer under a, and a step of a takeover stopped this node there.
func (c *CatchUp) isLate(a record.NormalAuthority, hash record.Hash, stream record.OriginStream) bool {
	return stream.Origin == a.Sequencer.Node && c.takeover != nil && c.takeover.answers != nil && errors.Is(c.takeover.answers.Held(hash), participant.ErrGatesStopped)
}

// room is whether work more fits.
func (l *lateCopies) room(hash record.Hash, work int64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.authority != hash || l.took+work <= cmp.Or(l.most, record.ReportWorkUnderWay)
}

func (l *lateCopies) takes(hash record.Hash, work int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.authority != hash {
		l.authority, l.took, l.full = hash, 0, false
	}
	l.took += work
}

// refuses is true once for an authority.
func (l *lateCopies) refuses() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	was := l.full
	l.full = true
	return !was
}

// lateFull is for receiver.Config.Pinned: the frame stays owed. The receiver holds its lock, so this takes none of the node.
func (c *CatchUp) lateFull(a record.NormalAuthority, hash record.Hash, stream record.OriginStream, size int) bool {
	if !c.isLate(a, hash, stream) || c.lateCopies.room(hash, int64(size)+record.ReportFrameRoom) {
		return false
	}
	if c.lateCopies.refuses() {
		c.o.Report("late frames refused", record.UUID{}, fmt.Errorf("%w: %d MiB", errLateFull, record.ReportWorkUnderWay>>20))
	}
	return true
}
