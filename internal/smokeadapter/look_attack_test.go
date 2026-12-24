package smokeadapter

// Attacks of the second look at slice A3: the look before the removal and the moment after
// it, the log's copy, and an answer that comes twice. The findings F2 to F4 of that review
// are cured; the tests that held them are turned round.

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/labrunner"
)

func TestSecondLookAttacks(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", fakeAgent(t))
	for name, attack := range map[string]func(*testing.T){
		"OwnersThatDiffer":    ownersThatDiffer,
		"AfterTheLook":        afterTheLook,
		"BlankName":           blankName,
		"LogGrowsAfterCopy":   logGrowsAfterCopy,
		"LogAtItsLimit":       logAtItsLimit,
		"OldAnswerComesAgain": oldAnswerComesAgain,
		"PIDFileComesBack":    pidFileComesBack,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			attack(t)
		})
	}
}

// Files and directories of another user stop the removal, wherever they are.
func ownersThatDiffer(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("NOT TESTED with other users: needs root")
	}
	for name, want := range sample(t, 3, map[string]string{
		"db/run":                         "own directory",
		volumeAt:                         "own directory",
		volumeAt + "/volume":             "own directory",
		"run":                            "own directory",
		"CONTROL":                        "own directory",
		"CONTROL/node.json":              "plain files",
		volumeAt + "/daemon.log":         "plain files",
		volumeAt + "/volume/source/data": "plain files",
		volumeAt + "/volume/source":      "plain files",
	}) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := fakeMachinesWithAgent(t)
			m.mustCreate(t)
			must(t, os.Lchown(m.path(strings.Replace(name, "CONTROL", m.control(), 1)), 12345, 0))
			r, err := m.step(t, "L10")
			if err != nil || r.VolumeDeleted || !strings.Contains(r.Message, want) || !m.exists(volumeAt+"/volume/source/data") || !m.exists(m.control()+"/node.json") {
				t.Errorf("%q, %v", r.Message, err)
			}
		})
	}
}

// F2: what happens while the last and slow part of the look runs is still seen, because the
// quick part comes once more. A daemon cannot start: the script keeps the volume's lock.
func afterTheLook(t *testing.T) {
	for name, tc := range map[string]struct{ then, kept, want string }{
		"evidence comes":         {`touch "$T/` + volumeAt + `/evidence.tar"`, volumeAt + "/evidence.tar", "exact contents"},
		"a daemon starts":        {`"$T/bin/homelabfs" nfs-serve --config "$T/copy.json" --disposable-validation </dev/null >/dev/null 2>"$T/said" & echo $! >"$T/byhand"; sleep 1`, "", ""},
		"the run becomes a link": {`cp -a "$T/db/run" "$T/kept"; mv "$T/db/run" "$T/first"; ln -s "$T/kept" "$T/db/run"`, "kept/hfs-smoke-run-f0/volume/source/data", "directory but a link"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := fakeMachinesWithAgent(t)
			m.mustCreate(t)
			raw, err := os.ReadFile(m.path(volumeAt, "config.json"))
			must(t, err)
			m.file(t, "copy.json", strings.NewReplacer(labrunner.SmokeHostRoot, m.path("db"), labrunner.SmokeControlRoot, m.path("run")).Replace(string(raw)))
			must(t, writeProgram(m.path("bin/id"), "#!/bin/sh\n"+tc.then+"\n[ -e \"$T/then\" ] || touch \"$T/then\"\nPATH=/usr/bin:/bin exec id \"$@\"\n"))
			t.Cleanup(func() { m.endByHand() })
			r, err := m.step(t, "L10")
			if !m.exists("then") {
				t.Fatalf("nothing happened at that moment: %q, %v", r.Message, err)
			}
			if tc.want == "" { // the daemon's own refusal, and the removal goes on
				said, _ := os.ReadFile(m.path("said"))
				if err != nil || !r.VolumeDeleted || m.exists("serving") || !strings.Contains(string(said), "temporarily unavailable") {
					t.Errorf("%q, %v; the daemon says %q", r.Message, err, said)
				}
				return
			}
			if err != nil || r.VolumeDeleted || !strings.Contains(r.Message, tc.want) || !m.exists(tc.kept) || !m.exists(m.control()+"/node.json") {
				t.Errorf("%q, %v", r.Message, err)
			}
		})
	}
}

func (m *machines) endByHand() {
	if pid, err := os.ReadFile(m.path("byhand")); err == nil {
		if p := strings.TrimSpace(string(pid)); p != "" {
			_ = exec.Command("kill", p).Run()
		}
	}
}

// F3: a name of blanks alone is a name like any other.
func blankName(t *testing.T) {
	for _, name := range []string{volumeAt + "/ ", volumeAt + "/volume/\n", "CONTROL" + "/\t"} {
		m := fakeMachinesWithAgent(t)
		m.mustCreate(t)
		name = strings.Replace(name, "CONTROL", m.control(), 1)
		m.file(t, name, "evidence")
		if r, err := m.step(t, "L10"); err != nil || r.VolumeDeleted || !m.exists(name) || !strings.Contains(r.Message, "exact contents") {
			t.Errorf("%q: %q, %v", name, r.Message, err)
		}
	}
}

// F4: a log that has more than its copy stays, and all with it.
func logGrowsAfterCopy(t *testing.T) {
	m := fakeMachinesWithAgent(t)
	m.mustCreate(t)
	ssh, err := os.ReadFile(m.adapter.ssh)
	must(t, err)
	grow := `case "$remote" in *'echo "$0 remove done"'*) echo late >>"$T/` + volumeAt + `/daemon.log"; touch "$T/grown";; esac` + "\nline="
	must(t, writeProgram(m.adapter.ssh, strings.Replace(string(ssh), "\nline=", "\n"+grow, 1)))
	r, err := m.step(t, "L10")
	kept, _ := os.ReadFile(filepath.Join(m.req.Plan.EvidenceDir, "smoke-daemon.hfs-smoke-run-f0.log"))
	if err != nil || !m.exists("grown") || r.VolumeDeleted || strings.Contains(string(kept), "late") || !strings.Contains(r.Message, "remove failed: copied log") || !m.exists(volumeAt+"/daemon.log") {
		t.Errorf("%q, %v", r.Message, err)
	}
}

// The largest log arrives whole, whatever is in it: bytes that JSON writes with six
// characters, and words that look like a script's last. One byte more keeps the volume.
func logAtItsLimit(t *testing.T) {
	const fixed = len("serving\n") + len("closed\n")
	forged := "\nhfs-smoke log done\nhfs-smoke log failed: x\n\x00\xff\r\n"
	for name, size := range map[string]int{"at the limit": maxLog, "one more": maxLog + 1} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := fakeMachinesWithAgent(t)
			m.mustCreate(t)
			m.appendLog(t, forged+strings.Repeat("\x01", size-fixed-len(forged)))
			r, err := m.step(t, "L10")
			kept, _ := os.ReadFile(filepath.Join(m.req.Plan.EvidenceDir, "smoke-daemon.hfs-smoke-run-f0.log"))
			if size > maxLog {
				if err != nil || r.VolumeDeleted || len(kept) != 0 || !m.exists(volumeAt+"/daemon.log") {
					t.Errorf("%.300q, %v, kept %d", r.Message, err, len(kept))
				}
				return
			}
			raw, merr := json.Marshal(r)
			must(t, merr)
			if err != nil || !r.Success || len(kept) != maxLog || !strings.Contains(string(kept), forged) {
				t.Errorf("%.300q, %v, kept %d", r.Message, err, len(kept))
			}
			t.Logf("the receipt has %d bytes, the check %d", len(raw), len(r.Evidence["volume-deleted"]))
		})
	}
}

// A machine that gives its answer to the first attempt again proves nothing for the second.
func oldAnswerComesAgain(t *testing.T) {
	m := fakeMachinesWithAgent(t)
	m.mustCreate(t)
	m.file(t, "busy", "")
	ssh, err := os.ReadFile(m.adapter.ssh)
	must(t, err)
	program := string(ssh)
	again := `case "$remote" in *'echo "$0 unmount done"'*) if [ -e "$T/old" ]; then cat "$T/old"; exit 11; fi; cp "$T/out" "$T/old";; esac` + "\n"
	i := strings.LastIndex(program, "\nexit $s")
	if i < 0 {
		t.Fatal("the fake ssh is another one")
	}
	must(t, writeProgram(m.adapter.ssh, program[:i+1]+again+program[i+1:]))
	if r, err := m.step(t, "L10"); err != nil || !strings.Contains(r.Message, "in use") || !m.exists("old") {
		t.Fatalf("%q, %v", r.Message, err)
	}
	if _, err := m.step(t, "L10"); !isUncertain(err) || !strings.Contains(err.Error(), "without the script's own last words") {
		t.Errorf("%v", err)
	}
	before := len(m.sent(t))
	if _, err := m.step(t, "L10"); !isUncertain(err) || !slices.Equal(m.sent(t)[before:], nil) || !m.exists(volumeAt+"/volume/source/data") {
		t.Errorf("%v, sent %q", err, m.sent(t)[before:])
	}
}

// Two parts of the looks that no other test held: found by taking them out.

// A PID file that is there again after the stop belongs to a daemon(8) that starts another.
func pidFileComesBack(t *testing.T) {
	m := fakeMachinesWithAgent(t)
	m.mustCreate(t)
	ssh, err := os.ReadFile(m.adapter.ssh)
	must(t, err)
	back := `case "$remote" in *'echo "$0 remove done"'*) echo 1 >"$T/` + m.control() + `.pid";; esac` + "\nline="
	must(t, writeProgram(m.adapter.ssh, strings.Replace(string(ssh), "\nline=", "\n"+back, 1)))
	if r, err := m.step(t, "L10"); err != nil || r.VolumeDeleted || !strings.Contains(r.Message, "remove failed: stopped daemon") || !m.exists(volumeAt+"/volume/source/data") {
		t.Errorf("%q, %v", r.Message, err)
	}
}

// A mount with the recorded device at the recorded place, but from another source, is no copy.
func TestCopyHasTheSource(t *testing.T) {
	v := labrunner.SmokeVolume{NFSServer: "172.31.254.1", NFSPort: 32049, GuestMount: "/mnt/x"}
	m := made{Device: "0:52", Source: "172.31.254.1:/"}
	const rest = " rw,port=32049,addr=172.31.254.1\n"
	for source, foreign := range map[string]int{"172.31.254.1:/": 0, "172.31.254.1:/a": 1, "server:/": 1} {
		s, err := readViews("90 80 0:52 / /mnt/x rw - nfs "+source+rest+"--\n", v, m)
		if err != nil || len(s.Mounts) != 1 || len(s.foreign) != foreign {
			t.Errorf("%s: %+v, %v", source, s, err)
		}
	}
}
