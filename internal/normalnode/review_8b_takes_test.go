package normalnode

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/vfs"
)

// takes8b is takes with the report that Node.takeJournals makes: it knows the authority and no attempt.
func (k *keeping) takes8b(file string) error {
	k.t.Helper()
	r := k.reportOf(roleB)
	r.copies = r.openCopies
	r.promise = record.TransitionPromise{PredecessorAuthority: k.promise.PredecessorAuthority}
	return r.takeJournals(k.t.Context(), k.promise.PredecessorAuthority, file)
}

// next8b starts role again, with a journal of its own as each launch of a daemon has.
func (k *keeping) next8b(role int, journal byte) {
	k.t.Helper()
	k.boot(role)
	k.nodes[role].r.roles.cfg.Journal = id(journal)
	k.journalsOf(role).cuts.Store(true)
}

// twoFiles are the one of an older state of A's disk, which lacks the last answered write, and the right one. A's disk is the old one then.
func twoFiles8b(t *testing.T, seed uint64) (m *pairMix, old, right string, stream record.OriginStream, frames [][]byte, last int) {
	t.Helper()
	m = newMix(t, seed, vfs.Lose)
	if !m.begin() || !m.work(2) {
		t.Fatal("dark")
	}
	w, _ := m.keeping.own("own")
	if err := m.accepted(w); err != nil {
		t.Fatal(err)
	}
	s := w.told()
	if m.own[w.operation] = s.State == origin.Replied && !s.NoEffect && s.Denied == nil; !m.own[w.operation] {
		t.Fatal("nobody was told")
	}
	m.over(t)
	m.power[roleA].cut()
	m.power[roleA].Crash()
	m.next8b(roleB, 231)
	m.next8b(roleC, 232)
	saved, err := m.saves()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(saved.File)
	if err != nil {
		t.Fatal(err)
	}
	right = filepath.Join(t.TempDir(), "right")
	if err := os.WriteFile(right, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	stream, frames = m.ofA7b()
	for i, raw := range frames {
		if refOf7c(t, raw).Kind == record.NormalGrantKind {
			last = i
		}
	}
	for n := last + 1; n <= len(frames); n++ {
		if err := m.disks[roleA].Unlink(t.Context(), fmt.Sprintf("%s/s%020d.hfsn", segment.OriginDirectory(stream), n)); err != nil {
			t.Fatal(err)
		}
	}
	if saved, err = m.saves(); err != nil {
		t.Fatal(err)
	}
	return m, saved.File, right, stream, frames, last
}

// A launch of B wrote nothing but its report for an attempt. The next one takes the file.
func TestReview8bAJournalOfAReportAlone(t *testing.T) {
	k := lives(t, 14010, 2)
	k.power[roleA].cut()
	k.power[roleA].Crash()
	k.next8b(roleB, 231)
	k.next8b(roleC, 232)
	if _, err := k.reportOf(roleB).seal(t.Context()); err != nil {
		t.Fatal(err)
	}
	k.next8b(roleB, 233)
	saved, err := k.saves()
	if err != nil {
		t.Fatal(err)
	}
	if err := k.takes8b(saved.File); err != nil {
		t.Errorf("an honest file is refused: %v", err)
	}
}

// Part 19, item 8: C has whole frames that the old disk of A lacks. The first attempt ends behind S5. B is started again and takes the right
// file, and another attempt goes on with every answered write.
func TestReview8bTheRightFileAndAnotherAttempt(t *testing.T) {
	m, old, right, stream, frames, last := twoFiles8b(t, 14020)
	m.puts7b(roleC, stream, frames[:last+2])
	if err := m.takes8b(old); err != nil {
		t.Fatal(err)
	}
	m.promise.Exclusions = []record.NormalRef{refOf7c(t, frames[selectionsIn(t, frames[:last])[0]])}
	x := m.asks7c()
	err := errors.Join(x.toS5())
	t.Log("the first attempt:", err)
	if err == nil {
		t.Fatal("the first attempt goes on")
	}
	m.next8b(roleB, 233)
	if err := m.takes8b(right); err != nil {
		t.Fatalf("B, started again, does not take the right file: %v", err)
	}
	m.promise.Transition = id(202)
	x = m.asks7c()
	if err := errors.Join(x.toS5(), x.toM4()); err != nil {
		t.Fatalf("another attempt: %v", err)
	}
	m.judge8b(x)
}

func (m *pairMix) judge8b(x *choosingRuns) {
	m.t.Helper()
	e, _, err := x.node[0].seals.readEvidence(m.t.Context())
	if err != nil {
		m.t.Fatal(err)
	}
	start, err := m.begins(roleB, e)
	if err != nil {
		m.t.Fatal(err)
	}
	if err := m.answered(start); err != nil {
		m.t.Error(err)
	}
}

// The right file comes while an attempt goes by the old one, and is behind M4. Nothing may change what the pair chose from: once etcd has the
// successor there is no other attempt.
func TestReview8bAFileBehindTheChoice(t *testing.T) {
	for _, again := range []bool{false, true} {
		t.Run(fmt.Sprint("B started again ", again), func(t *testing.T) {
			m, old, right, _, frames, last := twoFiles8b(t, 14030)
			if err := m.takes8b(old); err != nil {
				t.Fatal(err)
			}
			m.promise.Exclusions = []record.NormalRef{refOf7c(t, frames[selectionsIn(t, frames[:last])[0]])}
			x := m.asks7c()
			if err := errors.Join(x.toS5(), x.toM4()); err != nil {
				t.Fatal(err)
			}
			asks, err := x.toI3()
			if err != nil {
				t.Fatal(err)
			}
			node := x.node[0]
			if again {
				m.next8b(roleB, 233)
				node = m.choosingNode(roleB)
				node.copies = node.openCopies
				node.successors = x.node[0].successors
			}
			t.Log("B takes the longer file:", m.takes8b(right))
			if _, _, err := node.inherits(t.Context(), asks[0]); err != nil && (!again || !errors.Is(err, errOtherLaunch)) { // that rule is not about the file
				t.Errorf("V1 at B, with the successor in etcd: %v", err)
			}
			if _, _, err := x.node[1].inherits(t.Context(), asks[1]); err != nil {
				t.Errorf("V1 at C: %v", err)
			}
		})
	}
}
