// Package nfsdev creates and opens disposable local validation volumes for
// the NFS1 dev entry point and tests. It is not the daemon's volume code
// (internal/daemoncli stays unchanged) and it never imports existing data:
// Init refuses an existing directory and Open uses only what Init wrote.
package nfsdev

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/initleft"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
	"golang.org/x/sys/unix"
)

const profile = "homelabfs-nfs1-dev-disposable-v1"

const manifestName = "volume.json"

// DefaultLimits returns today's disposable validation budget (as
// internal/daemoncli): 4 MiB of logical data and 64 KiB per I/O. The NFS
// volume budget (task e55) is OpenWithBudget.
func DefaultLimits() fsservice.Limits {
	return fsservice.Limits{LogicalBytes: 4 << 20, IOBytes: 64 << 10}
}

type manifest struct {
	Profile  string   `json:"profile"`
	IDs      []string `json:"ids"`
	OwnerUID uint32   `json:"owner_uid"`
	OwnerGID uint32   `json:"owner_gid"`
	RootMode uint16   `json:"root_mode"`
}

// Volume is one open disposable volume.
type Volume struct {
	Service *fsservice.Service
	Info    fsservice.FrontendInfo
	// Reclamation is the volume's local reclamation policy (task 265); the
	// front end installs its reference check with SetReferences.
	Reclamation *fsservice.LocalReclamation
	roots       []*vfs.OS
	lock        *os.File
}

func freshID() (fsapi.UUID, error) {
	var id fsapi.UUID
	if _, err := rand.Read(id[:]); err != nil {
		return id, err
	}
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	return id, nil
}

func mkPrivate(name string) error {
	if err := os.Mkdir(name, 0o700); err != nil {
		return fmt.Errorf("create new private directory %s (existing resources preserved): %w", name, err)
	}
	return nil
}

// Init creates a new disposable volume in dir, which must not exist. The
// root directory is owned by the calling process with mode rootMode.
func Init(ctx context.Context, dir string, rootMode uint16) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || rootMode&^0o7777 != 0 {
		return fmt.Errorf("nfsdev: %w: volume directory or root mode", fsapi.Invalid)
	}
	m := manifest{Profile: profile, OwnerUID: uint32(os.Geteuid()), OwnerGID: uint32(os.Getegid()), RootMode: rootMode}
	for range 9 {
		id, err := freshID()
		if err != nil {
			return err
		}
		m.IDs = append(m.IDs, id.String())
	}
	c, err := serviceConfig(m)
	if err != nil {
		return err
	}
	for _, name := range []string{dir, filepath.Join(dir, "source"), filepath.Join(dir, "reservations"), filepath.Join(dir, "workspaces")} {
		if err := mkPrivate(name); err != nil {
			if name == dir && errors.Is(err, fs.ErrExist) {
				_, state := readManifest(dir)
				err = errors.Join(err, state)
			}
			return err
		}
	}
	source, err := vfs.NewOS(ctx, filepath.Join(dir, "source"))
	if err != nil {
		return err
	}
	defer func() { _ = source.Close() }()
	if err := genesis(ctx, source, c, m); err != nil {
		return err
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	// The manifest is published last, after the genesis record is durable, and
	// never shows unfinished.
	root, err := vfs.NewOS(ctx, dir)
	if err != nil {
		return err
	}
	if err := errors.Join(vfs.PublishFile(ctx, root, manifestName+".tmp", manifestName, raw, nil), root.Close()); err != nil {
		return err
	}
	// The volume's own directory holds the entries of the manifest and of
	// source, reservations and workspaces; its parent holds the volume's
	// (task dc5). A volume that Init reported is there after a power cut.
	if err := syncDir(dir); err != nil {
		return err
	}
	return syncDir(filepath.Dir(dir))
}

func serviceConfig(m manifest) (fsservice.Config, error) {
	var c fsservice.Config
	if m.Profile != profile || len(m.IDs) != 9 {
		return c, fmt.Errorf("nfsdev: volume profile mismatch")
	}
	ids := make([]fsapi.UUID, len(m.IDs))
	for i, raw := range m.IDs {
		id, err := fsapi.ParseUUID(raw)
		if err != nil {
			return c, err
		}
		if slices.Contains(ids[:i], id) {
			return c, fmt.Errorf("nfsdev: reused manifest identity")
		}
		ids[i] = id
	}
	volume, generation, configuration := ids[0], ids[1], ids[2]
	policy, err := fsservice.NewUnixPermissions(volume)
	if err != nil {
		return c, err
	}
	members := slices.Clone(ids[4:7])
	slices.SortFunc(members, func(a, b fsapi.UUID) int { return bytes.Compare(a[:], b[:]) })
	c.Stream = segment.Stream{Volume: volume, Generation: generation, Configuration: configuration, Epoch: 1, Kind: 1}
	c.Authority = record.Authority{Volume: volume, Generation: generation, Configuration: configuration, Epoch: 1, Owner: ids[4], Partner: ids[5], Members: members, CoordinatorTerm: 1, OwnerIncarnation: ids[7], PartnerIncarnation: ids[8]}
	c.Storage = storage.Config{Volume: volume, Root: fsapi.ObjectID{Home: volume, Allocation: ids[3]}, OwnerUID: uint32(os.Geteuid())}
	c.Validation = &fsservice.ValidationProfile{Disposable: true, Name: profile}
	c.Permissions = policy
	// Unlinked files free their space (task 265): the local policy of the
	// disposable profile reclaims orphans that nothing holds.
	if c.Reclamation, err = fsservice.NewLocalReclamation(*c.Validation); err != nil {
		return c, err
	}
	c.Limits = DefaultLimits()
	c.Segment.MaximumBytes = 1 << 20
	return c, nil
}

func genesis(ctx context.Context, source *vfs.OS, c fsservice.Config, m manifest) error {
	dir := "."
	for _, part := range strings.Split(c.Stream.Directory(), "/") {
		next := path.Join(dir, part)
		if err := source.Mkdir(ctx, next, 0o700); err != nil {
			return err
		}
		if err := source.SyncDir(ctx, dir); err != nil {
			return err
		}
		dir = next
	}
	ids := make([]fsapi.UUID, 4)
	for i := range ids {
		id, err := freshID()
		if err != nil {
			return err
		}
		ids[i] = id
	}
	h := record.Header{Volume: c.Stream.Volume, Generation: c.Stream.Generation, Configuration: c.Stream.Configuration, Epoch: 1, Operation: ids[0], Incarnation: c.Authority.OwnerIncarnation, Observed: (fsapi.WallClock{}).Now()}
	w, err := segment.NewWriter(ctx, source, c.Stream, segment.Options{MaximumBytes: 1 << 20, Structural: func(uint64) record.Header { return h }, NewSegment: func() fsapi.UUID { return ids[1] }})
	if err != nil {
		return err
	}
	defer func() { _ = w.Close() }()
	root := c.Storage.Root
	init := record.VolumeInit{Root: root, Initial: record.Metadata{Revision: 1, Type: 2, UID: m.OwnerUID, GID: m.OwnerGID, Mode: m.RootMode, Nlink: 2}, RootParent: record.ParentState{Revision: 1, Parent: root}, RootLedger: record.LedgerEdit{Object: root, ResultingRevision: 1}, Authority: c.Authority, Authorization: record.Artifact{Kind: 6, ID: ids[2], Length: 1}}
	ih := h
	ih.Operation = ids[3]
	r, err := w.Append(ctx, record.Record{Header: ih, Payload: init})
	if err != nil {
		return err
	}
	if err := r.Wait(ctx); err != nil {
		return err
	}
	return w.Close()
}

// Open replays the volume in dir into a fresh workspace and starts serving.
// One process at a time may open a volume (exclusive flock).
func Open(ctx context.Context, dir string) (*Volume, error) {
	return OpenWithLimits(ctx, dir, DefaultLimits())
}

// OpenWithLimits is Open with explicit service limits, for benchmarks that
// need a larger logical budget than the disposable default.
func OpenWithLimits(ctx context.Context, dir string, limits fsservice.Limits) (*Volume, error) {
	return open(ctx, dir, func(c *fsservice.Config) error { c.Limits = limits; return nil })
}

// open opens the volume after configure has adjusted its service config. The probes
// wrap the root of the journal; only the power-cut gate has one.
func open(ctx context.Context, dir string, configure func(*fsservice.Config) error, probes ...func(storage.Filesystem) storage.Filesystem) (_ *Volume, retErr error) {
	m, err := readManifest(dir)
	if err != nil {
		return nil, err
	}
	c, err := serviceConfig(m)
	if err != nil {
		return nil, err
	}
	if err := configure(&c); err != nil {
		return nil, err
	}
	v := &Volume{}
	v.Reclamation, _ = c.Reclamation.(*fsservice.LocalReclamation)
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, v.closeAfter(retErr))
		}
	}()
	if err := v.lockVolume(dir); err != nil {
		return nil, err
	}
	workspace, err := freshID()
	if err != nil {
		return nil, err
	}
	// Storage step S5 (K10): with Reuse on, the workspace the pointer
	// names is opened again (a fresh serving generation over the same
	// roots); a refused one is left in place and a new one replaces it.
	kept := ""
	if c.Storage.Reuse {
		if kept, err = readReusePointer(dir); err != nil {
			return nil, err
		}
	}
	base, err := v.openRoots(ctx, dir, workspace, kept)
	if err != nil {
		return nil, err
	}
	c.Source, c.Reservations = v.roots[0], v.roots[1]
	for _, p := range probes {
		c.Source = p(c.Source)
	}
	c.Workspace = fsservice.Workspace{ID: workspace, Data: v.roots[2], Journal: v.roots[3], Progress: v.roots[4]}
	if c.Storage.Reuse {
		v.keepWorkspace(dir, &c, &base)
	}
	v.Service, err = fsservice.New(ctx, c)
	if err != nil {
		return nil, fmt.Errorf("nfsdev: replay into workspace %s: %w", base, err)
	}
	v.Info = v.Service.FrontendInfo()
	return v, nil
}

// keepWorkspace sets what Reuse needs: a new workspace after a refusal, and
// the pointer to the one that serves (base). The pointer is durable before
// the service may trim (task dc5): the start sweep's last commit can trim as
// soon as the service allows it, and without genesis a start that finds no
// pointer, or one to an older workspace, could never open the volume.
func (v *Volume) keepWorkspace(dir string, c *fsservice.Config, base *string) {
	c.FreshWorkspace = func(ctx context.Context) (fsservice.Workspace, error) {
		id, e := freshID()
		if e != nil {
			return fsservice.Workspace{}, e
		}
		nb, roots, e := v.newWorkspace(ctx, dir, id)
		if e != nil {
			return fsservice.Workspace{}, e
		}
		*base = nb
		return fsservice.Workspace{ID: id, Data: roots[0], Journal: roots[1], Progress: roots[2]}, nil
	}
	fp := c.Storage.Failpoints
	c.WorkspaceReady = func(ctx context.Context) error {
		if fp != nil {
			if err := fp.Hit(ctx, failpoint.NFSDevReusePointer); err != nil {
				return err
			}
		}
		return writeReusePointer(dir, filepath.Base(*base))
	}
}

func readManifest(dir string) (manifest, error) {
	var m manifest
	if _, err := os.Stat(dir); err != nil {
		return m, err
	}
	raw, err := os.ReadFile(filepath.Join(dir, manifestName))
	if errors.Is(err, fs.ErrNotExist) || err == nil && vfs.UnfinishedJSON(raw) {
		return m, unfinished(dir, err)
	}
	if err != nil {
		return m, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return m, fmt.Errorf("nfsdev: %s: %w", filepath.Join(dir, manifestName), err)
	}
	return m, nil
}

// unfinished says what to do about a volume.json that is missing (cause) or ends
// early. Nothing replaces it: its random identities are the only key to the
// journal. Removing the directory is advised only if it provably holds nothing
// but what init makes.
func unfinished(dir string, cause error) error {
	if cause == nil {
		cause = io.ErrUnexpectedEOF
	}
	name := filepath.Join(dir, manifestName)
	unused := []string{filepath.Join(dir, "workspaces"), filepath.Join(dir, "reservations")}
	if doubt := initleft.VolumeDoubt(dir, manifestName, filepath.Join(dir, "source"), unused); doubt != "" {
		return fmt.Errorf("nfsdev: %s is unfinished or missing, and %s, so %s: %w", name, doubt, initleft.Keep, cause)
	}
	return fmt.Errorf("nfsdev: %s is unfinished or missing, and the directory holds only what an interrupted init leaves, no data: if no init runs now, remove the directory %s and run init again: %w", name, dir, cause)
}

// lockVolume takes the exclusive per-volume lock; v.Close releases it.
func (v *Volume) lockVolume(dir string) error {
	fd, err := unix.Open(filepath.Join(dir, manifestName), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	v.lock = os.NewFile(uintptr(fd), "nfsdev volume lock")
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fmt.Errorf("nfsdev: volume in use: %w", segment.LockRefused(v.lock, err))
	}
	return nil
}

// openRoots creates a fresh workspace and opens the source, reservation and
// workspace roots in that order; v.Close closes them.
func (v *Volume) openRoots(ctx context.Context, dir string, workspace fsapi.UUID, kept string) (string, error) {
	base := filepath.Join(dir, "workspaces", workspace.String())
	if kept != "" {
		base = filepath.Join(dir, "workspaces", kept)
	}
	paths := []string{filepath.Join(dir, "source"), filepath.Join(dir, "reservations"), filepath.Join(base, "data"), filepath.Join(base, "journal"), filepath.Join(base, "progress")}
	if kept == "" {
		if err := mkPrivate(base); err != nil {
			return base, err
		}
		for _, name := range paths[2:] {
			if err := mkPrivate(name); err != nil {
				return base, err
			}
		}
	}
	for _, name := range paths {
		root, err := vfs.NewOS(ctx, name)
		if err != nil {
			return base, err
		}
		v.roots = append(v.roots, root)
	}
	return base, nil
}

// Close drains the service and releases the volume.
func (v *Volume) Close() error { return v.closeAfter(nil) }

// closeAfter is Close after an open that failed with cause. The volume's lock
// stays while an undo of the journal still runs (segment.CloseLock).
func (v *Volume) closeAfter(cause error) error {
	var err error
	if v.Service != nil {
		err = v.Service.Close()
		v.Service = nil
	}
	for i := len(v.roots) - 1; i >= 0; i-- {
		err = errors.Join(err, v.roots[i].Close())
	}
	v.roots = nil
	if v.lock != nil {
		err = errors.Join(err, segment.CloseLock(v.lock, errors.Join(cause, err)))
		v.lock = nil
	}
	return err
}

// newWorkspace creates and opens a further fresh workspace (the S5
// fallback after a refused reuse); v.Close closes its roots.
func (v *Volume) newWorkspace(ctx context.Context, dir string, workspace fsapi.UUID) (string, []*vfs.OS, error) {
	base := filepath.Join(dir, "workspaces", workspace.String())
	if err := mkPrivate(base); err != nil {
		return base, nil, err
	}
	var roots []*vfs.OS
	for _, name := range []string{"data", "journal", "progress"} {
		p := filepath.Join(base, name)
		if err := mkPrivate(p); err != nil {
			return base, nil, err
		}
		root, err := vfs.NewOS(ctx, p)
		if err != nil {
			return base, nil, err
		}
		v.roots = append(v.roots, root)
		roots = append(roots, root)
	}
	return base, roots, nil
}

// reusePointer names the workspace a start with Reuse on serves from
// (storage step S5, K10). It is written when a start can serve, before the
// first trim; a workspace it no longer names is preserved, never deleted.
const reusePointer = "REUSE"

func readReusePointer(dir string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "workspaces", reusePointer))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	name := strings.TrimSuffix(string(raw), "\n")
	id, err := fsapi.ParseUUID(name)
	if err != nil || id.String() != name {
		return "", fmt.Errorf("nfsdev: %w: reuse pointer %q", fsapi.Invalid, raw)
	}
	if _, err = os.Stat(filepath.Join(dir, "workspaces", name, "data")); err != nil {
		return "", fmt.Errorf("nfsdev: reuse pointer names a missing workspace: %w", err)
	}
	return name, nil
}

// syncDir makes the entries of a directory durable (a variable so a test can
// see the order and fail one).
var syncDir = func(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

// writeReusePointer replaces the pointer durably. First the workspace's own
// directories are synced, so a durable pointer never names a workspace whose
// roots or index a power cut took; then write, fsync, rename and the fsync of
// workspaces/, which also holds the workspace's entry.
func writeReusePointer(dir, name string) error {
	ws := filepath.Join(dir, "workspaces")
	for _, d := range []string{"data", "journal", "progress", "."} {
		if err := syncDir(filepath.Join(ws, name, d)); err != nil {
			return err
		}
	}
	tmp := filepath.Join(ws, reusePointer+".tmp")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(name + "\n")
	err = errors.Join(err, f.Sync(), f.Close())
	if err != nil {
		return err
	}
	if err = os.Rename(tmp, filepath.Join(ws, reusePointer)); err != nil {
		return err
	}
	return syncDir(ws)
}
