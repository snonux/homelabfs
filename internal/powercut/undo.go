package powercut

import (
	"context"
	"encoding/json"
	"fmt"
)

// The undo job fills the dataset of its journal and stops in the undo of a write that
// failed inside a frame (task gc5). A write that failed between two frames has nothing
// to undo: the job then makes room and goes on, so that it fails elsewhere.

// fillUp runs the undo job until the cut. It says where each write failed (F) before
// it stops at its point (P) or gives up (N).
func (w *writer) fillUp(ctx context.Context, j Job) error {
	more := w.more
	if more == nil {
		f, err := newFiller(j)
		if err != nil {
			return err
		}
		more = f.more
	}
	s := j.script()
	o, n := s.Next(), 1
	for try := 1; ; try++ {
		look := &watch{dir: j.Dir, under: w.under}
		opts := look.options()
		opts.SegmentStage = func(stage string) error {
			look.stage(stage)
			w.stopInside(j, stage, look.failure())
			return nil
		}
		c, err := openVolume(ctx, j, opts)
		if err != nil && try == 1 {
			return err
		}
		if err != nil {
			w.miss(j, fmt.Errorf("the start after a write that failed between two frames: %w", err))
			return nil
		}
		failed, there := w.fillOnce(c, j, s, &o, &n)
		if !there {
			return nil
		}
		if failed == nil {
			return fmt.Errorf("no cut within %d commands", maxFill)
		}
		f := look.failure()
		w.sayFailure(j, f)
		_ = c.v.Close() // a blocked service may have an error; Verify opens the volume
		again := false
		if inside, _ := f.place(); !inside {
			again, err = more()
		}
		if !again || err != nil {
			w.miss(j, fmt.Errorf("command %d, try %d: %w: %s", n, try, errorOr(failed, err), f))
			return nil
		}
	}
}

func errorOr(first, second error) error {
	if second != nil {
		return fmt.Errorf("%w (no more room: %w)", first, second)
	}
	return first
}

// fillOnce runs the script from command *n on until one fails. There is false if the
// recorder is gone.
func (w *writer) fillOnce(c *client, j Job, s *Script, o *Op, n *int) (failed error, there bool) {
	for ; *n <= maxFill; *n++ {
		if !w.admit(j.Name, *n) {
			return nil, false
		}
		if err := c.runAligned(j.Dir, *o); err != nil {
			return err, true
		}
		w.say("A %s %d", j.Name, *n)
		if *n >= j.MinAcks {
			<-w.armed // the room is for the time of the cut
		}
		*o = s.Next()
	}
	return nil, true
}

// stopInside stops for ever if the undo stands at the job's point and a part of the
// failed frame was in the file when it began.
func (w *writer) stopInside(j Job, stage string, f WriteFailure) {
	if inside, _ := f.place(); !inside || "segment."+stage != j.Point {
		return
	}
	select {
	case <-w.armed:
	default:
		return
	}
	w.sayFailure(j, f)
	w.say("P %s %s", j.Name, j.Point)
	select {}
}

func (w *writer) sayFailure(j Job, f WriteFailure) {
	raw, err := json.Marshal(f)
	if err != nil {
		raw = []byte("{}")
	}
	w.say("F %s %s", j.Name, raw)
}

// undoFault says what the volume of an undo job shows against the writer ("" if
// nothing): half a frame that a finished undo left.
func (e RoundEvidence) undoFault(job Job, r Result) string {
	switch {
	case job.Case != CaseUndo:
	case r.Outcome == OutcomeTorn && job.Point == undoPoints[2] && e.held(job):
		return "the undo had been synced, but half a frame refused the start"
	case r.Journal != nil && !r.Journal.Whole():
		return fmt.Sprintf("after the restart the journal ends in half a frame, whole up to %d of %d bytes", r.Journal.Frame, r.Journal.Size)
	}
	return ""
}

// notInside says why the volume of an undo job is no sample ("" if it is one): its
// write did not fail inside a frame, which is known, or nobody measured it.
// So is that of a first trim that had nothing left to unlink behind its point, and that
// of a daemon whose journal still has its beginning, or that did not run at the cut.
func (e RoundEvidence) notInside(job Job, r Result) (why string, known bool) {
	if m, missed := e.missed(job); job.Case == CaseDaemon && missed {
		return "the daemon did not run at the cut: " + m.Error, true
	}
	if job.Case == CaseFirstTrim && job.Point != firstTrimPoints[0] || job.Case == CaseDaemon {
		return r.Unmeasured, true
	}
	if job.Case != CaseUndo || e.Acks == nil {
		return "", true
	}
	var f WriteFailure
	if all := e.Acks.Writes[job.Name]; len(all) > 0 {
		f = all[len(all)-1]
	}
	if inside, known := f.place(); !inside {
		return f.String(), known
	}
	if r.Journal == nil {
		return "nobody measured the journal after the restart: " + r.Unmeasured, false
	}
	return "", true
}
