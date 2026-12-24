package fencebroker

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The external tombstone copy: a second place, outside the failure domain of
// the store, that holds the same allowlist and the same tombstones. A store
// put back to an earlier state agrees with itself; only the copy shows that a
// tombstone is gone.
//
// A tombstone goes to the store first, then to the copy, and only then is
// anything written or done that relies on it. The two must be equal whenever
// one is read. Any difference is a manual incident and is never repaired here,
// also not the one a kill between the two writes leaves.

const guardPrefix = "guard/"

// copied reads a store and refuses a tombstone that its copy contradicts.
type copied struct{ store, copy Reader }

// ReadWithCopy returns a Reader over store whose tombstones must equal those
// of copy. The two must hold the same allowlist: an empty directory, as an
// unmounted dataset leaves, is no copy.
func ReadWithCopy(store, copy Reader) (Reader, error) {
	c := copied{store, copy}
	return c, c.sameAllowlist()
}

// ErrCopyDiffers marks each error that says that the store and its tombstone copy are not equal. It
// adds nothing to the text.
const ErrCopyDiffers = constError("store and tombstone copy differ")

type copyDiffers struct{ error }

func (e copyDiffers) Unwrap() []error { return []error{e.error, ErrCopyDiffers} }

func (c copied) sameAllowlist() error {
	a, err := c.store.Get(AllowlistPath)
	if err != nil {
		return fmt.Errorf("%w: allowlist of the store: %v", ErrConfig, err)
	}
	b, err := c.copy.Get(AllowlistPath)
	if err != nil {
		return fmt.Errorf("%w: allowlist of the tombstone copy: %v", ErrConfig, err)
	}
	if !bytes.Equal(a, b) {
		return copyDiffers{fmt.Errorf("%w: the tombstone copy belongs to another allowlist", ErrConfig)}
	}
	return nil
}

// Get implements Reader.
func (c copied) Get(name string) ([]byte, error) {
	a, err := c.store.Get(name)
	if !strings.HasPrefix(name, guardPrefix) {
		return a, err
	}
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	b, copyErr := c.copy.Get(name)
	switch {
	case copyErr != nil && !errors.Is(copyErr, ErrNotFound):
		return nil, fmt.Errorf("tombstone copy: %w", copyErr)
	case err != nil && copyErr != nil:
		return nil, err // never fenced
	case err != nil:
		return nil, copyDiffers{fmt.Errorf("%w: %s is only in the tombstone copy", ErrIncident, name)}
	case copyErr != nil:
		return nil, copyDiffers{fmt.Errorf("%w: %s is missing in the tombstone copy", ErrIncident, name)}
	case !bytes.Equal(a, b):
		return nil, copyDiffers{fmt.Errorf("%w: %s differs from the tombstone copy", ErrIncident, name)}
	}
	return a, nil
}

// List implements Reader.
func (c copied) List(prefix string) ([]string, error) {
	names, err := c.store.List(prefix)
	if err != nil || !strings.HasPrefix(guardPrefix, prefix) && !strings.HasPrefix(prefix, guardPrefix) {
		return names, err
	}
	other, err := c.copy.List(prefix)
	if err != nil {
		return nil, fmt.Errorf("tombstone copy: %w", err)
	}
	guards := func(names []string) []string {
		return slices.DeleteFunc(slices.Clone(names), func(n string) bool { return !strings.HasPrefix(n, guardPrefix) })
	}
	if !slices.Equal(guards(names), guards(other)) {
		return nil, copyDiffers{fmt.Errorf("%w: the store and the tombstone copy name different VMs", ErrIncident)}
	}
	return names, nil
}

// copiedStore is the Store of a broker with an external copy.
type copiedStore struct {
	mu     sync.Mutex // a read never falls between the two writes of a Put
	reader copied
	store  Store
	copy   Store
}

// WithCopy returns store with copy as its external tombstone copy. Every
// answer about a tombstone needs both.
func WithCopy(store, copy Store) (Store, error) {
	c := copied{store, copy}
	if err := c.sameAllowlist(); err != nil {
		return nil, err
	}
	return &copiedStore{reader: c, store: store, copy: copy}, nil
}

// HasCopy says that every tombstone it returns was compared with an external copy.
func (c *copiedStore) HasCopy() bool { return true }

// InspectCopy is InspectCopy between the store and its copy.
func (c *copiedStore) InspectCopy(vm record.UUID) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return InspectCopy(c.store, c.copy, vm)
}

func (c *copiedStore) Get(name string) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reader.Get(name)
}

func (c *copiedStore) List(prefix string) ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reader.List(prefix)
}

// Put writes a tombstone to the store, then to the copy. It first proves that
// the two agree, so that a copy that is already gone changes nothing.
func (c *copiedStore) Put(name string, data []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !strings.HasPrefix(name, guardPrefix) {
		return c.store.Put(name, data)
	}
	if _, err := c.reader.Get(name); err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	if err := c.store.Put(name, data); err != nil {
		return err
	}
	if err := c.copy.Put(name, data); err != nil {
		return fmt.Errorf("tombstone copy: %w", err)
	}
	return nil
}

// ErrInterrupted: the store holds a tombstone one revision newer than the
// copy, and no record relies on it. A kill between the two writes leaves
// this. It always comes with ErrIncident; docs/lab/Fence-store.md says how to
// finish the write by hand.
const ErrInterrupted = constError("tombstone write interrupted before its copy")

// constError needs no package initialisation, which the default daemon would
// run although it uses nothing here.
type constError string

func (e constError) Error() string { return string(e) }

// CheckRecords cross-checks everything the store says about vm, as a stop
// request does before it relies on the records. Nil permits nothing: a launch
// needs PermitLaunch.
func CheckRecords(s Reader, vm record.UUID) error {
	v, err := checkVM(s, vm)
	if err == nil {
		_, err = readOrdinal(s, v.ops)
	}
	return err
}

// InspectCopy says how the copy of vm's tombstone relates to the store, for
// the report of an operator tool: nil when they are equal, ErrInterrupted, or
// another incident. It changes and permits nothing.
func InspectCopy(store, copy Reader, vm record.UUID) error {
	v, err := checkVM(store, vm)
	if err != nil {
		return err
	}
	c, raw, exists, err := readTombstone(copy, vm)
	switch {
	case err != nil:
		return fmt.Errorf("tombstone copy: %w", err)
	case exists == v.exists && bytes.Equal(raw, v.raw):
		return nil
	case !v.exists || c.Revision > v.guard.Revision:
		return fmt.Errorf("%w: VM %v: the store is older (revision %d) than the copy (%d)", ErrIncident, vm, v.guard.Revision, c.Revision)
	case c.Revision == v.guard.Revision:
		return fmt.Errorf("%w: VM %v: store and copy differ at revision %d", ErrIncident, vm, c.Revision)
	case c.Revision+1 == v.guard.Revision && c.precedes(v.guard) && !v.reliedOn(vm, c):
		return fmt.Errorf("%w: %w: VM %v: store at revision %d, copy at %d", ErrIncident, ErrInterrupted, vm, v.guard.Revision, c.Revision)
	}
	return fmt.Errorf("%w: VM %v: the copy is older (revision %d) than the store (%d)", ErrIncident, vm, c.Revision, v.guard.Revision)
}

// precedes reports whether next keeps every revocation of t.
func (t tombstone) precedes(next tombstone) bool {
	return len(t.Revoked) <= len(next.Revoked) && slices.Equal(t.Revoked, next.Revoked[:len(t.Revoked)])
}

// reliedOn reports whether a record was written after the newest revision of
// the tombstone and its copy were durable, where older is the revision before.
// A confirmed grant says so only if that revision is the grant: after a
// revocation, an earlier grant can still stand.
func (v vmRecords) reliedOn(vm record.UUID, older tombstone) bool {
	isGrant := len(older.Revoked) == len(v.guard.Revoked)
	return isGrant && v.guard.Recovery != nil && v.granted(vm, v.guard.Recovery.Launch) ||
		slices.ContainsFunc(v.ops, func(op stored) bool {
			return op.req.Target.VM == vm && op.state.GuardRevision >= v.guard.Revision
		})
}
