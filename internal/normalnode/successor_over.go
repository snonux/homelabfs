package normalnode

// What takeovers leave beside the authority file (task ad5; docs/spec/Takeover/21-a-node-that-comes-back.md, "What a takeover leaves behind"). Each one
// stores an authority, which is small, and a base, which has the whole volume. The authorities stay: a set of snapshots, a rollback and a node on a
// new disk read them. But those that can never be activated any more take no place from the next takeover, and their bases go.

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
)

const (
	// maxSuccessorsEver bounds the authorities beside one installed file, of every takeover and every attempt that came as far as I3.
	maxSuccessorsEver = 2 * record.MaxSeenLineage
	// An authority takes 4,096 fences, and L1, behind C1, adds one for each launch that the takeover excludes.
	maxFences, fencesOfOne = 4096, 64
)

// Each of those authorities and the first one have a place in the store of join records, which I3 writes to, and a rollback can end
// them all, also if the three disks of the volume have only the first one in common.
var (
	_ [participant.MaxJoinAuthorities - maxSuccessorsEver - 1]struct{}
	_ [coord.MaxRolledBack - 3*maxSuccessorsEver - 1]struct{}
)

// clearPause is from a try that failed to the next one.
const clearPause = time.Minute

// presentAuthority is the one that this disk keeps the activation of, and the one that it took the place of. None if no activation is kept.
type presentAuthority struct {
	hash, before record.Hash
	authority    record.NormalAuthority
	lineage      int
}

// present syncs nothing, as nobody is given a right by it.
func (s *SuccessorFiles) present() (_ *presentAuthority, err error) {
	kept, ok, err := s.readActivation()
	if err != nil || !ok {
		return nil, err
	}
	p := &presentAuthority{hash: kept.Authority, before: kept.Lineage[0], lineage: len(kept.Lineage)}
	p.authority, err = s.lookAtStored(kept.Authority)
	return p, err
}

// isOver says that etcd never activates the authority of that hash any more, or never again: it is of the same volumes, and in an epoch below that
// of the present one. Etcd gives each epoch to one attempt, and activates one only in place of an authority of a lower epoch. One that cannot be
// read is not over, and so is none of another recovery generation.
func (s *SuccessorFiles) isOver(hash record.Hash, now *presentAuthority) bool {
	if now == nil || hash == now.hash {
		return false
	}
	a, err := s.lookAtStored(hash)
	if err != nil || a.Cluster != now.authority.Cluster || a.Closure != now.authority.Closure || a.RecoveryGeneration != now.authority.RecoveryGeneration || len(a.Volumes) != len(now.authority.Volumes) {
		return false
	}
	for i, v := range a.Volumes { // sorted by the rule of the encoding
		if n := now.authority.Volumes[i]; v.Volume != n.Volume || v.Generation != n.Generation || v.Epoch >= n.Epoch {
			return false
		}
	}
	return true
}

// room counts what attempts left behind that could still be activated, and what nobody can read: that lies on the same disk. The present
// authority and those that are over do not count. It also refuses a takeover that would meet another bound behind C1.
func (s *SuccessorFiles) room() error {
	now, err := s.present()
	if err != nil {
		now = nil // every other step names that fault; here all of them count
	}
	if now != nil && now.lineage >= record.MaxSeenLineage {
		return fmt.Errorf("%w: it had %d", ErrNoMoreTakeovers, now.lineage)
	}
	if fences := s.fences(now); fences > maxFences-fencesOfOne {
		return fmt.Errorf("%w: its authority has %d fences of at most %d", ErrNoMoreTakeovers, fences, maxFences)
	}
	open, all := 0, 0
	err = s.each(successorInfix, 2*len(record.Hash{}), func(e os.DirEntry) error {
		all++
		if hash, ok := hashOfName(e.Name()); !ok || now == nil || hash != now.hash && !s.isOver(hash, now) {
			open++
		}
		return nil
	})
	if err == nil && (open >= maxSuccessorFiles || all >= maxSuccessorsEver) {
		err = fmt.Errorf("%w: %d beside %s, and %d of them could still be activated or cannot be read", ErrSuccessorRoom, all, s.name, open)
	}
	return err
}

// fences are those of the present authority, or of the installed one without a kept activation. None if it cannot be read, which has its own name.
func (s *SuccessorFiles) fences(now *presentAuthority) int {
	if now != nil {
		return len(now.authority.FenceLineage)
	}
	a, _, err := loadAuthorityFile(s.name, func(string) error { return nil })
	if err != nil {
		return 0
	}
	return len(a.FenceLineage)
}

// hashOfName is the hash at the end of the name of an authority or a base.
func hashOfName(name string) (hash record.Hash, ok bool) {
	n, err := hex.Decode(hash[:], []byte(name[strings.LastIndexByte(name, '-')+1:]))
	return hash, err == nil && n == len(hash)
}

// rolledRuns is the authority of the authority file, if that is one of a rollback with transactions. A recovery of a later one that finds no start
// reads the files that it began with, so they stay.
func (s *SuccessorFiles) rolledRuns() (record.Hash, error) {
	a, ok, err := loadAuthorityFile(s.name, func(string) error { return nil })
	if on, _ := a.Runs(); err != nil || !ok || !on || !record.RestoredAuthority(a) {
		return record.Hash{}, err
	}
	return record.NormalAuthorityHash(a)
}

// dropBases removes the base of every authority that is over, but not that of the one right before the present one, and syncs that. It does nothing
// unless this disk keeps the activation of installed, under which the node is now. So a takeover that runs has all its files: its authority is in a
// higher epoch than installed. A base without its authority, or beside a damaged one, stays. names are those that went.
func (s *SuccessorFiles) dropBases(installed record.Hash) (names []string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unsynced.Load() {
		return nil, fmt.Errorf("%w: an earlier sync failed; restart", ErrSuccessorUnsynced)
	}
	now, err := s.present()
	if err != nil || now == nil || now.hash != installed {
		return nil, err
	}
	rolled, err := s.rolledRuns()
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(s.name)
	err = s.each(baseInfix, 2*len(record.Hash{}), func(e os.DirEntry) error {
		hash, ok := hashOfName(e.Name())
		if !ok || !e.Type().IsRegular() || hash == now.hash || hash == now.before || hash == rolled || !s.isOver(hash, now) {
			return nil
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		names = append(names, e.Name())
		return nil
	})
	if len(names) > 0 {
		// Not syncNames: nobody relies on it, as a file that a power cut brings back goes at the next start. So a failure holds no takeover.
		err = errors.Join(err, s.syncDir(dir))
	}
	return slices.Clip(names), err
}

// clearing is what DropOldBases did last.
type clearing struct {
	mu   sync.Mutex
	done record.Hash // the authority under which all of them went
	next time.Time   // not before this, behind err
	err  error
}

// DropOldBases removes what this node needs no more behind a takeover, once under each authority, and again a minute after a failure. It gives the
// names of the files that went. Nothing waits for it, and it takes no right from this node if it fails.
func (n *Node) DropOldBases() ([]string, error) {
	if n.takeover == nil || n.takeover.successors == nil || n.repl == nil {
		return nil, nil
	}
	hash, ok := n.repl.installedHash()
	c := &n.takeover.cleared
	c.mu.Lock()
	defer c.mu.Unlock()
	if !ok || c.done == hash || time.Now().Before(c.next) {
		return nil, c.err
	}
	var names []string
	if names, c.err = n.takeover.successors.dropBases(hash); c.err == nil {
		c.done = hash
	} else {
		c.next = time.Now().Add(clearPause)
	}
	return names, c.err
}
