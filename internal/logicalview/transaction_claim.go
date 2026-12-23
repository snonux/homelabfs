package logicalview

import (
	"crypto/sha256"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// TransactionClaim is the view identity of a transaction: the same request
// bytes always have the same one, on every node and after every recovery.
func TransactionClaim(id record.TxnID) fsapi.UUID {
	h := sha256.Sum256(append([]byte("homelabfs transaction claim\x00"), id.Digest[:]...))
	var claim fsapi.UUID
	copy(claim[:], h[:])
	claim[6], claim[8] = claim[6]&15|128, claim[8]&63|128
	return claim
}
