//go:build linux

package daemoncli

// Attacks of the reviewer on the cold start of a successor (task ad5, T15, second part; docs/reviews/REVIEW-ad5-t15.md).

import (
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// writes has C take n more files, each of which a client is told of.
func (l *coldAgain) writes(n int, why string) {
	l.t.Helper()
	for i := range n {
		name := fmt.Sprintf("%s-%d", why, i)
		l.p.must(2, createCommand(l.root, name))
		l.names = append(l.names, name)
	}
}

// A had copies, went down, and C told clients of more. Then B and C go down too, before A has any of that. So A's disk is the slower one, and
// it is of the next pair.
func TestReviewT15bTheDiskOfALags(t *testing.T) {
	for _, at := range []int{0, 2} {
		t.Run(itoa(at), func(t *testing.T) {
			l := newColdAgain(t)
			l.endsHere(0)
			l.writes(40, "behind A")
			l.endsHere(2)
			l.endsHere(1)
			l.rises(0, 60) // alone: it waits for somebody who takes its join record
			l.noneServes(0)
			l.rises(1, 61)
			l.rises(2, 62)
			l.settled2(0, 1, 2)
			for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
				l.noneServes(0, 1, 2)
			}
			lacks := 0
			for _, j := range l.p.journalsOf(2) {
				lacks += len(j.Frames) - len(l.p.framesOf(0, j.Stream))
			}
			if lacks < 40 {
				t.Fatalf("A lacks only %d frames of C", lacks)
			}
			l.goesOver(at, "--cold")
			l.has(0)
		})
	}
}

// Only C was started again, and B and A run on. C has a disk with everything and a session with nobody who counts it: it never gets a right.
func TestReviewT15bOnlyCIsNew(t *testing.T) {
	l := newColdAgain(t)
	l.endsHere(2)
	l.rises(2, 62)
	l.settled2(2)
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		l.noneServes(0, 2)
		if err := l.serves[1].node.Replication().Ready(); err == nil {
			t.Log("B is ready still")
		}
	}
}

// The command comes at A's node and at C's at once. One attempt gets the volume.
func TestReviewT15bTwoCommandsAtOnce(t *testing.T) {
	l := newColdAgain(t)
	for _, m := range []int{0, 1, 2} {
		l.endsHere(m)
	}
	for _, m := range []int{0, 1, 2} {
		l.rises(m, byte(60+m))
	}
	l.settled2(0, 1, 2)
	var got [3]string
	l.p.await("an attempt", func() bool {
		t.Run("both", func(t *testing.T) {
			for _, m := range []int{0, 2} {
				t.Run(itoa(m), func(t *testing.T) {
					t.Parallel()
					r, _, _ := l.give(m, "takeover-start", append(l.named2(), "--cold")...)
					got[m] = r.Attempt
				})
			}
		})
		return got[0] != "" || got[2] != ""
	})
	t.Logf("%q", got)
	owner := ""
	l.p.await("a reservation", func() bool {
		owner = l.reserved(2)
		return owner == got[0] && owner != "" || owner == got[2] && owner != ""
	})
	at := 0
	if owner == got[2] {
		at = 2
	}
	l.leads(at)
	if c := l.goesThroughIt(owner); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	if got[2-at] != "" {
		if c := l.controller(2 - at); c != nil && c.State == "FINISHED" {
			t.Fatalf("two attempts finished: %+v", c)
		}
	}
	l.has(0)
}

// All go down once more behind a step of the cold start of a successor, and the next one finishes, with the other node as its leader.
func TestReviewT15bDownBehindEachStep(t *testing.T) {
	for _, x := range []struct {
		step   string
		kind   uint8
		behind bool
		at     int
	}{
		{"C1", transition.TypeComplete, false, 0}, {"S2", transition.TypeComplete, false, 2}, {"L2", transition.TypeComplete, true, 0}, {"I3", transition.TypeComplete, true, 2}, {"I4", transition.TypeIntent, true, 0},
	} {
		t.Run(x.step+"-"+itoa(x.at), func(t *testing.T) {
			l := newColdAgain(t)
			l.writes(5, "before")
			dead, opts := new(atomic.Bool), l.opts()
			opts.takeoverSeams.disk = func(r participant.Root) participant.Root {
				return &deadDisk{Root: r, step: x.step, kind: x.kind, behind: x.behind, dead: dead}
			}
			for _, m := range []int{0, 1, 2} {
				l.endsHere(m)
			}
			for _, m := range []int{0, 1, 2} {
				if m == x.at {
					l.risesWith(m, byte(60+m), opts)
				} else {
					l.rises(m, byte(60+m))
				}
			}
			l.settled2(0, 1, 2)
			l.leads(x.at)
			first := ""
			l.p.await("the first attempt", func() bool {
				r, _, err := l.give(x.at, "takeover-start", append(l.named2(), "--cold")...)
				first = r.Attempt
				return err == nil
			})
			done := map[int]bool{}
			for end := time.Now().Add(20 * time.Minute); !dead.Load(); time.Sleep(5 * time.Millisecond) {
				if c := l.controller(x.at); c.Approval != nil && !done[int(c.Approval.Number)] {
					done[int(c.Approval.Number)] = true
					l.approves(c.Approval, first)
				}
				if time.Now().After(end) {
					t.Fatalf("%+v", l.controller(x.at))
				}
			}
			l.noneServes(0, 1, 2)
			for _, m := range []int{0, 1, 2} {
				if l.rig.Guest(l.node(m)).Running {
					l.endsHere(m)
				} else {
					l.stopOne(m)
				}
			}
			for _, m := range []int{0, 1, 2} {
				l.rises(m, byte(70+m))
			}
			told := ""
			second, other := "", 2-x.at
			l.leads(other)
			l.p.await("the second attempt", func() bool {
				r, _, err := l.give(other, "takeover-start", append(l.named2(), "--cold", "--supersede", first, "--node-gone", l.configs[x.at].NodeID)...)
				if now := fmt.Sprintf("%+v", r.Refused); now != told {
					told = now
					t.Log(now)
				}
				second = r.Attempt
				return err == nil
			})
			if c := l.goesThroughIt(second); c.State != "FINISHED" {
				t.Fatalf("%+v", c)
			}
			l.has(0)
		})
	}
}

// carries is a person who brings the authority and its base from node from to node to.
func (l *coldAgain) carries(from, to int, files []string) {
	l.t.Helper()
	for _, name := range files {
		raw, err := os.ReadFile(name)
		at := filepath.Join(filepath.Dir(l.configs[to].AllOriginAuthority), filepath.Base(name))
		if err = errors.Join(err, os.WriteFile(at, raw, 0o600)); err != nil {
			l.t.Fatal(err)
		}
	}
}

// Two takeovers, and then a cold start: C is the sequencer of the third authority, A has the clients, and B's node came back. A and C go down,
// and B's node and A's are the pair. B's disk has two bases, the older one first in the chain, and gets the newer one from A.
func TestReviewT15bBehindTwoTakeovers(t *testing.T) {
	l := newColdAgain(t)
	l.writes(3, "second")
	l.endsHere(1)
	l.rises(1, 61)
	l.settled2(1)
	l.goesOver(0, "--stops-recorded")
	l.has(0)
	l.names = append(l.names, "behind the cold start")
	older := l.second
	_, third, _ := l.serves[0].node.Replication().InstalledAuthority()
	r, _, err := l.give(0, "takeover-base", "--volume", l.configs[0].VolumeID)
	if err != nil || len(r.Files) != 2 {
		t.Fatalf("%+v, %v", r, err)
	}
	l.stopOne(1)
	l.mu.Lock()
	running := l.rig.Guest(l.node(1)).Running
	l.mu.Unlock()
	t.Log("B's guest runs:", running)
	l.p.ontoCopy(1)
	l.carries(0, 1, r.Files)
	// The base of the second authority under the name of the third: an old one must not be taken for the new.
	name := l.configs[1].AllOriginAuthority + ".base-" + hex.EncodeToString(third[:])
	good, err := os.ReadFile(name)
	old, err2 := os.ReadFile(l.configs[1].AllOriginAuthority + ".base-" + hex.EncodeToString(older[:]))
	if err = errors.Join(err, err2, os.WriteFile(name, old, 0o600)); err != nil {
		t.Fatal(err)
	}
	l.rises(1, 71)
	l.second, l.lost = third, l.node(2)
	l.p.await("the refusal of the old base", func() bool {
		h, ok := l.serves[1].node.Held()
		return ok && errors.Is(h.Err, normalnode.ErrBaseFile)
	})
	name = l.configs[1].AllOriginAuthority + ".base-" + hex.EncodeToString(third[:])
	for _, raw := range [][]byte{good[:len(good)-7], good} { // a torn one, and then the good one
		if err := errors.Join(os.WriteFile(name+".x", raw, 0o600), os.Rename(name+".x", name)); err != nil {
			t.Fatal(err)
		}
		if len(raw) < len(good) {
			time.Sleep(time.Second)
			if h, ok := l.serves[1].node.Held(); !ok || !errors.Is(h.Err, normalnode.ErrBaseFile) {
				t.Fatalf("a torn base is taken: %+v", h)
			}
		}
	}
	l.settled2(1)
	for i := range 10 {
		n := fmt.Sprintf("third-%d", i)
		l.p.must(0, createCommand(l.root, n))
		l.names = append(l.names, n)
	}
	for i, m := range []int{0, 2} {
		l.stopOne(m)
		l.recorded(m, byte(80+i), l.node(2), l.node(0))
	}
	l.startsHere(0)
	l.startsHere(2)
	l.settled2(0, 2)
	l.leads(1)
	attempt, told := "", ""
	l.p.await("the start of the third takeover", func() bool {
		r, _, err := l.give(1, "takeover-start", "--volume", l.configs[0].VolumeID, "--lost-node", l.configs[2].NodeID, "--authority", hexHash(third), "--cold")
		if now := fmt.Sprintf("%+v", r.Refused); now != told {
			told = now
			t.Log(now)
		}
		attempt = r.Attempt
		return err == nil
	})
	if c := l.goesThroughIt(attempt); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	l.p.await("a write at B", func() bool {
		_, err := l.p.call(1, clientRoot, createCommand(l.root, "of the fourth"))
		return err == nil || errors.Is(err, fsapi.Exists)
	})
	for _, name := range append(l.names, "of the fourth") {
		if _, err := l.p.call(1, clientRoot, fsapi.Command{Operation: fsapi.Lookup, Parent: l.root, Name: name, Unreferenced: true}); err != nil {
			t.Errorf("%s at B: %v", name, err)
		}
	}
}
