package normalnode

import (
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"git.buetow.org/homelabfs/internal/journal/record"
	"golang.org/x/sys/unix"
)

// The successor authority on this node's disk (slice T18 of task ad5, finding F7;
// docs/spec/Takeover/06-rc02-steps-and-partner-trigger.md, "The successor authority on a
// node's disk"). Step I3 stores it beside the installed authority file, before etcd
// activates anything. The installed file is never written, renamed, linked or removed here:
// it stays the node's authority until etcd's activation names another (Choose).
//
// Each successor has a file of its own, named by its hash:
//
//	<authority file>.successor-<SHA-256 of the authority, 64 hex digits>
//	<authority file>.successor-tmp-<16 hex digits>    a write that did not end
//	<authority file>.activation                       what etcd activated (successor_activated.go)
//
// So an attempt that died between I3 and I4 is never in the way of the next one, nothing has
// to be replaced, and the hash that etcd gives leads to one file, whatever lies beside it.
//
// Only an ask of I3 stores one (takeover_install.go), and no daemon has a controller that sends it. No start chooses yet.
const (
	successorInfix     = ".successor-"
	successorTempInfix = ".successor-tmp-"
	// maxSuccessorFiles bounds what attempts leave behind. A successor takes a file only
	// once an operator's attempt came as far as I3. Nothing is removed to make room: only
	// etcd knows which of them it will name, and here it is not asked.
	maxSuccessorFiles = 16
	maxFileName       = 255 // of Linux, and of UFS and ZFS on FreeBSD
)

var (
	// ErrSuccessorFile refuses a stored successor that is damaged, not canonical, not
	// private, no regular file, or not the authority of its name. It is kept as it is.
	ErrSuccessorFile = errors.New("normalnode: the stored successor authority cannot be used")
	// ErrInstalledFile: the installed authority file is gone or cannot be used. No start can choose a successor beside it.
	ErrInstalledFile = errors.New("normalnode: the installed authority file cannot be used")
	// ErrNotSuccessor refuses an authority that does not follow the installed one.
	ErrNotSuccessor = errors.New("normalnode: the authority is no successor of the installed one at this node")
	// ErrSuccessorRoom refuses one more successor beside maxSuccessorFiles others.
	ErrSuccessorRoom = errors.New("normalnode: too many stored successor authorities; an operator must look which can go")
	// ErrSuccessorUnsynced reports a failed sync of the directory or of a file that has its
	// name. Nothing more is stored or chosen until the next start: the system may answer the
	// next sync of what it lost with success. A new file whose bytes fail to sync is no such
	// case: it is removed before it has a name, and the next try writes another one.
	ErrSuccessorUnsynced = errors.New("normalnode: an authority file may not be durable")
)

// SuccessorFiles stores successor authorities beside one installed authority file, and
// chooses between them at a start (Choose). One process uses it at a time, the one that
// holds the node's lifetime lock.
type SuccessorFiles struct {
	name  string // the installed authority file
	local record.UUID
	mu    sync.Mutex // one Store at a time
	// unsynced is set by the first sync that failed.
	unsynced atomic.Bool

	refusedBase baseSeen // the last base whose content was refused, for refused
	refused     error

	// The three steps that a crash can fall between; of a test, else the system's.
	syncFile func(*os.File) error
	syncDir  func(string) error
	rename   func(from, to string) error
}

// NewSuccessorFiles is for the installed authority file name, at the node local.
func NewSuccessorFiles(name string, local record.UUID) (*SuccessorFiles, error) {
	if !filepath.IsAbs(name) || filepath.Clean(name) != name || name == "/" || !local.Valid() {
		return nil, fmt.Errorf("normalnode: successor authorities need a clean absolute authority file and a node")
	}
	// Found here and not at I3, when the old authority is closed already.
	if longer := len(successorInfix) + 2*len(record.Hash{}); len(filepath.Base(name))+longer > maxFileName || len(name)+longer >= unix.PathMax {
		return nil, fmt.Errorf("normalnode: %s leaves no room for the names of its successors: %w", name, unix.ENAMETOOLONG)
	}
	return &SuccessorFiles{name: name, local: local, syncFile: (*os.File).Sync, syncDir: syncDirectory, rename: os.Rename}, nil
}

// Store is what I3 does to the disk. It returns nil only when exactly next is in its file
// and the file and its name are synced. The same authority again is answered in the same
// way, after the same syncs: the process that wrote it may have ended before its own.
//
// predecessors are the hashes of the authorities that the attempt replaces. What could not
// be chosen after the activation (descends, follows) is refused here, while the attempt can
// still end without harm.
func (s *SuccessorFiles) Store(next record.NormalAuthority, predecessors []record.Hash) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	hash, raw, err := encodeSuccessor(next)
	if err != nil {
		return err
	}
	old, oldHash, err := s.installed()
	if err != nil {
		return err
	}
	if err := s.descends(old, oldHash, next, predecessors); err != nil {
		return err
	}
	if err := s.sweep(); err != nil {
		return err
	}
	if _, ok, err := s.load(hash); ok || err != nil {
		return err
	}
	if err := s.room(); err != nil {
		return err
	}
	if err := s.write(hash, raw); err != nil {
		return err
	}
	if _, ok, err := s.load(hash); err != nil || ok {
		return err
	}
	return fmt.Errorf("%w: %s is gone after it was written", ErrSuccessorFile, s.path(hash))
}

// Stored says whether the authority of that hash is in its file, and whether a start could choose it: the installed one that it
// follows is asked for too (finding F5 of the review of T12). If so all are synced, as by Store. It writes nothing.
func (s *SuccessorFiles) Stored(hash record.Hash, predecessors ...record.Hash) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	old, oldHash, err := s.installed()
	if err != nil {
		return false, err
	}
	next, ok, err := s.load(hash)
	if err != nil || !ok {
		return false, err
	}
	if len(predecessors) == 0 {
		err = s.follows(old, next)
	} else {
		err = s.descends(old, oldHash, next, predecessors)
	}
	return err == nil, err
}

// encodeSuccessor refuses what the loader would refuse for its size.
func encodeSuccessor(a record.NormalAuthority) (record.Hash, []byte, error) {
	raw, err := record.EncodeNormalAuthority(a)
	if err != nil {
		return record.Hash{}, nil, err
	}
	if len(raw) > maxAuthorityBytes {
		return record.Hash{}, nil, fmt.Errorf("%w: %d bytes", ErrNotSuccessor, len(raw))
	}
	hash, err := record.NormalAuthorityHash(a)
	return hash, raw, err
}

// installed is the authority file that the node has today. Without one nothing can be
// compared, so nothing is stored and nothing is chosen.
func (s *SuccessorFiles) installed() (record.NormalAuthority, record.Hash, error) {
	if s.unsynced.Load() {
		return record.NormalAuthority{}, record.Hash{}, fmt.Errorf("%w: an earlier sync failed; restart", ErrSuccessorUnsynced)
	}
	a, ok, err := loadAuthorityFile(s.name, s.syncNames)
	if err == nil && !ok {
		err = fmt.Errorf("installed authority: %s: %w", s.name, os.ErrNotExist)
	}
	if errors.Is(err, ErrSuccessorUnsynced) {
		return a, record.Hash{}, err
	}
	if err != nil {
		return a, record.Hash{}, fmt.Errorf("%w: %w", ErrInstalledFile, err)
	}
	hash, err := record.NormalAuthorityHash(a)
	return a, hash, err
}

func (s *SuccessorFiles) path(hash record.Hash) string {
	return SuccessorName(s.name, hash)
}

// load returns the stored successor of that hash. False with no error means that there is
// none. One that it returns is durable, bytes and name.
func (s *SuccessorFiles) load(hash record.Hash) (record.NormalAuthority, bool, error) {
	path := s.path(hash)
	// The directory is synced below, where a failure has its own name.
	a, ok, err := loadAuthorityFile(path, func(string) error { return nil })
	if err != nil {
		return a, false, fmt.Errorf("%w: %s: %w", ErrSuccessorFile, path, err)
	}
	if !ok {
		return a, false, nil
	}
	got, err := record.NormalAuthorityHash(a)
	if err != nil {
		return a, false, err
	}
	if got != hash {
		return a, false, fmt.Errorf("%w: %s holds the authority %x", ErrSuccessorFile, path, got[:6])
	}
	if err := s.syncBytes(path); err != nil {
		return a, false, err
	}
	return a, true, s.syncNames(filepath.Dir(path))
}

// write puts raw under the name of its hash. The bytes are synced before the name exists,
// so no crash leaves a part of them there. A rename and not a link, since a crash after a
// link leaves a file with two names, which the loader refuses. The caller has seen that the
// name is free; if another writer took it since, that one wrote the same bytes.
func (s *SuccessorFiles) write(hash record.Hash, raw []byte) error {
	temp, err := writePrivateTempAs(s.name+successorTempInfix, raw, s.syncFile)
	if err != nil {
		return err
	}
	if err := s.rename(temp, s.path(hash)); err != nil {
		return errors.Join(fmt.Errorf("successor authority: %w", err), os.Remove(temp))
	}
	return nil
}

func (s *SuccessorFiles) syncBytes(path string) error {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrSuccessorFile, path, err)
	}
	f := os.NewFile(uintptr(fd), path)
	defer func() { _ = f.Close() }()
	return s.synced(s.syncFile(f))
}

func (s *SuccessorFiles) syncNames(dir string) error { return s.synced(s.syncDir(dir)) }

func (s *SuccessorFiles) synced(err error) error {
	if err == nil {
		return nil
	}
	s.unsynced.Store(true)
	return fmt.Errorf("%w: %w", ErrSuccessorUnsynced, err)
}

// sweep removes the temporary files of writes that did not end. Nothing was ever answered
// for them. The removal is synced before the next one is written, so there is never more
// than one, whatever a power cut brings back.
func (s *SuccessorFiles) sweep() error { return s.sweepOf(successorTempInfix) }

// Room says whether one more successor could be stored now. A takeover asks it before it reserves
// anything: at I3, where the file is written, every right is closed already. It reads the directory only.
func (s *SuccessorFiles) Room() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unsynced.Load() {
		return fmt.Errorf("%w: an earlier sync failed; restart", ErrSuccessorUnsynced)
	}
	return s.room()
}

// room counts the damaged files too: they lie on the same disk.
func (s *SuccessorFiles) room() error {
	n := 0
	err := s.each(successorInfix, 2*len(record.Hash{}), func(os.DirEntry) error { n++; return nil })
	if err == nil && n >= maxSuccessorFiles {
		err = fmt.Errorf("%w: %d beside %s", ErrSuccessorRoom, n, s.name)
	}
	return err
}

// each calls do for every name of this authority file with that infix and as many
// lowercase hex digits after it.
func (s *SuccessorFiles) each(infix string, digits int, do func(os.DirEntry) error) error {
	entries, err := os.ReadDir(filepath.Dir(s.name))
	if err != nil {
		return fmt.Errorf("successor authority: %w", err)
	}
	for _, e := range entries {
		rest, ok := strings.CutPrefix(e.Name(), filepath.Base(s.name)+infix)
		if !ok || len(rest) != digits || strings.Trim(rest, "0123456789abcdef") != "" {
			continue
		}
		if err := do(e); err != nil {
			return fmt.Errorf("successor authority: %w", err)
		}
	}
	return nil
}

// HasSuccessorFiles says whether a takeover stored a successor beside the authority file
// name, whole or not. It reads names only, so a damaged one counts.
func HasSuccessorFiles(name string) (bool, error) {
	found := false
	s := &SuccessorFiles{name: name}
	err := s.each(successorInfix, 2*len(record.Hash{}), func(os.DirEntry) error { found = true; return nil })
	return found, err
}

// SuccessorName is the file of the successor with that hash beside the installed authority file, whether it is there or not. For a reader that is no
// daemon: it has to compare the hash itself.
func SuccessorName(installed string, hash record.Hash) string {
	return installed + successorInfix + hex.EncodeToString(hash[:])
}
