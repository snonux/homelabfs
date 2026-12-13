package record

import "crypto/sha256"

// TxnRedoDigest is the RedoSHA256 a TxnPrepared and its TxnPrepareRef must
// state: the SHA-256 of the redo's canonical encoding. It is exported so the
// phase machine outside this package can build a kind 49 frame (SN23).
func TxnRedoDigest(redo Redo) (Hash, error) {
	b, err := marshal(redo)
	if err != nil {
		return Hash{}, err
	}
	return sha256.Sum256(b), nil
}
