package normalnode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The authority that a control directory shows without etcd and without a daemon (task cb5, disk-fill;
// docs/design/Fill-an-older-disk.md, "Which authority"). The directory may be a snapshot, so nothing is written or synced.

// AuthorityOnDisk is the last authority that the node of a control directory served under or followed, as far as that disk knows.
type AuthorityOnDisk struct {
	Authority record.NormalAuthority
	Hash      record.Hash
	// Before are the ones that it took the place of, the newest first, down to the installed file. None if it is that one.
	Before []record.Hash
}

// Follows says whether x is of the same line as y, and not of before it.
func (x AuthorityOnDisk) Follows(y AuthorityOnDisk) bool {
	return x.Hash == y.Hash || slices.Contains(x.Before, y.Hash)
}

// LookAtAuthority reads the installed authority file name and what is beside it. A successor counts once its activation is kept: a node keeps it
// before it serves or follows, so no client was told of anything under one that nobody kept.
func LookAtAuthority(name string, node record.UUID) (x AuthorityOnDisk, err error) {
	s, err := NewSuccessorFiles(name, node)
	if err != nil {
		return x, err
	}
	kept, ok, err := s.readActivation()
	if err != nil {
		return x, err
	}
	a, there, err := loadAuthorityFile(name, func(string) error { return nil })
	if err == nil && !there {
		err = os.ErrNotExist
	}
	if err != nil {
		return x, fmt.Errorf("%w: %s: %w", ErrInstalledFile, name, err)
	}
	installed, err := record.NormalAuthorityHash(a)
	if err != nil {
		return x, err
	}
	if !ok {
		return AuthorityOnDisk{Authority: a, Hash: installed}, nil
	}
	if n := len(kept.Lineage); n == 0 || kept.Lineage[n-1] != installed {
		return x, fmt.Errorf("%w: it does not go back to the installed authority %x", ErrActivationFile, installed[:6])
	}
	x = AuthorityOnDisk{Hash: kept.Authority, Before: kept.Lineage}
	x.Authority, err = s.lookAtStored(kept.Authority)
	return x, err
}

// lookAtStored reads the stored successor of that hash and syncs nothing.
func (s *SuccessorFiles) lookAtStored(hash record.Hash) (record.NormalAuthority, error) {
	path := s.path(hash)
	a, ok, err := loadAuthorityFile(path, func(string) error { return nil })
	if err == nil && !ok {
		return a, fmt.Errorf("%w: %s", ErrSuccessorAbsent, path)
	}
	var got record.Hash
	if err == nil {
		got, err = record.NormalAuthorityHash(a)
	}
	if err == nil && got != hash {
		err = errors.New("it holds another authority")
	}
	if err != nil {
		return a, fmt.Errorf("%w: %s: %w", ErrSuccessorFile, path, err)
	}
	return a, nil
}

// ErrTwoBehind: more than one takeover came since that disk. A node can only follow the authority right behind its own (linked).
var ErrTwoBehind = errors.New("normalnode: this disk is from before more than one takeover, and a node can only go on behind the last one")

// CanGoOnWith says why a start in the control directory of the authority file name could not go on under x, or nil. For a successor it needs that
// file, the one right before it, and its base, as takeover-base gives them to a node that was away.
func CanGoOnWith(ctx context.Context, name string, node record.UUID, x AuthorityOnDisk) error {
	mine, err := LookAtAuthority(name, node)
	if err != nil || mine.Hash == x.Hash && len(x.Before) == 0 {
		return err
	}
	if !x.Follows(mine) {
		return fmt.Errorf("%w: this disk has %x, which is not before %x", ErrNotSuccessor, mine.Hash[:6], x.Hash[:6])
	}
	if mine.Hash != x.Hash && mine.Hash != x.Before[0] {
		return fmt.Errorf("%w: it has %x, and %x came between that and %x", ErrTwoBehind, mine.Hash[:6], x.Before[0][:6], x.Hash[:6])
	}
	s, err := NewSuccessorFiles(name, node)
	if err != nil {
		return err
	}
	next, err := s.lookAtStored(x.Hash)
	if err != nil {
		return err
	}
	if mine.Hash != x.Hash {
		if err := s.follows(mine.Authority, next); err != nil {
			return err
		}
	}
	_, err = s.lookAtBase(ctx, x.Hash)
	return err
}
