package powercut

import (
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

// syncs counts the cuts and the finished syncs of one open volume, and in which command
// each cut fell. Its rules never fire; they count.
type syncs struct {
	mu           sync.Mutex
	ctl          *failpoint.Control
	cut, flushed *failpoint.Activation
	before       uint64 // syncs that a replaced rule counted
	running      int    // the command that runs now
	at           []int  // the command in which each cut fell
	said         int
}

// watchSyncs counts from now on, before command 1.
func watchSyncs(ctl *failpoint.Control) (*syncs, error) {
	never := failpoint.Rule{Action: failpoint.Block, Nth: math.MaxUint64}
	cut, err := ctl.Enable(failpoint.StorageCut, never)
	if err != nil {
		return nil, err
	}
	flushed, err := ctl.Enable(failpoint.StorageCommitFlushed, never)
	return &syncs{ctl: ctl, cut: cut, flushed: flushed, running: 1}, err
}

// enable adds the rule of the job's point. At StorageCommitFlushed it takes the place of
// the one that counts there.
func (y *syncs) enable(name failpoint.Name, r failpoint.Rule) (*failpoint.Activation, error) {
	y.mu.Lock()
	defer y.mu.Unlock()
	a, err := y.ctl.Enable(name, r)
	if err == nil && name == failpoint.StorageCommitFlushed {
		y.before += y.flushed.Hits()
		y.flushed = a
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

// news is the command in which the last cut fell whose files are synced, if it was not
// told before (else 0). All commands before it are synced; whether that one is, nobody
// knows.
func (y *syncs) news() int {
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
	if n <= y.said {
		return 0
	}
	y.said = n
	return n
}

// saySynced tells the recorder how far the syncs came.
func (w *writer) saySynced(j Job, y *syncs) {
	if n := y.news(); n > 0 {
		w.say("S %s %d", j.Name, n)
	}
}

// syncedPoint reports that a job at this point stands between the sync of the files and
// the commit of the index.
func syncedPoint(point string) bool {
	return point == string(failpoint.StorageCommitFlushed) || point == string(failpoint.StorageCommitPages)
}

// synced is how far the files of the job's volume were synced (BlockReport.fault); 0 if
// the writer did not say. A start job has it from the round that wrote the volume.
func (j *judge) synced(e RoundEvidence, job Job) int {
	if job.Resume {
		if l := j.left[leftKey(e, job)]; l != nil {
			return l.synced
		}
		return 0
	}
	if e.Acks == nil {
		return 0
	}
	return e.Acks.Synced[job.Name]
}
