package smokeadapter

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/labrunner"
)

func endIs(from, to string) string { return strings.Replace(itDid, from, to, 1) }

// recordOf puts the start and the end of a command of volume on record, as an adapter does.
func (m *machines) recordOf(t *testing.T, volume, key, end string) {
	t.Helper()
	m.stateFile(t, "smoke-sent."+volume+"."+key+".json", "{}")
	if end != "" {
		m.stateFile(t, "smoke-ended."+volume+"."+key+".json", end)
	}
}

func (m *machines) stateFile(t *testing.T, name, data string) {
	t.Helper()
	old := m.dir
	m.dir = m.req.Plan.StateDir
	defer func() { m.dir = old }()
	m.file(t, name, data)
}

// Whatever the request says: a run with a failure or an open end on record keeps everything,
// and L10 sends nothing, so that preservation finds all as it was.
func TestCleanL10NeedsACleanRun(t *testing.T) {
	t.Parallel()
	const own, other = "hfs-smoke-run-f0", "hfs-smoke-run-f1"
	journal := func(result, history string) func(*testing.T, *machines) {
		return func(t *testing.T, m *machines) {
			m.stateFile(t, "journal.json", `{"plan_hash":"`+m.req.PlanHash+`","results":[`+result+`],"history":[`+history+`]}`)
		}
	}
	record := func(volume, key, end string) func(*testing.T, *machines) {
		return func(t *testing.T, m *machines) { m.recordOf(t, volume, key, end) }
	}
	for name, tc := range map[string]struct {
		before func(*testing.T, *machines)
		want   string // "" if the volume goes
	}{
		"nothing more":          {func(*testing.T, *machines) {}, ""},
		"a probe that was done": {record(own, "L03-0.probe", itDid), ""},
		"a failed probe":        {record(own, "L03-0.probe", endIs(`"exit": 0`, `"exit": 10`)), "failure as its recorded end"},
		"a killed one":          {record(own, "L03-0.probe", endIs(`"exit": 0`, `"exit": 137`)), "failure as its recorded end"},
		"one that never ran":    {record(own, "L03-0.probe", itDidNot), "never done"},
		"one that ran later": {func(t *testing.T, m *machines) {
			m.recordOf(t, own, "L03-0.probe", itDidNot)
			m.recordOf(t, own, "L03-0.probe.2", itDid)
		}, ""},
		"an unmount in use":      {record(own, "L10-9.unmount", endIs(`"busy": false`, `"busy": true`)), ""},
		"an unmount that failed": {record(own, "L10-9.unmount", endIs(`"exit": 0`, `"exit": 10`)), "failure as its recorded end"},
		"another volume failed":  {record(other, "L03-0.probe", endIs(`"exit": 0`, `"exit": 10`)), other + ": L03-0.probe has a failure"},
		"another volume's end":   {record(other, "L03-0.probe", ""), other + ": "},
		"a step without a probe": {func(t *testing.T, m *machines) {
			m.req.Step.ID = "L03-0"
			must(t, labrunner.WriteJSON(operationPath(m.req), operation{PlanHash: m.req.PlanHash, Volume: own, Step: "L03-0", Directory: "d"}))
		}, "the probe of L03-0 was never done"},
		"a failed check":       {journal(`{"id":"L03-0","phase":"smoke","status":"failed"}`, ""), "L03-0 as failed"},
		"an ambiguous step":    {journal(`{"id":"L03-0","phase":"smoke","status":"ambiguous"}`, ""), "L03-0 as ambiguous"},
		"failed before":        {journal(`{"id":"L03-0","phase":"smoke","status":"passed"}`, `{"id":"L03-0","phase":"smoke","status":"failed"}`), "had step L03-0 as failed"},
		"a journal of its own": {journal(`{"id":"L03-0","phase":"smoke","status":"passed"},{"id":"L10-0","phase":"cleanup","status":"started"}`, `{"id":"L10-0","phase":"cleanup","status":"failed"}`), ""},
		"another plan":         {func(t *testing.T, m *machines) { m.stateFile(t, "journal.json", `{"plan_hash":"x"}`) }, "another plan"},
		"aborted": {func(t *testing.T, m *machines) {
			m.stateFile(t, "journal.json", `{"plan_hash":"`+m.req.PlanHash+`","aborted":true}`)
		}, "aborted"},
		"a journal cut": {func(t *testing.T, m *machines) { m.stateFile(t, "journal.json", `{"plan`) }, "the runner's journal cannot be read"},
		"no journal": {func(t *testing.T, m *machines) {
			must(t, os.Remove(filepath.Join(m.req.Plan.StateDir, journalName)))
		}, "the runner's journal is missing"},
		"a journal that does not open": {func(t *testing.T, m *machines) {
			at := filepath.Join(m.req.Plan.StateDir, journalName)
			must(t, os.Remove(at))
			must(t, os.Mkdir(at, 0o700))
		}, "the runner's journal cannot be read"},
		"an empty journal": {func(t *testing.T, m *machines) { m.stateFile(t, journalName, "") }, "the runner's journal cannot be read"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := fakeMachinesWithAgent(t)
			m.mustCreate(t)
			if strings.HasPrefix(name, "another volume") {
				second := m.req.Plan.Live.Volumes[0]
				second.ID = other
				m.req.Plan.Live.Volumes = append(slices.Clone(m.req.Plan.Live.Volumes), second)
				m.authorize(t)
			}
			tc.before(t, m)
			sent := len(m.sent(t))
			r, err := m.step(t, "L10")
			if err != nil || r.Success != (tc.want == "") || r.VolumeDeleted != r.Success || !strings.Contains(r.Message, tc.want) {
				t.Fatalf("%q, %v", r.Message, err)
			}
			if tc.want != "" && (len(m.since(t, sent)) != 0 || !m.exists("serving") || !m.exists(volumeAt+"/volume/source/data")) {
				t.Errorf("sent %q", m.since(t, sent))
			}
		})
	}
}

// Without a floor in the plan nothing is healthy, and the reason names the key.
func TestNoFloorInThePlan(t *testing.T) {
	t.Parallel()
	m := fakeMachinesWithAgent(t).asks(t)
	m.req.Plan.Live.MinFreeBytes = 0
	m.mustCreate(t)
	m.file(t, "facts", laterFacts().String())
	if r, err := m.step(t, "L10"); err != nil || r.VolumeDeleted || !strings.Contains(r.Message, "health-unchanged (f0: the plan does not set live.min_free_bytes") {
		t.Errorf("%q, %v", r.Message, err)
	}
}

// The floor itself is enough, one byte less is not, although the loss is within the budget.
func TestFloorOfFreeSpace(t *testing.T) {
	t.Parallel()
	for free, want := range map[uint64]string{1 << 29: "", 1<<29 - 1: "bytes free, the plan wants 536870912 left"} {
		m := fakeMachinesWithAgent(t).asks(t)
		s := plainFacts
		s.free = 1 << 30
		m.file(t, "facts", s.String())
		m.mustCreate(t)
		s = laterFacts()
		s.free = free
		m.file(t, "facts", s.String())
		if r, err := m.step(t, "L10"); err != nil || r.VolumeDeleted != (want == "") || !strings.Contains(r.Message, want) {
			t.Errorf("%d: %q, %v", free, r.Message, err)
		}
	}
}
