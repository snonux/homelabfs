//go:build linux

package daemoncli

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
)

// rvHold makes a statement at each node and does what planning.written does with them: a journal that a launch of a directory wrote, and that another
// node has a copy of, has to be in the statement of that directory.
func rvHold(t *testing.T, l *coldAgain) {
	t.Helper()
	x := &rolling{snapshotLab: &snapshotLab{wholeLab: l.wholeLab}}
	l.stop()
	var all []rollback.Statement
	var ends []record.NormalAuthority
	for m := range l.configs {
		x.unlocked(m)
		s := x.state(m)
		all = append(all, s)
		for _, raw := range s.Authorities {
			a, err := record.DecodeNormalAuthority(raw)
			if err != nil {
				t.Fatal(err)
			}
			ends = append(ends, a)
		}
		t.Logf("node %d: launches %v, %d streams, %d cleared", m, s.Launches, len(s.Streams), len(s.Cleared))
	}
	cleared := func(s rollback.Statement, stream record.OriginStream) bool {
		return slices.ContainsFunc(ends, func(a record.NormalAuthority) bool {
			h, err := record.NormalAuthorityHash(a)
			return err == nil && slices.Contains(s.Cleared, h) && rollback.Wrote(a, stream)
		})
	}
	of := func(hash record.Hash) *record.NormalAuthority {
		for _, a := range ends {
			if h, err := record.NormalAuthorityHash(a); err == nil && h == hash {
				return &a
			}
		}
		return nil
	}
	for at, from := range all {
		for _, c := range from.Streams {
			if !c.Copy || c.Last == nil || c.Last.Kind == record.NormalLossRecoveryKind {
				continue
			}
			for m, s := range all {
				if s.Node != c.Last.Creator.Node || !slices.Contains(s.Launches, c.Last.Creator.Incarnation) || cleared(s, c.Stream) ||
					s.Filled.Lacks(c.Last.Creator.Incarnation, c.Stream, of) ||
					slices.ContainsFunc(s.Streams, func(own rollback.StatedStream) bool { return !own.Copy && own.Stream == c.Stream }) {
					continue
				}
				t.Errorf("no plan can be made: node %d wrote journal %s in epoch %d, node %d has a copy of it, and the statement of node %d does not have it", m, c.Stream.Journal, c.Stream.Epoch, at, m)
			}
		}
	}
}

func TestRvFill(t *testing.T) {
	// The partner's disk is lost behind the commit.
	t.Run("B", func(t *testing.T) {
		l := unserved(t)
		l.fillsAt(2, 0)
		l.rises(2, 52)
		l.settled2(2)
		rvHold(t, l)
	})
	// The same, and the next takeover serves.
	t.Run("B2", func(t *testing.T) {
		l := unserved(t)
		l.fillsAt(2, 0)
		l.rises(2, 52)
		l.settled2(2)
		l.hasFloors(2, l.named2())
		l.goesOver(2, "--cold")
		l.has(0)
		rvHold(t, l)
	})
	// The third node in an attempt.
	for _, step := range []string{"S1", "S5"} {
		t.Run(step, func(t *testing.T) { rvHold(t, lostBehindATakeover(t, step)) })
	}
	// The third node behind a takeover.
	t.Run("C", func(t *testing.T) {
		l, s, files := firstReturn(t)
		for _, name := range files {
			l.brings(name)
		}
		l.p.startsOnCopy(0)
		l.p.await("A under the successor", func() bool { return l.follows(l.second) })
		l.told("late 1", "late 2")
		l.copied()
		l.endsHere(0)
		l.losesDisk(0)
		if err := os.Mkdir(filepath.Join(l.configs[0].ControlDir, "normal-journal"), 0o700); err != nil {
			t.Fatal(err)
		}
		if out, err := s.nodeFills(0, s.diskOf(1), s.diskOf(2), "--new-disk", "--confirm"); err != nil {
			t.Fatal(out, err)
		}
		l.rises(0, 51)
		l.settled2(0)
		rvHold(t, l)
	})
}
