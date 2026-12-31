package normalnode

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// The activation that this node saw (task ad5, T12; docs/spec/Takeover/19-the-successor.md, "The kept activation"). etcd can be
// set back to a copy from before I4. It then names the old authority as if nothing had been, and a takeover of it would make a
// second successor. So B and C each keep the activation before either serves:
//
//	<authority file>.activation                       SeenActivation, and the SHA-256 of it
//	<authority file>.activation-tmp-<16 hex digits>   a write that did not end
//
// There is one file, for the newest. The one of a later takeover takes its place only if it is in place of exactly the authority that
// the file names, so the lineage in it goes back to the installed authority without a gap.
const (
	activationSuffix    = ".activation"
	activationTempInfix = ".activation-tmp-"
)

var (
	// ErrActivationFile: the kept activation is damaged or cannot be read. It is never "none": it is not written over, and
	// until a person has compared both nodes and etcd, nothing is chosen or begun here.
	ErrActivationFile = errors.New("normalnode: the kept activation cannot be used")
	// ErrOtherActivation refuses to keep an activation that does not follow the one that is kept.
	ErrOtherActivation = errors.New("normalnode: this node keeps another activation")
	// ErrActivationLost: etcd does not have what this node saw in it, so it was set back.
	ErrActivationLost = errors.New("normalnode: etcd does not have the activation that this node keeps")
)

// KeepActivation returns nil only once x is on the disk with its lineage, file and name synced, and gives what is kept. x is as etcd
// has it, with its predecessor alone. The same again is answered in the same way. The successor has to be stored already.
func (s *SuccessorFiles) KeepActivation(x record.SeenActivation) (kept record.SeenActivation, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, installed, err := s.installed()
	if err != nil {
		return kept, err
	}
	if _, ok, err := s.load(x.Authority); err != nil {
		return kept, err
	} else if !ok {
		return kept, fmt.Errorf("%w: %x", ErrSuccessorAbsent, x.Authority[:6])
	}
	had, ok, err := s.keptActivation()
	if err != nil {
		return kept, err
	}
	kept, err = linked(x, had, ok, installed)
	if err != nil || ok && had.Authority == kept.Authority {
		return kept, err
	}
	raw, err := record.EncodeSeenActivation(kept)
	if err != nil {
		return kept, err
	}
	if err := s.writeActivation(raw); err != nil {
		return kept, err
	}
	if had, ok, err = s.keptActivation(); err != nil {
		return kept, err
	}
	if again, err := record.EncodeSeenActivation(had); !ok || err != nil || !bytes.Equal(again, raw) {
		return kept, fmt.Errorf("%w: it is another one than was written", ErrActivationFile)
	}
	return kept, nil
}

// linked is x with the lineage back to the installed authority, or why it cannot be kept. had is what is kept, if ok.
func linked(x, had record.SeenActivation, ok bool, installed record.Hash) (record.SeenActivation, error) {
	if len(x.Lineage) != 1 {
		return x, fmt.Errorf("%w: it is in place of %d authorities", ErrOtherActivation, len(x.Lineage))
	}
	before := x.Lineage[0]
	switch {
	case !ok && before != installed:
		return x, fmt.Errorf("%w: none, and this one is in place of %x, not of the installed authority", ErrOtherActivation, before[:6])
	case !ok:
		return x, nil
	case had.Authority == x.Authority:
		same := x
		if same.Lineage = had.Lineage; before != had.Lineage[0] || !sameActivation(same, had) {
			return x, fmt.Errorf("%w of authority %x, at revision %d", ErrOtherActivation, had.Authority[:6], had.Revision)
		}
		return had, nil
	case before != had.Authority || x.Revision <= had.Revision:
		return x, fmt.Errorf("%w: authority %x at revision %d, and this one is in place of %x at revision %d", ErrOtherActivation, had.Authority[:6], had.Revision, before[:6], x.Revision)
	}
	x.Lineage = append([]record.Hash{had.Authority}, had.Lineage...)
	return x, nil
}

func sameActivation(x, y record.SeenActivation) bool {
	return x.Attempt == y.Attempt && x.Authority == y.Authority && x.Manifest == y.Manifest && x.Revision == y.Revision && x.Sequencer == y.Sequencer && x.Partner == y.Partner && slices.Equal(x.Lineage, y.Lineage)
}

// KeptActivation is what is kept, durable, and false for none. An error is never none.
func (s *SuccessorFiles) KeptActivation() (record.SeenActivation, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unsynced.Load() {
		return record.SeenActivation{}, false, fmt.Errorf("%w: an earlier sync failed; restart", ErrSuccessorUnsynced)
	}
	return s.keptActivation()
}

func (s *SuccessorFiles) keptActivation() (x record.SeenActivation, ok bool, err error) {
	if x, ok, err = s.readActivation(); err != nil || !ok {
		return x, false, err
	}
	// Whoever wrote it may have ended before its own syncs.
	path := s.name + activationSuffix
	if err := s.syncBytes(path); err != nil {
		return x, false, err
	}
	return x, true, s.syncNames(filepath.Dir(path))
}

// readActivation is what the file has now, and may not be durable. It needs no lock: the file is only ever replaced as a whole.
func (s *SuccessorFiles) readActivation() (x record.SeenActivation, ok bool, err error) {
	path := s.name + activationSuffix
	raw, ok, err := readPrivateFile(path)
	if err != nil {
		return x, false, fmt.Errorf("%w: %s: %w", ErrActivationFile, path, err)
	}
	if !ok {
		return x, false, nil
	}
	body, sum := raw[:max(0, len(raw)-sha256.Size)], raw[max(0, len(raw)-sha256.Size):]
	if want := sha256.Sum256(body); !bytes.Equal(want[:], sum) {
		return x, false, fmt.Errorf("%w: %s is damaged", ErrActivationFile, path)
	}
	if x, err = record.DecodeSeenActivation(body); err != nil {
		return x, false, fmt.Errorf("%w: %s: %w", ErrActivationFile, path, err)
	}
	return x, true, nil
}

// writeActivation replaces the file as a whole: a crash leaves the old one or the new one.
func (s *SuccessorFiles) writeActivation(raw []byte) error {
	if err := s.sweepOf(activationTempInfix); err != nil {
		return err
	}
	sum := sha256.Sum256(raw)
	temp, err := writePrivateTempAs(s.name+activationTempInfix, slices.Concat(raw, sum[:]), s.syncFile)
	if err != nil {
		return err
	}
	if err := s.rename(temp, s.name+activationSuffix); err != nil {
		return errors.Join(fmt.Errorf("kept activation: %w", err), os.Remove(temp))
	}
	return s.syncNames(filepath.Dir(s.name))
}

// stillActive refuses an activation x of etcd that is not the kept one and none behind it.
func (s *SuccessorFiles) stillActive(x coord.Activation) error {
	kept, ok, err := s.keptActivation()
	if err != nil || !ok {
		return err
	}
	if why := takeover.Lost(kept, x, 0); why != "" {
		return fmt.Errorf("%w: %s; it names authority %s", ErrActivationLost, why, x.Authority)
	}
	return nil
}

// sweepOf is sweep for one kind of temporary file.
func (s *SuccessorFiles) sweepOf(infix string) error {
	dir, removed := filepath.Dir(s.name), false
	err := s.each(infix, 2*8, func(e os.DirEntry) error {
		if !e.Type().IsRegular() {
			return nil // not of this code
		}
		removed = true
		return os.Remove(filepath.Join(dir, e.Name()))
	})
	if err != nil || !removed {
		return err
	}
	return s.syncNames(dir)
}
