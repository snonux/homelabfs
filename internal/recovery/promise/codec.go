package promise

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"strconv"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Lineage is one volume of one (Cluster, RecoveryGeneration) lineage: the
// unit of one floor and one store directory.
type Lineage struct {
	Cluster, Generation, Volume record.UUID
}

// Counter is an etcd-derived counter floor (P1c): the counters of one grant.
type Counter struct {
	Lineage
	Configuration                              record.UUID
	Epoch, Term, GrantRevision, PolicyRevision uint64
}

// Directory is the store's directory in a node's control directory.
const Directory = "promise-v1"

// CounterSuffix ends the name of a counter floor, which a node takes from etcd by itself. Every other entry is a word that it gave.
const CounterSuffix = ".hfsc"

const (
	headerBytes      = 24
	lineageBytes     = 48
	counterBodyBytes = 112
	maxEntryBytes    = 1 << 20
	storeRoot        = Directory
	promiseMagic     = "HFSNPRM\x00"
	counterMagic     = "HFSNPRC\x00"
)

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

var errCodec = errors.New("promise store entry")

func codecError(detail string) error { return fmt.Errorf("%w: %s", errCodec, detail) }

func (l Lineage) valid() bool {
	return l.Cluster.Valid() && l.Generation.Valid() && l.Volume.Valid()
}

func (l Lineage) append(b []byte) []byte {
	return append(append(append(b, l.Cluster[:]...), l.Generation[:]...), l.Volume[:]...)
}

func readLineage(b []byte) Lineage {
	var l Lineage
	copy(l.Cluster[:], b)
	copy(l.Generation[:], b[16:])
	copy(l.Volume[:], b[32:])
	return l
}

// envelope frames a body with the HFSNPRM/HFSNPRC header and CRC32C trailer.
func envelope(magic string, body []byte) []byte {
	b := make([]byte, headerBytes, headerBytes+len(body)+4)
	copy(b, magic)
	binary.BigEndian.PutUint16(b[8:], 1)
	binary.BigEndian.PutUint32(b[16:], uint32(headerBytes+len(body)+4))
	binary.BigEndian.PutUint32(b[20:], uint32(len(body)))
	b = append(b, body...)
	return binary.BigEndian.AppendUint32(b, crc32.Checksum(b, castagnoli))
}

// open checks the header, lengths and CRC32C and returns the body.
func open(magic string, b []byte) ([]byte, error) {
	if len(b) < headerBytes+lineageBytes+4 || len(b) > maxEntryBytes || !bytes.Equal(b[:8], []byte(magic)) {
		return nil, codecError("header")
	}
	if binary.BigEndian.Uint16(b[8:]) != 1 || binary.BigEndian.Uint16(b[10:]) != 0 || binary.BigEndian.Uint32(b[12:]) != 0 {
		return nil, codecError("version")
	}
	if uint64(binary.BigEndian.Uint32(b[16:])) != uint64(len(b)) || uint64(binary.BigEndian.Uint32(b[20:]))+headerBytes+4 != uint64(len(b)) {
		return nil, codecError("length")
	}
	if crc32.Checksum(b[:len(b)-4], castagnoli) != binary.BigEndian.Uint32(b[len(b)-4:]) {
		return nil, codecError("CRC32C")
	}
	body := b[headerBytes : len(b)-4]
	if !readLineage(body).valid() {
		return nil, codecError("zero lineage")
	}
	return body, nil
}

// validPromise is the store's admission check beyond the canonical codec.
func validPromise(p record.TransitionPromise) bool {
	return p.Transition.Valid() && p.PredecessorAuthority != (record.Hash{}) && p.Epoch > 0 && p.Term > 0 && p.RegistryRevision > 0
}

func encodePromiseFile(l Lineage, p record.TransitionPromise) ([]byte, error) {
	if !l.valid() || !validPromise(p) {
		return nil, codecError("invalid promise")
	}
	body, err := record.EncodeTransitionPromise(p)
	if err != nil {
		return nil, err
	}
	return envelope(promiseMagic, append(l.append(make([]byte, 0, lineageBytes+len(body))), body...)), nil
}

// decodePromiseFile returns the lineage, the promise and its exact body bytes.
func decodePromiseFile(b []byte) (Lineage, record.TransitionPromise, []byte, error) {
	body, err := open(promiseMagic, b)
	if err != nil {
		return Lineage{}, record.TransitionPromise{}, nil, err
	}
	p, err := record.DecodeTransitionPromise(body[lineageBytes:])
	if err != nil {
		return Lineage{}, record.TransitionPromise{}, nil, err
	}
	if !validPromise(p) {
		return Lineage{}, record.TransitionPromise{}, nil, codecError("invalid promise")
	}
	return readLineage(body), p, bytes.Clone(body[lineageBytes:]), nil
}

func (c Counter) valid() bool {
	return c.Lineage.valid() && c.Configuration.Valid() && c.Epoch > 0 && c.Term > 0 && c.GrantRevision > 0
}

func encodeCounterFile(c Counter) ([]byte, error) {
	if !c.valid() {
		return nil, codecError("invalid counter")
	}
	body := c.append(make([]byte, 0, counterBodyBytes))
	body = append(body, c.Configuration[:]...)
	for _, v := range []uint64{c.Epoch, c.Term, c.GrantRevision, c.PolicyRevision} {
		body = binary.BigEndian.AppendUint64(body, v)
	}
	body = append(body, make([]byte, 16)...)
	return envelope(counterMagic, body), nil
}

// matchCounter decodes a counter file, which must be that of its name.
func matchCounter(raw []byte, l Lineage, e, t uint64) (Counter, error) {
	c, err := decodeCounterFile(raw)
	if err != nil || c.Lineage != l || c.Epoch != e || c.Term != t {
		return c, codecError("counter file does not match its name")
	}
	return c, nil
}

// matchPromise decodes a promise file, which must be that of its name.
func matchPromise(raw []byte, l Lineage, e, t uint64) (record.TransitionPromise, []byte, error) {
	got, p, body, err := decodePromiseFile(raw)
	if err != nil || got != l || p.Epoch != e || p.Term != t {
		return p, nil, codecError("promise file does not match its name")
	}
	return p, body, nil
}

func decodeCounterFile(b []byte) (Counter, error) {
	body, err := open(counterMagic, b)
	if err != nil {
		return Counter{}, err
	}
	if len(body) != counterBodyBytes || !bytes.Equal(body[96:], make([]byte, 16)) {
		return Counter{}, codecError("counter body")
	}
	c := Counter{Lineage: readLineage(body)}
	copy(c.Configuration[:], body[48:])
	c.Epoch, c.Term = binary.BigEndian.Uint64(body[64:]), binary.BigEndian.Uint64(body[72:])
	c.GrantRevision, c.PolicyRevision = binary.BigEndian.Uint64(body[80:]), binary.BigEndian.Uint64(body[88:])
	if !c.valid() {
		return Counter{}, codecError("invalid counter")
	}
	return c, nil
}

type entryKind uint8

const (
	promiseEntry entryKind = iota + 1
	counterEntry
)

const tmpSuffix = ".tmp"

func promiseName(e, t uint64) string { return fmt.Sprintf("p%020d-%020d.hfsp", e, t) }
func counterName(e, t uint64) string { return fmt.Sprintf("c%020d-%020d"+CounterSuffix, e, t) }

// parseName accepts only the exact spelling promiseName/counterName produce.
func parseName(name string) (entryKind, uint64, uint64, bool) {
	if len(name) != 47 || name[21] != '-' {
		return 0, 0, 0, false
	}
	e, err1 := strconv.ParseUint(name[1:21], 10, 64)
	t, err2 := strconv.ParseUint(name[22:42], 10, 64)
	if err1 != nil || err2 != nil {
		return 0, 0, 0, false
	}
	switch name {
	case promiseName(e, t):
		return promiseEntry, e, t, true
	case counterName(e, t):
		return counterEntry, e, t, true
	}
	return 0, 0, 0, false
}

func lineageDir(l Lineage) string {
	return storeRoot + "/" + l.Cluster.String() + "/" + l.Generation.String() + "/" + l.Volume.String()
}

// CheckFile verifies raw, the file name of a store relative to its control directory, as a
// load does. It is for a reader that has to know that nothing in it is hidden by damage. A
// temporary file passes: it was never acknowledged.
func CheckFile(name string, raw []byte) error {
	_, err := DecodeFile(name, raw)
	return err
}

// Entry is one file of a store: a promise, the epoch of a counter, a retirement, or none of them for a temporary file.
type Entry struct {
	Lineage
	Promise *record.TransitionPromise
	Epoch   uint64 // of the promise or the counter
	Retired *Retirement
}

// DecodeFile is CheckFile, and says what the file has.
func DecodeFile(name string, raw []byte) (Entry, error) {
	var e Entry
	parts := strings.Split(name, "/")
	if len(parts) != 5 || parts[0] != storeRoot {
		return e, codecError("a file outside of a volume's directory")
	}
	for i, id := range []*record.UUID{&e.Cluster, &e.Generation, &e.Volume} {
		got, err := fsapi.ParseUUID(parts[i+1])
		if err != nil {
			return e, err
		}
		*id = got
	}
	base := parts[4]
	if isTemporary(vfs.Entry{Name: base}) {
		return e, nil
	}
	if base == retiredName {
		r, err := decodeRetirementFile(raw)
		if err == nil && r.Lineage != e.Lineage {
			err = codecError("retirement does not match its directory")
		}
		e.Retired = &r
		return e, err
	}
	kind, epoch, t, ok := parseName(base)
	e.Epoch = epoch
	switch {
	case !ok:
		return e, codecError("unexpected entry")
	case kind == counterEntry:
		_, err := matchCounter(raw, e.Lineage, epoch, t)
		return e, err
	}
	p, _, err := matchPromise(raw, e.Lineage, epoch, t)
	e.Promise = &p
	return e, err
}
