package smokeadapter

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// removingFind stands in for find in a removal. It removes one name after the other, and
// after as many as "cut" says it kills the script that called it. The name in "stuck" stays,
// like a file with a flag of FreeBSD's that forbids to unlink it.
const removingFind = `#!/bin/sh
case " $* " in *" -delete "*) ;; *) PATH=/usr/bin:/bin exec find "$@";; esac
for a; do shift; [ "$a" = -delete ] && set -- "$@" -depth -print || set -- "$@" "$a"; done
PATH=/usr/bin:/bin find "$@" >"$T/names"
while IFS= read -r name; do
	if [ -e "$T/cut" ]; then
		n=$(cat "$T/cut")
		[ "$n" -gt 0 ] || { unlink "$T/cut"; kill -9 $PPID; exit 1; }
		echo $((n-1)) >"$T/cut"
	fi
	case "$name" in *"$(cat "$T/stuck" 2>/dev/null || echo //)") echo "find: $name: Operation not permitted" >&2; continue;; esac
	if [ -d "$name" ] && [ ! -L "$name" ]; then rmdir "$name"; else unlink "$name"; fi
done <"$T/names"
`

// remove sends the script of the removal itself, as a person does with the written scripts:
// the adapter never sends it a second time.
func (m *machines) remove(t *testing.T) string {
	t.Helper()
	var r made
	must(t, labrunner.ReadJSON(madePath(m.req), &r))
	kept, err := os.ReadFile(m.req.Plan.EvidenceDir + "/smoke-daemon." + r.Volume + ".log")
	must(t, err)
	name := strings.TrimPrefix(m.control(), "run/")
	c, err := script{name: "remove", body: removeBody, args: []string{"run", r.Volume, r.MarkSHA256, r.ConfigSHA256, name, r.VolumeID, sum(kept)}}.command()
	must(t, err)
	out, _ := exec.Command(m.adapter.ssh, "HostKeyAlias=f0", "timeout -k 5 20 "+c.line).CombinedOutput()
	return string(out)
}

// F1: a removal that ended in the middle can be sent again and then ends whole: after a kill
// between any two names, and after a name that could not go and now can.
func TestRemovalCanBeRepeated(t *testing.T) {
	m := fakeMachines(t)
	m.mustCreate(t)
	must(t, writeProgram(m.path("bin/find"), removingFind))
	m.file(t, "cut", "0")
	if _, err := m.step(t, "L10"); !isUncertain(err) || m.exists("cut") || !m.exists(volumeAt+"/volume/source/data") {
		t.Fatalf("the first removal was not cut off before its first name: %v", err)
	}
	must(t, exec.Command("cp", "-a", m.path("db"), m.path("db.whole")).Run())
	must(t, exec.Command("cp", "-a", m.path("run"), m.path("run.whole")).Run())
	whole := func() {
		for _, d := range []string{"db", "run"} {
			must(t, os.RemoveAll(m.path(d)))
			must(t, exec.Command("cp", "-a", m.path(d+".whole"), m.path(d)).Run())
		}
	}
	again := func(what string) {
		left := m.tree(t)
		if said := m.remove(t); !strings.HasSuffix(said, "remove done\n") || m.exists(volumeAt) || m.exists(m.control()) {
			t.Errorf("%s: the second one says %q; the first had left\n%s", what, said, left)
		}
	}
	cuts := 0
	for ; ; cuts++ {
		whole()
		m.file(t, "cut", strconv.Itoa(cuts))
		said := m.remove(t)
		if m.exists("cut") { // it came to its end before
			must(t, os.Remove(m.path("cut")))
			if !strings.HasSuffix(said, "remove done\n") {
				t.Fatalf("not cut off: %q", said)
			}
			break
		}
		again("killed after " + strconv.Itoa(cuts) + " names")
	}
	if cuts < 10 {
		t.Errorf("only %d moments: this tests too little", cuts)
	}
	for _, name := range []string{"source/data", "volume.json", "daemon.log", "node.json"} {
		whole()
		m.file(t, "stuck", name)
		if said := m.remove(t); strings.HasSuffix(said, "remove done\n") {
			t.Fatalf("%s went: %q", name, said)
		}
		must(t, os.Remove(m.path("stuck")))
		again(name + " could not go")
	}
}

// begun is a volume whose removal was cut off right after its first change.
func begun(t *testing.T) *machines {
	t.Helper()
	m := fakeMachinesWithAgent(t)
	m.mustCreate(t)
	must(t, writeProgram(m.path("bin/find"), removingFind))
	m.file(t, "cut", "0")
	if _, err := m.step(t, "L10"); !isUncertain(err) || !m.exists(volumeAt+"/run.json.removing") || m.exists(volumeAt+"/run.json") || !m.exists(m.control()+"/node.json") {
		t.Fatalf("not cut off after the first change: %v", err)
	}
	return m
}

// The states that a kill can leave where no find runs, and a boot in between, which takes
// all below /var/run: the second call ends each of them, and a third has nothing to do.
func TestRemovalIsEndedFromEveryState(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", fakeAgent(t))
	for name, left := range map[string][]string{
		"begun":                      nil,
		"a boot after it":            {"run"},
		"only the mark is left":      {"CONTROL", volumeAt + "/volume", volumeAt + "/config.json", volumeAt + "/daemon.log"},
		"only the directory is left": {"CONTROL", volumeAt + "/volume", volumeAt + "/config.json", volumeAt + "/daemon.log", volumeAt + "/run.json.removing"},
		"only the run is left":       {"CONTROL", volumeAt},
		"nothing is left":            {"CONTROL", "db/run"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := begun(t)
			for _, gone := range left {
				must(t, os.RemoveAll(m.path(strings.Replace(gone, "CONTROL", m.control(), 1))))
			}
			for range 2 {
				if said := m.remove(t); !strings.HasSuffix(said, "remove done\n") || m.exists("db/run") || m.exists(m.control()) || !m.exists("db") {
					t.Errorf("%q", said)
				}
			}
		})
	}
}

// That a removal has begun excuses only what is gone, nothing that is there.
func TestBegunRemovalStillLooks(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", fakeAgent(t))
	put := func(name string) func(*testing.T, *machines) {
		return func(t *testing.T, m *machines) { m.file(t, strings.Replace(name, "CONTROL", m.control(), 1), "x") }
	}
	for name, tc := range sample(t, 3, map[string]struct {
		before func(*testing.T, *machines)
		want   string
	}{
		"evidence":              {put(volumeAt + "/evidence.tar"), "exact contents of the host directory"},
		"in the volume":         {put(volumeAt + "/volume/x"), "exact contents of the volume"},
		"in the control":        {put("CONTROL/x"), "exact contents of the control directory"},
		"another mark":          {put(volumeAt + "/run.json.removing"), "recorded mark"},
		"two marks":             {put(volumeAt + "/run.json"), "single mark"},
		"another configuration": {put(volumeAt + "/config.json"), "recorded configuration"},
		"another log":           {put(volumeAt + "/daemon.log"), "copied log"},
		"a PID file":            {put("CONTROL.pid"), "stopped daemon"},
		"a mount": {func(t *testing.T, m *machines) {
			m.file(t, "hostmounts", "x "+m.path(volumeAt)+"/volume/in nullfs rw 0 0\n")
		}, "place without mounts"},
		"a link": {func(t *testing.T, m *machines) { must(t, os.Symlink("/", m.path(volumeAt, "volume/source/l"))) }, "plain files"},
		"the mark is a link": {func(t *testing.T, m *machines) {
			must(t, os.Rename(m.path(volumeAt, "run.json.removing"), m.path("mark")))
			must(t, os.Symlink(m.path("mark"), m.path(volumeAt, "run.json.removing")))
		}, "plain files"},
		"no control, no mark": {func(t *testing.T, m *machines) {
			must(t, os.RemoveAll(m.path(m.control())))
			must(t, os.Remove(m.path(volumeAt, "run.json.removing")))
		}, "own directory"},
	}) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := begun(t)
			tc.before(t, m)
			before := m.tree(t)
			if said := m.remove(t); !strings.Contains(said, "remove failed: ") || !strings.Contains(said, tc.want) || m.tree(t) != before {
				t.Errorf("%q", said)
			}
		})
	}
}

// F1: a flag that keeps a name is seen before anything goes, wherever it is.
func TestFlagsStopTheRemoval(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", fakeAgent(t))
	for name, want := range sample(t, 3, map[string]string{
		"db/run": "directory without flags", "run": "directory without flags",
		volumeAt: "plain files", volumeAt + "/run.json": "plain files", volumeAt + "/volume/source": "plain files", volumeAt + "/volume/source/data": "plain files",
		"CONTROL": "plain files", "CONTROL/node.json": "plain files",
	}) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := fakeMachinesWithAgent(t)
			m.mustCreate(t)
			at := m.path(strings.Replace(name, "CONTROL", m.control(), 1))
			info, err := os.Stat(at)
			must(t, err)
			must(t, os.Chmod(at, info.Mode()|os.ModeSticky)) // see machines_test.go
			before := m.tree(t)
			r, err := m.step(t, "L10")
			if err != nil || r.VolumeDeleted || !strings.Contains(r.Message, want) || m.tree(t) != strings.Replace(before, "./"+m.control()+".pid\n", "", 1) {
				t.Errorf("%q, %v", r.Message, err)
			}
			// The adapter does not send it again, even when nothing is in the way any more.
			must(t, os.Chmod(at, info.Mode()))
			if r, err := m.step(t, "L10"); err == nil && r.VolumeDeleted || !m.exists(volumeAt+"/run.json") {
				t.Errorf("sent again: %q, %v", r.Message, err)
			}
			kept := m.tree(t)
			if said := m.remove(t); !strings.HasSuffix(said, "remove done\n") {
				t.Errorf("by hand: %q; there was\n%s", said, kept)
			}
		})
	}
}
