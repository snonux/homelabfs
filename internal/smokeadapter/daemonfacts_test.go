package smokeadapter

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// saidFacts is what the daemon of the lab adds to its nfs-status.
type saidFacts struct {
	used, disk, history, diskAge, uptime, peak, free, fsAge uint64
	boot                                                    string
}

var plainFacts = saidFacts{used: 5000, disk: 1 << 20, history: 2 << 20, diskAge: 9, uptime: 100, peak: 60 << 20, free: 5 << 30, fsAge: 3, boot: strings.Repeat("0a", 16)}

func (s saidFacts) String() string {
	return fmt.Sprintf(`,"used_bytes":%d,"disk_bytes":%d,"history_disk_bytes":%d,"disk_age_seconds":%d,"host":{"boot_id":%q,"daemon_uptime_seconds":%d,`+
		`"daemon_memory_bytes":1,"daemon_memory_peak_bytes":%d,"fs_total_bytes":%d,"fs_free_bytes":%d,"fs_age_seconds":%d}`,
		s.used, s.disk, s.history, s.diskAge, s.boot, s.uptime, s.peak, uint64(9<<30), s.free, s.fsAge)
}

// asks makes the adapter ask for the facts, as Serve does it, with a daemon that says them.
func (m *machines) asks(t *testing.T) *machines {
	t.Helper()
	m.req.Plan.Live.DaemonFacts, m.req.Plan.Live.MinFreeBytes, m.adapter.health = true, 1<<29, nil
	m.file(t, "facts", plainFacts.String())
	return m
}

// laterFacts is what the daemon says after another look at everything.
func laterFacts() saidFacts {
	s := plainFacts
	s.uptime += 300
	return s
}

func TestCleanupWithDaemonFacts(t *testing.T) {
	m := fakeMachines(t).asks(t)
	createAndCleanup(t, m, func() { m.file(t, "facts", laterFacts().String()) })
}

// Without the key nothing of it is used, whatever the daemon says.
func TestDaemonFactsAreOff(t *testing.T) {
	t.Parallel()
	m := writing(t, "").asks(t)
	m.ranClean(t)
	m.req.Plan.Live.DaemonFacts = false
	// L10 comes last, for it unmounts. Over a map it came first in half of the runs, and L09 was not asked.
	for _, x := range []struct{ operation, want string }{{"L09", noUsedBytes}, {"L10", noFacts}} {
		r, err := m.step(t, x.operation)
		if err != nil || r.Success || !strings.Contains(r.Message, x.want) || !strings.Contains(r.Message, noFacts) {
			t.Errorf("%s: %q, %v", x.operation, r.Message, err)
		}
	}
	var made made
	if err := labrunner.ReadJSON(madePath(m.req), &made); err != nil || made.Before != nil {
		t.Errorf("%+v, %v", made, err)
	}
}

// Every difference that the daemon can see keeps the volume, with its daemon.
func TestHostChanged(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		change func(*saidFacts)
		want   string // "" if it is no change
	}{
		"nothing":            {func(*saidFacts) {}, ""},
		"space of the run":   {func(s *saidFacts) { s.free -= 1 << 30 }, ""},
		"more space":         {func(s *saidFacts) { s.free *= 2 }, ""},
		"a byte too many":    {func(s *saidFacts) { s.free -= 1<<30 + 1 }, "less free than after create"},
		"the floor":          {func(s *saidFacts) { s.free = 9 << 29 }, ""},
		"another boot":       {func(s *saidFacts) { s.boot = strings.Repeat("0b", 16) }, "the host was started again"},
		"a younger daemon":   {func(s *saidFacts) { s.uptime = 99 }, "the daemon was started again"},
		"no boot":            {func(s *saidFacts) { s.boot = "" }, "does not know the boot"},
		"the same look":      {func(s *saidFacts) { s.uptime, s.fsAge = 150, 53 }, errSameLook.Error()},
		"cut to seconds":     {func(s *saidFacts) { s.uptime, s.fsAge = 105, 4 }, errSameLook.Error()},
		"just another look":  {func(s *saidFacts) { s.uptime, s.fsAge = 105, 3 }, ""},
		"a disk that hangs":  {func(s *saidFacts) { s.fsAge = maxFSAge + 1 }, "last answered 61 seconds ago"},
		"another generation": {nil, "the daemon was started again"},
		"an older daemon":    {nil, "says nothing of its host"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := fakeMachinesWithAgent(t).asks(t)
			m.mustCreate(t)
			s := laterFacts()
			if tc.change != nil {
				tc.change(&s)
			}
			m.file(t, "facts", s.String())
			if tc.change == nil {
				m.file(t, map[string]string{"another generation": "restarted", "an older daemon": "facts"}[name], strings.Repeat("later", len(name)/16))
			}
			r, err := m.step(t, "L10")
			if err != nil || r.Success != (tc.want == "") || !strings.Contains(r.Message, tc.want) || r.VolumeDeleted != r.Success || m.exists("serving") == r.Success {
				t.Fatalf("%q, %v", r.Message, err)
			}
			seen := string(r.Evidence["health-unchanged"])
			for _, unknown := range unknownToDaemon {
				if !strings.Contains(seen, unknown) {
					t.Errorf("the evidence does not name %q: %s", unknown, seen)
				}
			}
		})
	}
}

// A create that did not see the facts leaves nothing to compare with.
func TestNoFactsAtCreate(t *testing.T) {
	t.Parallel()
	m := fakeMachinesWithAgent(t).asks(t)
	m.file(t, "facts", "")
	m.mustCreate(t)
	m.asks(t)
	if r, err := m.step(t, "L10"); err != nil || r.VolumeDeleted || !strings.Contains(r.Message, "after create: the daemon says nothing of its host") {
		t.Errorf("%q, %v", r.Message, err)
	}
}

func TestBoundedResources(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		change func(*saidFacts)
		want   string
	}{
		"within":          {func(s *saidFacts) { s.used, s.disk, s.history = 16<<20, 1<<29, 1<<29 }, ""},
		"used":            {func(s *saidFacts) { s.used = 16<<20 + 1 }, "more than the plan allows"},
		"disk":            {func(s *saidFacts) { s.disk = 1<<30 + 1 }, "more than the plan allows"},
		"the two of them": {func(s *saidFacts) { s.disk, s.history = 1<<29, 1<<29+1 }, "more than the plan allows"},
		"an overflow":     {func(s *saidFacts) { s.disk, s.history = 1<<20, 1<<64-1 }, "more than the plan allows"},
		"memory":          {func(s *saidFacts) { s.peak = 4<<30 + 1 }, "more than the plan allows"},
		"an old look":     {func(s *saidFacts) { s.diskAge = maxDiskAge + 1 }, "last looked at the disk"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := writing(t, "").asks(t)
			// create saw no facts, so only bounded-resources is asked here.
			s := plainFacts
			tc.change(&s)
			m.file(t, "facts", s.String())
			r, err := m.step(t, "L09")
			if err != nil || r.Success || slices.Contains(r.Checks, "bounded-resources") != (tc.want == "") || !strings.Contains(r.Message, tc.want) || !strings.Contains(r.Message, noReplicas) {
				t.Errorf("%q, %q, %v", r.Checks, r.Message, err)
			}
		})
	}
	t.Run("unknown", func(t *testing.T) {
		t.Parallel()
		m := writing(t, "").asks(t)
		m.file(t, "facts", "")
		if r, err := m.step(t, "L09"); err != nil || slices.Contains(r.Checks, "bounded-resources") || !strings.Contains(r.Message, "does not know all of its use") {
			t.Errorf("%q, %q, %v", r.Checks, r.Message, err)
		}
	})
}

// A failed run whose volume is kept, with all that the runner asks for.
func TestFailedRunWithDaemonFacts(t *testing.T) {
	t.Parallel()
	m := fakeMachinesWithAgent(t).asks(t)
	m.mustCreate(t)
	m.preserves(t)
	m.file(t, "facts", laterFacts().String())
	m.keptWith(t, 5000)

	// The daemon has ended: nobody can say it now, and nothing is made up.
	r, err := m.step(t, "L10")
	if err != nil || r.Success || len(r.RetainedVolumes) != 0 || !r.PreservedFailedData || !strings.Contains(r.Message, "had ended before it was asked") || strings.Contains(r.Message, noUsedBytes) {
		t.Errorf("again: %q, %+v, %v", r.Message, r.RetainedVolumes, err)
	}
}

// keptWith wants an L10 after a failed run that proves everything.
func (m *machines) keptWith(t *testing.T, used int64) {
	t.Helper()
	r, err := m.step(t, "L10")
	if err != nil || !r.Success || !slices.Equal(r.Checks, labrunner.SmokeChecks(m.req)) || !r.PreservedFailedData || len(r.RetainedVolumes) != 1 || m.exists("serving") {
		t.Fatalf("%q, %q, %+v, %v", r.Checks, r.Message, r.RetainedVolumes, err)
	}
	v := m.req.Plan.Live.Volumes[0]
	want := labrunner.RetainedSmokeVolume{ID: v.ID, Guest: v.Guest, Owner: v.Owner, Exists: true, MaxBytes: v.MaxBytes, UsedBytes: used, RetainUntil: retainUntil(m.req.Plan)}
	if got := r.RetainedVolumes[0]; got != want || !strings.Contains(string(r.Evidence["retained-inventory"]), fmt.Sprintf(`"used_bytes":%d`, used)) {
		t.Errorf("%+v, want %+v; %s", got, want, r.Evidence["retained-inventory"])
	}
}

func TestMoreUsedThanThePlan(t *testing.T) {
	t.Parallel()
	m := fakeMachinesWithAgent(t).asks(t)
	m.mustCreate(t)
	m.preserves(t)
	s := plainFacts
	s.used = 1 << 40
	m.file(t, "facts", s.String())
	if r, err := m.step(t, "L10"); err != nil || r.Success || len(r.RetainedVolumes) != 0 || !r.PreservedFailedData || !strings.Contains(r.Message, "are more than the plan's") {
		t.Errorf("%q, %v", r.Message, err)
	}
}
