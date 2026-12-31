package normalnode

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Disks that keep what they synced. B gets A's journal through its receiver, with a seal behind every few frames, and its power goes at any
// sync of that, several times over, also within the take. Whatever beginnings and seals that leaves, the file of A's disk is taken.
func TestReview8bAnHonestDiskIsTaken(t *testing.T) {
	tries := 25
	if os.Getenv("HOMELABFS_ALL_CUTS") != "" {
		tries = 100
	}
	ran, begun, bare, damaged := 0, 0, 0, 0
	for seed := range uint64(3) {
		loss := []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear}[seed]
		for try := range tries {
			rng := rand.New(rand.NewPCG(seed, uint64(try))) //nolint:gosec // small
			m := &pairMix{keeping: &keeping{powerWorld: newPowerWorldWith(t, 14100+seed, loss, shortInstances)}, own: map[record.UUID]bool{}, ofC: map[record.UUID]bool{}}
			look5cOn(m.powerWorld)
			m.authority.ManifestSHA256 = record.RunsManifest()
			m.power[roleA].at = 60 + rng.IntN(160)
			if m.begin() {
				m.works(rng, 6)
			}
			m.over(t)
			m.power[roleA].cut()
			stream, frames := m.ofA7b() // what is durable at A, and nothing else was sent
			journal := byte(100)
			next := func() { m.next8b(roleB, journal); journal++ }
			next()
			m.next8b(roleC, 99)
			what := fmt.Sprintf("loss %v, try %d", loss, try)
			at := 0
			for range 3 {
				p := m.power[roleB]
				p.mu.Lock()
				p.at = p.syncs + 8 + rng.IntN(100)
				p.mu.Unlock()
				r := m.reportOf(roleB)
				in, err := r.openCopies(t.Context())
				if err == nil {
					for _, src := range r.look(t.Context()).streams {
						if src.stream == stream {
							at = int(src.end) //nolint:gosec // small
						}
					}
					for ; at < len(frames) && err == nil; at++ {
						_, err = in(t.Context(), stream.Origin, frames[at])
					}
				}
				next()
			}
			saved, err := m.saves()
			if errors.Is(err, segment.ErrNotCutOff) || errors.Is(err, segment.ErrCorrupt) {
				continue // A's own last frame can be damage
			}
			if err != nil {
				t.Fatalf("%s: %v", what, err)
			}
			r := m.reportOf(roleB)
			d := r.look(t.Context())
			b, err := r.began(t.Context(), d.streams)
			if err != nil {
				t.Logf("%s: began: %v", what, err)
			}
			for _, f := range b {
				if begun++; f.Kind == 0 {
					bare++
				}
			}
			torn := false
			for cut := range 3 { // twice cut within the take
				p := m.power[roleB]
				if cut < 2 {
					p.mu.Lock()
					p.at = p.syncs + 1 + rng.IntN(60)
					p.mu.Unlock()
				}
				err = m.takes8b(saved.File)
				if torn = loss == vfs.Tear && (errors.Is(err, segment.ErrNotCutOff) || errors.Is(err, segment.ErrCorrupt)); torn {
					break // a file of B is damaged; that permits no report either
				}
				if errors.Is(err, ErrSequencerFile) {
					t.Fatalf("%s: an honest file is refused at take %d with %+v: %v", what, cut, b, err)
				}
				if cut < 2 {
					next()
				}
			}
			if torn {
				if _, err := m.both(); err == nil {
					t.Errorf("%s: a report is made of the disk that refuses the file", what)
				}
				damaged++
				continue
			}
			if err != nil {
				t.Fatalf("%s: %v", what, err)
			}
			if m.looksAt(roleB, m.old).runs.lost {
				t.Fatalf("%s: the plan does not go by it", what)
			}
			both, err := m.both()
			if err != nil || both.Basis.Own != selection.OwnKept {
				t.Fatalf("%s: %v, %+v", what, err, both.Basis)
			}
			e, err := m.evidenceOf(both)
			if err != nil {
				t.Fatalf("%s: %v", what, err)
			}
			start, err := m.begins(roleB, e)
			if err == nil {
				err = m.answered(start)
			}
			if err != nil {
				t.Fatalf("%s: %v", what, err)
			}
			ran++
		}
	}
	t.Logf("%d ran, with %d beginnings, %d of them without a kind; %d with a damaged file", ran, begun, bare, damaged)
	if ran < 2*tries || begun < tries/5 {
		t.Error("it does not reach the rule")
	}
}
