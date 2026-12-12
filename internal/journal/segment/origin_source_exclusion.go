package segment

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// MaxExclusionRevocations bounds the per-peer revocation confirmations of one
// exclusion attestation.
const MaxExclusionRevocations = 1024

// exclusionHeaderBytes is magic, major, minor, reserved and two lengths.
const exclusionHeaderBytes = 24

// exclusionFixedBody is cluster, old, successor, boot, two facts and a count.
const exclusionFixedBody = 16 + 32 + 32 + 16 + 1 + 1 + 2

var exclusionMagic = []byte("HFSNEXA\x00")

// LocalCacheProof is how fact 2 (local cache domains) was proven.
type LocalCacheProof uint8

const (
	// CacheBootChanged: the guest boot identity changed.
	CacheBootChanged LocalCacheProof = iota + 1
	// CacheUnmounted: a mount-table proof that every FUSE mount of the old
	// session was unmounted normally.
	CacheUnmounted
)

// ClientProof is how fact 3 (non-local client domains) was proven.
type ClientProof uint8

const (
	// ClientsNone: no non-local client domain is enrolled for this node.
	ClientsNone ClientProof = iota + 1
	// ClientsFrontendBarrier: positive exclusion through the frontend barrier.
	ClientsFrontendBarrier
	// ClientsNativeFence: the approved native fence policy.
	ClientsNativeFence
)

// ExclusionAttestation is the successor's control-root record of positive
// exclusion of an old lifetime (docs/spec/Takeover.md, R17 addendum,
// "Positive exclusion"). It is not a normal record and no NormalRef names it;
// its SHA-256 is the Exclusion field of LifetimeReport and LifetimeSeal. Fact
// 1 (the cluster.Start lock) is held by the successor Lifetime that writes it.
// Revocations are the sequencer peers that confirmed revocation on a
// recovery-only session, strictly sorted by node then incarnation.
type ExclusionAttestation struct {
	Cluster        record.UUID
	Old, Successor record.Launch
	Boot           record.UUID
	LocalCache     LocalCacheProof
	Clients        ClientProof
	Revocations    []record.Launch
}

// EncodeExclusionAttestation returns the canonical bytes, refusing any fact
// that is not positively proven. A deadline or silence has no encoding.
func EncodeExclusionAttestation(a ExclusionAttestation) ([]byte, error) {
	if err := a.validate(); err != nil {
		return nil, err
	}
	body := make([]byte, 0, exclusionFixedBody+32*len(a.Revocations))
	body = append(body, a.Cluster[:]...)
	body = appendLaunch(appendLaunch(body, a.Old), a.Successor)
	body = append(body, a.Boot[:]...)
	body = append(body, byte(a.LocalCache), byte(a.Clients))
	body = binary.BigEndian.AppendUint16(body, uint16(len(a.Revocations)))
	for _, peer := range a.Revocations {
		body = appendLaunch(body, peer)
	}
	b := make([]byte, exclusionHeaderBytes, exclusionHeaderBytes+len(body)+4)
	copy(b, exclusionMagic)
	binary.BigEndian.PutUint16(b[8:], 1)
	binary.BigEndian.PutUint32(b[16:], uint32(exclusionHeaderBytes+len(body)+4))
	binary.BigEndian.PutUint32(b[20:], uint32(len(body)))
	b = append(b, body...)
	return binary.BigEndian.AppendUint32(b, crc32.Checksum(b, crc32.MakeTable(crc32.Castagnoli))), nil
}

// DecodeExclusionAttestation accepts only exact canonical, valid bytes.
func DecodeExclusionAttestation(b []byte) (ExclusionAttestation, error) {
	var a ExclusionAttestation
	if len(b) < exclusionHeaderBytes+exclusionFixedBody+4 || !bytes.Equal(b[:8], exclusionMagic) {
		return a, exclusionError("header")
	}
	if binary.BigEndian.Uint16(b[8:]) != 1 || binary.BigEndian.Uint16(b[10:]) != 0 || binary.BigEndian.Uint32(b[12:]) != 0 {
		return a, exclusionError("version")
	}
	if uint64(binary.BigEndian.Uint32(b[16:])) != uint64(len(b)) || uint64(binary.BigEndian.Uint32(b[20:]))+exclusionHeaderBytes+4 != uint64(len(b)) {
		return a, exclusionError("length")
	}
	if crc32.Checksum(b[:len(b)-4], crc32.MakeTable(crc32.Castagnoli)) != binary.BigEndian.Uint32(b[len(b)-4:]) {
		return a, exclusionError("CRC32C")
	}
	body := b[exclusionHeaderBytes : len(b)-4]
	copy(a.Cluster[:], body)
	a.Old, a.Successor = readLaunch(body[16:]), readLaunch(body[48:])
	copy(a.Boot[:], body[80:])
	a.LocalCache, a.Clients = LocalCacheProof(body[96]), ClientProof(body[97])
	count := int(binary.BigEndian.Uint16(body[98:]))
	if len(body) != exclusionFixedBody+32*count {
		return ExclusionAttestation{}, exclusionError("revocation count")
	}
	for i := range count {
		a.Revocations = append(a.Revocations, readLaunch(body[exclusionFixedBody+32*i:]))
	}
	if err := a.validate(); err != nil {
		return ExclusionAttestation{}, err
	}
	return a, nil
}

// ExclusionAttestationHash is the SHA-256 of the exact canonical encoding.
func ExclusionAttestationHash(a ExclusionAttestation) (record.Hash, error) {
	b, err := EncodeExclusionAttestation(a)
	if err != nil {
		return record.Hash{}, err
	}
	return sha256.Sum256(b), nil
}

func (a ExclusionAttestation) validate() error {
	var zero record.UUID
	switch {
	case a.Cluster == zero:
		return exclusionError("zero cluster")
	case a.Old.Node == zero || a.Old.Incarnation == zero || a.Successor.Incarnation == zero:
		return exclusionError("zero launch")
	case a.Successor.Node != a.Old.Node || a.Successor == a.Old:
		return exclusionError("successor is not a new launch of the old node")
	case a.Boot == zero:
		return exclusionError("zero boot identity")
	case a.LocalCache < CacheBootChanged || a.LocalCache > CacheUnmounted:
		return exclusionError("local cache proof")
	case a.Clients < ClientsNone || a.Clients > ClientsNativeFence:
		return exclusionError("client domain proof")
	case len(a.Revocations) == 0 || len(a.Revocations) > MaxExclusionRevocations:
		return exclusionError("revocation count")
	}
	for i, peer := range a.Revocations {
		if peer.Node == zero || peer.Incarnation == zero || peer.Node == a.Old.Node {
			return exclusionError("revocation peer")
		}
		if i > 0 && !launchLess(a.Revocations[i-1], peer) {
			return exclusionError("revocation order")
		}
	}
	return nil
}

func launchLess(a, b record.Launch) bool {
	if c := bytes.Compare(a.Node[:], b.Node[:]); c != 0 {
		return c < 0
	}
	return bytes.Compare(a.Incarnation[:], b.Incarnation[:]) < 0
}

func appendLaunch(b []byte, l record.Launch) []byte {
	return append(append(b, l.Node[:]...), l.Incarnation[:]...)
}

func readLaunch(b []byte) record.Launch {
	var l record.Launch
	copy(l.Node[:], b)
	copy(l.Incarnation[:], b[16:])
	return l
}

var errExclusion = errors.New("exclusion attestation")

func exclusionError(detail string) error { return fmt.Errorf("%w: %s", errExclusion, detail) }
