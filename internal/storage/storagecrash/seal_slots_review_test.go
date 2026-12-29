package storagecrash

import (
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/storage"
)

// TestReviewSealSlotsOverManyKills attacks the claim of TestASealBeforeTheMarkAfterAKill over long
// lives: one volume is killed, stopped cleanly, set back by one commit (a lost one, D4) and has its key
// switched off and on, in random order, so that a floor with too many slots meets each of them
// (rare here; the next test has them in a row). Each start has to reuse the store, which recounts receipts and operation IDs, and serve every byte.
func TestReviewSealSlotsOverManyKills(t *testing.T) {
	seeds := uint64(2) // about 10 s each; 6 passed too
	for seed := range seeds {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			rng := rand.New(rand.NewPCG(seed, 77))
			v, want := format(t, t.TempDir()), map[string][]byte{}
			v.Reuse, v.Trim, v.Interval = true, true, 64<<10
			high, floors, cleanHigh, count := map[uint64]bool{}, map[uint64]bool{}, 0, map[string]int{}
			end := "clean"
			var kept storage.Committed // the record that this start found
			for life := range 30 {
				v.Trim = rng.IntN(5) != 0
				n, _ := attachInStep(t, v)
				if err := n.start(0); err != nil {
					t.Fatalf("life %d after %s: %v", life, end, err)
				}
				if s := n.service.Reuse(); life > 0 && (!s.Reused || s.Refused != "") {
					t.Fatalf("life %d after %s: %+v", life, end, s)
				}
				if got, err := n.snapshot(); err != nil || diff(got, want) != "" {
					t.Fatalf("life %d after %s: %v %s", life, end, err, diff(got, want))
				}
				start := n.service.Status().Catalog
				if end == "clean" {
					kept = start
				}
				var before string // the index before the last command
				var last storage.Committed
				save := func() string {
					to := filepath.Join(t.TempDir(), "index.db")
					copyFile(t, filepath.Join(v.Base, "ws-1", "data", "index.db"), to)
					return to
				}
				if err := quiet(n); err != nil {
					t.Fatal(err)
				}
				end0 := end
				end = []string{"kill", "kill", "clean", "lost commit", "lost commit"}[rng.IntN(5)]
				look := func() {
					if err := quiet(n); err != nil {
						t.Fatal(err)
					}
					c := n.service.Status().Catalog
					at := storage.MarkSequence(c.NextFloor)
					if at > storage.MarkSequence(kept.NextFloor) && at < storage.MarkSequence(kept.Through) && c.NextFloor.Slots == kept.Through.Slots && !high[at] {
						high[at] = true
						if end0 == "clean" {
							cleanHigh++
						}
					}
					if f := storage.MarkSequence(c.Floor); high[f] {
						floors[f] = true
					}
					if c.Floor.Slots > c.Through.Slots || c.NextFloor.Slots < c.Floor.Slots || c.Floor.Slots < start.Floor.Slots {
						t.Fatalf("life %d: floor %+v next %+v through %+v, before %+v", life, c.Floor, c.NextFloor, c.Through, start.Floor)
					}
				}
				runRound(t, n, life, seed*100+uint64(life), 30+rng.IntN(40), want, func() bool { look(); return false })
				// A lost commit takes the index back to just before it, not further. Empty files change
				// no payload meanwhile, whose sums the index has at once.
				for i := 0; end == "lost commit"; i++ {
					before, last = save(), n.service.Status().Catalog
					o := op{Kind: "create", Name: fmt.Sprintf("l%d-pad%d", life, i)}
					if err := n.run(o, func(string) {}, func() {}); err != nil {
						t.Fatal(err)
					}
					o.applyTo(want)
					look()
					if n.service.Status().Catalog.Epoch != last.Epoch {
						break
					}
				}
				count[end]++
				if end == "clean" {
					if err := n.stop(); err != nil {
						t.Fatal(err)
					}
					n.close()
					continue
				}
				dead := copyVolume(t, v)
				next := n.service.Status().Catalog
				if end == "lost commit" {
					copyFile(t, before, filepath.Join(dead.Base, "ws-1", "data", "index.db"))
					next = last
				}
				kept = next
				n.close()
				v = dead
			}
			t.Logf("%v; %d SEALs before a mark with its slots, %d after a clean stop; %d became the floor", count, len(high), cleanHigh, len(floors))
		})
	}
}

// TestReviewSealSlotsKillAfterKill puts such floors one after another: of several kill points in a
// life it goes on with the first whose start notes a SEAL before the mark with the mark's slots,
// and takes the next kill points in that life.
func TestReviewSealSlotsKillAfterKill(t *testing.T) {
	type killed struct {
		v    volume
		want map[string][]byte
		kept storage.Committed
	}
	v, want := format(t, t.TempDir()), map[string][]byte{}
	v.Reuse, v.Trim, v.Interval = true, true, 64<<10
	n, _ := attachInStep(t, v)
	if err := n.start(0); err != nil {
		t.Fatal(err)
	}
	var floor storage.Committed
	inRow, reached, starts := 0, 0, 0
	for life := range 8 {
		var kills []killed
		i := 0
		runRound(t, n, 2*life, uint64(life), 80, want, func() bool {
			c := n.service.Status().Catalog
			if life > 0 && storage.MarkSequence(floor.NextFloor) == storage.MarkSequence(c.Floor) {
				reached++
				floor = storage.Committed{NextFloor: c.Through}
			}
			if i++; i > 8 && i%3 == 0 {
				then := map[string][]byte{}
				for name, b := range want {
					then[name] = slices.Clone(b)
				}
				kills = append(kills, killed{copyVolume(t, v), then, c})
			}
			return false
		})
		n.close()
		found := false
		for _, k := range kills {
			starts++
			k.v.Trim = true
			n, _ = attachInStep(t, k.v)
			if err := n.start(0); err != nil {
				t.Fatalf("life %d: %v", life, err)
			}
			if s := n.service.Reuse(); !s.Reused || s.Refused != "" {
				t.Fatalf("life %d: %+v", life, s)
			}
			if got, err := n.snapshot(); err != nil || diff(got, k.want) != "" {
				t.Fatalf("life %d: %v %s", life, err, diff(got, k.want))
			}
			runRound(t, n, 2*life+1, uint64(100+life), 25, k.want, func() bool {
				c := n.service.Status().Catalog
				at := storage.MarkSequence(c.NextFloor)
				found = at > storage.MarkSequence(k.kept.NextFloor) && at < storage.MarkSequence(k.kept.Through) && c.NextFloor.Slots == k.kept.Through.Slots
				floor = c
				return found || at >= storage.MarkSequence(k.kept.Through)
			})
			if found {
				v, want = k.v, k.want
				break
			}
			n.close()
		}
		if !found {
			t.Fatalf("fixture: life %d: no kill of %d noted a SEAL before the mark", life, len(kills))
		}
		inRow++
	}
	n.close()
	t.Logf("%d kills in a row with a SEAL before the mark, of %d starts; %d became the floor", inRow, starts, reached)
}
