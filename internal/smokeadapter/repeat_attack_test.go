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
	name := strings.TrimPrefix(m.control(), "run/")
	c, err := script{name: "remove", body: removeBody, args: []string{"run", r.Volume, r.MarkSHA256, r.ConfigSHA256, name, r.VolumeID}}.command()
	must(t, err)
	out, _ := exec.Command(m.adapter.ssh, "HostKeyAlias=f0", "timeout -k 5 20 "+c.line).CombinedOutput()
	return string(out)
}

// F1: a removal that ended in the middle can be sent again and then ends whole: after a kill
// between any two names, and after a name that could not go and now can.
//
// THIS TEST IS RED until F1 is cured.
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
