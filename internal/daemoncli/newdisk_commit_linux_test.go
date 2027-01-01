//go:build linux

package daemoncli

// C's disk is lost behind the commit, and then more goes wrong (docs/spec/Takeover/24-a-new-disk.md, "Behind the commit").

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// emptyDisk gives node m a new, empty disk. Its daemon is down.
func (l *wholeLab) emptyDisk(m int) {
	l.t.Helper()
	l.losesDisk(m)
	if err := os.Mkdir(filepath.Join(l.configs[m].ControlDir, "normal-journal"), 0o700); err != nil {
		l.t.Fatal(err)
	}
}

// fillsAt fills the new disk of node m from the sequencer B and from other, whose picture is the older one.
func (l *coldAgain) fillsAt(m, other int) {
	l.t.Helper()
	l.emptyDisk(m)
	s := l.sets()
	third := s.diskOf(other)
	if out, err := s.nodeFills(m, s.diskOf(1), third, "--new-disk", "--confirm"); err != nil {
		l.t.Fatalf("%v\n%s", err, out)
	}
}

// unserved is a volume whose takeover came to I4, with C's daemon down and A and B under the successor that served nobody.
func unserved(t *testing.T) *coldAgain {
	t.Helper()
	besideTheBarrier(t)
	l := newCommitted(t, "I4")
	l.endsHere(2)
	l.endsHere(1)
	l.rises(0, 59)
	l.rises(1, 51)
	l.settled2(1)
	l.endsHere(0)
	l.joins(0, 1, 60)
	return l
}

// lostAgain begins the cold start at node m and waits until its log is dead. Then the disk of m is lost, B's guest starts again if it was stopped, and the
// next attempt goes on from a new disk of m.
func (l *coldAgain) lostAgain(m, other int, dead interface{ Load() bool }) {
	l.t.Helper()
	l.leads(m)
	attempt, stopped := "", false
	l.p.await("the start", func() bool {
		r, _, err := l.give(m, "takeover-start", append(l.named2(), "--cold")...)
		attempt = r.Attempt
		return err == nil
	})
	done := map[int]bool{}
	l.p.await("the end of the controller's log", func() bool {
		if c := l.controller(m); c.Approval != nil && !done[int(c.Approval.Number)] {
			done[int(c.Approval.Number)] = true
			stopped = stopped || c.Approval.Stop
			l.approves(c.Approval, attempt)
		}
		return dead.Load()
	})
	l.endsHere(m)
	l.fillsAt(m, other)
	if stopped {
		l.stopOne(1)
	} else {
		l.endsHere(1)
	}
	l.rises(1, 71)
	l.rises(m, 72)
	l.p.await("the floors", func() bool {
		_, _, err := l.give(m, "takeover-floors", "--volume", l.configs[m].VolumeID)
		return err == nil
	})
	l.goesOver(m, "--cold", "--supersede", attempt)
}

// The next takeover loses C's disk too, the first one of C or one that was filled, when A or B has its promise and nobody has a frame of C. The new disk gets
// the promise, which closes the authority, and has to open its journal all the same.
func TestTheDiskIsLostAgain(t *testing.T) {
	for _, x := range []struct {
		name, step string
		filled     bool
		// at A: behind its S1 the report of A names the first frame of C, of which nobody has a copy yet.
		atA bool
	}{{"C2", "C2", false, false}, {"S1", "S1", false, true}, {"S2", "S2", false, false}, {"filled", "C1", true, false}} {
		t.Run(x.name, func(t *testing.T) {
			l := unserved(t)
			if x.filled {
				l.fillsAt(2, 0)
			}
			var at fsapi.UUID
			if x.atA {
				at = l.node(0)
			}
			dead := l.risesUntilAt(2, 52, x.step, at)
			l.settled2(2)
			if x.filled {
				l.hasFloors(2, l.named2())
			}
			l.lostAgain(2, 0, dead)
			l.has(0)
		})
	}
}

// The same at A, the third node, which leads the cold start.
func TestTheThirdNodeLosesItsDiskInTheColdStart(t *testing.T) {
	besideTheBarrier(t)
	l := newCommitted(t, "I4")
	l.endsHere(2)
	l.endsHere(1)
	l.rises(2, 52)
	l.rises(1, 51)
	l.settled2(1, 2)
	r, _, err := l.give(2, "takeover-base", "--volume", l.configs[2].VolumeID)
	if err != nil || len(r.Files) != 2 {
		t.Fatalf("%+v, %v", r, err)
	}
	for _, name := range r.Files {
		l.brings(name)
	}
	dead := l.risesUntil(0, 60, "C2")
	l.settled2(0)
	l.lostAgain(0, 2, dead)
}

// A power cut in the first frame of the partner on its new disk leaves half a frame. The next start writes one.
func TestTheFirstFrameOfThePartnerIsCut(t *testing.T) {
	l := unserved(t)
	l.fillsAt(2, 0)
	l.rises(2, 52)
	l.settled2(2)
	l.endsHere(2)
	if err := os.RemoveAll(filepath.Join(l.configs[2].ControlDir, "journal-ends-v1")); err != nil { // the note of a clean stop
		t.Fatal(err)
	}
	cut := 0
	err := filepath.WalkDir(filepath.Join(l.configs[2].ControlDir, "normal-journal", "origin-v3"), func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		st, err := d.Info()
		if err != nil {
			return err
		}
		cut++
		return os.Truncate(name, st.Size()/2)
	})
	if err != nil || cut != 1 {
		t.Fatal(err, cut)
	}
	l.rises(2, 53)
	l.settled2(2)
	l.hasFloors(2, l.named2())
	l.goesOver(2, "--cold")
	l.has(0)
}

// The successor served. Whether B runs on in the launch that it names or was started again, the partner gets no new disk.
func TestThePartnerOfAnAuthorityThatServed(t *testing.T) {
	besideTheBarrier(t)
	l := newColdAgain(t)
	s := l.sets()
	l.endsHere(2)
	l.emptyDisk(2)
	for _, again := range []bool{false, true} {
		if again {
			l.endsHere(1)
			l.rises(1, 51)
			l.settled2(1)
		}
		third := s.diskOf(0)
		if out, err := s.fills(s.diskOf(1), third, "--new-disk", "--confirm"); err == nil || !strings.Contains(err.Error(), "shows that the volume served") {
			t.Fatalf("%v\n%s", err, out)
		}
	}
}
