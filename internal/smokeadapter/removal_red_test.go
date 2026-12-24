package smokeadapter

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// R1: when a removal has begun, the script takes the control directory's name from its caller
// and compares it with nothing. The one of a neighbour whose create stopped after node-init
// goes, and the volume's own stays without a mark.
//
// THIS TEST IS RED until R1 is cured.
func TestRemovalOfANeighboursControl(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", fakeAgent(t))
	r := removable(t)
	must(t, os.Rename(r.path(volumeAt, "run.json"), r.path(volumeAt, "run.json.removing")))
	before := r.tree(t)
	for _, name := range []string{"0123456789ab", "ba9876543210"} { // a neighbour's, and none
		if said := r.send(t, map[int]string{5: name}); strings.HasSuffix(said, "remove done\n") || r.tree(t) != before {
			t.Errorf("%s: %q; the neighbour's identity is there: %v, the volume's own control directory: %v", name, said, r.exists("run/0123456789ab/node.json"), r.exists(r.control()))
		}
		r.whole(t)
		must(t, os.Rename(r.path(volumeAt, "run.json"), r.path(volumeAt, "run.json.removing")))
	}
}

// R2: after the mark's new name the volume's place becomes a link to a kept copy: at no turn
// does anything of the copy go.
//
// THIS TEST IS RED until R2 is cured.
func TestRemovalLinkAfterTheMark(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", fakeAgent(t))
	r := removable(t)
	for turn := 0; ; turn++ {
		r.whole(t)
		if r.exists("kept") {
			must(t, os.RemoveAll(r.path("kept")))
			must(t, os.RemoveAll(r.path("aside")))
		}
		r.when(t, turn, `cp -a "$T/db/run/hfs-smoke-run-f0" "$T/kept" 2>/dev/null && find "$T/kept" | sort >"$T/kept.before" && PATH=$real mv "$T/db/run/hfs-smoke-run-f0" "$T/aside" && ln -s "$T/kept" "$T/db/run/hfs-smoke-run-f0"; :`)
		said := r.send(t, nil)
		if !r.fired(t) {
			return
		}
		if !r.exists("kept") {
			continue
		}
		before, err := os.ReadFile(r.path("kept.before"))
		must(t, err)
		after, err := exec.Command("sh", "-c", `find "$0" | sort`, r.path("kept")).Output()
		must(t, err)
		if string(after) != string(before) {
			t.Errorf("turn %d: %q; the copy had\n%s and has\n%s", turn, said, before, after)
		}
	}
}
