package normalnode

// What rollback-install does to the disk of a new node (task or3; docs/design/Rollback-in-the-daemon.md, L5 to L7): the three files of a restored
// authority. Each is written whole or not at all, never written over, synced and read back. The authority file is the last one, as the daemon
// there looks for that name.

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
)

const restoredTempInfix = ".rollback-new-" // of a write that did not end

// ErrOtherRestored: this node has something in the place of what an order brings. It stays as it is.
var ErrOtherRestored = errors.New("normalnode: this node has something else in that place, and a rollback replaces nothing")

// InstallRestored does the step of an order at this node, whose daemon is of the launch self, and gives the SHA-256 of the bytes that it read
// back. view is what the volume begins with. It can be nil where its file is there already. The same order again changes nothing.
func (s *SuccessorFiles) InstallRestored(o rollback.Order, self record.Launch, view *nextview.View) (record.Hash, error) {
	bad := func(err error) (record.Hash, error) {
		return record.Hash{}, fmt.Errorf("normalnode: the step %q of the rollback: %w", o.Step, err)
	}
	a, err := record.DecodeNormalAuthority(o.Authority)
	if err != nil {
		return bad(err)
	}
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return bad(err)
	}
	switch {
	case self.Node != s.local || self != (record.Launch{Node: o.Node, Incarnation: o.Incarnation}):
		return bad(fmt.Errorf("%w: the order is for launch %s of node %s, and here is launch %s of node %s", fsapi.Stale, o.Incarnation, o.Node, self.Incarnation, self.Node))
	case !record.RestoredAuthority(a) || len(a.Volumes) != 1 || !slices.Contains(a.Admitted, self.Node):
		return bad(fmt.Errorf("%w: its authority is not that of a rollback of one volume of this node", fsapi.Invalid))
	}
	for _, l := range []record.Launch{a.Sequencer, a.OwnerPartner} {
		if l.Node == self.Node && l != self {
			return bad(fmt.Errorf("%w: the authority names launch %s of this node", fsapi.Stale, l.Incarnation))
		}
	}
	if view != nil && view.Digest() != o.View {
		return bad(fmt.Errorf("%w: the view is %x, and the approved one %x", fsapi.Stale, view.Digest(), o.View))
	}
	if err := s.onlyThis(hash); err != nil {
		return bad(err)
	}
	if err := s.sweepOf(restoredTempInfix); err != nil {
		return bad(err)
	}
	var got record.Hash
	switch o.Step {
	case rollback.StepView:
		if view == nil {
			return bad(fmt.Errorf("%w: the step needs the file of the view", fsapi.Invalid))
		}
		got, err = s.putBase(hash, view)
	case rollback.StepRecord:
		got, err = s.putStart(a, hash, o)
	case rollback.StepAuthority:
		if view != nil {
			_, err = s.putBase(hash, view)
		}
		if err == nil {
			_, err = s.putStart(a, hash, o)
		}
		if err == nil {
			got, err = s.putNew(s.name, o.Authority, maxAuthorityBytes)
		}
		if err == nil {
			err = s.onlyThis(hash) // as the daemon reads it
		}
	default:
		err = fmt.Errorf("%w: it is none of a new node", fsapi.Invalid)
	}
	if err != nil {
		return bad(err)
	}
	return got, nil
}

// onlyThis refuses a directory with another authority, or with a successor of any. A new one has neither.
func (s *SuccessorFiles) onlyThis(hash record.Hash) error {
	a, ok, err := loadAuthorityFile(s.name, s.syncNames)
	if err != nil {
		return err
	}
	if ok {
		if have, err := record.NormalAuthorityHash(a); err != nil || have != hash {
			return errors.Join(fmt.Errorf("%w: %s is authority %x", ErrOtherRestored, s.name, have[:6]), err)
		}
	}
	if stored, err := HasSuccessorFiles(s.name); err != nil || stored {
		return errors.Join(fmt.Errorf("%w: a stored successor beside %s", ErrOtherRestored, s.name), err)
	}
	return nil
}

func (s *SuccessorFiles) putBase(hash record.Hash, view *nextview.View) (record.Hash, error) {
	var raw bytes.Buffer
	if err := view.WriteBase(&raw, hash); err != nil {
		return record.Hash{}, err
	}
	return s.putNew(s.BasePath(hash), raw.Bytes(), maxBaseBytes)
}

// putStart wants the base first: the record is held to it, as the daemon will do.
func (s *SuccessorFiles) putStart(a record.NormalAuthority, hash record.Hash, o rollback.Order) (none record.Hash, _ error) {
	base, err := s.base(hash)
	if err != nil {
		return none, err
	}
	if base == nil {
		return none, fmt.Errorf("%w: %s is missing. Give the file of the view too", ErrNoBase, s.BasePath(hash))
	}
	start, err := rollback.DecodeStart(o.Start)
	if err != nil {
		return none, err
	}
	loss, err := start.Verify(a, base)
	if err != nil {
		return none, err
	}
	if base.Digest() != o.View || loss.Transition != o.Transition || loss.Plan != o.Plan {
		return none, fmt.Errorf("%w: the record is not of the plan and the view of the order", fsapi.Stale)
	}
	return s.putNew(s.StartPath(hash), o.Start, maxStartBytes)
}

// putNew makes raw durable under name, and reads it back. What is there already is only synced, if it is the same.
func (s *SuccessorFiles) putNew(name string, raw []byte, most int64) (none record.Hash, _ error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if int64(len(raw)) > most {
		return none, fmt.Errorf("%w: %d bytes for %s", fsapi.NoSpace, len(raw), name)
	}
	if _, err := os.Lstat(name); errors.Is(err, os.ErrNotExist) {
		temp, err := writePrivateTempAs(s.name+restoredTempInfix, raw, s.syncFile)
		if err != nil {
			return none, err
		}
		if err := s.rename(temp, name); err != nil { // a link would leave two names behind a crash, which no reader takes
			return none, errors.Join(err, os.Remove(temp))
		}
	} else if err != nil {
		return none, err
	}
	if same, err := holds(name, raw); err != nil || !same {
		return none, errors.Join(fmt.Errorf("%w: %s", ErrOtherRestored, name), err)
	}
	if err := errors.Join(s.syncBytes(name), s.syncNames(filepath.Dir(name))); err != nil {
		return none, err
	}
	return sha256.Sum256(raw), nil
}
