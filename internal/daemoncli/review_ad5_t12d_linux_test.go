//go:build linux

package daemoncli

// The second look at the cures of T12: what lies in the directory of the fence broker when another attempt takes the place of one.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/brokerfiles"
)

// stopCall is how long the call for a stop waits on the clock of the lab: three minutes, made sixty times shorter.
const stopCall = 3 * time.Second

// A person approved a stop for the first attempt, and nobody carried it yet. Then they give the command again and name that attempt. It
// is over, and the second one waits for an approval of its own. Who carries the files now must not stop the guest of A for the first one.
func TestReviewT12dAStopOfAnAttemptThatWasReplaced(t *testing.T) {
	l := newWholeLab(t)
	l.isAway(true)
	l.stopOne(0)
	first := l.begins(2)
	want := l.waitsForAPerson()
	l.approves(want, first)
	asks := func(kind string) (n int) {
		all, err := os.ReadDir(filepath.Join(l.dirs[2], "ask"))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range all {
			if strings.HasPrefix(e.Name(), kind) {
				n++
			}
		}
		return n
	}
	carry := func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if _, err := brokerfiles.Serve(t.Context(), l.dirs[2], l.rig.Client()); err != nil {
			t.Fatal(err)
		}
	}
	l.p.await("the question", func() bool { return asks("recorded-stop-") == 1 })
	carry()
	l.p.await("the request for the stop", func() bool { return asks("submit-") == 1 })
	time.Sleep(stopCall + 300*time.Millisecond) // between two tries: a call that is cut off takes its ask away by itself
	second := l.begins(2, "--supersede", first)
	l.comesTo(2, "the wait of the second attempt for a person", func(c *admin.TakeoverController) bool { return c.Attempt == second && c.Approval != nil })
	left := asks("submit-")
	carry()
	if n := l.rig.Stops(l.node(0)); left != 0 || n != 0 {
		t.Errorf("%d requests of the attempt that is over lie there, and the guest of A was stopped %d times without an approval for the second one", left, n)
	}
}
