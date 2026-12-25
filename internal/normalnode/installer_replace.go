package normalnode

import (
	"errors"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// ErrNoSuccessor (stub).
var ErrNoSuccessor = errors.New("normalnode: no successor")

// ReplaceAuthorityFile (stub).
func ReplaceAuthorityFile(name string, replaces record.Hash, next record.NormalAuthority) (kept string, err error) {
	return "", errors.New("not built")
}
