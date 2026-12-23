package powercut

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
)

// The full case (review of task gc5, N4): a dataset reaches its quota so that
// a journal write fails inside a frame; the volume is stopped, the quota is
// raised, and the next start must open it. Nothing is cut here.

// CaseFull is the verdict's name.
const CaseFull = "full"

// maxFill stops the fill: at 64 KiB a write it is far beyond the quota.
const maxFill = 3000

// FullAttempt is one volume that ran full (full.json).
type FullAttempt struct {
	Name string `json:"name"`
	// Acked commands succeeded; Failed is the error of the next one. Full:
	// afterwards a plain file in the same dataset could not grow either.
	Acked  int    `json:"acked"`
	Failed string `json:"failed"`
	Full   bool   `json:"full"`
	// Stop is the error of the stop, if any; a blocked service may have one.
	Stop string `json:"stop,omitempty"`
	// SizeAtFailure is the open segment's size when the writer began to undo
	// the failed write, FrameAt after it had cut it back (task gc5). Both
	// are zero if the writer undid nothing.
	SizeAtFailure int64   `json:"size_at_failure,omitempty"`
	FrameAt       int64   `json:"frame_at,omitempty"`
	Result        *Result `json:"result,omitempty"`
}

// Inside reports that a part of the failed frame had reached the file.
func (a FullAttempt) Inside() bool {
	return a.SizeAtFailure > a.FrameAt || a.Result != nil && a.Result.Tail != nil
}

// FullJob is the volume of one attempt. It runs the default path (Reuse off)
// with the default segment size.
func FullJob(dir string, seed uint64) Job {
	return Job{Name: filepath.Base(dir), Case: CaseFull, Kind: KindVolume, Dir: dir, Seed: seed, Fill: true}
}

// Fill creates the volume and writes until a command fails, then stops it.
func Fill(ctx context.Context, j Job) (FullAttempt, error) {
	a := FullAttempt{Name: j.Name}
	if err := nfsdev.Init(ctx, j.Dir, 0o700); err != nil {
		return a, err
	}
	return FillExisting(ctx, j)
}

// FillExisting is Fill for a volume that Init made; the lab mounts another
// dataset over its empty workspaces first, so that only the journal runs full.
func FillExisting(ctx context.Context, j Job) (FullAttempt, error) {
	a := FullAttempt{Name: j.Name}
	stage := func(name string) error {
		switch name {
		case "before-undo":
			a.SizeAtFailure = openSegmentSize(j.Dir)
		case "undo-truncated":
			a.FrameAt = openSegmentSize(j.Dir)
		}
		return nil
	}
	c, err := openVolume(ctx, j, nfsdev.GateOptions{SegmentStage: stage})
	if err != nil {
		return a, err
	}
	s := j.script()
	for a.Failed == "" && a.Acked < maxFill {
		if err := c.run(s.Next()); err != nil {
			a.Failed = err.Error()
			break
		}
		a.Acked++
	}
	if err := c.v.Close(); err != nil {
		a.Stop = err.Error()
	}
	a.Full, err = isFull(filepath.Join(j.Dir, "probe"))
	return a, err
}

// openSegmentSize is the size of the volume's open journal segment (0: none).
func openSegmentSize(dir string) int64 {
	var size int64
	_ = filepath.WalkDir(filepath.Join(dir, "source"), func(p string, e os.DirEntry, err error) error {
		if ok, _ := filepath.Match("*-open.hfj", filepath.Base(p)); err == nil && ok {
			if info, err := e.Info(); err == nil {
				size = info.Size()
			}
		}
		return nil
	})
	return size
}

// isFull tries to write 4 MiB to a new file. It stays: removing it could make
// the room that the next start must not need.
func isFull(path string) (bool, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		_, err = f.Write(Frame(2, 0, 1, 4<<20))
		err = errors.Join(err, f.Sync(), f.Close())
	}
	if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
		return true, nil
	}
	return false, err
}

// VerifyFull starts the volume again after the quota was raised.
func VerifyFull(ctx context.Context, j Job, a FullAttempt) Result {
	return verifyVolume(ctx, j, a.Acked)
}

// JudgeFull judges the attempts: four are needed, one of them with a write
// that failed inside a frame.
func JudgeFull(attempts []FullAttempt) Verdict {
	v := Verdict{Name: CaseFull, Verdict: Pass}
	good, inside := 0, 0
	failed := false
	for i, a := range attempts {
		at := fmt.Sprintf("attempt %d (%s)", i+1, a.Name)
		r := a.Result
		switch {
		case r == nil:
			v.Why = append(v.Why, at+" was not verified")
			v.Verdict = Inconclusive
			continue
		case r.Outcome == OutcomeTorn:
			failed = true
			v.Why = append(v.Why, at+": half a frame refuses the start; a build without task gc5 does that")
			continue
		case r.Outcome != OutcomeOK || r.At < a.Acked || r.At > a.Acked+Window:
			failed = true
			v.Why = append(v.Why, fmt.Sprintf("%s: outcome %q, state after %d commands, %d acknowledged: %s", at, r.Outcome, r.At, a.Acked, r.Error))
			continue
		case a.Failed == "" || !a.Full:
			v.Why = append(v.Why, at+" did not run full")
			v.Verdict = Inconclusive
			continue
		}
		good++
		if a.Inside() {
			inside++
		}
	}
	v.Why = append(v.Why, fmt.Sprintf("%d of 4 attempts, %d with a write that failed inside a frame (1 needed)", good, inside))
	if good < 4 || inside < 1 {
		v.Verdict = Inconclusive
	}
	if failed {
		v.Verdict = Fail
	}
	return v
}
