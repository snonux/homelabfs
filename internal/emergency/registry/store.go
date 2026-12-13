package registry

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"sync"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// Pointer names: CURRENT in the host store names the current Control,
// FRONTIER in the audit store names the newest RegistryFrontier.
const (
	CurrentName  = "CURRENT"
	FrontierName = "FRONTIER"
)

// Store holds immutable objects named by their ObjectRef and replaceable
// 50-byte pointers. CreateObject is an exclusive create that is durable
// (file and parent synced) when it returns; creating an object whose exact
// bytes already exist succeeds. ReplacePointer is atomic and durable when it
// returns. Reads return ErrNotFound for a missing name.
type Store interface {
	CreateObject(ctx context.Context, ref em.ObjectRef, b []byte) error
	ReadObject(ctx context.Context, ref em.ObjectRef) ([]byte, error)
	ReadPointer(ctx context.Context, name string) ([]byte, error)
	ReplacePointer(ctx context.Context, name string, b []byte) error
}

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// ObjectRefOf validates the HFS2OBJ envelope of b (minor 0 or 1) and returns
// the reference to its exact bytes. Approvals are 2.0 objects in either
// registry minor, so the minor is read from the envelope.
func ObjectRefOf(b []byte) (em.ObjectRef, error) {
	if len(b) < em.ObjectOverhead || len(b) > em.ObjectMaxLength {
		return em.ObjectRef{}, fmt.Errorf("%w: object of %d bytes", ErrCorrupt, len(b))
	}
	if binary.BigEndian.Uint16(b[10:]) == em.Minor20 {
		return em.RefOf(b)
	}
	kind := em.Kind(binary.BigEndian.Uint16(b[12:]))
	switch {
	case string(b[:8]) != em.ObjectMagic, binary.BigEndian.Uint16(b[8:]) != em.ObjectMajor,
		binary.BigEndian.Uint16(b[10:]) != em.Minor21, !kind.Known(), binary.BigEndian.Uint16(b[14:]) != 0,
		uint64(binary.BigEndian.Uint32(b[16:])) != uint64(len(b)-em.ObjectOverhead),
		crc32.Checksum(b[:len(b)-4], castagnoli) != binary.BigEndian.Uint32(b[len(b)-4:]):
		return em.ObjectRef{}, fmt.Errorf("%w: invalid object envelope", ErrCorrupt)
	}
	return em.ObjectRef{Kind: kind, Length: uint32(len(b)), SHA256: sha256.Sum256(b)}, nil
}

// matches reports whether b is exactly the object ref names.
func matches(ref em.ObjectRef, b []byte) bool {
	return uint64(len(b)) == uint64(ref.Length) && sha256.Sum256(b) == ref.SHA256
}

// MemStore is the in-memory backend. Its fault hooks (SetPointer,
// DeletePointer, FailPointerAfter) model restores and failed writes in
// simulations only.
type MemStore struct {
	mu       sync.Mutex
	objects  map[em.ObjectRef][]byte
	pointers map[string][]byte
	failName string
	failLeft int
}

// NewMemStore returns an empty store.
func NewMemStore() *MemStore {
	return &MemStore{objects: map[em.ObjectRef][]byte{}, pointers: map[string][]byte{}}
}

// CreateObject implements Store.
func (s *MemStore) CreateObject(_ context.Context, ref em.ObjectRef, b []byte) error {
	if !matches(ref, b) {
		return fmt.Errorf("%w: bytes do not match ref", ErrCorrupt)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.objects[ref]; !ok {
		s.objects[ref] = append([]byte(nil), b...)
	}
	return nil
}

// ReadObject implements Store.
func (s *MemStore) ReadObject(_ context.Context, ref em.ObjectRef) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.objects[ref]
	if !ok {
		return nil, ErrNotFound
	}
	return append([]byte(nil), b...), nil
}

// ReadPointer implements Store.
func (s *MemStore) ReadPointer(_ context.Context, name string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.pointers[name]
	if !ok {
		return nil, ErrNotFound
	}
	return append([]byte(nil), b...), nil
}

// ReplacePointer implements Store.
func (s *MemStore) ReplacePointer(_ context.Context, name string, b []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if name == s.failName {
		if s.failLeft == 0 {
			return fmt.Errorf("registry: injected failure replacing %s", name)
		}
		s.failLeft--
	}
	s.pointers[name] = append([]byte(nil), b...)
	return nil
}

// SetPointer overwrites a pointer, as restoring an old copy would.
func (s *MemStore) SetPointer(name string, b []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pointers[name] = append([]byte(nil), b...)
}

// DeletePointer removes a pointer, as losing the file would.
func (s *MemStore) DeletePointer(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.pointers, name)
}

// FailPointerAfter makes replacing name fail after n more successes; an
// empty name clears the fault.
func (s *MemStore) FailPointerAfter(name string, n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failName, s.failLeft = name, n
}

// Len returns the number of stored objects and pointers.
func (s *MemStore) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.objects) + len(s.pointers)
}
