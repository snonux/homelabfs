package normalnode

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The operator's command for a new authority with another B (r15 slice 4d-5; Transactions
// part 6, item 3, "The way out of the exception").

// replaceable is an installed authority file, its authority and hash, and a successor of
// it with another B.
func replaceable(t *testing.T) (name string, old record.NormalAuthority, hash record.Hash, next record.NormalAuthority) {
	t.Helper()
	old = testAuthority(t)
	name = filepath.Join(t.TempDir(), "authority")
	if err := InstallAuthorityFile(name, old); err != nil {
		t.Fatal(err)
	}
	hash, err := record.NormalAuthorityHash(old)
	if err != nil {
		t.Fatal(err)
	}
	next = old
	next.RegistryRevision++
	next.ManifestVersion++
	next.Volumes = slices.Clone(old.Volumes)
	highest := uint64(0)
	for _, v := range old.Volumes {
		highest = max(highest, v.Epoch)
	}
	for i := range next.Volumes {
		next.Volumes[i].Epoch = highest + 1
	}
	other := slices.IndexFunc(old.Admitted, func(n record.UUID) bool { return n != old.Sequencer.Node && n != old.OwnerPartner.Node })
	if other < 0 {
		t.Fatal("no third node")
	}
	next.OwnerPartner = record.Launch{Node: old.Admitted[other], Incarnation: id(77)}
	return name, old, hash, next
}

func sameAuthority(t *testing.T, name string, want record.NormalAuthority) bool {
	t.Helper()
	got, ok, err := LoadAuthorityFile(name)
	if err != nil || !ok {
		t.Fatalf("%s does not load: %v %v", name, ok, err)
	}
	a, _ := record.EncodeNormalAuthority(got)
	b, _ := record.EncodeNormalAuthority(want)
	return string(a) == string(b)
}

// The successor replaces the file, which loads as before; the authority that was replaced
// is kept beside it under its hash, loads too, and nothing else is left.
func TestReplaceAuthorityFile(t *testing.T) {
	name, old, hash, next := replaceable(t)
	kept, err := ReplaceAuthorityFile(name, hash, next)
	if err != nil {
		t.Fatal(err)
	}
	if !sameAuthority(t, name, next) || !sameAuthority(t, kept, old) {
		t.Fatal("the file is not the successor, or the kept one not the predecessor")
	}
	if filepath.Dir(kept) != filepath.Dir(name) || !strings.Contains(filepath.Base(kept), "replaced") {
		t.Fatalf("kept as %s", kept)
	}
	if entries, _ := os.ReadDir(filepath.Dir(name)); len(entries) != 2 {
		t.Fatalf("%d entries", len(entries))
	}
	if _, err := ReplaceAuthorityFile(name, hash, next); err == nil || !sameAuthority(t, name, next) {
		t.Fatalf("a second call with the hash of the replaced one: %v", err)
	}
}

// B is a launch: another launch of the node that was B is another B, which may give the
// word that the one before did not.
func TestReplaceAuthorityFileTakesAnotherLaunchOfBsNode(t *testing.T) {
	name, old, hash, next := replaceable(t)
	next.OwnerPartner = record.Launch{Node: old.OwnerPartner.Node, Incarnation: id(78)}
	if _, err := ReplaceAuthorityFile(name, hash, next); err != nil || !sameAuthority(t, name, next) {
		t.Fatal(err)
	}
}

// Whatever is not a successor with another B over the very authority that the operator
// names is refused, and the file and its directory stay as they were.
func TestReplaceAuthorityFileRefusals(t *testing.T) {
	for what, edit := range map[string]func(old record.NormalAuthority, hash *record.Hash, next *record.NormalAuthority){
		"another authority is installed than the one named": func(_ record.NormalAuthority, hash *record.Hash, _ *record.NormalAuthority) { hash[0] ^= 1 },
		"the same B": func(old record.NormalAuthority, _ *record.Hash, next *record.NormalAuthority) {
			next.OwnerPartner = old.OwnerPartner
		},
		"B is A": func(_ record.NormalAuthority, _ *record.Hash, next *record.NormalAuthority) {
			next.OwnerPartner.Node = next.Sequencer.Node
		},
		"the same authority": func(old record.NormalAuthority, _ *record.Hash, next *record.NormalAuthority) { *next = old },
		"another cluster":    func(_ record.NormalAuthority, _ *record.Hash, next *record.NormalAuthority) { next.Cluster = id(90) },
		"another closure":    func(_ record.NormalAuthority, _ *record.Hash, next *record.NormalAuthority) { next.Closure = id(91) },
		"the manifest version of before": func(old record.NormalAuthority, _ *record.Hash, next *record.NormalAuthority) {
			next.ManifestVersion = old.ManifestVersion
		},
		"an older registry": func(old record.NormalAuthority, _ *record.Hash, next *record.NormalAuthority) {
			next.RegistryRevision = old.RegistryRevision - 1
		},
		"an epoch of before": func(old record.NormalAuthority, _ *record.Hash, next *record.NormalAuthority) {
			next.Volumes[0].Epoch = old.Volumes[0].Epoch
		},
		"an epoch far ahead": func(old record.NormalAuthority, _ *record.Hash, next *record.NormalAuthority) {
			next.Volumes[0].Epoch = 2
			for _, v := range old.Volumes {
				next.Volumes[0].Epoch = max(next.Volumes[0].Epoch, v.Epoch+2)
			}
		},
		"another generation of a volume": func(_ record.NormalAuthority, _ *record.Hash, next *record.NormalAuthority) {
			next.Volumes[0].Generation = id(95)
		},
		"another recovery generation": func(_ record.NormalAuthority, _ *record.Hash, next *record.NormalAuthority) {
			next.RecoveryGeneration = id(97)
		},
		"another fence lineage": func(_ record.NormalAuthority, _ *record.Hash, next *record.NormalAuthority) {
			next.FenceLineage = []record.Hash{{9}}
		},
		"A on the third node": func(old record.NormalAuthority, _ *record.Hash, next *record.NormalAuthority) {
			next.Sequencer.Node, next.OwnerPartner = next.OwnerPartner.Node, record.Launch{Node: old.OwnerPartner.Node, Incarnation: id(79)}
		},
		"A and B change places": func(old record.NormalAuthority, _ *record.Hash, next *record.NormalAuthority) {
			next.Sequencer, next.OwnerPartner = old.OwnerPartner, old.Sequencer
		},
		"one node more is admitted": func(_ record.NormalAuthority, _ *record.Hash, next *record.NormalAuthority) {
			next.Admitted = append(slices.Clone(next.Admitted), id(98))
			slices.SortFunc(next.Admitted, func(x, y record.UUID) int { return strings.Compare(string(x[:]), string(y[:])) })
		},
		"another volume": func(_ record.NormalAuthority, _ *record.Hash, next *record.NormalAuthority) {
			next.Volumes[0].Volume = id(92)
		},
		"a node is no longer admitted": func(_ record.NormalAuthority, _ *record.Hash, next *record.NormalAuthority) {
			next.Admitted = slices.Clone(next.Admitted)
			next.Admitted[0] = id(93)
			slices.SortFunc(next.Admitted, func(x, y record.UUID) int { return strings.Compare(string(x[:]), string(y[:])) })
		},
	} {
		name, old, hash, next := replaceable(t)
		edit(old, &hash, &next)
		before, _ := os.ReadFile(name)
		kept, err := ReplaceAuthorityFile(name, hash, next)
		after, _ := os.ReadFile(name)
		entries, _ := os.ReadDir(filepath.Dir(name))
		if err == nil || kept != "" || string(before) != string(after) || len(entries) != 1 {
			t.Fatalf("%s: %v, kept %q, %d entries, changed %v", what, err, kept, len(entries), string(before) != string(after))
		}
		if what != "another authority is installed than the one named" && !errors.Is(err, ErrNoSuccessor) {
			t.Fatalf("%s: %v", what, err)
		}
	}
}

// Without an installed authority there is nothing to replace.
func TestReplaceAuthorityFileNeedsAnInstalledOne(t *testing.T) {
	_, _, hash, next := replaceable(t)
	dir := t.TempDir()
	if _, err := ReplaceAuthorityFile(filepath.Join(dir, "authority"), hash, next); err == nil {
		t.Fatal("replaced nothing")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("%d entries", len(entries))
	}
}

// What changes with every successor may change beside B: another launch of A, a later
// registry revision, one fence more.
func TestReplaceAuthorityFileTakesWhatEverySuccessorChanges(t *testing.T) {
	name, old, hash, next := replaceable(t)
	next.Sequencer.Incarnation = id(80)
	next.RegistryRevision = old.RegistryRevision + 7
	next.FenceLineage = append(slices.Clone(old.FenceLineage), record.Hash{255})
	slices.SortFunc(next.FenceLineage, func(x, y record.Hash) int { return strings.Compare(string(x[:]), string(y[:])) })
	if _, err := ReplaceAuthorityFile(name, hash, next); err != nil || !sameAuthority(t, name, next) {
		t.Fatal(err)
	}
}

// R2: a replacement that ended after the copy and before the rename. The same call takes
// the copy and goes on. A file of that name that is no such copy is refused and stays, and
// so does the installed authority.
func TestReplaceAuthorityFileGoesOnAfterACut(t *testing.T) {
	name, old, hash, next := replaceable(t)
	raw, err := record.EncodeNormalAuthority(old)
	if err != nil {
		t.Fatal(err)
	}
	left, err := keepReplaced(name, hash, raw) // the power goes here
	if err != nil {
		t.Fatal(err)
	}
	if !sameAuthority(t, name, old) {
		t.Fatal("the installed one changed")
	}
	kept, err := ReplaceAuthorityFile(name, hash, next)
	if err != nil || kept != left || !sameAuthority(t, name, next) || !sameAuthority(t, kept, old) {
		t.Fatalf("after the cut: %q %v", kept, err)
	}
	if entries, _ := os.ReadDir(filepath.Dir(name)); len(entries) != 2 {
		t.Fatalf("%d entries", len(entries))
	}
	if _, err := ReplaceAuthorityFile(name, hash, next); !errors.Is(err, ErrNoSuccessor) || !strings.Contains(err.Error(), "already") {
		t.Fatalf("again, after it was done: %v", err)
	}
	for what, leave := range map[string]func(kept string) error{
		"half a copy": func(kept string) error { return os.WriteFile(kept, raw[:len(raw)/2], 0o600) },
		"another authority": func(kept string) error {
			other, err := record.EncodeNormalAuthority(next)
			return errors.Join(err, os.WriteFile(kept, other, 0o600))
		},
		"a copy that others can read": func(kept string) error { return errors.Join(os.WriteFile(kept, raw, 0o600), os.Chmod(kept, 0o644)) },
		"a link":                      func(kept string) error { return os.Symlink(name, kept) },
		"a directory":                 func(kept string) error { return os.Mkdir(kept, 0o700) },
	} {
		name, _, hash, next := replaceable(t)
		there := filepath.Join(filepath.Dir(name), filepath.Base(name)+strings.TrimPrefix(filepath.Base(left), "authority"))
		if err := leave(there); err != nil {
			t.Fatal(err)
		}
		if _, err := ReplaceAuthorityFile(name, hash, next); err == nil || !strings.Contains(err.Error(), there) || !sameAuthority(t, name, old) {
			t.Fatalf("%s: %v", what, err)
		}
		if _, err := os.Lstat(there); err != nil {
			t.Fatalf("%s is gone: %v", what, err)
		}
	}
}

// Each part of the rule by itself, where the encoding would refuse first or where another
// part of the rule would: the replicas of a volume, one less, one more or another.
func TestTheSuccessorKeepsTheReplicas(t *testing.T) {
	_, old, _, next := replaceable(t)
	if err := successorWithAnotherB(old, next); err != nil {
		t.Fatal(err)
	}
	r := old.Volumes[0].Replicas
	for _, replicas := range [][]record.UUID{r[:len(r)-1], append(slices.Clone(r), id(94)), append(slices.Clone(r[:len(r)-1]), id(94))} {
		next.Volumes[0].Replicas = replicas
		if err := successorWithAnotherB(old, next); !errors.Is(err, ErrNoSuccessor) || !strings.Contains(err.Error(), "replicas") {
			t.Fatalf("%d replicas: %v", len(replicas), err)
		}
	}
}
