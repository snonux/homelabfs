//go:build linux

package daemoncli

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/diskfill"
)

// basesAt brings node m the two files that takeover-base writes at A.
func (l *wholeLab) basesAt(m int) {
	l.t.Helper()
	r, _, err := l.give(0, "takeover-base", "--volume", l.configs[0].VolumeID)
	if err != nil || len(r.Files) != 2 {
		l.t.Fatalf("%+v, %v", r, err)
	}
	for _, name := range r.Files {
		raw, err := os.ReadFile(name)
		to := filepath.Join(filepath.Dir(l.configs[m].AllOriginAuthority), filepath.Base(name))
		if err = errors.Join(err, os.WriteFile(to, raw, 0o600)); err != nil {
			l.t.Fatal(err)
		}
	}
}

// quietDiskOf is diskOf of one moment, as a snapshot is: nothing changed while it was copied. Else a checkpoint can be there without its frames or its
// manifest, which says that the disk lost something.
func (l *snapshotLab) quietDiskOf(m int) (dir string) {
	l.t.Helper()
	list := func() string {
		out, err := exec.CommandContext(l.t.Context(), "find", l.configs[m].ControlDir, "-type", "f", "-printf", "%P %s %T@\n").Output()
		if err != nil {
			return "" // a file went meanwhile
		}
		return string(out)
	}
	l.p.ends() // the lab's own clients write all the time
	l.p.await("a moment without a write at daemon "+itoa(m), func() bool {
		before := list()
		dir = l.diskOf(m)
		return before != "" && list() == before
	})
	return dir
}

// The disk of the partner B is set back, and B started on it by mistake. No fill is offered to a partner. A stays the owner and takes C as its new
// partner, so B is the third node then, and comes back on that disk. At last A is lost, and B leads the takeover, with every write that a client was
// told of.
func TestAPartnerOnAnOlderDiskComesBack(t *testing.T) {
	for _, x := range []struct {
		name string
		runs bool // B still runs on the older disk when A is told to stay
		fill bool // the disk is filled before B starts again
	}{{"down", false, true}, {"runs", true, true}, {"nofill", false, false}} {
		t.Run(x.name, func(t *testing.T) {
			besideTheBarrier(t)
			l := &coldAgain{from: 0, to: 2, coldLab: newColdLab(t), names: []string{"of1", "of2"}}
			s := l.sets()
			writes := func(m int, name string) {
				l.p.await(name+", as a full view retires only what every node has", func() bool {
					_, err := l.p.call(m, clientRoot, createCommand(l.root, name))
					if err != nil && !errors.Is(err, fsapi.Unavailable) {
						t.Fatal(name, err)
					}
					return err == nil
				})
				l.names = append(l.names, name)
			}
			writes(1, "of B")
			l.copied()
			older := s.quietDiskOf(1)
			for _, name := range []string{"late 1", "late 2", "late 3"} {
				writes(1, name+" of B")
				writes(2, name)
			}
			l.goesDown(1)
			s.nodeIsOn(1, older)
			if out, err := s.nodeFills(1, s.diskOf(0), s.diskOf(2), "--confirm"); !errors.Is(err, diskfill.ErrRefused) || !strings.Contains(err.Error(), "this node is A or B") {
				t.Fatalf("%v\n%s", err, out)
			}
			l.rises(1, 41)
			l.p.await("the mistaken start under the authority", func() bool { return l.serves[1].node.Replication().Installed() })
			writes(2, "beside the older disk")
			if !x.runs {
				l.goesDown(1)
			}
			l.losesB()
			attempt := l.ownerStaysOnce("--stops-recorded")
			if x.runs {
				l.p.await("the wait for a person", func() bool { return l.controller(0).Approval != nil })
				l.stopOne(1)
			}
			if c := l.goesThroughIt(attempt); c.State != "FINISHED" {
				t.Fatalf("%+v", c)
			}
			l.second = l.authorityIs(0, 2)
			l.p.await("the first write", func() bool { return l.serves[0].node.Replication().FirstWriteWait() == nil })
			writes(2, "of the new pair")
			if x.fill {
				b, a := s.diskOf(2), s.diskOf(0)
				if out, err := s.nodeFills(1, a, b); !errors.Is(err, normalnode.ErrSuccessorAbsent) {
					t.Fatalf("%v\n%s", err, out)
				}
				l.basesAt(1)
				out, err := s.nodeFills(1, a, b, "--confirm")
				t.Log(out)
				if err != nil {
					t.Fatal(err)
				}
			} else {
				l.basesAt(1)
			}
			l.rises(1, 51)
			l.p.await("B under the successor", func() bool {
				_, has, ok := l.serves[1].node.Replication().InstalledAuthority()
				return ok && has == l.second
			})
			writes(2, "with B back")
			l.copied()
			l.endsHere(0)
			l.goesOver(1, "--stops-recorded")
			l.has(1)
		})
	}
}

// The same with the sequencer A. The other two take the volume over without it, and it comes back on the older disk as the third node, without a fill.
// B is the sequencer then. It is lost, and A leads the next takeover from that disk.
func TestASequencerOnAnOlderDiskComesBack(t *testing.T) {
	besideTheBarrier(t)
	l := &coldAgain{from: 1, to: 2, coldLab: newColdLab(t), names: []string{"of1", "of2"}}
	s := l.sets()
	writes := func(m int, name string) {
		l.p.await(name+", as a full view retires only what every node has", func() bool {
			_, err := l.p.call(m, clientRoot, createCommand(l.root, name))
			return err == nil
		})
		l.names = append(l.names, name)
	}
	writes(1, "of B")
	l.copied()
	older := s.quietDiskOf(0)
	for _, name := range []string{"late 1", "late 2", "late 3"} {
		writes(1, name+" of B")
		writes(2, name)
	}
	l.goesDown(0)
	s.nodeIsOn(0, older)
	l.rises(0, 41)
	l.p.await("the mistaken start under the authority", func() bool { return l.serves[0].node.Replication().Installed() })
	l.goesDown(0)
	attempt := ""
	l.p.await("the start of the attempt", func() bool {
		r, _, err := l.give(2, "takeover-start", append(l.named(), "--stops-recorded")...)
		attempt = r.Attempt
		return err == nil
	})
	if c := l.goesThroughIt(attempt); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	_, l.second, _ = l.serves[2].node.Replication().InstalledAuthority()
	l.pairServes()
	writes(2, "of the new pair")
	r, _, err := l.give(2, "takeover-base", "--volume", l.configs[2].VolumeID)
	if err != nil || len(r.Files) != 2 {
		t.Fatalf("%+v, %v", r, err)
	}
	for _, name := range r.Files {
		l.brings(name)
	}
	l.rises(0, 51)
	l.p.await("A under the successor", func() bool { return l.follows(l.second) })
	writes(2, "with A back")
	l.copied()
	l.lost = l.node(1)
	l.endsHere(1)
	l.goesOver(0, "--stops-recorded")
	l.has(0)
}

// The disk of the partner is from before the last takeover, which is two behind the next one. It gets the authority of now first, and then the volume is taken over
// without it. Then it follows, and leads the takeover after that.
func TestAPartnerOnADiskFromBeforeTheLastTakeover(t *testing.T) {
	besideTheBarrier(t)
	l := &coldAgain{from: 1, to: 2, coldLab: newColdLab(t), names: []string{"of1", "of2", "of the second authority"}}
	s := l.sets()
	l.copied()
	older := s.quietDiskOf(2)
	writes := func(m int, name string) {
		l.p.await(name+", as a full view retires only what every node has", func() bool {
			_, err := l.p.call(m, clientRoot, createCommand(l.root, name))
			return err == nil
		})
		l.names = append(l.names, name)
	}
	bringsBase := func(from, to int) {
		r, _, err := l.give(from, "takeover-base", "--volume", l.configs[from].VolumeID)
		if err != nil || len(r.Files) != 2 {
			t.Fatalf("%+v, %v", r, err)
		}
		for _, name := range r.Files {
			raw, err := os.ReadFile(name)
			if err = errors.Join(err, os.WriteFile(filepath.Join(filepath.Dir(l.configs[to].AllOriginAuthority), filepath.Base(name)), raw, 0o600)); err != nil {
				t.Fatal(err)
			}
		}
	}
	has := func(m int) bool {
		_, now, ok := l.serves[m].node.Replication().InstalledAuthority()
		return ok && now == l.second
	}
	files := []string(nil)
	l.second, files = l.comesBack()
	for _, name := range files {
		l.brings(name)
	}
	l.p.startsOnCopy(0)
	l.p.await("A under the second authority", func() bool { return has(0) })
	writes(2, "with A back")
	l.copied()

	l.endsHere(2)
	s.nodeIsOn(2, older)
	bringsBase(1, 2)
	l.rises(2, 41)
	l.p.await("C's older disk under the authority of now", func() bool { return has(2) })
	l.endsHere(2)
	l.from, l.lost = 2, l.node(2) // who is lost, for the command
	l.goesOver(1, "--owner-stays", "--stops-recorded")
	l.from, l.to = 1, 0
	_, l.second, _ = l.serves[1].node.Replication().InstalledAuthority()
	writes(0, "of the third authority")
	bringsBase(1, 2)
	l.rises(2, 51)
	l.p.await("C under the third authority", func() bool { return has(2) })
	writes(0, "with C back")
	l.copied()
	l.lost = l.node(1)
	l.endsHere(1)
	l.goesOver(2, "--stops-recorded")
	l.has(2)
}
