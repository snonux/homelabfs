package smokeadapter

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// journalName is the runner's journal in the plan's state directory.
const journalName = "journal.json"

// cleaning are L10's own commands. Before their end nothing is lost, so one that was in use
// or not sent may be tried again.
var cleaning = []string{"unmount", "stop", "stop-a", "stop-b", "remove", "remove-a", "remove-b", "mount-point"}

// cleanRun says why the records on the controller are not those of a run without a failure, or
// nothing. The request only repeats what the runner or a person made of them, and a clean L10
// removes what a failure left to look at. It looks at all volumes of the run.
func cleanRun(req labrunner.SmokeRequest) error {
	for _, v := range req.Plan.Live.Volumes {
		one := req
		one.Volume = v.ID
		ended, err := ledgerOf(one).ended()
		if err != nil {
			return refused("%s: %s", v.ID, err) // nothing is sent, so this end is certain
		}
		steps, err := stepsOf(one)
		if err != nil {
			return err
		}
		if why := commandEnds(ended).unclean(steps); why != "" {
			return refused("%s: %s", v.ID, why)
		}
	}
	return cleanJournal(req)
}

// unclean names the first command that failed or was never done, or the first step whose
// probe has no end.
func (c commandEnds) unclean(steps map[string]operation) string {
	done := map[string]bool{}
	for key, end := range c {
		done[attemptOf(key)] = done[attemptOf(key)] || did(end)
	}
	for _, key := range slices.Sorted(maps.Keys(c)) {
		_, name, _ := strings.Cut(attemptOf(key), ".")
		if end := c[key]; end.Sent && !end.Busy && !did(end) {
			return key + " has a failure as its recorded end"
		}
		if !done[attemptOf(key)] && !slices.Contains(cleaning, name) {
			return key + " was never done"
		}
	}
	for _, dir := range slices.Sorted(maps.Keys(steps)) {
		if step := steps[dir].Step; !done[step+".probe"] {
			return "the probe of " + step + " was never done"
		}
	}
	return ""
}

// attemptOf is STEP.COMMAND of a key that may have a number.
func attemptOf(key string) string {
	parts := strings.Split(key, ".")
	return strings.Join(parts[:min(2, len(parts))], ".")
}

// cleanJournal looks at the runner's own record of the steps before cleanup, but not of the one
// that asks, which is still running if it is collect: a check can fail
// although every command was done, and only the runner writes that down. So without its journal
// nobody can say that the run was clean.
func cleanJournal(req labrunner.SmokeRequest) error {
	var s labrunner.State
	err := labrunner.ReadJSON(filepath.Join(req.Plan.StateDir, journalName), &s)
	if errors.Is(err, os.ErrNotExist) {
		return refused("the runner's journal is missing, so nobody can say that no step failed: %w", err)
	}
	if err != nil {
		return refused("the runner's journal cannot be read: %w", err)
	}
	if s.PlanHash != req.PlanHash || s.Aborted {
		return refused("the runner's journal is of another plan or an aborted run")
	}
	for _, r := range s.Results {
		if r.Phase != "cleanup" && r.ID != req.Step.ID && slices.Contains([]string{"failed", "ambiguous", "started"}, r.Status) {
			return refused("the runner has step %s as %s", r.ID, r.Status)
		}
	}
	for _, r := range s.History {
		if r.Phase != "cleanup" && r.Status == "failed" {
			return refused("the runner had step %s as failed", r.ID)
		}
	}
	return nil
}
