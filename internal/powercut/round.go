package powercut

import (
	"errors"
	"fmt"
	"hash/fnv"
	"path/filepath"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/failpoint"
)

// Case names; the counts that Judge asks for are per case.
const (
	CaseWrite      = "write"
	CaseCheckpoint = "checkpoint"
	CaseRotation   = "rotation"
	CaseStart      = "start"
	CaseTrim       = "trim"
	CasePace       = "pace"
	CasePointer    = "pointer"
	CaseUndo       = "undo"
	CaseTear       = "tear"
	CaseControl    = "control"
	// The cases of docs/lab/Power-cut-trim-window.md, before the daemon's trim key
	// is set anywhere.
	CaseTrimmedStart = "trimmed-start"
	CaseFirstTrim    = "first-trim"
	CaseDaemon       = "daemon"
)

// Job kinds.
const (
	KindVolume = "volume"
	KindFrames = "frames"
	// KindDaemon is a volume that the real homelabfs serves (daemon.go).
	KindDaemon = "daemon"
)

// Window is how many operations a volume job may run ahead of the
// acknowledgements that the recorder has logged. After a cut the state must
// be the one after k operations, logged <= k <= logged+Window.
const Window = 8

// Job is one volume or one group of frame files of a round.
type Job struct {
	Name string `json:"name"`
	Case string `json:"case"`
	Kind string `json:"kind"`
	Dir  string `json:"dir"`
	Seed uint64 `json:"seed"`

	// Reuse, Trim and the sizes are the storage switches of a volume job.
	Reuse         bool   `json:"reuse"`
	Trim          bool   `json:"trim"`
	SegmentBytes  uint64 `json:"segment_bytes"`
	IntervalBytes int64  `json:"interval_bytes"`
	// Point is where the job stops until the cut; empty means it writes on.
	Point string `json:"point"`
	// Left: the round does not open this volume after its cut. The next
	// round's start job is its first opener.
	Left bool `json:"left"`
	// Resume: the job only starts the volume that the Left job of the round
	// before wrote; Logged is what that round acknowledged.
	Resume bool `json:"resume"`
	Logged int  `json:"logged"`
	// Fill: the job runs the script that fills a dataset (full.go). Filler is
	// how many bytes lie beside its journal from the start (filler.go). Pads: its
	// long frames lie on record borders (pad.go).
	Fill   bool  `json:"fill"`
	Pads   bool  `json:"pads"`
	Filler int64 `json:"filler"`
	// Restart: the job first runs MinAcks commands without Trim (and with
	// Reuse only if KeptIndex), stops cleanly, and then starts the volume with
	// its own switches. The point lies in that start.
	Restart   bool `json:"restart"`
	KeptIndex bool `json:"kept_index"`

	// FrameBytes and Streams size a frames job. NoSync acknowledges frames
	// without fsync: the control, which a real cut must hurt.
	FrameBytes int  `json:"frame_bytes"`
	Streams    int  `json:"streams"`
	NoSync     bool `json:"no_sync"`

	// MinAcks is how many acknowledgements each key needs before the cut.
	MinAcks int `json:"min_acks"`

	// Start is what a start case has beyond that (start_plan.go).
	Start *StartPlan `json:"start,omitempty"`
}

// Round is the plan of one cut.
type Round struct {
	Run    string `json:"run"`
	Number int    `json:"number"`
	Jobs   []Job  `json:"jobs"`
}

// Options choose the opt-in cases. Trim: the trim itself, a step of the history's
// pace and the write of the REUSE pointer (the last two need task ub5). Undo:
// the undo of a failed journal write (needs task gc5). Trimmed: the volume left for
// the next round is trimmed, so its start is that of a trimmed volume, in place of the
// plain start case; and a volume's first trim. Daemon: the real daemon with its trim key.
type Options struct{ Trim, Undo, Trimmed, Daemon bool }

// starts reports a job that starts a volume that exists, so that a refusal under the
// recorder is a loss.
func (j Job) starts() bool { return j.Resume || j.Restart || j.Point == daemonStarts }

// Keys are the names under which a job acknowledges.
func (j Job) Keys() []string {
	if j.Kind != KindFrames {
		return []string{j.Name}
	}
	keys := make([]string, j.Streams)
	for i := range keys {
		keys[i] = fmt.Sprintf("%s.%d", j.Name, i)
	}
	return keys
}

func (j Job) script() *Script {
	if j.Fill {
		return NewFill(j.Seed, j.Pads)
	}
	return NewScript(j.Seed)
}

// The points each held case walks through, one per round.
var (
	checkpointPoints = []string{
		string(failpoint.StorageCommitFlushed), string(failpoint.StorageCommitPages), string(failpoint.StorageCommitMeta),
		string(failpoint.StorageCommitReread),
	}
	rotationPoints = []string{"segment.before-rename", "segment.before-create", "segment.after-create"}
	startPoints    = []string{
		string(failpoint.RecoverIndexOpened), string(failpoint.RecoverRedoWrite), string(failpoint.RecoverRedoCommitted),
		string(failpoint.RecoverServing),
	}
	trimPoints = []string{
		string(failpoint.StorageTrimBeforeUnlink), string(failpoint.StorageTrimUnlinked), string(failpoint.StorageTrimDirSynced),
		string(failpoint.StorageCommitFloorChosen), string(failpoint.StoragePayloadWritten),
	}
	// A pace step closes the segment, then has the store cut; the commit of
	// that cut trims. The first two points are in the closing, the third is
	// the step's cut and the last the trim after it (hold).
	pacePoints = []string{
		"segment.before-rename", "segment.after-create", string(failpoint.StorageCut), string(failpoint.StorageTrimUnlinked),
	}
	pointerPoints = []string{reusePointer}
	undoPoints    = []string{"segment.before-undo", "segment.undo-truncated", "segment.undo-synced"}
	// In the order in which a start over a floor comes to them. PayloadWritten lies
	// behind the first file data that the redo writes.
	trimmedStartPoints = []string{
		string(failpoint.RecoverJournalSynced), string(failpoint.RecoverIndexOpened), string(failpoint.RecoverL0Committed),
		string(failpoint.StoragePayloadWritten), string(failpoint.RecoverRedoWrite), string(failpoint.RecoverRedoCommitted),
		string(failpoint.RecoverServing),
	}
	// The order of the rounds, 12 of them. The first round of a window has no start. A redo
	// may write no file data, so PayloadWritten comes three times; or it has nothing to do,
	// so RedoWrite and L0Committed come twice. The rounds 2 to 8 have every point once.
	trimmedStartRounds = []string{
		string(failpoint.RecoverIndexOpened), string(failpoint.RecoverRedoWrite), string(failpoint.RecoverIndexOpened),
		string(failpoint.StoragePayloadWritten), string(failpoint.RecoverL0Committed), string(failpoint.RecoverJournalSynced),
		string(failpoint.RecoverServing), string(failpoint.RecoverRedoCommitted), string(failpoint.StoragePayloadWritten),
		string(failpoint.RecoverL0Committed), string(failpoint.RecoverRedoWrite), string(failpoint.StoragePayloadWritten),
	}
	// Before the first unlink of the first trim; behind it, before and after the sync of
	// the directory. The last two lie between two unlinks if the trim has a second one.
	firstTrimPoints = []string{
		string(failpoint.StorageTrimBeforeUnlink), string(failpoint.StorageTrimUnlinked), string(failpoint.StorageTrimDirSynced),
	}
	daemonPoints = []string{daemonTrimmed, daemonStarts}
)

// reusePointer is failpoint.NFSDevReusePointer of task ub5: a start built or
// opened its workspace and has not yet written workspaces/REUSE, which names it.
const reusePointer = "nfsdev.reuse-pointer"

// Sizes of the volume jobs: small enough that a few hundred operations
// commit, rotate and trim many times. The first segment has 1 MiB
// (nfsdev.Init), so a rotation needs that much journal first.
const (
	segmentBytes  = 64 << 10
	intervalBytes = 16 << 10
	rotateAcks    = 450
	writeAcks     = 60
	frameAcks     = 20
	// So many commands close three segments or more, so that the first trim has more
	// than one to unlink (TestReviewFirstTrimHasMoreThanOneSegment).
	firstAcks = 700
	// The daemon has its own sizes: its first trim comes behind about this many writes
	// of 64 KiB.
	daemonAcks = 100
	// Segments that no pace job fills, so that only a pace step closes one;
	// the interval makes a step due about every 150 commands (a quarter of the
	// redo bound of ten intervals).
	paceSegment  = 8 << 20
	paceInterval = 128 << 10
)

// PlanRound builds round n (from 1) of run under root: volumes in root/vol,
// frame files in root/frames, two datasets in the lab. logged is what the round
// before acknowledged for its Left job; 0 leaves the start job out. An undo
// volume lies in root/undo/rNN, which the lab gives a small quota.
func PlanRound(run, root string, n, logged int, o Options) Round {
	r := Round{Run: run, Number: n}
	dir := func(round int, name string) string {
		return filepath.Join(root, "vol", fmt.Sprintf("r%02d-%s", round, name))
	}
	pick := func(points []string) string { return points[(n-1)%len(points)] }
	volume := func(name, c string, reuse bool, acks int, point string) *Job {
		r.Jobs = append(r.Jobs, Job{Name: name, Case: c, Kind: KindVolume, Dir: dir(n, name), Seed: seedOf(run, n, len(r.Jobs)),
			Reuse: reuse, SegmentBytes: segmentBytes, IntervalBytes: intervalBytes, MinAcks: acks, Point: point})
		return &r.Jobs[len(r.Jobs)-1]
	}
	volume("plain", CaseWrite, false, writeAcks, "")
	volume("reuse", CaseWrite, true, writeAcks, "")
	volume("commit", CaseCheckpoint, true, writeAcks, pick(checkpointPoints))
	volume("rotate", CaseRotation, n%2 == 0, rotateAcks, pick(rotationPoints))
	volume("left", CaseStart, true, writeAcks, "").Left = true
	if logged > 0 {
		r.Jobs = append(r.Jobs, Job{Name: "start", Case: CaseStart, Kind: KindVolume, Dir: dir(n-1, "left"), Seed: seedOf(run, n-1, 4),
			Reuse: true, SegmentBytes: segmentBytes, IntervalBytes: intervalBytes, Resume: true, Logged: logged, Point: pick(startPoints)})
	}
	if o.Trimmed {
		r.leaveTrimmed(pick(trimmedStartRounds))
		p := volume("first", CaseFirstTrim, true, firstAcks, pick(firstTrimPoints))
		p.Trim, p.Restart, p.KeptIndex = true, true, n%2 == 0
	}
	if o.Daemon {
		p := volume("daemon", CaseDaemon, false, daemonAcks, pick(daemonPoints))
		p.Kind, p.Fill, p.SegmentBytes, p.IntervalBytes = KindDaemon, true, 0, 0
	}
	if o.Trim {
		volume("trim", CaseTrim, true, rotateAcks, pick(trimPoints)).Trim = true
		p := volume("pace", CasePace, true, writeAcks, pick(pacePoints))
		p.Trim, p.SegmentBytes, p.IntervalBytes = true, paceSegment, paceInterval
		p = volume("pointer", CasePointer, true, rotateAcks, pick(pointerPoints))
		p.Trim, p.Restart, p.KeptIndex = true, true, n%2 == 0
	}
	if o.Undo {
		p := volume("undo", CaseUndo, n%2 == 0, writeAcks, pick(undoPoints))
		p.Filler = fillerFor(n)
		p.Fill, p.Pads, p.Dir, p.SegmentBytes, p.IntervalBytes = true, true, filepath.Join(root, "undo", fmt.Sprintf("r%02d", n), "undo"), 0, 0
	}
	frames := func(name, c string, bytes, streams int, noSync bool) {
		r.Jobs = append(r.Jobs, Job{Name: name, Case: c, Kind: KindFrames, Dir: filepath.Join(root, "frames", fmt.Sprintf("r%02d-%s", n, name)), Seed: seedOf(run, n, len(r.Jobs)),
			FrameBytes: bytes, Streams: streams, NoSync: noSync, MinAcks: frameAcks})
	}
	// 66,000 bytes is a full 64 KiB write with its record around it.
	frames("tear4k", CaseTear, 4<<10, 4, false)
	frames("tear66k", CaseTear, 66000, 4, false)
	frames("tear1m", CaseTear, 1<<20, 4, false)
	frames("control", CaseControl, 4<<10, 1, true)
	return r
}

// leaveTrimmed makes the volume that is left for the next round, and the one that this
// round starts, trimmed ones. That needs more commands before the cut.
func (r *Round) leaveTrimmed(point string) {
	for i := range r.Jobs {
		switch j := &r.Jobs[i]; {
		case j.Left:
			j.Case, j.Trim, j.MinAcks = CaseTrimmedStart, true, rotateAcks
		case j.Resume:
			j.Case, j.Trim, j.Point = CaseTrimmedStart, true, point
		}
	}
}

// seedOf is the seed of a job. It depends on the run too, so that no run repeats the
// scripts of another. Frame needs the upper 16 bits for the stream.
func seedOf(run string, round, job int) uint64 {
	h := fnv.New64a()
	_, _ = fmt.Fprintf(h, "%s/%d/%d", run, round, job)
	return h.Sum64() >> 16
}

// Supported refuses a round with a point that this build does not have: no cut
// could hit it. A pace step has no point of its own, but it came with the REUSE
// pointer's (task ub5). A build without gc5 cannot be told from here; its undo
// jobs never stand at their point and the judge says so.
func (r Round) Supported() error {
	_, ctl := failpoint.NewForTesting()
	for _, j := range r.Jobs {
		point := j.Point
		if j.Case == CasePace {
			point = reusePointer
		}
		if point == "" || strings.HasPrefix(point, "segment.") || j.Kind == KindDaemon || j.Kind == KindStart {
			continue
		}
		if _, err := ctl.Enable(failpoint.Name(point), failpoint.Rule{Action: failpoint.Block}); errors.Is(err, failpoint.ErrUnknownName) {
			return fmt.Errorf("powercut: job %s needs a build with task ub5: %w", j.Name, err)
		}
	}
	return nil
}

// Validate refuses a round that Write or Verify could misread.
func (r Round) Validate() error {
	if r.Run == "" || r.Number < 1 || len(r.Jobs) == 0 {
		return fmt.Errorf("powercut: round without run, number or jobs")
	}
	var names []string
	for _, j := range r.Jobs {
		if j.Name == "" || strings.ContainsAny(j.Name, " \n./") || slices.Contains(names, j.Name) {
			return fmt.Errorf("powercut: job name %q is empty, unsafe or used twice", j.Name)
		}
		names = append(names, j.Name)
		if !filepath.IsAbs(j.Dir) || filepath.Clean(j.Dir) != j.Dir {
			return fmt.Errorf("powercut: job %s: directory %q is not a clean absolute path", j.Name, j.Dir)
		}
		switch j.Kind {
		case KindVolume, KindDaemon:
		case KindStart:
			if j.Start == nil || len(j.Start.Past) == 0 || j.Point == "" {
				return fmt.Errorf("powercut: job %s: no plan of a start", j.Name)
			}
		case KindFrames:
			if j.FrameBytes < 16 || j.Streams < 1 {
				return fmt.Errorf("powercut: job %s: frame size or streams", j.Name)
			}
		default:
			return fmt.Errorf("powercut: job %s: kind %q", j.Name, j.Kind)
		}
	}
	return nil
}
