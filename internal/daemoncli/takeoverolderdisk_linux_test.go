//go:build linux

package daemoncli

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// diskOf copies the control directory of node m, with its journals, as it is at one moment: a snapshot of ZFS. A copy that takes a while has frames that
// name others which it lacks. So only the frames count that are no newer than a file made before the list, a moment before, as a clock of files has
// ticks: what such a frame names was there before it. None of them changes. Clients may write on meanwhile: until 2027-01-01 this waited for two
// lists that were the same, and beside a client that wrote fast enough it waited for good.
func (l *snapshotLab) diskOf(m int) string {
	l.t.Helper()
	dir := filepath.Join(l.t.TempDir(), "disk")
	const script = `set -e
cd "$1"
touch "$2.now"
sleep 0.05
is=$(find normal-journal \( -type d -o ! -newer "$2.now" \) | sort)
mkdir -m 700 "$2"
find . -mindepth 1 -maxdepth 1 ! -name normal-journal -exec cp -a -t "$2" {} +
printf '%s\n' "$is" | tar -c --no-recursion -T - | tar -xp -C "$2"`
	if out, err := exec.CommandContext(l.t.Context(), "sh", "-c", script, "sh", l.configs[m].ControlDir, dir).CombinedOutput(); err != nil {
		l.t.Fatalf("%v: %s", err, out)
	}
	return dir
}

// olderLab is a volume with a snapshot set, and the disk of C from that set. Behind it more was written, and C is down.
func olderLab(t *testing.T) (c *coldLab, l *snapshotLab, older string) {
	t.Helper()
	besideTheBarrier(t)
	c = newColdLab(t)
	l = c.sets()
	l.want["of1"], l.want["of2"] = true, true // of the lab itself
	l.makes(4, 1, 2)
	set := l.s.set(0xb1)
	l.s.hold(set.id, l.s.auth)
	older = l.diskOf(2)
	for _, x := range l.s.allow.Entries {
		if err := set.ack(x); err != nil {
			t.Fatal(err)
		}
	}
	if st := l.s.awaitPhase(set.id, "RELEASED"); *st.Outcome != "CAPTURED" {
		t.Fatalf("%+v", st)
	}
	l.makes(4, 1, 2)
	c.goesDown(2)
	return c, l, older
}

// refusedFor gives takeover-start at C until it is refused for want. It never begins.
func (l *snapshotLab) refusedFor(c *coldLab, want ...string) {
	l.t.Helper()
	said := ""
	defer func() {
		if l.t.Failed() {
			l.t.Log(said)
		}
	}()
	l.p.await("the refusal", func() bool { // until C joined again it is refused for that
		r, _, err := l.give(2, "takeover-start", append(c.named(), "--stops-recorded")...)
		if err == nil {
			l.t.Fatalf("begun: %+v", r)
		}
		said = fmt.Sprintf("%v %+v", err, r.Refused)
		return !slices.ContainsFunc(want, func(w string) bool { return !strings.Contains(said, w) })
	})
}

// C starts again on its disk of a snapshot set, and lacks what was written since. takeover-start refuses it before anything is stopped, so A and
// B go on. The disk that C had last is refused behind that start too, as it does not know the launch that ran on the other one: at S4 nobody
// could report for it.
func TestATakeoverRefusesADiskThatWasSetBack(t *testing.T) {
	c, l, older := olderLab(t)
	last := l.configs[2].ControlDir
	l.isOn(older)
	c.rises(2, 42)
	l.refusedFor(c, takeover.BlockSetBack, "ends there at frame", "nothing was written")
	mistaken := launchOf(l.serves[2]).Incarnation.String()
	l.makes(2, 1)

	c.goesDown(2)
	l.isOn(last)
	c.rises(2, 43)
	l.refusedFor(c, takeover.BlockSetBack, "knows its launch "+mistaken)
	l.makes(2, 1)
	if got := l.controller(2); got != nil && got.Runs {
		t.Fatalf("%+v", got)
	}
}
