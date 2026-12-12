package record

// NormalRefSize is the exact encoded size of one NormalRef: stream 104,
// sequence 8, creator 32, kind 2 and hash 32.
const NormalRefSize = 178

// EncodeNormalRef returns the canonical encoding of one valid NormalRef, as
// it appears inside a payload. Storage manifests (the RC05 stream anchor) embed
// it to name their basis frame.
func EncodeNormalRef(ref NormalRef) ([]byte, error) {
	return marshal(ref)
}

// DecodeNormalRef decodes exactly one canonical NormalRef and applies the same
// validation as inside a payload, including the known-kind rule.
func DecodeNormalRef(data []byte) (NormalRef, error) {
	var ref NormalRef
	if len(data) != NormalRefSize {
		return NormalRef{}, failure("normal ref size")
	}
	if err := unmarshal(data, &ref, false); err != nil {
		return NormalRef{}, err
	}
	return ref, nil
}
