package smokeadapter

import (
	"encoding/json"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
)

// beforeOf is what create records of a daemon that says s.
func beforeOf(t *testing.T, s saidFacts) *hostBefore {
	t.Helper()
	var said admin.NFS
	must(t, json.Unmarshal([]byte("{"+strings.TrimPrefix(s.String(), ",")+"}"), &said))
	return &hostBefore{Generation: "at-start", Host: said.Host}
}

// Health is asked without the runner's word: a daemon that says after with what it said of
// its file system before.
func compareHealth(t *testing.T, before, after func(*saidFacts)) (healthy bool, message string, deleted bool) {
	t.Helper()
	m := fakeMachinesWithAgent(t).asks(t)
	s := plainFacts
	before(&s)
	m.file(t, "facts", s.String())
	m.mustCreate(t)
	after(&s)
	m.file(t, "facts", s.String())
	r, err := m.step(t, "L10")
	if err != nil {
		t.Fatal(err)
	}
	return r.Success, r.Message, r.VolumeDeleted
}

// The file system had just what the plan needs, and now it has nothing left.
func TestAFullFileSystemIsNotHealthy(t *testing.T) {
	t.Parallel()
	healthy, message, deleted := compareHealth(t, func(s *saidFacts) { s.free = 1 << 30 }, func(s *saidFacts) { s.free = 0; s.uptime += 300 })
	if healthy || deleted {
		t.Errorf("healthy with 0 bytes free, volume deleted: %v, %q", deleted, message)
	}
}

// The disk hangs since right after create: the answer that the daemon gives is the one that it
// gave then, so nothing was compared.
func TestTheSameAnswerIsNoComparison(t *testing.T) {
	t.Parallel()
	healthy, message, _ := compareHealth(t, func(*saidFacts) {}, func(s *saidFacts) { s.uptime += 50; s.fsAge += 50 })
	if healthy {
		t.Errorf("the answer of before create's end counts as one of now: %q", message)
	}
}

// The adapter has it on record that a probe failed. If the request says all the same that the
// run was clean, the volume must stay: it is the evidence.
func TestCleanL10AfterAFailedProbeKeepsTheVolume(t *testing.T) {
	t.Parallel()
	m := writing(t, failingL03).asks(t)
	m.record(t, func(r *made) { r.Before = beforeOf(t, plainFacts) })
	if r, err := m.step(t, "L03"); err != nil || r.Success || !strings.Contains(r.Message, "squashed") {
		t.Fatalf("L03: %q, %v", r.Message, err)
	}
	if r, err := m.step(t, "L10"); err != nil || r.VolumeDeleted || r.Success {
		t.Errorf("the volume of a failed probe is removed: %q, %v", r.Message, err)
	}
}

// An earlier L10 has unmounted. The volume is blocked by now, and its daemon says the last
// used bytes that it knew: they are not proven to be those of the volume that is kept.
func TestUsedBytesOfABlockedDaemonAreNotProven(t *testing.T) {
	t.Parallel()
	m := fakeMachinesWithAgent(t).asks(t)
	m.mustCreate(t)
	m.preserves(t)
	m.file(t, "superblock-stays", "")
	if r, err := m.step(t, "L10"); err != nil || r.Success {
		t.Fatalf("%q, %v", r.Message, err)
	}
	m.file(t, "nfsfs", superblocks)
	// The fake daemon has no such state: its answer is changed on the way.
	raw := m.program(t)
	must(t, writeProgram(m.adapter.ssh, strings.Replace(raw, "\ns=$?\n", "\ns=$?\nsed -i 's/SERVING/BLOCKED/' \"$T/out\"\n", 1)))
	r, err := m.step(t, "L10")
	if err != nil || len(r.RetainedVolumes) != 0 {
		t.Errorf("%+v, %q, %v", r.RetainedVolumes, r.Message, err)
	}
}
