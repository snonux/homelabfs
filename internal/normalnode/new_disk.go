package normalnode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// A node whose disk is gone for good comes back with its ID on a new, empty one (task nr3; docs/spec/Takeover/24-a-new-disk.md). It is a
// member of each authority still, so nobody has to admit it. What it needs are files that the nodes have that serve.

// ErrNewDisk refuses to name the files for a new disk.
var ErrNewDisk = errors.New("normalnode: this node cannot give what a new disk needs")

// FilesForANewDisk names what lies beside the authority file name, and the file itself, that a new disk needs before it can follow x, which
// that control directory shows:
//
//   - the installed authority, which each start reads;
//   - the one right before x, as x is only taken in the place of one that is there (descends);
//   - x and its base;
//   - the activation that is kept. It has the whole line back to the installed authority, which etcd does not have.
//
// Without a takeover it is the authority file alone. Each of them is looked at, and nothing is written or synced.
func FilesForANewDisk(ctx context.Context, name string, node record.UUID) (files []string, x AuthorityOnDisk, err error) {
	if x, err = LookAtAuthority(name, node); err != nil {
		return nil, x, err
	}
	s, err := NewSuccessorFiles(name, node)
	if err != nil {
		return nil, x, err
	}
	installed := x.Authority
	if len(x.Before) > 0 {
		if installed, _, err = loadAuthorityFile(name, func(string) error { return nil }); err != nil {
			return nil, x, err
		}
	}
	if record.RestoredAuthority(installed) {
		return nil, x, fmt.Errorf("%w: the volume was rolled back to a snapshot set, and this is not built for the node of such a volume", ErrNewDisk)
	}
	if files = []string{name}; len(x.Before) == 0 {
		return files, x, nil
	}
	if before := x.Before[0]; len(x.Before) > 1 {
		if _, err := s.lookAtStored(before); err != nil {
			return nil, x, fmt.Errorf("%w: the authority before the present one: %w", ErrNewDisk, err)
		}
		files = append(files, s.path(before))
	}
	if st, err := os.Lstat(s.BasePath(x.Hash)); err != nil || !st.Mode().IsRegular() {
		return nil, x, errors.Join(fmt.Errorf("%w: what the present authority began with is not here, in %s", ErrNewDisk, s.BasePath(x.Hash)), err)
	}
	return append(files, s.path(x.Hash), s.BasePath(x.Hash), s.name+activationSuffix), x, ctx.Err()
}

// NewDiskFiles is FilesForANewDisk at a node that runs, behind SaveBase, which gave base.
func (n *Node) NewDiskFiles(ctx context.Context, base []string) ([]string, error) {
	files, _, err := FilesForANewDisk(ctx, n.authorityFile, n.repl.local.Node)
	if err != nil {
		return nil, err
	}
	for _, name := range base {
		if !slices.Contains(files, name) {
			return nil, fmt.Errorf("%w: a takeover goes on, as %s is not of the authority that is kept; give the command again behind it", ErrNewDisk, name)
		}
	}
	return files, nil
}
