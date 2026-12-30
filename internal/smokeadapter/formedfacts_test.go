package smokeadapter

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// nodeAt are the directories of the three nodes: f1 is A, f2 is B, and f0, the owner, is C.
var nodeAt = map[string]string{"f0": "", "f1": "nodes/f1/", "f2": "nodes/f2/"}

// nodesSay makes every daemon say s; only A says the used bytes.
func (m *machines) nodesSay(t *testing.T, s saidFacts) {
	t.Helper()
	for name := range nodeAt {
		m.nodeSays(t, name, s)
	}
}

func (m *machines) nodeSays(t *testing.T, name string, s saidFacts) {
	t.Helper()
	said := s.String()
	if name != "f1" {
		said = strings.Replace(said, fmt.Sprintf(`"used_bytes":%d,`, s.used), "", 1)
	}
	m.file(t, nodeAt[name]+"facts", said)
}

// threeFacts is a volume on three nodes, made under live.daemon_facts.
func threeFacts(t *testing.T) *machines {
	t.Helper()
	m := threeNodes(t).asks(t)
	m.nodesSay(t, plainFacts)
	m.mustCreate(t)
	return m
}

// create records what each daemon said of its host.
func TestFormedFactsAreRecorded(t *testing.T) {
	m := threeFacts(t)
	r, err := readMade(m.req)
	must(t, err)
	for name, b := range map[string]*hostBefore{"f0": r.Before, "f1": r.Peers["f1"].Before, "f2": r.Peers["f2"].Before} {
		if b == nil || hostKnown(b.Host) != nil || b.Generation == "" || time.Since(b.Asked) < 0 || time.Since(b.Asked) > time.Minute {
			t.Errorf("%s: %+v", name, b)
		}
	}
}

// Without the key none of it is recorded, whatever the daemons say.
func TestFormedFactsAreOff(t *testing.T) {
	m := threeNodes(t)
	m.nodesSay(t, plainFacts)
	m.mustCreate(t)
	raw, err := os.ReadFile(madePath(m.req))
	if must(t, err); strings.Contains(string(raw), `"before"`) || strings.Contains(string(raw), "asked") {
		t.Errorf("recorded without the key: %s", raw)
	}
}

// The preservation proves everything if all three daemons are well: the health of each, and the
// used bytes that A said while it still ran. A later one cannot ask again.
func TestKeepAFormedVolumeWithFacts(t *testing.T) {
	m := threeFacts(t)
	m.nodesSay(t, laterFacts())
	m.req.PreserveFailedData = true
	before := len(m.calls(t))
	m.keptWith(t, 5000)
	asked, stopped := -1, -1
	for i, c := range m.calls(t)[before:] {
		if strings.Contains(c, " nfs-status ") {
			asked = i
		}
		if stopped < 0 && strings.Contains(c, `echo "$0 stop`) {
			stopped = i
		}
	}
	if asked < 0 || stopped < asked {
		t.Errorf("the last question is call %d, the first stop %d", asked, stopped)
	}
	r, err := m.step(t, "L10")
	if err != nil || r.Success || len(r.RetainedVolumes) != 0 || !r.PreservedFailedData || !strings.Contains(r.Message, "had ended before it was asked") {
		t.Errorf("again: %q, %+v, %v", r.Message, r.RetainedVolumes, err)
	}
}

// A clean L10 proves the health of all three, and keeps the volume for its one other reason. The
// evidence has each node and stays far below the limit.
func TestCleanL10OfAFormedVolumeWithFacts(t *testing.T) {
	m := threeFacts(t)
	m.nodesSay(t, laterFacts())
	r, err := m.step(t, "L10")
	if err != nil || r.VolumeDeleted || !slices.Contains(r.Checks, "health-unchanged") || !strings.Contains(r.Message, "nothing removes a volume of three nodes") {
		t.Fatalf("%q, %q, %v", r.Checks, r.Message, err)
	}
	raw := r.Evidence["health-unchanged"]
	var seen map[string]map[string]struct {
		Before, After *hostBefore
		Passed        *int64 `json:"seconds_passed"`
	}
	must(t, json.Unmarshal(raw, &seen))
	for name := range nodeAt {
		if n := seen["f0"][name]; n.Before == nil || n.After == nil || n.Passed == nil || n.After.Host.UptimeSeconds != 400 {
			t.Errorf("%s: %+v", name, n)
		}
	}
	if len(raw) > maxSeen/3 {
		t.Errorf("%d bytes of evidence", len(raw))
	}
}

// What changed on any one node keeps the health open, with that node in the reason.
func TestFormedHealth(t *testing.T) {
	t.Parallel()
	facts := func(name string, change func(*saidFacts)) func(*testing.T, *machines) {
		return func(t *testing.T, m *machines) {
			s := laterFacts()
			change(&s)
			m.nodeSays(t, name, s)
		}
	}
	// asked moves create's question into the past, as if so many seconds had passed.
	asked := func(name string, seconds int) func(*testing.T, *machines) {
		return func(t *testing.T, m *machines) {
			m.record(t, func(r *made) {
				b := r.Before
				if name != "f0" {
					b = r.Peers[name].Before
				}
				b.Asked = b.Asked.Add(-time.Duration(seconds) * time.Second)
			})
		}
	}
	for name, tc := range map[string]struct {
		node   string
		change func(*testing.T, *machines)
		want   string // "" if it is healthy
	}{
		"350 s later":           {"f2", asked("f2", 350), ""},
		"another boot of A":     {"f1", facts("f1", func(s *saidFacts) { s.boot = strings.Repeat("0b", 16) }), "the host was started again"},
		"another boot of B":     {"f2", facts("f2", func(s *saidFacts) { s.boot = strings.Repeat("0b", 16) }), "the host was started again"},
		"a younger B":           {"f2", facts("f2", func(s *saidFacts) { s.uptime = 99 }), "the daemon was started again"},
		"B again, for longer":   {"f2", asked("f2", 1000), "it runs for 400 s, and 100"},
		"C again, for longer":   {"f0", asked("f0", 1000), "it runs for 400 s, and 100"},
		"the clock is set back": {"f1", asked("f1", -1000), "by the controller's clock"},
		"the floor of B":        {"f2", facts("f2", func(s *saidFacts) { s.free = 1 << 28 }), "the file system of f2 has 268435456 bytes free"},
		"space gone at A":       {"f1", facts("f1", func(s *saidFacts) { s.free -= 1<<30 + 1 }), "the file system of f1 has 1073741825 bytes less free"},
		"the same look at B":    {"f2", facts("f2", func(s *saidFacts) { s.uptime, s.fsAge = 150, 53 }), errSameLook.Error()},
		"B says nothing":        {"f2", func(t *testing.T, m *machines) { m.file(t, nodeAt["f2"]+"facts", "") }, "says nothing of its host"},
		"B does not answer":     {"f2", func(t *testing.T, m *machines) { silent(t, m, "f2") }, "nfs-status on the replica f2"},
		"B has an export":       {"f2", func(t *testing.T, m *machines) { must(t, os.Remove(m.path(nodeAt["f2"]+"is-b"))) }, "node B says that it has an export"},
		"A has none":            {"f1", func(t *testing.T, m *machines) { m.file(t, nodeAt["f1"]+"is-b", "") }, "node A does not serve"},
		"another program at B":  {"f2", func(t *testing.T, m *machines) { must(t, os.Remove(m.path(nodeAt["f2"]+"bin"))); other(t, m, "f2") }, "the candidate has"},
		"another node at A":     {"f1", func(t *testing.T, m *machines) { swapNode(t, m, "f1") }, "create made"},
		"no record of B's facts": {"f2", func(t *testing.T, m *machines) {
			m.record(t, func(r *made) { p := r.Peers["f2"]; p.Before = nil; r.Peers["f2"] = p })
		}, "create did not record"},
	} {
		t.Run(name, func(t *testing.T) {
			m := threeFacts(t)
			m.nodesSay(t, laterFacts())
			tc.change(t, m)
			r, err := m.step(t, "L10")
			if err != nil || r.VolumeDeleted || slices.Contains(r.Checks, "health-unchanged") != (tc.want == "") || !strings.Contains(r.Message, tc.want) || tc.want != "" && !strings.Contains(r.Message, tc.node+": ") {
				t.Fatalf("%q, %q, %v", r.Checks, r.Message, err)
			}
			for other := range nodeAt {
				if tc.want != "" && other != "f0" && other != tc.node && strings.Contains(r.Message, other+": ") {
					t.Errorf("%s is named too: %q", other, r.Message)
				}
			}
		})
	}
}

// other gives a node its own programs, with a daemon that is not the candidate.
func other(t *testing.T, m *machines, name string) {
	t.Helper()
	at := m.path(nodeAt[name] + "bin")
	must(t, os.Mkdir(at, 0o700))
	entries, err := os.ReadDir(m.path("bin"))
	must(t, err)
	for _, e := range entries {
		if e.Name() != "homelabfs" {
			must(t, os.Symlink(m.path("bin", e.Name()), filepath.Join(at, e.Name())))
		}
	}
	must(t, writeProgram(filepath.Join(at, "homelabfs"), "#!/bin/sh\ntouch \"$T/started\"\n"))
	t.Cleanup(func() {
		if m.exists(nodeAt[name] + "started") {
			t.Error("a program that is not the candidate was started")
		}
	})
}

// silent stops a node from answering, while its daemon runs.
func silent(t *testing.T, m *machines, name string) {
	t.Helper()
	m.file(t, nodeAt[name]+"no-export", "")
	time.Sleep(200 * time.Millisecond) // the daemon looks every 20 ms
	must(t, os.Remove(m.path(nodeAt[name]+"serving")))
}

// swapNode lets the daemon of a node say that it is another one.
func swapNode(t *testing.T, m *machines, name string) {
	t.Helper()
	at := m.path(nodeAt[name] + volumeAt + "/config.json")
	raw, err := os.ReadFile(at)
	must(t, err)
	must(t, os.WriteFile(at, []byte(strings.Replace(string(raw), nodeIDs[name], nodeIDs["f0"], 1)), 0o600))
}

// A daemon that does not know its host yet is asked again. What stays missing is missing in the
// record, create passes, and the health does not.
func TestFormedFactsMissingAtCreate(t *testing.T) {
	m := threeNodes(t).asks(t)
	m.nodesSay(t, plainFacts)
	m.file(t, nodeAt["f2"]+"facts", "")
	m.mustCreate(t)
	m.nodesSay(t, laterFacts())
	r, err := m.step(t, "L10")
	if err != nil || slices.Contains(r.Checks, "health-unchanged") || !strings.Contains(r.Message, "f2: after create: the daemon says nothing of its host") {
		t.Errorf("%q, %v", r.Message, err)
	}
}

// L09 holds every node to the limits of one, takes the used bytes from A, and proves the health
// of all three.
func TestFormedResources(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		node   string
		change func(*saidFacts)
		want   string
	}{
		"within":         {"f1", func(s *saidFacts) { s.used, s.disk, s.history = labrunner.SmokeFormedBytes, 1<<29, 1<<29 }, ""},
		"used at A":      {"f1", func(s *saidFacts) { s.used = labrunner.SmokeFormedBytes + 1 }, "more than the plan allows"},
		"disk of B":      {"f2", func(s *saidFacts) { s.disk = 1<<30 + 1 }, "more than the plan allows"},
		"history of A":   {"f1", func(s *saidFacts) { s.history = 1 << 30 }, "more than the plan allows"},
		"memory of C":    {"f0", func(s *saidFacts) { s.peak = 4<<30 + 1 }, "more than the plan allows"},
		"an old B":       {"f2", func(s *saidFacts) { s.diskAge = maxDiskAge + 1 }, "last looked at the disk"},
		"A knows no use": {"f1", nil, "does not know all of its use"},
	} {
		t.Run(name, func(t *testing.T) {
			m := threeNodes(t).asks(t)
			p := &m.req.Plan
			p.Budget.IOBytes, p.Live.MaxOperations, p.Live.GuestWrites = 16<<20, 1000, true
			p.Live.UID, p.Live.GID, p.Live.DeniedUID = os.Getuid(), os.Getgid(), 21002
			m.realProbe(t, "")
			m.nodesSay(t, plainFacts)
			m.mustCreate(t)
			m.nodesSay(t, laterFacts())
			s := laterFacts()
			if tc.change != nil {
				tc.change(&s)
				m.nodeSays(t, tc.node, s)
			} else {
				m.file(t, nodeAt[tc.node]+"facts", strings.Replace(s.String(), fmt.Sprintf(`"used_bytes":%d,`, s.used), "", 1))
			}
			r, err := m.step(t, "L09")
			if err != nil || !slices.Contains(r.Checks, "health-after") || slices.Contains(r.Checks, "bounded-resources") != (tc.want == "") || !strings.Contains(r.Message, tc.want) {
				t.Fatalf("%q, %q, %v", r.Checks, r.Message, err)
			}
			if tc.want != "" && !strings.Contains(r.Message, tc.node+": the ") {
				t.Errorf("%s is not named: %q", tc.node, r.Message)
			}
			raw := r.Evidence["bounded-resources"]
			var seen map[string]map[string]resources
			must(t, json.Unmarshal(raw, &seen))
			if n := seen["f0"]; len(n) != 3 || n["f2"].After.UsedBytes != nil || n["f0"].Before == nil || n["f1"].Before != nil || len(raw) > maxSeen/3 {
				t.Errorf("%d bytes: %s", len(raw), raw)
			}
		})
	}
}

// No used bytes are made up: if A does not know them, or serves no more, the volume is kept all
// the same and its receipt says why.
func TestFormedUsedBytesUnknown(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		change func(*testing.T, *machines)
		want   string
	}{
		"not known": {func(t *testing.T, m *machines) {
			s := laterFacts()
			m.file(t, nodeAt["f1"]+"facts", strings.Replace(s.String(), fmt.Sprintf(`"used_bytes":%d,`, s.used), "", 1))
		}, "f1: the daemon does not know the used bytes"},
		"too many": {func(t *testing.T, m *machines) {
			s := laterFacts()
			s.used = 1 << 30
			m.nodeSays(t, "f1", s)
		}, "f1: 1073741824 used bytes are more than the plan's"},
		"A serves no more": {func(t *testing.T, m *machines) { m.file(t, nodeAt["f1"]+"is-b", "") }, "f1: node A does not serve"},
	} {
		t.Run(name, func(t *testing.T) {
			m := threeFacts(t)
			m.nodesSay(t, laterFacts())
			tc.change(t, m)
			m.req.PreserveFailedData = true
			r, err := m.step(t, "L10")
			if err != nil || r.Success || !r.PreservedFailedData || len(r.RetainedVolumes) != 0 || slices.Contains(r.Checks, "retained-inventory") || !strings.Contains(r.Message, tc.want) || m.exists("serving") {
				t.Errorf("%q, %+v, %v", r.Message, r.RetainedVolumes, err)
			}
		})
	}
}
