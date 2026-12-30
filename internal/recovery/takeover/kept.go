package takeover

// What somebody saw activated, held against etcd (task ad5, T12; docs/spec/Takeover/19-the-successor.md, "The kept activation").

import (
	"encoding/hex"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Lost is why etcd, which has the activation x at that revision, does not go with the one that somebody saw there; empty if it is the
// same, or one that a later takeover put in its place. Revision 0 is not compared.
func Lost(saw record.SeenActivation, x coord.Activation, revision int64) string {
	authority := hex.EncodeToString(saw.Authority[:])
	switch {
	case x.Attempt == saw.Attempt && (x.Authority != authority || x.Manifest != hex.EncodeToString(saw.Manifest[:]) || revision != 0 && uint64(revision) != saw.Revision):
		return fmt.Sprintf("attempt %s activated authority %s at revision %d, and etcd has authority %s of it at revision %d", saw.Attempt, authority, saw.Revision, x.Authority, revision)
	case x.Attempt == saw.Attempt:
		return ""
	case !slices.Contains(x.Lineage, authority) || revision != 0 && uint64(revision) <= saw.Revision:
		return fmt.Sprintf("attempt %s activated authority %s at revision %d, and etcd has neither that nor one behind it", saw.Attempt, authority, saw.Revision)
	}
	return ""
}
