package powercut

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// What a start case does after its cut. The first look is before any start, so the evidence
// of the cut is known. The judge decides from the looks alone what went and what had to stay.

// The journal of a step.
const (
	journalCut   = "cut"   // the one that the cut left
	journalOlder = "older" // the copy without the last commands
)

// sweepWait is how long the removal beside the commands may take: some 10 s for a workspace of
// 300 files in an emulated VM, and there can be several.
const sweepWait = 15 * time.Minute

// maxSaid bounds the lines of the log that go into the evidence.
const maxSaid = 60

// StartResult is what a start case found.
type StartResult struct {
	Cut Look `json:"cut"` // before any start
	// Since is the number of the first workspace that knows more than the older journal.
	Since uint64 `json:"since"`
	Steps []Step `json:"steps"`
}

// Step is one start after the cut, with its clean stop.
type Step struct {
	Journal string `json:"journal"`
	Trim    bool   `json:"trim"`
	// Error is why it did not start, or what failed while it ran or stopped.
	Error string `json:"error"`
	// Served: it said that it is ready.
	Served bool `json:"served"`
	// Swept: it had looked at all old workspaces before it was stopped.
	Swept bool `json:"swept"`
	// Said are the lines of its log about workspaces.
	Said []string `json:"said"`
	// Taken is how a start with trim took its kept store.
	Taken string `json:"taken"`
	After Look   `json:"after"`
}

// verifyStart starts the volume after the cut: with the older journal if the case has one,
// then with its own, which must hold every acknowledged command.
func verifyStart(ctx context.Context, j Job, logged int) Result {
	r := Result{Job: j.Name, Outcome: OutcomeRefused, Logged: logged, At: -1, Start: &StartResult{}}
	var err error
	if j.Start.Quota != "" {
		err = quotaOf(j.Dir, -1)
	}
	if err == nil {
		r.Start.Cut, err = lookAt(j.Dir)
	}
	if err == nil && j.Start.exchanged() {
		if err = ReadJSON(olderSince(j.Dir), &r.Start.Since); err == nil {
			err = r.withOlder(ctx, j)
		}
	}
	if err == nil {
		err = r.afterCut(ctx, j)
	}
	if err != nil {
		r.Outcome, r.Error = OutcomeRefused, oneLine(err.Error())
	}
	return r
}

// withOlder puts the older journal in place for two starts. In the first the workspace of a
// kill is evidence for that alone. Behind its clean stop only the question whether the journal
// has all that the workspace knows keeps it.
//
// A start also cleans the reservations, and is refused for a torn one that its journal cites. The
// older journal does not cite those of the last commands. So these starts get an empty directory:
// with the real one they would take away what the start that is judged has to be refused for.
func (r *Result) withOlder(ctx context.Context, j Job) error {
	source := filepath.Join(daemonVolume(j.Dir), "source")
	reserved := filepath.Join(daemonVolume(j.Dir), "reservations")
	if err := errors.Join(os.Rename(source, source+".cut"), os.Rename(olderJournal(j.Dir), source),
		os.Rename(reserved, reserved+".cut"), os.Mkdir(reserved, 0o700)); err != nil {
		return err
	}
	for range 2 {
		s := r.step(ctx, j, journalOlder, false, func(*served) error { return nil })
		if s.Error != "" {
			break // the judge names it; what was acknowledged is in the other one
		}
	}
	return errors.Join(os.Rename(source, olderJournal(j.Dir)), setAside(olderJournal(j.Dir)), os.Rename(source+".cut", source),
		os.Rename(reserved, filepath.Join(j.Dir, "reserved")), setAside(filepath.Join(j.Dir, "reserved")), os.Rename(reserved+".cut", reserved), syncDir(daemonVolume(j.Dir)))
}

// step starts the daemon, lets use work with it, waits for the removal, and stops it.
func (r *Result) step(ctx context.Context, j Job, journal string, trim bool, use func(*served) error) *Step {
	s := Step{Journal: journal, Trim: trim, Swept: !j.Start.removes()}
	from, err := logEnd(j.Dir)
	var d *served
	if err == nil {
		d, err = serveDaemonWith(j.Dir, trim, startReady, nil)
	}
	if err == nil {
		s.Served = true
		err = use(d)
		if !s.Swept {
			s.Swept = waitSwept(ctx, j.Dir)
		}
		err = errors.Join(err, d.stop())
	}
	if err != nil {
		s.Error = oneLine(err.Error())
	}
	for _, line := range logOf(j.Dir, from) {
		if strings.Contains(line, "workspace") && len(s.Said) < maxSaid {
			s.Said = append(s.Said, line)
		}
	}
	if trim && s.Served {
		taken, err := startSaid(j.Dir, from, nil)
		if s.Taken = "reused"; err != nil {
			s.Taken = "unknown: " + err.Error()
		} else if why := taken.fallback(); why != "" {
			s.Taken = "built anew: " + why
		}
	}
	if s.After, err = lookAt(j.Dir); err != nil {
		s.Error = strings.TrimPrefix(s.Error+"; "+oneLine(err.Error()), "; ")
	}
	r.Start.Steps = append(r.Start.Steps, s)
	return &r.Start.Steps[len(r.Start.Steps)-1]
}

// afterCut starts the volume with the journal that the cut left, compares it, writes what the
// next round's older journal lacks, and starts it once more where that says something.
func (r *Result) afterCut(ctx context.Context, j Job) error {
	trim := j.Start.Case == startTrim
	var model *startScript
	use := func(d *served) error {
		got, err := d.client.snapshot()
		if err != nil {
			return err
		}
		if model, r.At, r.Outcome, r.Error = j.Start.find(j.Seed, r.Logged, got); r.Outcome != OutcomeOK {
			return nil
		}
		return model.tail(j, d, Stretch{modeChange, tailOps})
	}
	s := r.step(ctx, j, journalCut, trim, use)
	if m := tornText.FindStringSubmatch(s.Error); m != nil && !s.Served {
		r.Tail = &Tail{File: m[1]}
		r.Tail.At, _ = strconv.ParseInt(m[2], 10, 64)
		r.Tail.Size, _ = strconv.ParseInt(m[3], 10, 64)
		if err := repairTail(ctx, j.Dir); err != nil {
			return err
		}
		if s = r.step(ctx, j, journalCut, trim, use); r.Outcome == OutcomeOK {
			r.Outcome = OutcomeTorn
		}
	}
	if s.Error != "" {
		return errors.New(s.Error)
	}
	if !keeps(*r, r.Logged) || j.Start.exchanged() {
		return nil // the next round starts it once more
	}
	again := func(d *served) error {
		got, err := d.client.snapshot()
		if why := diff(got, model.model); err == nil && why != "" {
			err = fmt.Errorf("second start: %.600s", why)
		}
		return err
	}
	if s = r.step(ctx, j, journalCut, trim, again); s.Error != "" {
		return errors.New(s.Error)
	}
	return nil
}

// waitSwept asks the daemon until it has looked at all old workspaces. A stop would end that.
func waitSwept(ctx context.Context, dir string) bool {
	env, err := daemonHere()
	if err != nil {
		return false
	}
	for end := time.Now().Add(sweepWait); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		out, err := env.run(ctx, "nfs-status", "--config", daemonConfig(dir))
		var status struct {
			Kept *uint64 `json:"old_workspaces_kept"`
		}
		if err == nil && json.Unmarshal(out, &status) == nil && status.Kept != nil {
			return true
		}
	}
	return false
}

// logOf are the lines of the daemon's log behind from.
func logOf(dir string, from int64) []string {
	f, err := os.Open(filepath.Join(dir, "daemon.log"))
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	raw, _ := io.ReadAll(io.NewSectionReader(f, from, maxStartLog))
	return strings.Split(strings.TrimSpace(string(raw)), "\n")
}
