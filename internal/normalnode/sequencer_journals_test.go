package normalnode

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/vfs"
)

// B was started again and has nothing in memory. The disk of A gives what is missing (r15; docs/spec/Transactions/19-the-disk-of-the-lost-node.md).

// lives is newKeeping with an authority that says that it has transactions.
func lives(t *testing.T, seed uint64, renames int) *keeping {
	t.Helper()
	m := newMix(t, seed, vfs.Lose)
	if !m.begin() || !m.work(renames) {
		t.Fatal("dark")
	}
	w, _ := m.keeping.own("own")
	if err := m.accepted(w); err != nil {
		t.Fatal(err)
	}
	return m.over(t)
}

// allDown is a cut of all three nodes, of which B and C start again.
func (k *keeping) allDown() {
	k.t.Helper()
	k.power[roleA].cut()
	k.power[roleA].Crash()
	k.boot(roleB)
	k.boot(roleC)
}

// saves is the command at A's node, beside its journals.
func (k *keeping) saves() (SavedJournals, error) {
	k.t.Helper()
	return SaveSequencerJournals(k.t.Context(), filepath.Join(k.t.TempDir(), "authority"), k.old, k.disks[roleA], k.journalsOf(roleA).limits)
}

func (k *keeping) takes(file string) error {
	k.t.Helper()
	r := k.reportOf(roleB)
	r.copies = r.openCopies
	return r.takeJournals(k.t.Context(), k.promise.PredecessorAuthority, file)
}

// Whatever sync of A the power of all three goes at, and whatever A's disk keeps: with the journals of A both nodes of the pair begin with
// every write that a client was told of. It is the history of all three disks.
func TestThePairBeginsWithTheJournalsOfA(t *testing.T) {
	step := 17 // HOMELABFS_ALL_CUTS=1 takes every sync
	if os.Getenv("HOMELABFS_ALL_CUTS") != "" {
		step = 1
	}
	for _, loss := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear} {
		for seed := range uint64(2) {
			t.Run(fmt.Sprintf("loss %v, seed %d", loss, seed), func(t *testing.T) {
				t.Parallel()
				cuts, brought, early, torn := 0, 0, 0, 0
				for at := 1 + int(seed)*5; ; at += step {
					m := newMix(t, 9700+seed, loss)
					m.power[roleA].at = at
					ended := false
					if m.begin() {
						m.works(rand.New(rand.NewPCG(seed, 7)), 8)
						ended = m.power[roleA].syncs < at
					}
					m.over(t)
					m.allDown()
					saved, err := m.saves()
					if errors.Is(err, ErrSequencerDisk) && strings.Contains(err.Error(), "there is no journal of launch") && at < 60 {
						early++ // A never had a frame on its disk, so nobody was told of anything
						continue
					}
					if (errors.Is(err, segment.ErrNotCutOff) || errors.Is(err, segment.ErrCorrupt)) && loss == vfs.Tear { // what is there of the last frame could be damage as well
						torn++
						continue
					}
					if err != nil {
						t.Fatalf("sync %d: %v", at, err)
					}
					before := m.looksAt(roleB, m.old)
					if !before.runs.lost {
						t.Fatalf("sync %d: B lost nothing", at)
					}
					if err := m.takes(saved.File); err != nil {
						t.Fatalf("sync %d: %v", at, err)
					}
					after := m.looksAt(roleB, m.old)
					if after.runs.lost || after.unknown != nil {
						t.Fatalf("sync %d: the plan still misses it: %+v, %v", at, after.runs, after.unknown)
					}
					if after.work > before.work+1<<14 {
						brought++
					}
					b, err := m.both()
					if err != nil {
						t.Fatalf("sync %d: %v", at, err)
					}
					if b.Basis.Own != selection.OwnKept {
						t.Fatalf("sync %d: %+v", at, b.Basis)
					}
					e, err := m.evidenceOf(b)
					if err != nil {
						t.Fatalf("sync %d: %v", at, err)
					}
					start, err := m.begins(roleB, e)
					if err != nil {
						t.Fatalf("sync %d: %v", at, err)
					}
					if err := m.answered(start); err != nil {
						t.Fatalf("sync %d: %v", at, err)
					}
					other, err := m.begins(roleC, e)
					if err != nil || other.history.Baseline() != start.history.Baseline() || other.base != start.base {
						t.Fatalf("sync %d: C begins with something else: %v", at, err)
					}
					if more := m.onlyOnA(e); more != 0 {
						t.Errorf("sync %d: %d frames of A's journal are on its disk alone", at, more)
					}
					if cuts++; ended {
						break
					}
				}
				t.Logf("%d cuts, %d of them with more than a few frames on A's disk alone, %d before it had any, and %d with a damaged end", cuts, brought, early, torn)
				if cuts < 5 || brought == 0 {
					t.Error("it does not reach the rule")
				}
			})
		}
	}
}

// onlyOnA counts the whole frames of A's journals that the evidence lacks.
func (k *keeping) onlyOnA(e origintxn.Takeover) (n int) {
	has := map[string]bool{}
	for _, raw := range e.Equivalents[len(e.Equivalents)-1].Frames {
		has[string(raw)] = true
	}
	for raw := range review7aFiles(k.powerWorld) {
		if ref, err := record.NormalReference([]byte(raw)); err == nil && ref.Creator == k.old.Sequencer && !has[raw] {
			n++
		}
	}
	return n
}

// B stops at each write while it takes the file. The next launch takes it again, and in the end there is one word.
func TestACutWhileBTakesTheJournals(t *testing.T) {
	for at := 1; ; at++ {
		if at > 400 {
			t.Fatal("no end")
		}
		k := lives(t, 9720, 1)
		k.allDown()
		saved, err := k.saves()
		if err != nil {
			t.Fatal(err)
		}
		k.power[roleB].mu.Lock()
		k.power[roleB].at = k.power[roleB].syncs + at
		k.power[roleB].mu.Unlock()
		whole := k.takes(saved.File) == nil
		k.boot(roleB)
		if lost := k.looksAt(roleB, k.old).runs.lost; whole && lost {
			t.Fatalf("sync %d: it was said and is gone", at)
		}
		if err := k.takes(saved.File); err != nil {
			t.Fatalf("sync %d: the second launch: %v", at, err)
		}
		if err := k.takes(saved.File); err != nil {
			t.Fatalf("sync %d: once more: %v", at, err)
		}
		b, err := k.both()
		if err != nil {
			t.Fatalf("sync %d: %v", at, err)
		}
		ends, err := survey.Journals(k.old, b.Disks[0].Journals)
		if err != nil || !slices.Equal(ends, saved.Ends) {
			t.Fatalf("sync %d: %v, %v", at, ends, err)
		}
		if at += 6; whole {
			t.Logf("%d syncs", at)
			return
		}
	}
}

// Nothing of a file is kept that is not whole, or not of the launch that the authority names, or that has less than somebody knows of.
func TestWhatIsNoFileOfTheJournals(t *testing.T) {
	k := lives(t, 9730, 1)
	k.allDown()
	saved, err := k.saves()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(saved.File)
	if err != nil {
		t.Fatal(err)
	}
	work := k.looksAt(roleB, k.old).work
	flip := func(at int) []byte { b := bytes.Clone(raw); b[at] ^= 1; return b }
	for name, b := range map[string][]byte{
		"cut":                     raw[:len(raw)-1],
		"without its sum":         raw[:len(raw)-32],
		"without its last frame":  raw[:len(raw)-200],
		"without a frame":         raw[:len(sequencerMagic)+32],
		"empty":                   {},
		"with more behind":        append(bytes.Clone(raw), 0),
		"of another version":      flip(28),
		"of another authority":    flip(len(sequencerMagic)),
		"with a damaged frame":    flip(len(raw) / 2),
		"with another sum":        flip(len(raw) - 1),
		"with a length too large": flip(len(sequencerMagic) + 32),
		"public":                  raw,
	} {
		file := filepath.Join(t.TempDir(), "file")
		mode := os.FileMode(0o600)
		if name == "public" {
			mode = 0o644
		}
		if err := os.WriteFile(file, b, mode); err != nil {
			t.Fatal(err)
		}
		if err := k.takes(file); !errors.Is(err, ErrSequencerFile) {
			t.Errorf("%s: %v", name, err)
		}
		if now := k.looksAt(roleB, k.old); now.work != work || !now.runs.lost {
			t.Fatalf("%s: something of it was kept", name)
		}
	}
	if err := k.takes(filepath.Join(t.TempDir(), "none")); err != nil {
		t.Error(err)
	}
}

// The disk of A was set back, so that it has less than it sent. That is found before anything is kept if B knows, and by the survey if only
// C does.
func TestADiskOfAThatWasSetBack(t *testing.T) {
	for _, knows := range []int{roleB, roleC} {
		k := lives(t, 9740, 2)
		k.allDown()
		stream, frames := k.ofA7b()
		k.puts7b(knows, stream, frames)
		last := uint64(len(frames)) - 2
		for n := last + 1; n <= uint64(len(frames)); n++ {
			if err := k.disks[roleA].Unlink(t.Context(), fmt.Sprintf("%s/s%020d.hfsn", segment.OriginDirectory(stream), n)); err != nil {
				t.Fatal(err)
			}
		}
		saved, err := k.saves()
		if err != nil || len(saved.Ends) != 1 || saved.Ends[0].Sequence != last {
			t.Fatalf("%+v, %v", saved, err)
		}
		err = k.takes(saved.File)
		if knows == roleB {
			if !errors.Is(err, ErrSequencerFile) || !strings.Contains(err.Error(), "set back") || !k.looksAt(roleB, k.old).runs.lost {
				t.Errorf("B knows of more: %v", err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, err := k.both(); !errors.Is(err, survey.ErrJournals) {
			t.Errorf("C knows of more: %v", err)
		}
	}
}

// The file of an older state of A's disk came first. As long as the copies do not have what the right one brings, or go further than what B
// said, the plan asks for it. Behind the right one the old one is refused.
func TestTheRightFileComesSecond(t *testing.T) {
	k := lives(t, 9760, 2)
	k.allDown()
	right, err := k.saves()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(right.File)
	if err != nil {
		t.Fatal(err)
	}
	stream, frames := k.ofA7b()
	last := uint64(len(frames)) - 3
	for n := last + 1; n <= uint64(len(frames)); n++ {
		if err := k.disks[roleA].Unlink(t.Context(), fmt.Sprintf("%s/s%020d.hfsn", segment.OriginDirectory(stream), n)); err != nil {
			t.Fatal(err)
		}
	}
	old, err := k.saves()
	if err != nil {
		t.Fatal(err)
	}
	launch := byte(212)
	again := func() {
		k.boot(roleB)
		k.nodes[roleB].r.roles.cfg.Journal = id(launch)
		launch++
	}
	again()
	if err := k.takes(old.File); err != nil || k.looksAt(roleB, k.old).runs.lost {
		t.Fatal(err)
	}
	again()
	k.puts7b(roleB, stream, frames[:last+1]) // a launch that was cut off as it took the right one
	if !k.looksAt(roleB, k.old).runs.lost {
		t.Fatal("the plan goes by a word that the copies are ahead of")
	}
	if err := k.takes(old.File); !errors.Is(err, ErrSequencerFile) {
		t.Fatalf("the old file again: %v", err)
	}
	file := filepath.Join(t.TempDir(), "right")
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		again()
		if err := k.takes(file); err != nil || k.looksAt(roleB, k.old).runs.lost {
			t.Fatal(err)
		}
	}
	if err := k.takes(old.File); !errors.Is(err, ErrSequencerFile) || k.looksAt(roleB, k.old).runs.lost {
		t.Fatalf("the old file behind the right one: %v", err)
	}
	if b, err := k.both(); err != nil || b.Basis.Own != selection.OwnKept {
		t.Fatalf("%v, %+v", err, b.Basis)
	}
}

// The right file comes behind the choice of an attempt that went by an older one. As long as that attempt has the promise of B it may be
// done, so nothing changes. Behind another promise B takes the file, and the next attempt has every answered write.
func TestTheRightFileBehindAnAttemptThatWasGivenUp(t *testing.T) {
	m, old, right, _, frames, last := twoFiles8b(t, 14040)
	if err := m.takes8b(old); err != nil {
		t.Fatal(err)
	}
	m.promise.Exclusions = []record.NormalRef{refOf7c(t, frames[selectionsIn(t, frames[:last])[0]])}
	x := m.asks7c()
	if err := errors.Join(x.toS5(), x.toM4()); err != nil {
		t.Fatal(err)
	}
	m.next8b(roleB, 233)
	takes := func(promised record.UUID) error {
		r := m.reportOf(roleB)
		r.copies, r.promise, r.promised = r.openCopies, record.TransitionPromise{PredecessorAuthority: m.promise.PredecessorAuthority}, promised
		return r.takeJournals(t.Context(), m.promise.PredecessorAuthority, right)
	}
	before := m.looksAt(roleB, m.old)
	if err := takes(m.promise.Transition); err == nil || !strings.Contains(err.Error(), m.promise.Transition.String()) {
		t.Fatalf("under the attempt: %v", err)
	}
	if after := m.looksAt(roleB, m.old); after.work != before.work {
		t.Fatalf("%d bytes of work, and %d before", after.work, before.work)
	}
	m.promise.Transition, m.promise.Epoch, m.promise.Term = id(202), m.promise.Epoch+1, m.promise.Term+1
	if err := takes(m.promise.Transition); err != nil {
		t.Fatal(err)
	}
	x = m.asks7c()
	if err := errors.Join(x.toS5(), x.toM4()); err != nil {
		t.Fatal(err)
	}
	m.judge8b(x)
}
