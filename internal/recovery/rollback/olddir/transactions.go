package olddir

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
)

// transactions reads what a node with transactions keeps beside its journals: the starts, which cover what a trim took, and what each takeover
// began from. The files of a start have no names of records in them. A start whose checkpoint is gone is ErrUnread.
func (r *reader) transactions(name string) error {
	checkpoints, named := map[string]bool{}, map[string]string{} // by the names of their parts
	err := r.tree(name, func(as, name string) error {
		in, err := filepath.Rel(normalnode.TransactionsDirectory, as)
		if err != nil {
			return unread(name, err)
		}
		dir, base := path.Dir(in), path.Base(in)
		read := func() ([]byte, error) {
			raw, err := r.read(&r.files, as, name)
			if err == nil && !keepstore.Holds(base, raw) {
				err = unread(name, errors.New("it has other bytes than its name says"))
			}
			return raw, err
		}
		_, kept := strings.CutSuffix(base, keepstore.Suffix)
		switch {
		case dir == "starts/parts" && strings.HasSuffix(base, keepstore.PartSuffix):
			raw, err := read()
			if err != nil {
				return err
			}
			if !strings.HasPrefix(string(raw), objectMagic) {
				return nil
			}
			m, err := record.DecodeMixedClosureCheckpoint(raw)
			if err != nil {
				return unread(name, err)
			}
			r.named.value(m)
			checkpoints[base] = true
		case dir == "starts/digests" && kept:
			raw, err := read()
			if err != nil {
				return err
			}
			part, err := keepstore.CheckpointOf(raw)
			if err != nil {
				return unread(name, err)
			}
			named[part] = name
		case dir == "takeovers" && kept:
			raw, err := read()
			if err != nil {
				return err
			}
			t, err := keepstore.DecodeTakeover(raw)
			if err != nil {
				return unread(name, err)
			}
			r.named.carrier(t)
		case dir == "starts/parts", dir == "starts/digests", dir == "starts/agreed", dir == "takeovers":
			return r.note(as, name) // the data of a file, a note of a start that is read here, or a write that did not end
		default:
			return unread(name, errors.New("this version does not know the name"))
		}
		return nil
	})
	if err != nil {
		return err
	}
	for part, name := range named {
		if !checkpoints[part] {
			return unread(name, fmt.Errorf("its checkpoint %s is gone", part))
		}
	}
	return nil
}
