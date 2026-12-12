package record

import "bytes"

// EncodeTransitionPromise returns the exact canonical normal3 field encoding of
// a TransitionPromise with no record envelope: the promise body of an HFSNPRM
// promise-store file (Takeover.md, RC01 addendum, P1). It establishes nothing.
func EncodeTransitionPromise(p TransitionPromise) ([]byte, error) {
	return marshal(p)
}

// DecodeTransitionPromise accepts only exact canonical promise body bytes.
func DecodeTransitionPromise(b []byte) (TransitionPromise, error) {
	var p TransitionPromise
	if err := unmarshal(b, &p, false); err != nil {
		return TransitionPromise{}, err
	}
	again, err := marshal(p)
	if err != nil {
		return TransitionPromise{}, err
	}
	if !bytes.Equal(again, b) {
		return TransitionPromise{}, failure("non-canonical transition promise")
	}
	return p, nil
}
