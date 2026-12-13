package emergency

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"
)

// Errors returned by the emergency codecs. Callers match with errors.Is.
var (
	ErrTruncated    = errors.New("emergency: truncated input")
	ErrTrailing     = errors.New("emergency: trailing bytes")
	ErrLength       = errors.New("emergency: invalid object length")
	ErrMagic        = errors.New("emergency: bad object magic")
	ErrVersion      = errors.New("emergency: unsupported version")
	ErrUnknownKind  = errors.New("emergency: unknown object kind")
	ErrReserved     = errors.New("emergency: nonzero reserved field")
	ErrCRC          = errors.New("emergency: CRC32C mismatch")
	ErrKindMismatch = errors.New("emergency: object kind does not match reference")
	ErrRefMismatch  = errors.New("emergency: object bytes do not match reference")
	ErrUnsorted     = errors.New("emergency: set is not sorted")
	ErrDuplicate    = errors.New("emergency: duplicate set key")
	ErrCorrupt      = errors.New("emergency: unequal bytes at one set key")
	ErrZeroUUID     = errors.New("emergency: required UUID is zero")
	ErrBound        = errors.New("emergency: bound exceeded")
	ErrValue        = errors.New("emergency: invalid field value")
	ErrOverflow     = errors.New("emergency: integer overflow")
	ErrBudget       = errors.New("emergency: budget violation")
	ErrStopWrites   = errors.New("emergency: volume budget stop_at reached")
)

// Bounds from Emergency-format.md l.45-53 and Journal-format.md l.65-70.
const (
	MaxClosureVolumes = 64
	MaxClosures       = 64
	MaxArray          = 4096
	MaxFiles          = 4096
	MaxFileLength     = 1 << 30
	MaxGraphBytes     = 64 << 20
	MaxSubject        = 1024
	uuidLen           = 16
)

// UUID is 16 bytes in displayed byte order. A required UUID is nonzero.
type UUID [uuidLen]byte

// IsZero reports whether u is the all-zero UUID.
func (u UUID) IsZero() bool { return u == UUID{} }

func requireUUID(field string, u UUID) error {
	if u.IsZero() {
		return fmt.Errorf("%w: %s", ErrZeroUUID, field)
	}
	return nil
}

// Time is the shared `seconds:i64 || nanoseconds:u32` encoding.
type Time struct {
	Seconds     int64
	Nanoseconds uint32
}

// Validate enforces nanoseconds below one second.
func (t Time) Validate() error {
	if t.Nanoseconds >= 1_000_000_000 {
		return fmt.Errorf("%w: nanoseconds %d", ErrValue, t.Nanoseconds)
	}
	return nil
}

// Before reports whether t is strictly earlier than o.
func (t Time) Before(o Time) bool {
	return t.Seconds < o.Seconds || (t.Seconds == o.Seconds && t.Nanoseconds < o.Nanoseconds)
}

// Principal is the shared `realm:uuid || subject:blob` encoding.
type Principal struct {
	Realm   UUID
	Subject []byte
}

// Validate enforces a nonzero realm and a 1..1024-byte subject.
func (p Principal) Validate() error {
	if err := requireUUID("principal realm", p.Realm); err != nil {
		return err
	}
	if len(p.Subject) < 1 || len(p.Subject) > MaxSubject {
		return fmt.Errorf("%w: principal subject length %d", ErrBound, len(p.Subject))
	}
	return nil
}

// checkSet enforces that encoded set keys are strictly ascending. full holds
// the complete encoded elements; equal keys with unequal bytes are corruption.
func checkSet(keys, full [][]byte) error {
	for i := 1; i < len(keys); i++ {
		switch bytes.Compare(keys[i-1], keys[i]) {
		case 1:
			return fmt.Errorf("%w: element %d", ErrUnsorted, i)
		case 0:
			if !bytes.Equal(full[i-1], full[i]) {
				return fmt.Errorf("%w: element %d", ErrCorrupt, i)
			}
			return fmt.Errorf("%w: element %d", ErrDuplicate, i)
		}
	}
	return nil
}

// checkUUIDSet enforces a sorted, unique set of nonzero UUIDs.
func checkUUIDSet(field string, set []UUID, max int) error {
	if len(set) > max {
		return fmt.Errorf("%w: %s has %d entries", ErrBound, field, len(set))
	}
	keys := make([][]byte, len(set))
	for i := range set {
		if err := requireUUID(field, set[i]); err != nil {
			return err
		}
		keys[i] = set[i][:]
	}
	return checkSet(keys, keys)
}

// ClosureKey = closure:uuid || version:u64 || volumes:array<uuid>.
type ClosureKey struct {
	Closure UUID
	Version uint64
	Volumes []UUID
}

// Validate enforces a nonzero closure and 1..64 sorted unique volumes.
func (k ClosureKey) Validate() error {
	if err := requireUUID("closure", k.Closure); err != nil {
		return err
	}
	if len(k.Volumes) == 0 {
		return fmt.Errorf("%w: closure has no volumes", ErrBound)
	}
	return checkUUIDSet("closure volume", k.Volumes, MaxClosureVolumes)
}

func (k ClosureKey) encode() []byte {
	w := &writer{}
	w.closureKey(k)
	return w.b
}

// NodeLaunch = node:uuid || incarnation:uuid || launch:uuid, all required.
type NodeLaunch struct {
	Node        UUID
	Incarnation UUID
	Launch      UUID
}

// Validate enforces three nonzero identities.
func (n NodeLaunch) Validate() error {
	if err := requireUUID("launch node", n.Node); err != nil {
		return err
	}
	if err := requireUUID("launch incarnation", n.Incarnation); err != nil {
		return err
	}
	return requireUUID("launch", n.Launch)
}

// Scope = closures:array<ClosureKey> || unavailable:array<uuid>.
type Scope struct {
	Closures    []ClosureKey
	Unavailable []UUID
}

// Validate enforces sorted unique closures (one version per closure UUID),
// volumes owned by one closure, and unavailable volumes disjoint from them.
func (s Scope) Validate() error {
	if len(s.Closures) > MaxClosures {
		return fmt.Errorf("%w: scope has %d closures", ErrBound, len(s.Closures))
	}
	keys, full := make([][]byte, len(s.Closures)), make([][]byte, len(s.Closures))
	seen := make(map[UUID]bool)
	for i, k := range s.Closures {
		if err := k.Validate(); err != nil {
			return err
		}
		keys[i], full[i] = k.encode(), k.encode()
		if i > 0 && s.Closures[i-1].Closure == k.Closure {
			return fmt.Errorf("%w: closure %x has two versions", ErrDuplicate, k.Closure)
		}
		for _, v := range k.Volumes {
			if seen[v] {
				return fmt.Errorf("%w: volume %x in two closures", ErrDuplicate, v)
			}
			seen[v] = true
		}
	}
	if err := checkSet(keys, full); err != nil {
		return err
	}
	if err := checkUUIDSet("unavailable volume", s.Unavailable, MaxArray); err != nil {
		return err
	}
	for _, v := range s.Unavailable {
		if seen[v] {
			return fmt.Errorf("%w: volume %x both in a closure and unavailable", ErrDuplicate, v)
		}
	}
	return nil
}

// Volumes returns every volume of the scope's closures.
func (s Scope) Volumes() map[UUID]bool {
	out := make(map[UUID]bool)
	for _, k := range s.Closures {
		for _, v := range k.Volumes {
			out[v] = true
		}
	}
	return out
}

// File roles (Emergency-format.md l.359-361).
const (
	FileCatalog     uint8 = 1
	FilePayloadBase uint8 = 2
	FileSegment     uint8 = 3
	FileReplacement uint8 = 4
	FileSnapshot    uint8 = 5
	FileKeyEnvelope uint8 = 6
)

// File = role:u8 || home:uuid || id:uuid || length:u64 || sha256:bytes[32].
type File struct {
	Role   uint8
	Home   UUID
	ID     UUID
	Length uint64
	SHA256 [32]byte
}

// Validate enforces a known role, nonzero identities and the 1 GiB cap.
func (f File) Validate() error {
	if f.Role < FileCatalog || f.Role > FileKeyEnvelope {
		return fmt.Errorf("%w: file role %d", ErrValue, f.Role)
	}
	if err := requireUUID("file home", f.Home); err != nil {
		return err
	}
	if err := requireUUID("file id", f.ID); err != nil {
		return err
	}
	if f.Length > MaxFileLength {
		return fmt.Errorf("%w: file length %d", ErrBound, f.Length)
	}
	return nil
}

func (f File) encode() []byte {
	w := &writer{}
	w.file(f)
	return w.b
}

// CheckFileSet validates each file and enforces at most 4096 files sorted
// uniquely by (role, home, id).
func CheckFileSet(files []File) error {
	if len(files) > MaxFiles {
		return fmt.Errorf("%w: %d files", ErrBound, len(files))
	}
	keys, full := make([][]byte, len(files)), make([][]byte, len(files))
	for i, f := range files {
		if err := f.Validate(); err != nil {
			return err
		}
		full[i] = f.encode()
		keys[i] = full[i][:1+2*uuidLen]
	}
	return checkSet(keys, full)
}

func checkedAdd(a, b uint64) (uint64, error) {
	sum, carry := bits.Add64(a, b, 0)
	if carry != 0 {
		return 0, ErrOverflow
	}
	return sum, nil
}

// writer appends big-endian encodings.
type writer struct{ b []byte }

func (w *writer) u8(v uint8)            { w.b = append(w.b, v) }
func (w *writer) u16(v uint16)          { w.b = binary.BigEndian.AppendUint16(w.b, v) }
func (w *writer) u32(v uint32)          { w.b = binary.BigEndian.AppendUint32(w.b, v) }
func (w *writer) u64(v uint64)          { w.b = binary.BigEndian.AppendUint64(w.b, v) }
func (w *writer) raw(v []byte)          { w.b = append(w.b, v...) }
func (w *writer) uuid(v UUID)           { w.raw(v[:]) }
func (w *writer) time(t Time)           { w.u64(uint64(t.Seconds)); w.u32(t.Nanoseconds) }
func (w *writer) objectRef(r ObjectRef) { w.raw(r.Encode()) }

func (w *writer) principal(p Principal) {
	w.uuid(p.Realm)
	w.u32(uint32(len(p.Subject)))
	w.raw(p.Subject)
}

func (w *writer) uuids(set []UUID) {
	w.u32(uint32(len(set)))
	for _, u := range set {
		w.uuid(u)
	}
}

func (w *writer) closureKey(k ClosureKey) {
	w.uuid(k.Closure)
	w.u64(k.Version)
	w.uuids(k.Volumes)
}

func (w *writer) nodeLaunch(n NodeLaunch) {
	w.uuid(n.Node)
	w.uuid(n.Incarnation)
	w.uuid(n.Launch)
}

func (w *writer) scope(s Scope) {
	w.u32(uint32(len(s.Closures)))
	for _, k := range s.Closures {
		w.closureKey(k)
	}
	w.uuids(s.Unavailable)
}

func (w *writer) file(f File) {
	w.u8(f.Role)
	w.uuid(f.Home)
	w.uuid(f.ID)
	w.u64(f.Length)
	w.raw(f.SHA256[:])
}

func (w *writer) files(files []File) {
	w.u32(uint32(len(files)))
	for _, f := range files {
		w.file(f)
	}
}

// reader consumes big-endian encodings. The first error sticks; later reads
// return zero values. Counts are checked against caps and the remaining
// input before any allocation.
type reader struct {
	b   []byte
	off int
	err error
}

func (r *reader) take(n int) []byte {
	if r.err != nil {
		return nil
	}
	if n < 0 || len(r.b)-r.off < n {
		r.err = ErrTruncated
		return nil
	}
	out := r.b[r.off : r.off+n]
	r.off += n
	return out
}

func (r *reader) u8() uint8 {
	if b := r.take(1); b != nil {
		return b[0]
	}
	return 0
}

func (r *reader) u16() uint16 {
	if b := r.take(2); b != nil {
		return binary.BigEndian.Uint16(b)
	}
	return 0
}

func (r *reader) u32() uint32 {
	if b := r.take(4); b != nil {
		return binary.BigEndian.Uint32(b)
	}
	return 0
}

func (r *reader) u64() uint64 {
	if b := r.take(8); b != nil {
		return binary.BigEndian.Uint64(b)
	}
	return 0
}

func (r *reader) uuid() UUID {
	var u UUID
	copy(u[:], r.take(uuidLen))
	return u
}

func (r *reader) hash() [32]byte {
	var h [32]byte
	copy(h[:], r.take(32))
	return h
}

func (r *reader) time() Time {
	return Time{Seconds: int64(r.u64()), Nanoseconds: r.u32()}
}

// count reads an array count, refusing more than max elements or more
// elements of at least minSize bytes than the remaining input holds.
func (r *reader) count(max, minSize int) int {
	n := r.u32()
	if r.err != nil {
		return 0
	}
	if uint64(n) > uint64(max) {
		r.err = fmt.Errorf("%w: count %d over %d", ErrBound, n, max)
		return 0
	}
	if uint64(n)*uint64(minSize) > uint64(len(r.b)-r.off) {
		r.err = ErrTruncated
		return 0
	}
	return int(n)
}

func (r *reader) principal() Principal {
	p := Principal{Realm: r.uuid()}
	n := r.u32()
	if r.err == nil && (n < 1 || n > MaxSubject) {
		r.err = fmt.Errorf("%w: principal subject length %d", ErrBound, n)
	}
	if b := r.take(int(n)); b != nil {
		p.Subject = append([]byte(nil), b...)
	}
	return p
}

func (r *reader) uuids(max int) []UUID {
	n := r.count(max, uuidLen)
	if n == 0 {
		return nil
	}
	out := make([]UUID, n)
	for i := range out {
		out[i] = r.uuid()
	}
	return out
}

func (r *reader) objectRef() ObjectRef {
	return ObjectRef{Kind: Kind(r.u16()), Length: r.u32(), SHA256: r.hash()}
}

func (r *reader) closureKey() ClosureKey {
	return ClosureKey{Closure: r.uuid(), Version: r.u64(), Volumes: r.uuids(MaxClosureVolumes)}
}

func (r *reader) nodeLaunch() NodeLaunch {
	return NodeLaunch{Node: r.uuid(), Incarnation: r.uuid(), Launch: r.uuid()}
}

func (r *reader) scope() Scope {
	var s Scope
	if n := r.count(MaxClosures, uuidLen+8+4); n > 0 {
		s.Closures = make([]ClosureKey, n)
		for i := range s.Closures {
			s.Closures[i] = r.closureKey()
		}
	}
	s.Unavailable = r.uuids(MaxArray)
	return s
}

func (r *reader) file() File {
	return File{Role: r.u8(), Home: r.uuid(), ID: r.uuid(), Length: r.u64(), SHA256: r.hash()}
}

func (r *reader) files() []File {
	n := r.count(MaxFiles, 1+2*uuidLen+8+32)
	if n == 0 {
		return nil
	}
	out := make([]File, n)
	for i := range out {
		out[i] = r.file()
	}
	return out
}

// finish reports the sticky error or unconsumed input.
func (r *reader) finish() error {
	if r.err != nil {
		return r.err
	}
	if r.off != len(r.b) {
		return fmt.Errorf("%w: %d bytes", ErrTrailing, len(r.b)-r.off)
	}
	return nil
}
