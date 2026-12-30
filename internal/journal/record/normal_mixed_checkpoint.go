package record

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"hash/crc32"
)

// Mixed checkpoint object (r15 slice 5c; docs/spec/Transactions/10-one-order-mixed-chain.md
// item 5). HFSNOBJ 3.5, kind 2: a 3.0 reader refuses it as a version. Ordinary
// checkpoints stay 3.0. Digest D is SHA-256 of the exact payload.

// mixedCheckpointMinor is the HFSNOBJ minor of a 5c mixed-chain checkpoint.
const mixedCheckpointMinor uint16 = 5

// AuthoritySerial is the highest serial of one authority below a checkpoint.
type AuthoritySerial struct {
	Authority Hash
	Serial    uint64 `wire:"min=1"`
}

// MixedFloor is one TxnFloor a successor's first run would set up again.
type MixedFloor struct {
	Operation       UUID
	Previous, Floor uint64
}

// MixedSession is one session the checkpoint carries, with its floors.
type MixedSession struct {
	Principal Principal
	Anchor    UUID
	Nonce     UUID
	Operation UUID
	Creds     Credentials
	Floors    []MixedFloor `wire:"max=4096"`
	Closed    *UUID
}

// MixedAnswer is the terminal outcome of a transaction a client may still ask for.
type MixedAnswer struct {
	ID      TxnID
	Outcome TxnOutcome
}

// MixedIdentity is one ordinary write or transaction the answers table names.
// Below a trim a repeat is refused by this identity (K2).
type MixedIdentity struct {
	Operation UUID
	Origin    Launch
}

// MixedOpen is one transaction that is open at the checkpoint's place.
type MixedOpen struct {
	ID        TxnID
	Operation UUID
	Commit    bool
	Code      uint16 `wire:"max=17"`
}

// MixedEvidence is what a recovery that starts at the checkpoint needs of one answered
// transaction and cannot read below it any more: the exact frames of its first claim, of
// its result and, unless it ended before, of its COMPLETE and decision.
type MixedEvidence struct {
	Claim    []byte `wire:"min=1"`
	Result   []byte `wire:"min=1"`
	Complete []byte
	Decision []byte
}

// MixedAlive names the nodes that left a trace under one authority, admitted or not. It refutes a fence
// that a node came back from (origintxn.Equivalent.Fence).
type MixedAlive struct {
	Authority Hash
	Nodes     []UUID `wire:"max=4096,sort"`
}

// MixedImage is the digest of the encoded image of one volume that a recovery starts from.
type MixedImage struct {
	Volume UUID
	SHA256 Hash
}

// MixedStart lets a recovery start at the checkpoint and not at the first baseline (r15
// slice 5e). Evidence has one entry for each of Answers. Such a checkpoint has no open
// transaction, no answer of a retired request, and its Identities in the order of their
// operations and without those of declined writes, which may be asked for again. They are not in
// its frame: Operations names their table.
type MixedStart struct {
	Generation uint64
	Evidence   []MixedEvidence `wire:"max=4096"`
	Alive      []MixedAlive    `wire:"min=1,max=4096"`
	Images     []MixedImage    `wire:"min=1,max=64,sort"`
	Operations MixedOperations
}

// MixedInside is what a recovery needs of the authority that a start is inside of, to go on
// behind the start (r15 slice 6b). Baseline is the history that the authority began from, which
// each of its grants names. Opened has the frame of each session that it opened: a later floor
// names the session by it.
type MixedInside struct {
	Baseline Hash
	Opened   []MixedOpened `wire:"max=4096"`
}

// MixedOpened is the frame under which an authority opened the session with this operation.
type MixedOpened struct {
	Operation UUID
	Frame     NormalRef
}

// MixedChain is what a 5c checkpoint carries beside the image of today (K1, K2, S2).
// Version 2 has Start. Version 3 has Start and Inside: a recovery that starts there still reads
// the slots of the same authority behind the place.
type MixedChain struct {
	Version    uint16 `wire:"min=1"`
	Place      SelectedRef
	History    Hash
	Highest    []AuthoritySerial `wire:"max=4096"`
	Sessions   []MixedSession    `wire:"max=4096"`
	Affinity   []UUID            `wire:"max=64"`
	Answers    []MixedAnswer     `wire:"max=4096"`
	Identities []MixedIdentity   `wire:"max=4096"`
	Open       []MixedOpen       `wire:"max=4096"`
	Start      *MixedStart       `wire:"since=2"`
	Inside     *MixedInside      `wire:"since=3"`
}

// MixedClosureCheckpoint is a closure checkpoint of a mixed chain.
type MixedClosureCheckpoint struct {
	Manifest ClosureCheckpoint
	Mixed    MixedChain
}

// EncodeMixedClosureCheckpoint serializes a 5c checkpoint as HFSNOBJ 3.5 kind 2.
func EncodeMixedClosureCheckpoint(m MixedClosureCheckpoint) ([]byte, error) {
	b, err := mixedPayload(m)
	if err != nil {
		return nil, err
	}
	return mixedEnvelope(b)
}

// DecodeMixedClosureCheckpoint accepts exactly one 3.5 closure checkpoint.
func DecodeMixedClosureCheckpoint(data []byte) (MixedClosureCheckpoint, error) {
	var m MixedClosureCheckpoint
	body, err := mixedBody(data)
	if err != nil {
		return m, err
	}
	if err := unmarshal(body, &m, false); err != nil {
		return MixedClosureCheckpoint{}, err
	}
	if err := validateMixedCheckpoint(m); err != nil {
		return MixedClosureCheckpoint{}, err
	}
	if m.Mixed.Start != nil && len(m.Mixed.Identities) > 0 {
		return MixedClosureCheckpoint{}, failure("mixed checkpoint has operations in its frame beside their table")
	}
	return m, m.Mixed.tableOf()
}

// MixedClosureCheckpointDigest returns D of a 5c checkpoint.
func MixedClosureCheckpointDigest(m MixedClosureCheckpoint) (Hash, error) {
	b, err := mixedPayload(m)
	if err != nil {
		return Hash{}, err
	}
	return sha256.Sum256(b), nil
}

// MixedCheckpoint reports a 3.5 kind 2 object, without decoding it.
func MixedCheckpoint(data []byte) bool {
	return len(data) >= 14 && bytes.Equal(data[:8], []byte("HFSNOBJ\x00")) &&
		binary.BigEndian.Uint16(data[8:]) == NormalMajor && binary.BigEndian.Uint16(data[10:]) == mixedCheckpointMinor &&
		binary.BigEndian.Uint16(data[12:]) == ClosureCheckpointObject
}

func mixedPayload(m MixedClosureCheckpoint) ([]byte, error) {
	if err := validateMixedCheckpoint(m); err != nil {
		return nil, err
	}
	if m.Mixed.Start != nil { // the table is named and not written
		if err := m.Mixed.tableOf(); err != nil {
			return nil, err
		}
		m.Mixed.Identities = nil
	}
	return marshal(m)
}

func validateMixedCheckpoint(m MixedClosureCheckpoint) error {
	if err := validateClosureCheckpoint(m.Manifest); err != nil {
		return err
	}
	if m.Mixed.Version < 1 || m.Mixed.Version > 3 {
		return failure("mixed checkpoint version")
	}
	if s := m.Mixed.Start; (s != nil) != (m.Mixed.Version >= 2) || (m.Mixed.Inside != nil) != (m.Mixed.Version == 3) || s != nil && (len(m.Mixed.Open) > 0 || len(s.Evidence) != len(m.Mixed.Answers)) {
		return failure("mixed checkpoint start")
	}
	if m.Mixed.Place != m.Manifest.Cut {
		return failure("mixed checkpoint place is not K")
	}
	if !closureSorted(m.Mixed.Highest, func(s AuthoritySerial) any { return s.Authority }) {
		return failure("mixed checkpoint highest serials")
	}
	return nil
}

func mixedEnvelope(body []byte) ([]byte, error) {
	if len(body) > MaxFrame-28 {
		return nil, failure("normal frame size")
	}
	b := make([]byte, 24, 28+len(body))
	copy(b, "HFSNOBJ\x00")
	binary.BigEndian.PutUint16(b[8:], NormalMajor)
	binary.BigEndian.PutUint16(b[10:], mixedCheckpointMinor)
	binary.BigEndian.PutUint16(b[12:], ClosureCheckpointObject)
	binary.BigEndian.PutUint32(b[16:], uint32(28+len(body)))
	binary.BigEndian.PutUint32(b[20:], uint32(len(body)))
	b = append(b, body...)
	return binary.BigEndian.AppendUint32(b, crc32.Checksum(b, crc32.MakeTable(crc32.Castagnoli))), nil
}

func mixedBody(data []byte) ([]byte, error) {
	if len(data) < 24 {
		return nil, &Error{Torn, "normal incomplete envelope"}
	}
	if !bytes.Equal(data[:8], []byte("HFSNOBJ\x00")) {
		return nil, failure("normal magic")
	}
	if binary.BigEndian.Uint16(data[8:]) != NormalMajor || binary.BigEndian.Uint16(data[10:]) != mixedCheckpointMinor {
		return nil, &Error{Unsupported, "normal version"}
	}
	if binary.BigEndian.Uint16(data[12:]) != ClosureCheckpointObject {
		return nil, &Error{Unsupported, "normal object kind"}
	}
	if binary.BigEndian.Uint16(data[14:]) != 0 {
		return nil, failure("normal reserved bits")
	}
	n, size := uint64(binary.BigEndian.Uint32(data[16:])), uint64(binary.BigEndian.Uint32(data[20:]))
	if n < 28 || n > MaxFrame || n != size+28 {
		return nil, failure("normal bounded length")
	}
	if n > uint64(len(data)) {
		return nil, &Error{Torn, "normal incomplete bounded frame"}
	}
	if n != uint64(len(data)) {
		return nil, failure("normal trailing bytes")
	}
	if crc32.Checksum(data[:len(data)-4], crc32.MakeTable(crc32.Castagnoli)) != binary.BigEndian.Uint32(data[len(data)-4:]) {
		return nil, failure("normal CRC32C")
	}
	return data[24 : len(data)-4], nil
}
