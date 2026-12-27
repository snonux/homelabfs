package normalnode

import (
	"context"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/vfs"
)

// What a recovery keeps, on a real store (V1 of the review of slice 5b1: a power cut between
// each two of its writes, and a reader in between).

const keptDir = "kept-evidence"

func keptOn(t *testing.T, d keepstore.Backend, what func(*keepstore.Store) error) error {
	t.Helper()
	s, err := keepstore.Open(t.Context(), d, keptDir, keepstore.Limits{})
	if err != nil {
		return err
	}
	return errors.Join(what(s), s.Close())
}

func readKept(t *testing.T, d keepstore.Backend) (kept []origintxn.Equivalent) {
	t.Helper()
	if err := keptOn(t, d, func(s *keepstore.Store) (err error) {
		kept, err = s.Load(t.Context())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return kept
}

// Only C's journal shows that C's write was chosen. The recovery on A that reads it is cut at
// each sync of what it keeps; then C's disk comes back without the choice, and the next
// recovery has only what is on the disk of the store. It never reads that there was no write.
// If the first one had got through, so that its successor may have served, the next reads the
// same COMMIT. The same holds if the next one is itself cut and a third one follows.
func TestAPowerCutWhileARecoveryKeepsItsEvidence(t *testing.T) {
	w, _, _, all := look5b0Alone(t, 571)
	lost, ok := w.withoutCsChoice()
	if !ok {
		t.Fatal("C's journal has no choice")
	}
	seen := map[int]string{}
	for at := 1; ; at++ {
		disk, err := vfs.NewSimulator(vfs.Config{Seed: 1})
		if err != nil {
			t.Fatal(err)
		}
		p := &power{Simulator: disk, at: at}
		recoverAndKeep := func() error {
			w.hide = func(e *runEvidence) {
				e.Keep = func(ctx context.Context, c []origintxn.Equivalent) error {
					return keptOn(t, p, func(s *keepstore.Store) error { return s.Keep(ctx, c) })
				}
			}
			defer func() { w.hide = nil }()
			_, err := w.recoverOthers()
			return err
		}
		first := recoverAndKeep()
		if first != nil && !errors.Is(first, errPowerGone) {
			t.Fatal(first)
		}
		disk.Crash()
		kept := readKept(t, disk)
		if first == nil && len(kept) != len(all) {
			t.Fatalf("cut %d: the recovery went on with %d of %d things kept", at, len(kept), len(all))
		}
		read, err := look5aRead(look5b0With(lost, kept...))
		if read != "COMMIT" && (first == nil || len(kept) > 0 || read != "waits" && read != "nothing" && read != "refused") {
			t.Fatalf("cut %d, %d kept, the first recovery ended with %v: the next reads %s (%v)", at, len(kept), first, read, err)
		}
		seen[len(kept)] = read
		if len(kept) > 0 { // the next recovery keeps too, and is cut at its first write
			next, err := origintxn.Recover(look5b0With(lost, kept...))
			if err != nil {
				t.Fatal(err)
			}
			q := &power{Simulator: disk, at: 6}
			_ = keptOn(t, q, func(s *keepstore.Store) error { return s.Keep(t.Context(), next.Volatile()) })
			disk.Crash()
			if read, err := look5aRead(look5b0With(lost, readKept(t, disk)...)); read != "COMMIT" {
				t.Fatalf("cut %d: behind a second recovery that was cut: %s (%v)", at, read, err)
			}
		}
		if first == nil {
			break
		}
	}
	t.Logf("read with n things kept: %v", seen)
	for n := range len(all) + 1 {
		if _, ok := seen[n]; !ok {
			t.Errorf("no cut left %d of %d things kept", n, len(all))
		}
	}
}

// Whole lives with a store on A's disk and one on B's, each beside the journals and not in
// their root, where the look at the disk refuses files that it does not know. A's second begin
// keeps what B had sealed in its RAM, in B's store and then in its own, and its power goes at
// each sync of its own. Then B's power goes too, so only the stores have that. Either store
// alone is enough for the third life. B keeps nothing by itself.
func TestLivesOverKeptEvidence(t *testing.T) {
	for _, only := range []int{roleA, roleB} {
		cuts := 0
		for at := 1; ; at++ {
			w := newPowerWorld(t, 590, vfs.Lose)
			var disks [2]*vfs.Simulator
			stores := []int{roleA, roleB}
			first := 0 // the sync of A's store at which A's power goes
			for _, role := range stores {
				var err error
				if disks[role], err = vfs.NewSimulator(vfs.Config{Seed: uint64(role)}); err != nil { //nolint:gosec // small
					t.Fatal(err)
				}
				w.configs[role].runs.evidence = func(ctx context.Context, a record.NormalAuthority) (runEvidence, error) {
					e, err := w.evidence(ctx, a)
					if err != nil {
						return e, err
					}
					var kept [][]origintxn.Equivalent
					for _, i := range stores {
						kept = append(kept, readKept(t, disks[i]))
					}
					joined, err := keepstore.Join(kept...)
					if err != nil {
						return e, err
					}
					e.Copies = append(slices.Clone(w.sealed), joined...)
					e.Keep = func(ctx context.Context, c []origintxn.Equivalent) error {
						if role != roleA {
							t.Error("B keeps by itself")
						}
						keep := func(s *keepstore.Store) error { return s.Keep(ctx, c) }
						if err := keptOn(t, disks[roleB], keep); err != nil {
							return err
						}
						err := keptOn(t, &power{Simulator: disks[roleA], at: first}, keep)
						if errors.Is(err, errPowerGone) {
							w.power[roleA].cut()
							disks[roleA].Crash()
						}
						return err
					}
					return e, nil
				}
			}
			if !w.begin() || !w.work(1) {
				t.Fatal("dark")
			}
			w.cut(false)
			first = at
			on := w.begin()
			first = 0
			if !on {
				cuts++
				w.lineage = w.lineage[:len(w.lineage)-1] // it was never installed on B
				if err := w.nodes[roleB].r.Install(w.authority); err != nil {
					t.Fatal(err)
				}
				w.lineage = append(w.lineage, w.authority)
			} else if !w.work(2) {
				t.Fatal("dark")
			}
			w.cut(true)
			if a, b := len(readKept(t, disks[roleA])), len(readKept(t, disks[roleB])); on && a == 0 || b == 0 {
				t.Fatalf("cut %d: A kept %d things and B %d", at, a, b)
			}
			if on || only == roleB {
				stores = []int{only}
			}
			w.finish()
			if on {
				break
			}
		}
		if cuts == 0 {
			t.Fatal("no life in which A was cut while it kept")
		}
	}
}
