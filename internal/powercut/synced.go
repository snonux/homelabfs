package powercut

import (
	"fmt"
	"math"
	"sync"

	"git.buetow.org/homelabfs/internal/failpoint"
)

// The volumes of this test sync a payload block that is written again in one place only:
// each index commit syncs every file its interval wrote (C1, beforeCommit in
// internal/storage/committer.go), after its cut and before the index names it as the last
// checkpoint. (Store.Export syncs too, but no job calls it.) A power cut between the two
// leaves the checkpoint before it, but no block may be older than what C1 synced. So the
// writer says how far C1 came (S), and the judge asks for it (BlockReport.fault).
//
// How far is a frame of the journal: the one that the cut names as its checkpoint. A
// version whose COMMIT is at or below it was synced, any other was not. The command alone
// does not decide: a write opens its file first, and the frame of that can bring about the
// cut, before the write itself.

// syncs counts the cuts and the finished syncs of one open volume, and in which command
// each cut fell. Its rules never fire; they count.
type syncs struct {
	mu           sync.Mutex
	ctl          *failpoint.Control
	cut, flushed *failpoint.Activation
	redone       *failpoint.Activation // the frames that the start redid
	before       uint64                // syncs that a replaced rule counted
	running      int                   // the command that runs now
	at           []int                 // the command in which each cut fell
	said         int
	// through is the store's own word for the frame (0 until the volume is open), and
	// saidThrough what the recorder knows of it.
	through     func() uint64
	saidThrough uint64
}

// watchSyncs counts from now on, before command 1.
func watchSyncs(ctl *failpoint.Control) (*syncs, error) {
	never := failpoint.Rule{Action: failpoint.Block, Nth: math.MaxUint64}
	cut, err := ctl.Enable(failpoint.StorageCut, never)
	if err != nil {
		return nil, err
	}
	redone, err := ctl.Enable(failpoint.RecoverRedoWrite, never)
	if err != nil {
		return nil, err
	}
	flushed, err := ctl.Enable(failpoint.StorageCommitFlushed, never)
	return &syncs{ctl: ctl, cut: cut, flushed: flushed, redone: redone, running: 1, through: func() uint64 { return 0 }}, err
}

// enable adds the rule of the job's point. At StorageCommitFlushed and RecoverRedoWrite it
// takes the place of the one that counts there.
func (y *syncs) enable(name failpoint.Name, r failpoint.Rule) (*failpoint.Activation, error) {
	y.mu.Lock()
	defer y.mu.Unlock()
	a, err := y.ctl.Enable(name, r)
	if err == nil && name == failpoint.StorageCommitFlushed {
		y.before += y.flushed.Hits()
		y.flushed = a
	}
	if err == nil && name == failpoint.RecoverRedoWrite {
		y.redone = a
	}
	return a, err
}

// done says that the running command has ended.
func (y *syncs) done() {
	y.mu.Lock()
	defer y.mu.Unlock()
	for uint64(len(y.at)) < y.cut.Hits() {
		y.at = append(y.at, y.running)
	}
	y.running++
}

// opened gives y the store to ask.
func (y *syncs) opened(c *client) {
	y.mu.Lock()
	defer y.mu.Unlock()
	y.through = c.v.Service.PayloadsSynced
}

// news is the command in which the last cut fell whose files are synced, and the journal
// frame that this cut names, if they were not told before (else 0). Several cuts can fall
// in one command. The frame is asked last, and the store sets it before the sync counts,
// so it is never older than the command says.
func (y *syncs) news() (command int, frame uint64) {
	y.mu.Lock()
	defer y.mu.Unlock()
	k := y.before + y.flushed.Hits()
	n := 0
	switch {
	case k > uint64(len(y.at)):
		n = y.running
	case k > 0:
		n = y.at[k-1]
	}
	frame = y.through()
	if n <= y.said && frame <= y.saidThrough || n == 0 {
		return 0, 0
	}
	y.said, y.saidThrough = max(n, y.said), frame
	return y.said, frame
}

// saySynced tells the recorder how far the syncs came.
func (w *writer) saySynced(j Job, y *syncs) {
	if n, frame := y.news(); n > 0 {
		w.say("S %s %d %d", j.Name, n, frame)
	}
}

// syncedPoint reports that a job at this point stands between the sync of the files and
// the commit of the index.
func syncedPoint(point string) bool {
	return point == string(failpoint.StorageCommitFlushed) || point == string(failpoint.StorageCommitPages)
}

// syncedTo is how far the files of a volume were synced: the command in which the cut
// fell, and the journal frame that it names. 0: the writer did not say.
type syncedTo struct {
	command int
	frame   uint64
}

func (a *Acks) syncedTo(name string) syncedTo {
	if a == nil {
		return syncedTo{}
	}
	return syncedTo{a.Synced[name], a.SyncedThrough[name]}
}

// synced is how far the files of the job's volume were synced. A start job has it from
// the round that wrote the volume.
func (j *judge) synced(e RoundEvidence, job Job) syncedTo {
	if !job.Resume {
		return e.Acks.syncedTo(job.Name)
	}
	if l := j.left[leftKey(e, job)]; l != nil {
		return l.synced
	}
	return syncedTo{}
}

// against is the sync as the number that harmless and fault compare with b.Rewritten. The
// frame decides whether that command was synced. Without it only the command of the cut
// is known, and if that is the same one, the number is equal: not decided.
func (s syncedTo) against(b *BlockReport) int {
	switch {
	case b == nil || b.Rewritten == 0 || b.RewrittenAt == 0 || s.frame == 0:
		return s.command
	case b.RewrittenAt <= s.frame:
		return b.Rewritten + 1
	}
	return b.Rewritten - 1
}

// undecided says why the sync does not decide about b ("" if it does).
func (s syncedTo) undecided(b *BlockReport) string {
	if b == nil || b.Rewritten == 0 || s.against(b) != b.Rewritten {
		return ""
	}
	return fmt.Sprintf("; not decided: the cut fell in command %d too, and the evidence does not say at which frame of the journal", b.Rewritten)
}
