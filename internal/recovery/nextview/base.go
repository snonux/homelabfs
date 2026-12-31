package nextview

// A View as a file (task ad5, T14; docs/spec/Takeover/21-a-node-that-comes-back.md, "The base"): what a node needs that was
// not there when the view was made. Its journals of the old authority may lack frames, so it cannot make the view itself.

import (
	"bytes"
	"crypto/sha256"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// ErrBase: these bytes are not a whole base, or not the one that they say.
var ErrBase = errors.New("nextview: not a base")

const baseMagic = "HOMELABFS-SUCCESSOR-BASE/1\n"

// baseRolledBack stands between the baseFile and the sum if the view is RolledBack. It is no field, as gob writes the names of all fields: that
// would change the base of each volume that never was rolled back.
const baseRolledBack = "ROLLED-BACK\n"

// baseFile is what is behind the magic, and before the SHA-256 of all of it.
type baseFile struct {
	Successor record.Hash // the authority that began with it
	Digest    record.Hash // View.Digest
	Old       []byte      // record.EncodeNormalAuthority
	Inherited logicalview.Inherited
	Through   uint64
	Cut       *record.SelectedRef
	Last      Answer
	Answers   []Answer // of all authorities before the successor, by ID
	Before    *record.Hash
}

// WriteBase writes v as the base of the authority successor. Two nodes with the same view write the same bytes.
func (v *View) WriteBase(w io.Writer, successor record.Hash) error {
	f := baseFile{Successor: successor, Digest: v.Digest(), Inherited: v.inherited, Through: v.through, Cut: v.cut, Last: v.last}
	var err error
	if f.Old, err = record.EncodeNormalAuthority(v.old); err != nil {
		return err
	}
	all := map[record.UUID]Answer{}
	for x := v; x != nil; x = x.before {
		if x.checkpoint != nil {
			return fmt.Errorf("nextview: %w: a view that began at a checkpoint has its answers there", fsapi.Unsupported)
		}
		for id, a := range x.answers {
			if _, newer := all[id]; !newer {
				all[id] = a
			}
		}
	}
	for _, id := range slices.SortedFunc(maps.Keys(all), func(a, b record.UUID) int { return bytes.Compare(a[:], b[:]) }) {
		f.Answers = append(f.Answers, all[id])
	}
	if v.before != nil {
		f.Before = &v.before.history
	}
	sum := sha256.New()
	both := io.MultiWriter(w, sum)
	if _, err := io.WriteString(both, baseMagic); err != nil {
		return err
	}
	if err := gob.NewEncoder(both).Encode(f); err != nil {
		return fmt.Errorf("nextview: the base: %w", err)
	}
	if v.rolledBack {
		if _, err := io.WriteString(both, baseRolledBack); err != nil {
			return err
		}
	}
	_, err = w.Write(sum.Sum(nil))
	return err
}

// ReadBase is the view that WriteBase wrote for successor. The files, the ledger and the last slot are held against the digest that both
// nodes agreed on. The answers are not in that: the sum of the file alone guards them.
func ReadBase(raw []byte, successor record.Hash) (*View, error) {
	body := len(raw) - sha256.Size
	if body < len(baseMagic) || string(raw[:len(baseMagic)]) != baseMagic || sha256.Sum256(raw[:body]) != [sha256.Size]byte(raw[body:]) {
		return nil, fmt.Errorf("%w: it is cut off, damaged, or something else", ErrBase)
	}
	var f baseFile
	rest := bytes.NewReader(raw[len(baseMagic):body])
	if err := gob.NewDecoder(rest).Decode(&f); err != nil { // it reads no byte too many of a bytes.Reader
		return nil, fmt.Errorf("%w: %w", ErrBase, err)
	}
	behind := string(raw[body-rest.Len() : body])
	if behind != "" && behind != baseRolledBack {
		return nil, fmt.Errorf("%w: there is something behind it that this version does not know", ErrBase)
	}
	if f.Successor != successor {
		return nil, fmt.Errorf("%w: it is of authority %x and not of %x", ErrBase, f.Successor[:6], successor[:6])
	}
	old, err := record.DecodeNormalAuthority(f.Old)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBase, err)
	}
	hash, err := record.NormalAuthorityHash(old)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBase, err)
	}
	v := &View{old: old, inherited: f.Inherited, through: f.Through, cut: f.Cut, last: f.Last, answers: map[record.UUID]Answer{}, rolledBack: behind != ""}
	if f.Before != nil {
		v.before = &View{history: *f.Before}
	}
	for _, a := range f.Answers {
		v.answers[a.Operation] = a
	}
	if v.history, err = v.sum(hash); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBase, err)
	}
	if v.Digest() != f.Digest {
		return nil, fmt.Errorf("%w: it has the view %x, and says %x", ErrBase, v.Digest(), f.Digest)
	}
	return v, nil
}
