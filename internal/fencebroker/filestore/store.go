// Package filestore is the file-backed fencebroker.Store: the broker's
// durable store on the fence host, laid out as
// docs/spec/Takeover/09-v1-authority-and-fence.md pins it ("Pinned fence
// artefact formats (SN18)"); docs/spec/Fence-store.md has its rules. No
// command opens one for writing yet and the daemon does not import it. Open
// always needs the external tombstone copy; Read is for every other process.
//
// Everything fails closed. Only names of the pinned layout are reachable; a
// symlink, a foreign owner, a writable mode, a second link or a missing
// layout directory is an error and never "not found". Once a write may have
// reached the directory without being durable, the store answers nothing more
// until it is opened again, and opening syncs every directory first.
package filestore

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/journal/record"
)

var (
	// ErrName: the name is not part of the pinned store layout.
	ErrName = errors.New("filestore: name outside the store layout")
	// ErrImmutable: the stored bytes of this name never change.
	ErrImmutable = errors.New("filestore: record is immutable")
	// ErrSize: the record is larger than any broker record.
	ErrSize = errors.New("filestore: oversized record")
	// ErrUnsafe: a file or directory is not the broker's own private one.
	ErrUnsafe = errors.New("filestore: unsafe file or directory")
	// ErrLocked: another process has the store open.
	ErrLocked = errors.New("filestore: store is in use")
	// ErrBroken: an earlier write failed part way; open the store again.
	ErrBroken = errors.New("filestore: durability of an earlier write is unknown")
	// ErrReplaced: the path no longer names the locked store directory.
	ErrReplaced = errors.New("filestore: store directory was replaced")
	// ErrClosed: the store was closed.
	ErrClosed = errors.New("filestore: closed")
)

const (
	// maxFile bounds a record. The largest is a signed attestation: a body of
	// at most 1 MiB plus key id and signature.
	maxFile  = 1<<20 + 96
	tempName = ".put.tmp"
	dirFlags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
)

// layoutDirs exist from the installation on. Open never creates one, so a
// lost directory is noticed instead of read as a store without guards.
var layoutDirs = []string{"attest", "audit", "guard", "ops"}

// copyDirs are the directories of the external tombstone copy.
var copyDirs = []string{"guard"}

var (
	operation = regexp.MustCompile(`\A[0-9a-f]{64}\z`)
	immutable = regexp.MustCompile(`\A(allowlist\.bin|ops/[0-9a-f]{64}/request\.bin|attest/[0-9a-f]{64}\.bin|audit/[0-9]{20}\.bin)\z`)
	mutable   = regexp.MustCompile(`\A(ordinal|ops/[0-9a-f]{64}/state|guard/[0-9a-f]{32})\z`)
)

func checkName(name string) error {
	if !immutable.MatchString(name) && !mutable.MatchString(name) {
		return fmt.Errorf("%w: %q", ErrName, name)
	}
	return nil
}

// checkName also refuses what this store's layout does not have.
func (s *Store) checkName(name string) error {
	if err := checkName(name); err != nil {
		return err
	}
	dir, _, nested := strings.Cut(name, "/")
	if nested && !slices.Contains(s.dirs, dir) || name == "ordinal" && !slices.Contains(s.dirs, "ops") {
		return fmt.Errorf("%w: %q in a tombstone copy", ErrName, name)
	}
	return nil
}

// Store implements fencebroker.Store. It is safe for concurrent use and holds
// an exclusive lock on its root directory until Close.
type Store struct {
	mu     sync.Mutex
	path   string
	root   *os.File
	id     unix.Stat_t // the locked root directory
	uid    int
	dirs   []string // its layout directories
	failed error    // sticky: ErrClosed, ErrBroken or ErrReplaced
	sync   func(*os.File) error
	rename func(from int, old string, to int, name string) error
}

var _ fencebroker.Store = (*Store)(nil)

// Copied is an open store with its external tombstone copy.
type Copied struct {
	fencebroker.Store
	store, copy *Store
}

// Open opens the installed store at dir (/var/db/homelabfs-fence on the fence
// host) with its external tombstone copy at copyDir. Both must be root's with
// mode 0700, below directories only root can change, on different file
// systems, and no other process may have them open.
func Open(dir, copyDir string) (*Copied, error) {
	if err := checkPlaces(dir, copyDir, 0); err != nil {
		return nil, err
	}
	return openCopied(dir, copyDir, 0)
}

func checkPlaces(dir, copyDir string, uid int) error {
	for _, d := range []string{dir, copyDir} {
		if err := checkPath(d); err != nil {
			return err
		}
		if err := checkParents(d, uid); err != nil {
			return err
		}
	}
	return checkApart(dir, copyDir)
}

// checkApart refuses a copy on the file system of the store: one rollback
// would take both back.
func checkApart(dir, copyDir string) error {
	var a, b unix.Stat_t
	if err := errors.Join(unix.Lstat(dir, &a), unix.Lstat(copyDir, &b)); err != nil {
		return fmt.Errorf("store and tombstone copy: %w", err)
	}
	if a.Dev == b.Dev {
		return fmt.Errorf("%w: the tombstone copy %s is on the file system of the store", ErrUnsafe, copyDir)
	}
	return nil
}

func openCopied(dir, copyDir string, uid int) (*Copied, error) {
	s, err := open(dir, uid)
	if err != nil {
		return nil, err
	}
	c, err := openWith(copyDir, uid, copyDirs, (*os.File).Sync)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("tombstone copy: %w", err), s.Close())
	}
	both, err := fencebroker.WithCopy(s, c)
	if err != nil {
		return nil, errors.Join(err, c.Close(), s.Close())
	}
	return &Copied{Store: both, store: s, copy: c}, nil
}

// HasCopy says that every tombstone it returns was compared with the copy.
func (c *Copied) HasCopy() bool { return true }

// InspectCopy says how the copy of vm's tombstone relates to the store.
func (c *Copied) InspectCopy(vm record.UUID) error {
	return fencebroker.InspectCopy(c.store, c.copy, vm)
}

// Close releases the store and the copy.
func (c *Copied) Close() error { return errors.Join(c.store.Close(), c.copy.Close()) }

// parents are the directories above dir, the nearest first.
func parents(dir string) (out []string) {
	for dir != "/" {
		dir = filepath.Dir(dir)
		out = append(out, dir)
	}
	return out
}

func checkParents(dir string, uid int) error {
	for _, p := range parents(dir) {
		if err := checkParent(p, uid); err != nil {
			return err
		}
	}
	return nil
}

// OpenUnprivileged is for tests and simulations only: the store belongs to the
// calling user, the directories above it are not checked and it has no copy.
// A broker that may stop a VM uses Open.
func OpenUnprivileged(dir string) (*Store, error) { return open(dir, os.Getuid()) }

// OpenCopiedUnprivileged is OpenUnprivileged with a copy, which may be on the
// file system of the store.
func OpenCopiedUnprivileged(dir, copyDir string) (*Copied, error) {
	return openCopied(dir, copyDir, os.Getuid())
}

func checkPath(dir string) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || dir == "/" {
		return fmt.Errorf("%w: path %q", ErrUnsafe, dir)
	}
	return nil
}

func checkParent(dir string, uid int) error {
	var st unix.Stat_t
	if err := unix.Lstat(dir, &st); err != nil {
		return fmt.Errorf("parent %s: %w", dir, err)
	}
	return checkStat("parent "+dir, &st, unix.S_IFDIR, uid)
}

func checkStat(what string, st *unix.Stat_t, kind uint32, uid int) error {
	mode := uint32(st.Mode)
	if mode&unix.S_IFMT != kind || int(st.Uid) != uid || mode&0o022 != 0 {
		return fmt.Errorf("%w: %s has mode %o, owner %d", ErrUnsafe, what, mode, st.Uid)
	}
	return nil
}

func open(dir string, uid int) (*Store, error) {
	return openWith(dir, uid, layoutDirs, (*os.File).Sync)
}

func openWith(dir string, uid int, dirs []string, syncFile func(*os.File) error) (*Store, error) {
	s, err := openRoot(dir, uid, dirs)
	if err != nil {
		return nil, err
	}
	s.sync, s.rename = syncFile, unix.Renameat
	if err := s.start(); err != nil {
		return nil, errors.Join(err, s.root.Close())
	}
	return s, nil
}

// openRoot opens and checks the root directory. It neither locks nor writes.
func openRoot(dir string, uid int, dirs []string) (*Store, error) {
	if err := checkPath(dir); err != nil {
		return nil, err
	}
	root, err := openDir(unix.AT_FDCWD, dir, ".", uid)
	if err != nil {
		return nil, err
	}
	s := &Store{path: dir, root: root, uid: uid, dirs: dirs}
	err = unix.Fstat(int(root.Fd()), &s.id)
	if err == nil && uint32(s.id.Mode)&0o7777 != 0o700 {
		err = fmt.Errorf("%w: store has mode %o", ErrUnsafe, s.id.Mode)
	}
	if err != nil {
		return nil, errors.Join(err, root.Close())
	}
	return s, nil
}

// start locks the store and makes every name in it durable: a killed broker
// may have left a renamed record whose directory was never synced.
func (s *Store) start() error {
	if err := unix.Flock(int(s.root.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fmt.Errorf("%w: %w", ErrLocked, err)
	}
	if err := s.usable(); err != nil {
		return err
	}
	for _, d := range s.dirs {
		if err := s.within(d, func(chain []*os.File) error {
			if d == "ops" {
				if err := s.syncOperations(chain[1]); err != nil {
					return err
				}
			}
			return s.sync(chain[1])
		}); err != nil {
			return err
		}
	}
	return s.sync(s.root)
}

// usable returns the sticky failure, or proves that the path still names the
// locked directory: another broker could have locked one put in its place.
func (s *Store) usable() error {
	if s.failed != nil {
		return s.failed
	}
	var now unix.Stat_t
	if err := unix.Lstat(s.path, &now); err != nil {
		s.failed = fmt.Errorf("%w: %s: %w", ErrReplaced, s.path, err)
	} else if now.Dev != s.id.Dev || now.Ino != s.id.Ino {
		s.failed = fmt.Errorf("%w: %s", ErrReplaced, s.path)
	}
	return s.failed
}

func (s *Store) syncOperations(ops *os.File) error {
	names, err := ops.Readdirnames(-1)
	if err != nil {
		return err
	}
	for _, n := range names {
		if !operation.MatchString(n) {
			return fmt.Errorf("%w: %q", ErrName, "ops/"+n)
		}
		if err := s.within("ops/"+n, func(chain []*os.File) error { return s.sync(chain[2]) }); err != nil {
			return err
		}
	}
	return nil
}

// Close releases the store. Every later call fails.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if errors.Is(s.failed, ErrClosed) {
		return nil
	}
	s.failed = ErrClosed
	return s.root.Close()
}

// openDir opens one directory without following a symlink and checks it.
func openDir(at int, path, name string, uid int) (*os.File, error) {
	fd, err := unix.Openat(at, path, dirFlags, 0)
	if err != nil {
		return nil, fmt.Errorf("directory %s: %w", name, err)
	}
	f := os.NewFile(uintptr(fd), name)
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err == nil {
		err = checkStat("directory "+name, &st, unix.S_IFDIR, uid)
	}
	if err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return f, nil
}

// within calls fn with the open directories from the root down to dir ("."
// for the root itself). A missing operation directory is ErrNotFound; a
// missing layout directory is not.
func (s *Store) within(dir string, fn func(chain []*os.File) error) (retErr error) {
	chain := []*os.File{s.root}
	if dir != "." {
		path := ""
		for i, part := range strings.Split(dir, "/") {
			path = filepath.Join(path, part)
			f, err := openDir(int(chain[i].Fd()), part, path, s.uid)
			if err != nil {
				if i > 0 && errors.Is(err, unix.ENOENT) {
					err = fmt.Errorf("%w: %w", fencebroker.ErrNotFound, err)
				}
				return err
			}
			defer func() { retErr = errors.Join(retErr, f.Close()) }()
			chain = append(chain, f)
		}
	}
	return fn(chain)
}

// Get implements fencebroker.Store.
func (s *Store) Get(name string) ([]byte, error) {
	if err := s.checkName(name); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.usable(); err != nil {
		return nil, err
	}
	return s.get(name)
}

func (s *Store) get(name string) (data []byte, err error) {
	err = s.within(filepath.Dir(name), func(chain []*os.File) error {
		data, err = s.read(chain[len(chain)-1], name)
		return err
	})
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (s *Store) read(dir *os.File, name string) (data []byte, retErr error) {
	fd, err := unix.Openat(int(dir.Fd()), filepath.Base(name), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil, fmt.Errorf("%w: %s", fencebroker.ErrNotFound, name)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	f := os.NewFile(uintptr(fd), name)
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	return readSafe(f, name, s.uid)
}

// ReadFile reads one file outside the store by the rules for a record: root's, of
// one link, writable by nobody else, below directories of the same kind.
func ReadFile(name string) ([]byte, error) {
	if err := checkPath(name); err != nil {
		return nil, err
	}
	if err := checkParents(name, 0); err != nil {
		return nil, err
	}
	return readFile(name, 0)
}

// ReadFileUnprivileged is ReadFile for tests and simulations, as OpenUnprivileged
// is Open: the caller's own files, and the directories above are not looked at.
func ReadFileUnprivileged(name string) ([]byte, error) { return readFile(name, os.Getuid()) }

// CheckFolder is the rule of ReadFile for a folder: root's, writable by nobody else, below directories of the same kind.
func CheckFolder(name string) error {
	if err := errors.Join(checkPath(name), checkParents(name, 0)); err != nil {
		return err
	}
	return checkParent(name, 0)
}

// CheckFolderUnprivileged is CheckFolder for tests: the caller's own, and the directories above are not looked at.
func CheckFolderUnprivileged(name string) error {
	return errors.Join(checkPath(name), checkParent(name, os.Getuid()))
}

func readFile(name string, uid int) (data []byte, retErr error) {
	fd, err := unix.Open(name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	f := os.NewFile(uintptr(fd), name)
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	return readSafe(f, name, uid)
}

// readSafe reads an open file whose owner, mode, links and size are safe.
func readSafe(f *os.File, name string, uid int) ([]byte, error) {
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if err := checkStat(name, &st, unix.S_IFREG, uid); err != nil {
		return nil, err
	}
	if st.Nlink != 1 {
		return nil, fmt.Errorf("%w: %s has %d links", ErrUnsafe, name, st.Nlink)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxFile {
		return nil, fmt.Errorf("%w: %s", ErrSize, name)
	}
	return data, nil
}

// Put implements fencebroker.Store. Requests, attestations and audit records
// are written once: the same bytes again succeed, others are refused, as is
// any write of the allowlist.
func (s *Store) Put(name string, data []byte) error {
	if err := s.checkName(name); err != nil {
		return err
	}
	if name == fencebroker.AllowlistPath {
		return fmt.Errorf("%w: %s", ErrImmutable, name)
	}
	if len(data) > maxFile {
		return fmt.Errorf("%w: %s", ErrSize, name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.usable(); err != nil {
		return err
	}
	exists := false
	if immutable.MatchString(name) {
		old, err := s.get(name)
		switch {
		case err == nil && !bytes.Equal(old, data):
			return fmt.Errorf("%w: %s", ErrImmutable, name)
		case err == nil:
			exists = true
		case !errors.Is(err, fencebroker.ErrNotFound):
			return err
		}
	}
	return s.put(name, data, exists)
}

func (s *Store) put(name string, data []byte, exists bool) error {
	dir := filepath.Dir(name)
	if strings.HasPrefix(dir, "ops/") {
		if err := s.within("ops", func(chain []*os.File) error {
			err := unix.Mkdirat(int(chain[1].Fd()), filepath.Base(dir), 0o700)
			if errors.Is(err, unix.EEXIST) {
				return nil
			}
			return err
		}); err != nil {
			return fmt.Errorf("%s: %w", dir, err)
		}
	}
	return s.within(dir, func(chain []*os.File) error {
		if !exists {
			if err := s.writeTemp(data); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
		}
		if err := s.publish(chain, filepath.Base(name), exists); err != nil {
			s.failed = fmt.Errorf("%w: %s: %w", ErrBroken, name, err)
			return s.failed
		}
		return nil
	})
}

// writeTemp writes and syncs the one temporary file, in the store's root. A
// leftover of an interrupted write is removed first.
func (s *Store) writeTemp(data []byte) error {
	root := int(s.root.Fd())
	if err := unix.Unlinkat(root, tempName, 0); err != nil && !errors.Is(err, unix.ENOENT) {
		return err
	}
	fd, err := unix.Openat(root, tempName, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), tempName)
	_, err = f.Write(data)
	if err == nil {
		err = s.sync(f)
	}
	return errors.Join(err, f.Close())
}

// publish renames the temporary file to its name and syncs every directory
// from there up to the root, new operation directories included.
func (s *Store) publish(chain []*os.File, base string, exists bool) error {
	if !exists {
		if err := s.rename(int(s.root.Fd()), tempName, int(chain[len(chain)-1].Fd()), base); err != nil {
			return err
		}
	}
	for _, d := range slices.Backward(chain) {
		if err := s.sync(d); err != nil {
			return err
		}
	}
	return nil
}

// List implements fencebroker.Store. An entry that is not part of the layout
// is an error, and a state without its request is an incident.
func (s *Store) List(prefix string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.usable(); err != nil {
		return nil, err
	}
	var all []string
	for _, d := range s.dirs {
		if !strings.HasPrefix(d+"/", prefix) && !strings.HasPrefix(prefix, d+"/") {
			continue
		}
		names, err := s.names(d)
		if err != nil {
			return nil, err
		}
		all = append(all, names...)
	}
	for _, name := range []string{fencebroker.AllowlistPath, "ordinal"} {
		if !strings.HasPrefix(name, prefix) || s.checkName(name) != nil {
			continue
		}
		if _, err := s.get(name); err == nil {
			all = append(all, name)
		} else if !errors.Is(err, fencebroker.ErrNotFound) {
			return nil, err
		}
	}
	all = slices.DeleteFunc(all, func(n string) bool { return !strings.HasPrefix(n, prefix) })
	slices.Sort(all)
	return all, nil
}

// names lists the records below dir.
func (s *Store) names(dir string) (out []string, err error) {
	var entries []string
	if err := s.within(dir, func(chain []*os.File) error {
		entries, err = chain[len(chain)-1].Readdirnames(-1)
		return err
	}); err != nil {
		return nil, err
	}
	for _, e := range entries {
		name := dir + "/" + e
		if dir == "ops" && operation.MatchString(e) {
			sub, err := s.names(name)
			if err != nil {
				return nil, err
			}
			if slices.Contains(sub, name+"/state") && !slices.Contains(sub, name+"/request.bin") {
				return nil, fmt.Errorf("%w: %s has a state but no request", fencebroker.ErrIncident, name)
			}
			out = append(out, sub...)
			continue
		}
		if err := checkName(name); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, nil
}
