//go:build linux

package daemoncli

// The pair of a takeover, or one of it, goes down between the commit and the first write of the successor (task ad5). etcd has the
// successor, and nobody ever served it.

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
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// newCommitted is a volume whose A is lost, and whose takeover at C stops right behind that step for good.
func newCommitted(t *testing.T, step string) *coldAgain {
	t.Helper()
	l := &coldAgain{from: 1, to: 2, coldLab: newColdLab(t), names: []string{"of1", "of2"}}
	l.allDown()
	l.rises(1, 41)
	dead := l.risesUntil(2, 42, step)
	l.settled(1, 2)
	l.leads(2)
	l.stopsAt(2, step, l.cold(2), dead)
	return l
}

// risesUntil is rises for a node at which the log of a controller takes nothing any more behind the end of that step.
func (l *coldLab) risesUntil(m int, n byte, step string) *atomic.Bool {
	l.t.Helper()
	return l.risesUntilAt(m, n, step, fsapi.UUID{})
}

// risesUntilAt is risesUntil for a step that each node of the pair does, in the order of their IDs: behind the one of node at.
func (l *coldLab) risesUntilAt(m int, n byte, step string, at fsapi.UUID) *atomic.Bool {
	l.t.Helper()
	dead, opts := new(atomic.Bool), l.opts()
	opts.takeoverSeams.disk = func(r participant.Root) participant.Root {
		return &deadDisk{Root: r, step: step, kind: transition.TypeComplete, behind: true, at: at, dead: dead}
	}
	l.risesWith(m, n, opts)
	return dead
}

// stopsAt approves what the attempt at node m asks for until its log is dead, and takes the authority that etcd has then.
func (l *coldAgain) stopsAt(m int, step, attempt string, dead *atomic.Bool) {
	l.t.Helper()
	done := map[int]bool{}
	l.p.await("the end at "+step, func() bool {
		if c := l.controller(m); c.Approval != nil && !done[int(c.Approval.Number)] {
			done[int(c.Approval.Number)] = true
			l.approves(c.Approval, attempt)
		}
		return dead.Load()
	})
	got, err := l.p.ctl.GetActivation(l.t.Context(), uuidN(7))
	if err != nil {
		l.t.Fatal(err)
	}
	if n, err := hex.Decode(l.second[:], []byte(got.Activation.Authority)); err != nil || n != len(l.second) {
		l.t.Fatalf("%q, %v", got.Activation.Authority, err)
	}
	l.lost = l.node(l.from)
}

// joins starts the third node under the successor, with the files that takeover-base wrote at node at.
func (l *coldAgain) joins(m, at int, guest byte) {
	l.t.Helper()
	r, _, err := l.give(at, "takeover-base", "--volume", l.configs[at].VolumeID)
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
	l.rises(m, guest)
	l.settled2(m)
}

// The pair, or C alone, goes down behind each of the last steps, and starts again. C's node gives A's what it needs, and the next takeover
// ends with every write that a client was told of. A B that runs on is the lost node, and is stopped as such.
func TestAColdStartBehindTheCommit(t *testing.T) {
	for _, x := range []struct {
		step string
		down []int
		at   int
	}{
		{"I4", []int{1, 2}, 2},
		{"I5", []int{2, 1}, 0},
		{"V1", []int{1, 2}, 2},
		{"I4", []int{2}, 2},
		{"V1", []int{2}, 0},
	} {
		t.Run(fmt.Sprintf("%s-%v-at-%d", x.step, x.down, x.at), func(t *testing.T) {
			l := newCommitted(t, x.step)
			for _, m := range x.down {
				l.endsHere(m)
			}
			for _, m := range x.down {
				l.rises(m, byte(50+m))
			}
			l.settled2(x.down...)
			l.joins(0, 2, 60)
			l.goesOver(x.at, "--cold")
			l.has(0)
		})
	}
}

// The same happens to the takeover that brings the volume back: no slot was ever selected under two authorities, one behind the other. The
// third one serves, and has every write.
func TestTwoColdStartsBehindACommit(t *testing.T) {
	l := newCommitted(t, "I4")
	l.endsHere(1)
	l.endsHere(2)
	l.rises(1, 51)
	dead := l.risesUntil(2, 52, "I4")
	l.settled2(1, 2)
	l.joins(0, 2, 60)
	l.leads(2)
	attempt := ""
	l.p.await("the start of the second attempt", func() bool {
		r, _, err := l.give(2, "takeover-start", append(l.named2(), "--cold")...)
		attempt = r.Attempt
		return err == nil
	})
	l.stopsAt(2, "I4", attempt, dead)
	l.endsHere(2)
	l.endsHere(0)
	l.stopOne(1) // the broker stopped its guest in the second attempt
	l.from, l.to, l.lost = 2, 0, l.node(2)
	l.rises(2, 71)
	l.rises(0, 72)
	l.settled2(2, 0)
	l.joins(1, 0, 73)
	l.goesOver(0, "--cold")
	l.has(1)
}

// B or C ends while C begins to serve, some time around the first write. C may have that one, or a part of it, or nothing.
func TestOneEndsAroundTheFirstWrite(t *testing.T) {
	for _, x := range []struct {
		down int
		late time.Duration
	}{{1, 0}, {1, 30 * time.Millisecond}, {2, 0}, {2, 30 * time.Millisecond}} {
		t.Run(fmt.Sprintf("%d-%v", x.down, x.late), func(t *testing.T) {
			l := &coldAgain{from: 1, to: 2, coldLab: newColdLab(t), names: []string{"of1", "of2"}}
			_, first, _ := l.serves[2].node.Replication().InstalledAuthority()
			l.stopOne(0)
			attempt := l.begins(2)
			l.approves(l.waitsForAPerson(), attempt)
			for end := time.Now().Add(5 * time.Minute); ; time.Sleep(time.Millisecond) {
				_, now, ok := l.serves[2].node.Replication().InstalledAuthority()
				if ok && now != first {
					l.second = now
					break
				}
				if time.Now().After(end) {
					t.Fatalf("%+v", l.controller(2))
				}
			}
			time.Sleep(x.late)
			l.endsHere(x.down)
			l.p.ends()
			l.lost = l.node(1)
			l.rises(x.down, 51)
			l.settled2(x.down)
			l.joins(0, 2, 60)
			if x.down == 1 {
				l.goesOver(0, "--stops-recorded") // C is the B of the successor now, and a command there is refused
			} else {
				l.goesOver(0, "--cold")
			}
			l.has(0)
		})
	}
}
