package powercut

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
	"git.buetow.org/homelabfs/internal/storage"
)

// The full case (review of task gc5, N4): a dataset reaches its quota so that
// a journal write fails inside a frame; the volume is stopped, the quota is
// raised, and the next start must open it. Nothing is cut here.

// The two verdicts. CaseFull: every volume that ran full opens again with all that was
// acknowledged, and nothing of the failed write stayed in the file. CaseInside counts how
// many of the writes failed inside a frame.
const (
	CaseFull   = "full"
	CaseInside = "full inside a frame"
	// fullName joins the run and the number of an attempt to its name.
	fullName = "-full-"
	// The attempts from this one on have pads (pad.go). Before it a client's frames
	// lie where they fall, as at every real full disk.
	firstPadded = 4
)

// undoTime is how long a half frame may stay in the file of a writer that is still
// open: the writer may repeat its cut in the background.
const undoTime = 20 * time.Second

// maxFill stops the fill: at 64 KiB a write it is far beyond the quota.
const maxFill = 3000

// FullAttempt is one volume that ran full (attempt-K.json).
type FullAttempt struct {
	Name string `json:"name"`
	// Filler is how many bytes lay beside the journal from the start.
	Filler int64 `json:"filler"`
	// Acked commands succeeded; Failed is the error of the next one. Full:
	// afterwards a plain file in the same dataset could not grow either.
	Acked  int    `json:"acked"`
	Failed string `json:"failed"`
	Full   bool   `json:"full"`
	// Stop is the error of the stop, if any; a blocked service may have one.
	Stop string `json:"stop"`
	// Refused is the error of a start on the full dataset, after a write that failed
	// between two frames. NoRoom: it was refused for want of space, and the file system
	// of its payload and index, which a start may have to write, was full as well.
	Refused string `json:"refused"`
	NoRoom  bool   `json:"no_room"`
	// WriteFailure is the last write that failed. After is the journal once the
	// volume was stopped, before the quota was raised.
	WriteFailure
	After *End `json:"after"`
	// Earlier are the failures before it that were not inside a frame: after
	// each a spare filler went and the same volume was started again.
	Earlier []WriteFailure `json:"earlier"`
	Result  *Result        `json:"result"`
	// old: of one of oldRuns. copyOf: the same as that attempt before it (0: none).
	old    bool
	copyOf int
}

// FullJob is the volume of attempt k of a run. It runs the default path (Reuse off)
// with the default segment size.
func FullJob(dir, run string, k int) Job {
	return Job{Name: fmt.Sprintf("%s%s%d", run, fullName, k), Case: CaseFull, Kind: KindVolume, Dir: dir, Seed: seedOf(run, 0, k), Fill: true, Pads: k >= firstPadded, Filler: fillerFor(k)}
}

// Fill creates the volume and writes until a command fails, then stops it.
func Fill(ctx context.Context, j Job) (FullAttempt, error) {
	if err := nfsdev.Init(ctx, j.Dir, 0o700); err != nil {
		return FullAttempt{Name: j.Name}, err
	}
	return FillExisting(ctx, j)
}

// FillExisting is Fill for a volume that Init made; the lab mounts another
// dataset over its empty workspaces first, so that only the journal runs full.
func FillExisting(ctx context.Context, j Job) (FullAttempt, error) {
	f, err := newFiller(j)
	if err != nil {
		return FullAttempt{Name: j.Name}, err
	}
	a, err := fillUntilInside(ctx, j, f.more, nil)
	if err != nil {
		return a, err
	}
	a.Full, err = isFull(filepath.Join(j.Dir, "probe"))
	return a, err
}

// fillUntilInside writes until a command fails and stops the volume. If the failed
// write was not inside a frame, more makes room and the volume is started again with
// the same command, until more has no room left. under is a test's disk.
func fillUntilInside(ctx context.Context, j Job, more func() (bool, error), under func(storage.Filesystem) storage.Filesystem) (FullAttempt, error) {
	a := FullAttempt{Name: j.Name, Filler: j.Filler}
	s := j.script()
	o := s.Next()
	for {
		w := &watch{dir: j.Dir, under: under}
		c, err := openVolume(ctx, j, w.options())
		if err != nil && len(a.Earlier) == 0 {
			return a, err
		}
		if err != nil {
			// VerifyFull opens it with more room, but that says nothing about this start.
			a.Refused, a.NoRoom = err.Error(), noRoom(err, filepath.Join(j.Dir, "workspaces"))
			a.StartError = w.failure().StartError
			return a, nil
		}
		for a.Failed, a.Stop = "", ""; a.Failed == "" && a.Acked < maxFill; {
			if err := c.runAligned(j.Dir, o); err != nil {
				a.Failed = err.Error()
				break
			}
			a.Acked++
			o = s.Next()
		}
		waitForUndo(j.Dir)
		if err := c.v.Close(); err != nil {
			a.Stop = err.Error()
		}
		a.WriteFailure = w.failure()
		if a.After, err = journalEnd(j.Dir); err != nil {
			return a, err
		}
		if inside, _ := a.place(); a.Failed == "" || inside || !a.After.Whole() {
			return a, nil
		}
		if again, err := more(); err != nil || !again {
			return a, err
		}
		a.Earlier = append(a.Earlier, a.WriteFailure)
	}
}

// noRoom reports that a start was refused for want of space and that dir, where it keeps
// payload and index, has none: a payload write that failed is repeated by the next start,
// which refuses while there is no room (Durability, "Other truncates and failed writes").
// In the lab dir is a dataset of its own with room, and nothing excuses a refusal.
func noRoom(err error, dir string) bool {
	var s syscall.Statfs_t
	if !errors.Is(err, syscall.ENOSPC) && !errors.Is(err, syscall.EDQUOT) && !errors.Is(err, fsapi.NoSpace) || syscall.Statfs(dir, &s) != nil {
		return false
	}
	return int64(s.Bavail)*int64(s.Bsize) < probeBytes
}

// waitForUndo returns once the journal ends in a whole frame, or after undoTime.
func waitForUndo(dir string) {
	for end := time.Now().Add(undoTime); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if e, err := journalEnd(dir); err == nil && e.Whole() {
			return
		}
	}
}

// probeBytes no longer fit a dataset that is full.
const probeBytes = 4 << 20

// isFull tries to write probeBytes to a new file. It stays: removing it could make
// the room that the next start must not need.
func isFull(path string) (bool, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		_, err = f.Write(Frame(2, 0, 1, probeBytes))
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

// at names the attempt in a verdict.
func (a FullAttempt) at(i int) string { return fmt.Sprintf("attempt %d (%s)", i+1, a.Name) }

// JudgeFull judges the attempts, and counts where their writes failed. Four have to have
// run full, and each has to open with every acknowledged command and without half a frame
// in its journal, before and after there was more room.
func JudgeFull(attempts []FullAttempt) []Verdict {
	v := Verdict{Name: CaseFull, Verdict: Pass}
	good := 0
	for i, a := range attempts {
		why, verdict := a.judge()
		if verdict == Pass {
			good++
			why = fmt.Sprintf(": opened with all %d acknowledged commands", a.Acked)
		}
		v.Why = append(v.Why, a.at(i)+why)
		if worse(verdict, v.Verdict) {
			v.Verdict = verdict
		}
	}
	v.Why = append(v.Why, fmt.Sprintf("%d of 4 attempts", good))
	if good < 4 && v.Verdict == Pass {
		v.Verdict = Inconclusive
	}
	return []Verdict{v, countInside(attempts)}
}

// judge is the verdict on one volume. What is not a PASS says why, after the name of the
// attempt.
func (a FullAttempt) judge() (why, verdict string) {
	r := a.Result
	half, missing := a.halfFrame()
	switch {
	case r != nil && r.Outcome == OutcomeTorn:
		return ": half a frame refuses the start; a build without task gc5 does that", Fail
	case r != nil && (r.Outcome != OutcomeOK || r.At < a.Acked || r.At > a.Acked+Window):
		return fmt.Sprintf(": outcome %q, state after %d commands, %d acknowledged: %s", r.Outcome, r.At, a.Acked, r.Error), Fail
	case half != "":
		return ": " + half, Fail
	case a.Refused != "" && !a.NoRoom:
		return ": a start on the full dataset was refused: " + a.Refused, Fail
	case a.Refused != "":
		return ": a start was refused, and its payload and index had no room either: " + a.Refused, Inconclusive
	case r == nil:
		return " was not verified", Inconclusive
	case a.Failed == "" || !a.Full:
		return " did not run full", Inconclusive
	case a.Acked < 1:
		return " has no acknowledged command", Inconclusive
	case missing:
		return " does not say how the journal ended", Inconclusive
	case a.copyOf > 0:
		return fmt.Sprintf(" is attempt %d again: copied evidence counts once", a.copyOf), Inconclusive
	}
	return "", Pass
}

// countInside counts the writes that failed inside a frame. It decides nothing: on ZFS
// such a write is rare and needs frames that no client sends (pad.go). The undo itself is
// shown by TestZFSFull of the journal (docs/lab/Power-cut.md, 3.2).
func countInside(attempts []FullAttempt) Verdict {
	v := Verdict{Name: CaseInside, Verdict: Counted}
	inside, all := 0, 0
	places := map[int64]bool{}
	for i, a := range attempts {
		if a.copyOf > 0 {
			continue
		}
		all++
		v.Why = append(v.Why, fmt.Sprintf("%s: %s (try %d)", a.at(i), a.WriteFailure, len(a.Earlier)+1))
		for try, f := range a.Earlier {
			if f.StartError != "" {
				v.Why = append(v.Why, fmt.Sprintf("%s: %s (try %d)", a.at(i), f, try+1))
			}
		}
		if in, _ := a.place(); in && a.Failed != "" && a.Full && a.Acked > 0 {
			inside++
			places[*a.SizeAtFailure] = true
		}
	}
	v.Why = append(v.Why, fmt.Sprintf("%d of %d attempts with a write that failed inside a frame, at %d different sizes", inside, all, len(places)))
	return v
}

// halfFrame says where the journal ended in half a frame: after the stop, before there
// was more room, or after the restart. missing: one of the two was not measured.
func (a FullAttempt) halfFrame() (why string, missing bool) {
	if a.After != nil && !a.After.Whole() {
		return fmt.Sprintf("the undo left half a frame, whole up to %d of %d bytes", a.After.Frame, a.After.Size), false
	}
	if a.After == nil || a.Result == nil || a.Result.Journal == nil {
		return "", true
	}
	if e := a.Result.Journal; !e.Whole() {
		return fmt.Sprintf("after the restart the journal ends in half a frame, whole up to %d of %d bytes", e.Frame, e.Size), false
	}
	return "", false
}
