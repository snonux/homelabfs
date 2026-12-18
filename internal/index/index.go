// Package index is the narrow interface between the storage core and its
// on-disk key/value index (docs/design/Storage-core.md, option C, D1). Only
// this package knows bbolt. A second, in-memory implementation (Model) runs
// where bbolt cannot: on vfs.Simulator and in tests that must lose or roll
// back a commit.
//
// Every stored value ends with a CRC32C over its bucket's key and value
// (design 4.1). A read verifies it and returns ErrCorrupt on a mismatch, so a
// damaged record is refused, never returned. Values handed out are copies:
// they stay valid after the transaction ends.
//
// An index has a Layout: V1 (HFSIDX 1.0, buckets meta and sum) is the S3
// index; V2 (HFSIDX 2.0) adds the catalog buckets of design 4.1. Since
// storage step S4b every store writes V2; a 1.0 file is removed unread at
// start (the index is a derived cache) and a V2 reader refuses one.
package index

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"

	"git.buetow.org/homelabfs/internal/workstats"
)

// Errors. ErrCorrupt and ErrVersion are refusals: nothing is changed.
var (
	ErrCorrupt = errors.New("index: corrupt record")
	ErrVersion = errors.New("index: unsupported index format")
	ErrBucket  = errors.New("index: unknown bucket")
	ErrClosed  = errors.New("index: closed")
	// ErrInvalid refuses a value an encoder could not decode again.
	ErrInvalid = errors.New("index: invalid record to encode")
)

// Buckets of the S3 index. Meta holds the format marker; Sum holds one record
// per 64 blocks of a payload (design 4.1).
const (
	Meta = "meta"
	Sum  = "sum"
)

// Buckets lists every bucket of layout V1.
var Buckets = []string{Meta, Sum}

// Format marker of layout V1: key "format" in Meta, magic HFSIDX, major 1,
// minor 0.
const (
	Magic = "HFSIDX"
	Major = 1
	Minor = 0
)

// Layout is one index format version: its marker and its buckets. A reader
// of one layout refuses a file of another (ErrVersion), unread.
type Layout struct {
	Major, Minor uint16
	Buckets      []string
}

// V1 is HFSIDX 1.0, the S3 index (meta, sum).
var V1 = &Layout{Major: Major, Minor: Minor, Buckets: Buckets}

// V2 is HFSIDX 2.0 (storage step S4b, decision P6): the V1 buckets plus the
// catalog, ledger and derived buckets of design 4.1 and the orphan set.
var V2 = &Layout{Major: 2, Minor: 0, Buckets: []string{Meta, Sum, Objects, Entries, Tombs, Pins, PinsByObject, Retired, Receipts, OperationIDs, Orphans}}

func layoutOr(l *Layout) *Layout {
	if l == nil {
		return V1
	}
	return l
}

// FormatKey is the key of the format marker in Meta.
var FormatKey = []byte("format")

// Reader is a short read transaction. Implementations must not be used after
// the function passed to View or Update returns.
type Reader interface {
	// Get returns a copy of the value, false if the key is absent, or
	// ErrCorrupt if the record fails its CRC.
	Get(bucket string, key []byte) ([]byte, bool, error)
	// Scan visits, in key order, at most limit records whose key has the
	// prefix and is at or after from. A record that fails its CRC stops the
	// scan with ErrCorrupt.
	Scan(bucket string, prefix, from []byte, limit int, fn func(key, value []byte) error) error
}

// Writer is a write transaction. Its changes become visible atomically when
// the function passed to Update returns nil; an error discards all of them.
type Writer interface {
	Reader
	Put(bucket string, key, value []byte) error
	Delete(bucket string, key []byte) error
}

// Index is one open index. View and Update may be called from several
// goroutines; Update calls are serialized.
type Index interface {
	View(func(Reader) error) error
	Update(func(Writer) error) error
	Close() error
}

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// seal appends CRC32C(bucket, key length, key, value) to value.
func seal(bucket string, key, value []byte) []byte {
	out := make([]byte, len(value), len(value)+4)
	copy(out, value)
	return binary.BigEndian.AppendUint32(out, checksum(bucket, key, value))
}

// unseal verifies and strips the CRC. The result is a copy.
func unseal(bucket string, key, raw []byte) ([]byte, error) {
	if len(raw) < 4 {
		return nil, fmt.Errorf("%w: %s record of %d bytes", ErrCorrupt, bucket, len(raw))
	}
	value := raw[:len(raw)-4]
	if binary.BigEndian.Uint32(raw[len(raw)-4:]) != checksum(bucket, key, value) {
		return nil, fmt.Errorf("%w: %s record CRC", ErrCorrupt, bucket)
	}
	return bytes.Clone(value), nil
}

func checksum(bucket string, key, value []byte) uint32 {
	h := crc32.New(castagnoli)
	_, _ = h.Write([]byte(bucket))
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], uint32(len(key)))
	_, _ = h.Write(n[:])
	_, _ = h.Write(key)
	_, _ = h.Write(value)
	return h.Sum32()
}

func (l *Layout) knownBucket(name string) error {
	for _, b := range l.Buckets {
		if b == name {
			return nil
		}
	}
	return fmt.Errorf("%w: %q", ErrBucket, name)
}

// formatValue is the marker value: magic, major, minor.
func (l *Layout) formatValue() []byte {
	v := []byte(Magic)
	v = binary.BigEndian.AppendUint16(v, l.Major)
	return binary.BigEndian.AppendUint16(v, l.Minor)
}

// checkFormat refuses any marker but this layout's.
func (l *Layout) checkFormat(v []byte) error {
	if !bytes.Equal(v, l.formatValue()) {
		return fmt.Errorf("%w: marker %x", ErrVersion, v)
	}
	return nil
}

// initFormat writes the marker into an empty index or checks an existing one.
func (l *Layout) initFormat(w Writer) error {
	v, ok, err := w.Get(Meta, FormatKey)
	if err != nil {
		return err
	}
	if ok {
		return l.checkFormat(v)
	}
	return w.Put(Meta, FormatKey, l.formatValue())
}

// counted reports index records read or written to workstats.
func counted(n int) { workstats.IndexRecords(n) }
