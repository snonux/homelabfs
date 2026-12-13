package normalpublic

import (
	"bytes"
	"encoding/binary"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// EncodeBindRef returns the 178-byte normal3 NormalRef encoding of a kind 43
// TxnBind for CrossVolume.Bind. The layout equals record.EncodeNormalRef;
// it is local only because record's NormalRef kind enum stops at 33 until
// SN21 widens it to the transaction kinds.
func EncodeBindRef(ref record.NormalRef) ([]byte, error) {
	if ref.Kind != TxnBindKind || !validNormalRef(ref) {
		return nil, fmt.Errorf("public bind ref identity")
	}
	return encodeRef(ref), nil
}

// DecodeBindRef decodes exactly one canonical kind 43 bind reference.
func DecodeBindRef(data []byte) (record.NormalRef, error) {
	if len(data) != record.NormalRefSize {
		return record.NormalRef{}, fmt.Errorf("public bind ref size")
	}
	var ref record.NormalRef
	s := &ref.Stream
	off := 0
	for _, u := range []*record.UUID{&s.Cluster, &s.Volume, &s.Generation, &s.Configuration} {
		off += copy(u[:], data[off:])
	}
	s.Epoch = binary.BigEndian.Uint64(data[off:])
	off += 8
	for _, u := range []*record.UUID{&s.Origin, &s.Journal} {
		off += copy(u[:], data[off:])
	}
	ref.Sequence = binary.BigEndian.Uint64(data[off:])
	off += 8
	off += copy(ref.Creator.Node[:], data[off:])
	off += copy(ref.Creator.Incarnation[:], data[off:])
	ref.Kind = binary.BigEndian.Uint16(data[off:])
	copy(ref.SHA256[:], data[off+2:])
	if ref.Kind != TxnBindKind || !validNormalRef(ref) {
		return record.NormalRef{}, fmt.Errorf("public bind ref identity")
	}
	return ref, nil
}

// encodeRef writes the fixed normal3 NormalRef layout: stream 104, sequence 8,
// creator 32, kind 2 and hash 32, integers big-endian.
func encodeRef(ref record.NormalRef) []byte {
	s := ref.Stream
	data := make([]byte, 0, record.NormalRefSize)
	for _, u := range []record.UUID{s.Cluster, s.Volume, s.Generation, s.Configuration} {
		data = append(data, u[:]...)
	}
	data = binary.BigEndian.AppendUint64(data, s.Epoch)
	for _, u := range []record.UUID{s.Origin, s.Journal} {
		data = append(data, u[:]...)
	}
	data = binary.BigEndian.AppendUint64(data, ref.Sequence)
	data = append(data, ref.Creator.Node[:]...)
	data = append(data, ref.Creator.Incarnation[:]...)
	data = binary.BigEndian.AppendUint16(data, ref.Kind)
	return append(data, ref.SHA256[:]...)
}

func validNormalRef(ref record.NormalRef) bool {
	return validStream(ref.Stream) && ref.Sequence > 0 && ref.Creator.Node == ref.Stream.Origin && ref.Creator.Incarnation.Valid()
}

// txnSourceKind names the transaction kinds a bound binding's Sources carry.
// Terminal TxnResult/TxnComplete evidence lives in Graph.Txn instead.
func txnSourceKind(kind uint16) bool { return kind == TxnClaimKind || kind == TxnBindKind }

func dependencyVolume(b Binding, volume record.UUID) bool {
	if b.Cross == nil {
		return volume == b.Origin.Volume
	}
	return containsUUID(b.Cross.Participants, volume)
}

func containsUUID(list []record.UUID, value record.UUID) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// validateCross checks the participant vector, coordinator and affinity
// binding. Participants stay inside the binding's installed closure authority:
// the first engine admits no closure join (Transactions.md open choice 1).
func validateCross(b Binding) error {
	c := b.Cross
	if len(c.Participants) < 2 || len(c.Participants) > 64 {
		return fmt.Errorf("public cross participant count")
	}
	volumes := make([]record.UUID, 0, len(b.Authority.Volumes))
	for _, v := range b.Authority.Volumes {
		volumes = append(volumes, v.Volume)
	}
	for i, p := range c.Participants {
		if !p.Valid() || !containsUUID(volumes, p) || i > 0 && bytes.Compare(c.Participants[i-1][:], p[:]) >= 0 {
			return fmt.Errorf("public cross participants must be sorted unique closure members")
		}
	}
	if !containsUUID(c.Participants, b.Origin.Volume) || !containsUUID(c.Participants, c.Coordinator) {
		return fmt.Errorf("public cross participants omit anchor or coordinator")
	}
	if c.Closure != b.Authority.Closure || c.ManifestVersion == 0 || c.Manifest == (record.Hash{}) {
		return fmt.Errorf("public cross affinity binding")
	}
	bind, err := DecodeBindRef(c.Bind)
	if err != nil {
		return err
	}
	var claims, binds int
	for _, ref := range b.Sources {
		switch ref.Kind {
		case TxnClaimKind:
			claims++
		case TxnBindKind:
			binds++
			if ref != bind {
				return fmt.Errorf("public cross bind ref is not the bound source")
			}
		}
	}
	if claims != 1 || binds != 1 {
		return fmt.Errorf("public cross sources must name one TxnClaim and one TxnBind")
	}
	return nil
}
