package powercut

import (
	"fmt"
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
	CaseTear       = "tear"
	CaseControl    = "control"
)

// Job kinds.
const (
	KindVolume = "volume"
	KindFrames = "frames"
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
	Reuse         bool   `json:"reuse,omitempty"`
	Trim          bool   `json:"trim,omitempty"`
	SegmentBytes  uint64 `json:"segment_bytes,omitempty"`
	IntervalBytes int64  `json:"interval_bytes,omitempty"`
	// Point is where the job stops until the cut; empty means it writes on.
	Point string `json:"point,omitempty"`
	// Left: the round does not open this volume after its cut. The next
	// round's start job is its first opener.
	Left bool `json:"left,omitempty"`
	// Resume: the job only starts the volume that the Left job of the round
	// before wrote; Logged is what that round acknowledged.
	Resume bool `json:"resume,omitempty"`
	Logged int  `json:"logged,omitempty"`
	// Fill: the job runs the script that fills a dataset (full.go).
	Fill bool `json:"fill,omitempty"`

	// FrameBytes and Streams size a frames job. NoSync acknowledges frames
	// without fsync: the control, which a real cut must hurt.
	FrameBytes int  `json:"frame_bytes,omitempty"`
	Streams    int  `json:"streams,omitempty"`
	NoSync     bool `json:"no_sync,omitempty"`

	// MinAcks is how many acknowledgements each key needs before the cut.
	MinAcks int `json:"min_acks,omitempty"`
}

// Round is the plan of one cut.
type Round struct {
	Run    string `json:"run"`
	Number int    `json:"number"`
	Jobs   []Job  `json:"jobs"`
}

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
		return NewFill(j.Seed)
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
)

// Sizes of the volume jobs: small enough that a few hundred operations
// commit, rotate and trim many times. The first segment has 1 MiB
// (nfsdev.Init), so a rotation needs that much journal first.
const (
	segmentBytes  = 64 << 10
	intervalBytes = 16 << 10
	rotateAcks    = 450
	writeAcks     = 60
	frameAcks     = 20
)

// PlanRound builds round n (from 1) of run under root: volumes in root/vol,
// frame files in root/frames, two datasets in the lab. logged is what the round
// before acknowledged for its Left job; 0 leaves the start job out. Trim jobs
// exist only with trim.
func PlanRound(run, root string, n, logged int, trim bool) Round {
	r := Round{Run: run, Number: n}
	dir := func(round int, name string) string {
		return filepath.Join(root, "vol", fmt.Sprintf("r%02d-%s", round, name))
	}
	pick := func(points []string) string { return points[(n-1)%len(points)] }
	volume := func(name, c string, reuse bool, acks int, point string) {
		r.Jobs = append(r.Jobs, Job{Name: name, Case: c, Kind: KindVolume, Dir: dir(n, name), Seed: seedOf(n, len(r.Jobs)),
			Reuse: reuse, SegmentBytes: segmentBytes, IntervalBytes: intervalBytes, MinAcks: acks, Point: point})
	}
	volume("plain", CaseWrite, false, writeAcks, "")
	volume("reuse", CaseWrite, true, writeAcks, "")
	volume("commit", CaseCheckpoint, true, writeAcks, pick(checkpointPoints))
	volume("rotate", CaseRotation, n%2 == 0, rotateAcks, pick(rotationPoints))
	volume("left", CaseStart, true, writeAcks, "")
	r.Jobs[len(r.Jobs)-1].Left = true
	if logged > 0 {
		r.Jobs = append(r.Jobs, Job{Name: "start", Case: CaseStart, Kind: KindVolume, Dir: dir(n-1, "left"), Seed: seedOf(n-1, 4),
			Reuse: true, SegmentBytes: segmentBytes, IntervalBytes: intervalBytes, Resume: true, Logged: logged, Point: pick(startPoints)})
	}
	if trim {
		volume("trim", CaseTrim, true, rotateAcks, pick(trimPoints))
		r.Jobs[len(r.Jobs)-1].Trim = true
	}
	frames := func(name, c string, bytes, streams int, noSync bool) {
		r.Jobs = append(r.Jobs, Job{Name: name, Case: c, Kind: KindFrames, Dir: filepath.Join(root, "frames", fmt.Sprintf("r%02d-%s", n, name)), Seed: seedOf(n, len(r.Jobs)),
			FrameBytes: bytes, Streams: streams, NoSync: noSync, MinAcks: frameAcks})
	}
	// 66,000 bytes is a full 64 KiB write with its record around it.
	frames("tear4k", CaseTear, 4<<10, 4, false)
	frames("tear66k", CaseTear, 66000, 4, false)
	frames("tear1m", CaseTear, 1<<20, 4, false)
	frames("control", CaseControl, 4<<10, 1, true)
	return r
}

func seedOf(round, job int) uint64 { return uint64(round)*100 + uint64(job) + 1 }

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
		case KindVolume:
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
