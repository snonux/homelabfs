package normalnode

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/vfs"
)

// A's power goes at any sync. B lives, begins to write its set for an attempt and goes down within it, so its journal names frames of A that
// only its memory had. An honest disk of A never has less than that: the file is taken, and the pair begins with every answered write.
func TestReview8aAPartOfTheSetAndAnHonestDisk(t *testing.T) {
	ran, parts, refused := 0, 0, 0
	for seed := range uint64(4) {
		loss := []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear, vfs.Lose}[seed]
		for at := 41 + int(seed)*3; at < 260; at += 13 {
			m := newMix(t, 13100+seed, loss)
			m.power[roleA].at = at
			if m.begin() {
				m.works(rand.New(rand.NewPCG(seed, 17)), 9)
			}
			m.over(t)
			r := m.report()
			if r.kept == nil || r.kept.next.Of < 2 {
				continue
			}
			rng := rand.New(rand.NewPCG(seed, uint64(at)))
			m.power[roleB].mu.Lock()
			m.power[roleB].at = m.power[roleB].syncs + 2 + rng.IntN(2*int(r.kept.next.Of))
			m.power[roleB].mu.Unlock()
			if _, err := r.seal(t.Context()); err == nil {
				continue
			}
			if r.kept.next.Place > 1 {
				parts++
			}
			m.allDown()
			for n, role := range []int{roleB, roleC} {
				m.nodes[role].r.roles.cfg.Journal = id(byte(230 + n))
				m.journalsOf(role).cuts.Store(true) // as with the keys of a whole takeover
			}
			saved, err := m.saves()
			if loss == vfs.Tear && (errors.Is(err, segment.ErrNotCutOff) || errors.Is(err, segment.ErrCorrupt)) || err != nil && strings.Contains(err.Error(), "there is no journal of launch") {
				refused++
				continue
			}
			what := fmt.Sprintf("seed %d, sync %d, %d of %d records", seed, at, r.kept.next.Place-1, r.kept.next.Of)
			if err == nil {
				err = m.takes(saved.File)
			}
			if loss == vfs.Tear && (errors.Is(err, segment.ErrNotCutOff) || errors.Is(err, segment.ErrCorrupt)) {
				refused++ // B's own last frame can be damage
				continue
			}
			if err != nil {
				t.Fatalf("%s: %v", what, err)
			}
			b, err := m.both()
			if loss == vfs.Tear && (errors.Is(err, segment.ErrNotCutOff) || errors.Is(err, segment.ErrCorrupt)) {
				refused++ // or that of C
				continue
			}
			if err != nil || b.Basis.Own != selection.OwnKept {
				t.Fatalf("%s: %v, %+v", what, err, b.Basis)
			}
			e, err := m.evidenceOf(b)
			if err != nil {
				t.Fatalf("%s: %v", what, err)
			}
			start, err := m.begins(roleB, e)
			if err != nil {
				t.Fatalf("%s: %v", what, err)
			}
			if err := m.answered(start); err != nil {
				t.Fatalf("%s: %v", what, err)
			}
			ran++
		}
	}
	t.Logf("%d ran, %d had a part of the set, %d gave no file", ran, parts, refused)
	if ran < 20 || parts < 15 {
		t.Error("it does not reach the rule")
	}
}
