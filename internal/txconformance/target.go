// Package txconformance is the SN25 multi-mount transaction and alias
// conformance suite (local half). It drives a Target through
// fsapi.TransactionService plus ordinary alias operations and checks every
// reply and every visible namespace snapshot against an external
// anchored-ID/result oracle that computes the expected state independently.
//
// Today the suite runs against the in-process Fake (and planted defective
// fakes that it must refute). Native FUSE multi-mount and FreeBSD VM targets are
// the W8 gate: multi-mount process identity is not implemented
// (docs/spec/FUSE-adapter.md:24-30). CrossMountPOSIX separately checks that
// ordinary cross-mount rename/link reports EXDEV between two given mounts;
// today it runs on a plain local baseline only, and the Linux FUSE matrix run
// is W8 (task u15).
package txconformance

import (
	"git.buetow.org/homelabfs/internal/fsapi"
)

// VolumePath names one entry by its namespace volume and slash-joined
// component path relative to that volume's root. The root has no VolumePath.
type VolumePath struct {
	Volume fsapi.UUID
	Path   string
}

// ObjectState is the visible logical state of one object. Hash is SHA-256 of a
// regular file's bytes. Nlink is compared for regular files and symlinks only;
// directory link accounting is platform specific and is not part of the oracle.
type ObjectState struct {
	Kind     fsapi.Kind
	UID, GID uint32
	Mode     uint16
	Nlink    uint64
	Hash     [32]byte
	Symlink  string
}

// State is one visible snapshot: every reachable entry in every namespace
// volume, and every live object, including unlinked objects pinned by handles.
// Generation is the published visibility generation; it never decreases.
type State struct {
	Entries    map[VolumePath]fsapi.ObjectID
	Objects    map[fsapi.ObjectID]ObjectState
	Generation uint64
}

// Handle is a target-owned open file or mapping reference.
type Handle uint64

// AliasOps performs ordinary (non-transaction) operations through the mount
// that serves VolumePath.Volume. Each volume is one independent mount with its
// own kernel caches; a mapping reads through its mount's page cache.
type AliasOps interface {
	Read(VolumePath, fsapi.Cred) ([]byte, error)
	Write(VolumePath, []byte, fsapi.Cred) error
	Chmod(VolumePath, uint16, fsapi.Cred) error
	Unlink(VolumePath, fsapi.Cred) error
	Lock(path VolumePath, owner uint64) error
	Unlock(path VolumePath, owner uint64) error
	Open(VolumePath, fsapi.Cred) (Handle, error)
	Map(VolumePath, fsapi.Cred) (Handle, error)
	ReadHandle(Handle) ([]byte, error)
	Close(Handle) error
}

// Target is one system under test. Snapshot returns the visible committed
// namespace; it may fail while the target is down. Aliases may return nil when
// the target supports transactions only.
type Target interface {
	fsapi.TransactionService
	Snapshot() (State, error)
	Aliases() AliasOps
}

// Faults is the optional fault-injection capability.
//
// HoldApply keeps every later admitted request PENDING (stage Preparing) until
// ReleaseApply. CrashAfterDecision makes the next admitted request protect its
// COMMIT decision, install at most part of it behind the visibility gate and then
// stop the service, so its reply is INDETERMINATE. Restart restarts the service:
// protected history survives, volatile state is lost, and open handles and
// mount caches (kernel state) remain attached.
type Faults interface {
	HoldApply()
	ReleaseApply() error
	CrashAfterDecision()
	Restart() error
}

// Factory builds a fresh target seeded with a fixture.
type Factory func(Fixture) (Target, error)

// Node is one seeded entry. Data is a regular file's bytes; Target is a
// symlink's stored text.
type Node struct {
	Path     string
	Kind     fsapi.Kind
	UID, GID uint32
	Mode     uint16
	Data     string
	Target   string
}

// VolumeSpec is one namespace volume with a read-write and a read-only view.
// Its root directory is owned by RootUID:RootGID with mode 0755.
type VolumeSpec struct {
	Volume, RWView, ROView fsapi.UUID
	Nodes                  []Node
}

// Fixture is a complete seeded topology. Seeded objects have their creating
// volume as home.
type Fixture struct {
	Volumes []VolumeSpec
}

// Fixed identities of the default fixture.
var (
	AnchorVolume = id(1)
	VolumeOne    = id(2)
	VolumeTwo    = id(3)
	Realm        = id(9)
	SessionNonce = id(8)

	// User is the session's ordinary caller; Other is an unrelated user.
	User  = fsapi.Cred{UID: RootUID, GID: RootGID}
	Other = fsapi.Cred{UID: 2000, GID: 2000}
)

// Owner of the default fixture's roots and most nodes.
const (
	RootUID = 1000
	RootGID = 1000
)

func id(n byte) fsapi.UUID {
	var u fsapi.UUID
	u[0], u[15] = 0x5e, n
	return u
}

// DefaultFixture is the topology every case starts from. The anchor volume is
// empty; VolumeOne holds the sources and VolumeTwo the destinations.
func DefaultFixture() Fixture {
	file := func(path, data string, mode uint16) Node {
		return Node{Path: path, Kind: fsapi.Regular, UID: RootUID, GID: RootGID, Mode: mode, Data: data}
	}
	dir := func(path string, mode uint16) Node {
		return Node{Path: path, Kind: fsapi.Directory, UID: RootUID, GID: RootGID, Mode: mode}
	}
	link := func(path, target string) Node {
		return Node{Path: path, Kind: fsapi.Symlink, UID: RootUID, GID: RootGID, Mode: 0o777, Target: target}
	}
	foreign := file("d/foreign", "beta", 0o600)
	foreign.UID, foreign.GID = Other.UID, Other.GID
	return Fixture{Volumes: []VolumeSpec{
		{Volume: AnchorVolume, RWView: id(11), ROView: id(21)},
		{Volume: VolumeOne, RWView: id(12), ROView: id(22), Nodes: []Node{
			dir("d", 0o755), file("d/f", "alpha", 0o644), link("d/s", "f"),
			dir("d/sub", 0o755), file("d/sub/x", "xray", 0o644), foreign,
			dir("locked", 0o555), file("locked/k", "kilo", 0o644), link("lnk", "d"),
		}},
		{Volume: VolumeTwo, RWView: id(13), ROView: id(23), Nodes: []Node{
			dir("t", 0o755), file("t/existing", "old", 0o644), dir("t/emptydir", 0o755),
			dir("t/full", 0o755), file("t/full/y", "yankee", 0o644),
		}},
	}}
}

// Volume returns the fixture's spec for v.
func (f Fixture) Volume(v fsapi.UUID) (VolumeSpec, bool) {
	for _, spec := range f.Volumes {
		if spec.Volume == v {
			return spec, true
		}
	}
	return VolumeSpec{}, false
}
