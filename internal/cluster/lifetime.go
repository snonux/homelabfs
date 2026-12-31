package cluster

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs"
	"golang.org/x/sys/unix"
)

// Identity identifies one fresh local daemon lifetime. It is neither a current
// peer session nor proof that an earlier daemon/owner has been fenced.
type Identity struct {
	Cluster, Node, Incarnation fsapi.UUID
}

// Lifetime holds exclusive control-directory admission until Close. It must not
// be copied. All sockets and services using its identity must stop before Close.
// No API resumes a persisted incarnation or treats restart as tail continuity.
type Lifetime struct {
	mu          sync.Mutex
	identity    Identity
	dir         string     // the control directory
	phaseSlots  bool       // the binding says so (MarkPhaseSlots)
	ordered     []Identity // every ordered launch, ending in identity
	replicaDir  string     // only StartReplicaOnly
	replicaBoot fsapi.UUID
	lock        *os.File
}

type nodeManifest struct {
	FormatVersion uint64 `json:"format_version"`
	Node          string `json:"node_id"`
}

type clusterManifest struct {
	FormatVersion uint64 `json:"format_version"`
	Cluster       string `json:"cluster_id"`
	Node          string `json:"node_id"`
}

type incarnationManifest struct {
	FormatVersion uint64 `json:"format_version"`
	Cluster       string `json:"cluster_id"`
	Node          string `json:"node_id"`
	Incarnation   string `json:"incarnation_id"`
}

type lifetimeDisk interface {
	vfs.FS
	vfs.Discovery
}

// Start locks an existing node-init control directory, durably binds its cluster,
// then persists a fresh exclusive incarnation record before returning. The
// caller first validates its registry/local-node admission, and starts each new
// daemon in RECOVERING. Failed attempts preserve files and never reuse an ID.
// No volume, mount, socket, protocol or serving authority is created here.
func Start(ctx context.Context, controlDir string, cluster, node fsapi.UUID) (_ *Lifetime, retErr error) {
	return StartChecked(ctx, controlDir, cluster, node, nil)
}

// StartChecked runs an optional read-only check with the same node lock
// held through lifetime persistence. A refusal precedes even bindCluster.
func StartChecked(ctx context.Context, controlDir string, cluster, node fsapi.UUID, check func() error) (_ *Lifetime, retErr error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !cluster.Valid() || !node.Valid() || cluster == node {
		return nil, fmt.Errorf("invalid cluster/node identity")
	}
	if err := errors.Join(checkControl(controlDir), CheckNotShut(controlDir)); err != nil {
		return nil, err
	}
	nodePath := filepath.Join(controlDir, "node.json")
	lock, err := openPrivate(nodePath)
	if err != nil {
		return nil, nodeError(nodePath, err)
	}
	l := &Lifetime{lock: lock}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, l.Close())
		}
	}()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return nil, fmt.Errorf("exclusive node lifecycle: %w", err)
	}
	if err := checkLocked(lock, controlDir, node); err != nil {
		return nil, err
	}
	if check != nil {
		if err := check(); err != nil {
			return nil, err
		}
	}
	return l.persist(ctx, controlDir, cluster, node)
}

// HoldNode takes the lock that a daemon of this node holds for its whole life, and changes
// nothing: no launch comes from it. It is for an offline command that changes what the next
// start reads. It refuses at once while a daemon, or another such command, has the lock.
func HoldNode(controlDir string, node fsapi.UUID) (_ io.Closer, retErr error) {
	if err := errors.Join(checkControl(controlDir), CheckNotShut(controlDir)); err != nil {
		return nil, err
	}
	nodePath := filepath.Join(controlDir, "node.json")
	lock, err := openPrivate(nodePath)
	if err != nil {
		return nil, nodeError(nodePath, err)
	}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, lock.Close())
		}
	}()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return nil, fmt.Errorf("exclusive node lifecycle: a daemon of this node runs, or another command: %w", err)
	}
	if err := checkLocked(lock, controlDir, node); err != nil {
		return nil, err
	}
	return lock, nil
}

// CheckNode refuses a control directory that is not this node's, with the words of Start. It
// takes no lock and changes nothing, so a start asks it before it makes anything there: the
// directory can be the empty place of a disk that is not mounted (SEC09).
func CheckNode(controlDir string, node fsapi.UUID) (retErr error) {
	if err := errors.Join(checkControl(controlDir), CheckNotShut(controlDir)); err != nil {
		return err
	}
	nodePath := filepath.Join(controlDir, "node.json")
	f, err := openPrivate(nodePath)
	if err != nil {
		return nodeError(nodePath, err)
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	return checkIdentity(f, node)
}

func (l *Lifetime) persist(ctx context.Context, controlDir string, cluster, node fsapi.UUID) (_ *Lifetime, retErr error) {
	disk, err := vfs.NewOS(ctx, controlDir)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, disk.Close()) }()
	incarnation, err := persistLifetime(ctx, disk, cluster, node, freshUUID)
	if err != nil {
		return nil, fmt.Errorf("persist fresh node incarnation in %s (resources preserved): %w", controlDir, err)
	}
	version, err := boundVersion(ctx, disk)
	if err != nil {
		return nil, fmt.Errorf("read the binding in %s again: %w", controlDir, err)
	}
	l.dir, l.phaseSlots = controlDir, version == bindingPhaseSlots
	l.identity = Identity{Cluster: cluster, Node: node, Incarnation: incarnation}
	return l, nil
}

// checkLocked looks again behind the lock: a rollback can have shut the directory while the file was open here and not locked yet.
func checkLocked(lock *os.File, dir string, node fsapi.UUID) error {
	if err := CheckNotShut(dir); err != nil {
		return err
	}
	return checkIdentity(lock, node)
}

// checkIdentity checks that the locked node.json names node.
func checkIdentity(lock *os.File, node fsapi.UUID) error {
	data, err := io.ReadAll(io.LimitReader(lock, 4097))
	if err != nil {
		return err
	}
	return identifies(data, lock.Name(), node)
}

// identifies checks that data, the text of the node.json at path, names node.
func identifies(data []byte, path string, node fsapi.UUID) error {
	if len(data) > 4096 {
		return fmt.Errorf("node identity %s is oversized", path)
	}
	var n nodeManifest
	if err := decodeStrict(data, &n); err != nil {
		return nodeError(path, err)
	}
	if n.FormatVersion != 1 || n.Node != node.String() {
		return fmt.Errorf("node identity mismatch: %s names %s", path, n.Node)
	}
	return nil
}

// nodeError names node.json. No start replaces it: a new one is another node.
func nodeError(path string, err error) error {
	return fmt.Errorf("node identity %s: %w; it is never made again by a start, because that would be another node: "+
		"restore it from a snapshot if the node ran before", path, err)
}

// Identity returns this lifetime's immutable identity. Its use must remain
// bounded by the caller's held Lifetime; a copied value cannot prove liveness.
func (l *Lifetime) Identity() Identity { return l.identity }

// Close releases local exclusivity. Call only after draining all consumers.
// Close is idempotent and does not erase or rewrite the incarnation history.
func (l *Lifetime) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.lock == nil {
		return nil
	}
	err := l.lock.Close()
	l.lock = nil
	return err
}

func persistLifetime(ctx context.Context, disk lifetimeDisk, cluster, node fsapi.UUID, allocate func() (fsapi.UUID, error)) (fsapi.UUID, error) {
	var zero fsapi.UUID
	if err := bindCluster(ctx, disk, cluster, node); err != nil {
		return zero, err
	}
	if err := disk.Mkdir(ctx, incarnationsDir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return zero, err
	}
	// Revalidate even an existing directory before writing. vfs.Open rejects
	// symlink traversal; Start's private administrative tree excludes replacement.
	st, err := disk.Stat(ctx, incarnationsDir)
	if err != nil {
		return zero, err
	}
	if st.Mode != fs.ModeDir|0o700 || st.UID != uint32(os.Geteuid()) {
		return zero, fmt.Errorf("incarnations must be a private daemon-owned directory")
	}
	if err := disk.SyncDir(ctx, "."); err != nil {
		return zero, err
	}
	id, err := allocate()
	if err != nil {
		return zero, err
	}
	if !id.Valid() || id == cluster || id == node {
		return zero, fmt.Errorf("invalid allocated incarnation")
	}
	m := incarnationManifest{FormatVersion: 1, Cluster: cluster.String(), Node: node.String(), Incarnation: id.String()}
	// O_EXCL prevents reusing any prior or uncertain attempt, even with a repeated
	// random UUID. A collision fails; it never overwrites or resumes that file.
	if err := writeNew(ctx, disk, incarnationsDir+"/"+id.String()+".json", m); err != nil {
		return zero, err
	}
	if err := disk.SyncDir(ctx, incarnationsDir); err != nil {
		return zero, err
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	return id, nil
}

func writeNew(ctx context.Context, disk vfs.FS, name string, value any) (retErr error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	f, err := disk.Open(ctx, name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	raw = append(raw, '\n')
	n, err := f.WriteAt(ctx, raw, 0)
	if err != nil {
		return err
	}
	if n != len(raw) {
		return io.ErrShortWrite
	}
	return f.Sync(ctx)
}

func checkControl(dir string) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || dir == "/" {
		return fmt.Errorf("control path must be clean, absolute and below root")
	}
	if err := checkParents(filepath.Join(dir, "node.json")); err != nil {
		return err
	}
	var st unix.Stat_t
	if err := unix.Lstat(dir, &st); err != nil {
		return err
	}
	if st.Mode != unix.S_IFDIR|0o700 || st.Uid != uint32(os.Geteuid()) {
		return fmt.Errorf("control directory must be mode 0700 and owned by daemon UID")
	}
	return nil
}

func freshUUID() (fsapi.UUID, error) {
	var id fsapi.UUID
	if _, err := io.ReadFull(rand.Reader, id[:]); err != nil {
		return id, err
	}
	id[6], id[8] = id[6]&15|64, id[8]&63|128
	return id, nil
}
