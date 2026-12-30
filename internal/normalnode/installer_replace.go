package normalnode

import (
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// ErrNoSuccessor refuses an authority that does not follow the installed one with another
// B.
var ErrNoSuccessor = errors.New("normalnode: the authority is no successor of the installed one with another B")

// ErrSuccessorBeside refuses to replace the authority that a takeover may have ended already.
var ErrSuccessorBeside = errors.New("normalnode: a takeover left a successor beside the installed authority, and etcd may have activated it; nothing was changed")

// ReplaceAuthorityFile is the operator's way to a new authority with another B
// (docs/spec/Transactions/06-one-order-joining.md, item 3: no transition makes one by
// itself). It replaces the installed authority file name by next and returns the name
// under which the authority that was there is kept, in the same directory.
//
// It changes a file and nothing else. The node reads it at its next start, and that
// install decides from the disks what the new authority begins from, or refuses; the
// rights of the old launches are the transition's matter, not this file's.
//
// Defaults (fail closed, smallest scope):
//   - The operator names the hash of the authority to replace. Another one in the file,
//     none, or a file that does not load, is refused.
//   - next must follow it (successorWithAnotherB).
//   - No takeover stored a successor beside it, and none was activated: etcd may name that one, and it follows the file that would go
//     (finding F6 of the review of T12). Only a person who has read etcd can move such a file away.
//   - The caller holds the node's lifetime lock (cluster.HoldNode), so that no daemon runs
//     and no other operator replaces the file between the look at it and the rename.
//   - The predecessor is copied first, to a new private file that is synced; then next is
//     written beside it and renamed over name, which is the one step that changes what
//     the node loads. A crash before it leaves the old file and leftovers, one after it
//     the new file; in neither case a file with two links, which the loader refuses. After
//     a crash before it, or an error, the same call takes the copy that is there already.
//   - The file is read back through LoadAuthorityFile.
func ReplaceAuthorityFile(name string, replaces record.Hash, next record.NormalAuthority) (kept string, err error) {
	old, ok, err := LoadAuthorityFile(name)
	if err != nil || !ok {
		return "", fmt.Errorf("installed authority %s: nothing to replace: %v", name, err)
	}
	hash, err := record.NormalAuthorityHash(old)
	if err != nil {
		return "", err
	}
	if done, err := record.NormalAuthorityHash(next); err == nil && hash == done && hash != replaces {
		return "", fmt.Errorf("%w: installed authority %s is that authority already; nothing was changed", ErrNoSuccessor, name)
	}
	if hash != replaces {
		return "", fmt.Errorf("installed authority %s is %x, not %x, which was to be replaced", name, hash[:6], replaces[:6])
	}
	if err := successorWithAnotherB(old, next); err != nil {
		return "", err
	}
	if err := noSuccessorBeside(name); err != nil {
		return "", err
	}
	oldRaw, err := record.EncodeNormalAuthority(old)
	if err != nil {
		return "", err
	}
	raw, err := record.EncodeNormalAuthority(next)
	if err != nil {
		return "", err
	}
	if kept, err = keepReplaced(name, hash, oldRaw); err != nil {
		return "", err
	}
	temp, err := writePrivateTemp(filepath.Dir(name), raw)
	if err != nil {
		return "", err
	}
	if err := os.Rename(temp, name); err != nil {
		return "", errors.Join(fmt.Errorf("installed authority: %w", err), os.Remove(temp))
	}
	if err := syncDirectory(filepath.Dir(name)); err != nil {
		return kept, err
	}
	return kept, verifyInstalled(name, raw)
}

// noSuccessorBeside counts a damaged file too, as nobody knows what it was.
func noSuccessorBeside(name string) error {
	stored, err := HasSuccessorFiles(name)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(name + activationSuffix); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: a takeover activated a successor of %s, or that cannot be read: %v", ErrSuccessorBeside, name, err)
	}
	if stored {
		return fmt.Errorf("%w: %s", ErrSuccessorBeside, name)
	}
	return nil
}

// keepReplaced writes the authority that is replaced to a file of its own beside name, and
// makes it durable. One that is there already is taken if it holds the same and loads as an
// authority file does: a replacement that ended before its last step left it (R2). Anything
// else under that name is refused and stays.
func keepReplaced(name string, hash record.Hash, raw []byte) (string, error) {
	kept := name + ".replaced-" + hex.EncodeToString(hash[:8])
	if _, err := os.Lstat(kept); err == nil {
		if err := verifyInstalled(kept, raw); err != nil { // it syncs the directory too
			return "", fmt.Errorf("installed authority: %s is there already and is no copy of it; look at it and move it away: %w", kept, err)
		}
		return kept, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("installed authority: %w", err)
	}
	temp, err := writePrivateTemp(filepath.Dir(name), raw)
	if err != nil {
		return "", err
	}
	if err := os.Rename(temp, kept); err != nil {
		return "", errors.Join(fmt.Errorf("installed authority: %w", err), os.Remove(temp))
	}
	return kept, syncDirectory(filepath.Dir(name))
}

// successorWithAnotherB is what a file can show of a successor that differs in its B and in
// what every successor changes (R1; a configuration is new with each reservation): the same cluster, registry, closure, recovery generation
// and admitted nodes, the next manifest version, no older registry revision, the same
// volumes with the same generation and replicas, all in the epoch after the highest of the
// closure, every fence of before, A on the same node, and a B that is another launch than the B of before
// and not on A's node. A's launch may be another one, as after each restart. Whatever else is
// to change is another operation. It cannot show that the old launches are fenced.
func successorWithAnotherB(old, next record.NormalAuthority) error {
	refuse := func(why string) error { return fmt.Errorf("%w: %s", ErrNoSuccessor, why) }
	switch {
	case next.Cluster != old.Cluster || next.Registry != old.Registry || next.Closure != old.Closure:
		return refuse("another cluster, registry or closure")
	case next.RecoveryGeneration != old.RecoveryGeneration:
		return refuse("another recovery generation")
	case next.ManifestVersion != old.ManifestVersion+1:
		return refuse(fmt.Sprintf("manifest version %d does not follow %d", next.ManifestVersion, old.ManifestVersion))
	case next.RegistryRevision < old.RegistryRevision:
		return refuse("an older registry revision")
	case !record.KeepsSettings(next, old):
		return refuse("another setting of all_origin_nameless_end, or none any more")
	case next.Sequencer.Node != old.Sequencer.Node:
		return refuse("A on another node")
	case !slices.Equal(next.Admitted, old.Admitted):
		return refuse("other admitted nodes")
	case next.OwnerPartner == old.OwnerPartner:
		return refuse("the same B")
	case next.OwnerPartner.Node == next.Sequencer.Node:
		return refuse("B on A's node")
	case len(next.Volumes) != len(old.Volumes):
		return refuse("other volumes")
	}
	highest := uint64(0) // a reservation gives all volumes of a closure the one after it
	for _, v := range old.Volumes {
		highest = max(highest, v.Epoch)
	}
	for i, v := range old.Volumes { // both are sorted by the encoding's rule
		n := next.Volumes[i]
		if n.Volume != v.Volume || n.Epoch <= v.Epoch || n.Epoch != highest+1 {
			return refuse(fmt.Sprintf("volume %s is missing or not in epoch %d, the one after the highest of the closure", v.Volume, highest+1))
		}
		if n.Generation != v.Generation || !slices.Equal(n.Replicas, v.Replicas) {
			return refuse(fmt.Sprintf("volume %s has another generation or other replicas", v.Volume))
		}
	}
	for _, fence := range old.FenceLineage {
		if !slices.Contains(next.FenceLineage, fence) {
			return refuse(fmt.Sprintf("fence %x of before is missing", fence[:6]))
		}
	}
	return nil
}
