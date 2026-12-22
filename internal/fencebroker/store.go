package fencebroker

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Store is the broker's durable store under /var/db/homelabfs-fence. Put is
// atomic and durable before it returns (temporary file, fsync, rename,
// directory fsync). The file-backed store is filestore.Store.
type Store interface {
	// Get returns the bytes of name or an error wrapping ErrNotFound.
	Get(name string) ([]byte, error)
	// Put atomically and durably replaces name.
	Put(name string, data []byte) error
	// List returns the sorted names that start with prefix.
	List(prefix string) ([]string, error)
}

var (
	// ErrNotFound: the store holds no such name.
	ErrNotFound = errors.New("fencebroker: not found")
	// ErrCrashed: the MemStore simulates a broker crash.
	ErrCrashed = errors.New("fencebroker: simulated crash")
)

// AllowlistPath is the root-owned allowlist file.
const AllowlistPath = "allowlist.bin"

func opDir(req record.Hash) string       { return "ops/" + hex.EncodeToString(req[:]) + "/" }
func requestPath(req record.Hash) string { return opDir(req) + "request.bin" }
func statePath(req record.Hash) string   { return opDir(req) + "state" }
func guardPath(vm record.UUID) string    { return "guard/" + hex.EncodeToString(vm[:]) }
func attestPath(ref record.Hash) string  { return "attest/" + hex.EncodeToString(ref[:]) + ".bin" }
func auditPath(seq uint64) string        { return fmt.Sprintf("audit/%020d.bin", seq) }
func isRequestPath(name string) bool {
	return strings.HasPrefix(name, "ops/") && strings.HasSuffix(name, "/request.bin")
}
func requestDigestOf(name string) (h record.Hash, ok bool) {
	s := strings.TrimSuffix(strings.TrimPrefix(name, "ops/"), "/request.bin")
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != len(h) {
		return h, false
	}
	copy(h[:], b)
	return h, true
}

const ordinalPath = "ordinal"

// MemStore is an in-memory Store for tests and simulators. CrashAfter makes
// it fail every Put after n more successful ones until Restart, which
// models a broker crash between two durable writes.
type MemStore struct {
	mu      sync.Mutex
	files   map[string][]byte
	puts    int
	crashIn int // successful Puts left before the crash; <0 disabled
	crashed bool
}

// NewMemStore returns an empty store.
func NewMemStore() *MemStore { return &MemStore{files: map[string][]byte{}, crashIn: -1} }

// Get implements Store.
func (m *MemStore) Get(name string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.files[name]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	return bytes.Clone(b), nil
}

// Put implements Store.
func (m *MemStore) Put(name string, data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.crashed || m.crashIn == 0 {
		m.crashed = true
		return fmt.Errorf("%w: put %s", ErrCrashed, name)
	}
	if m.crashIn > 0 {
		m.crashIn--
	}
	m.files[name] = bytes.Clone(data)
	m.puts++
	return nil
}

// List implements Store.
func (m *MemStore) List(prefix string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for k := range m.files {
		if strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out, nil
}

// Delete removes name (fault injection only).
func (m *MemStore) Delete(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.files, name)
}

// CrashAfter fails every Put after n more successful ones.
func (m *MemStore) CrashAfter(n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.crashIn = n
}

// Restart clears a simulated crash; the durable contents stay.
func (m *MemStore) Restart() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.crashed, m.crashIn = false, -1
}

// Puts returns the number of successful Puts.
func (m *MemStore) Puts() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.puts
}
