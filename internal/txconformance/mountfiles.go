//go:build unix

package txconformance

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// The names of FileOp.Do.
const (
	OpSeed   = "seed"  // makes Path, of this kind, owner, mode, and bytes or target; done by whoever runs the test
	OpWalk   = "walk"  // every entry below Path, seen by whoever runs the test
	OpRead   = "read"  // opens and reads
	OpWrite  = "write" // cuts the file to nothing, writes Data and syncs
	OpChmod  = "chmod"
	OpUnlink = "unlink"
	OpRmdir  = "rmdir"
	OpRename = "rename" // from Path to Target, both below the root of the mount
	OpOpen   = "open"   // gives a Handle
	OpHeld   = "held"   // reads through a Handle
	OpClose  = "close"  // and waits until the client's hidden names of the file are gone
	OpExdev  = "exdev"  // CrossMountPOSIX between Path at both mounts
	OpWatch  = "watch"  // looks at Path until Target is there, see watch
)

// FileOp is one ordinary operation through one of two mounts, by the user UID and GID; those two are the owner in OpSeed.
type FileOp struct {
	Do     string     `json:"do"`
	Mount  int        `json:"mount"`
	Path   string     `json:"path"` // below the root of the mount
	UID    uint32     `json:"uid"`
	GID    uint32     `json:"gid"`
	Kind   fsapi.Kind `json:"kind,omitempty"`
	Mode   uint16     `json:"mode,omitempty"`
	Data   []byte     `json:"data,omitempty"`
	Target string     `json:"target,omitempty"`
	Handle uint64     `json:"handle,omitempty"`
}

// FileEntry is what one look at a mount shows of a name.
type FileEntry struct {
	Path     string     `json:"path"` // below that of the walk
	File     uint64     `json:"file"` // the number that the mount gives the file (st_ino)
	Kind     fsapi.Kind `json:"kind"`
	UID      uint32     `json:"uid"`
	GID      uint32     `json:"gid"`
	Mode     uint16     `json:"mode"`
	Nlink    uint64     `json:"nlink"`
	Hash     []byte     `json:"hash,omitempty"`
	Contents string     `json:"contents,omitempty"` // of a symlink
}

// FileAnswer is the answer to a FileOp.
type FileAnswer struct {
	Error   string      `json:"error,omitempty"`
	Data    []byte      `json:"data,omitempty"`
	Handle  uint64      `json:"handle,omitempty"`
	Entries []FileEntry `json:"entries,omitempty"`
	Results []Result    `json:"results,omitempty"`
}

// Mounts are two mounts of one volume.
type Mounts interface {
	Do(FileOp) (FileAnswer, error)
}

// HiddenName begins the name under which an NFS client keeps a removed file that it still has open.
const HiddenName = ".nfs"

// Folders are the two mounts as folders of this machine.
type Folders struct {
	Roots [2]string
	open  map[uint64]*os.File
	last  uint64
}

// Do is Mounts.
func (f *Folders) Do(op FileOp) (FileAnswer, error) {
	if op.Mount != 0 && op.Mount != 1 || op.Path != "" && !filepath.IsLocal(op.Path) {
		return FileAnswer{}, fmt.Errorf("no such place: mount %d, %q", op.Mount, op.Path)
	}
	if op.Do == OpSeed || op.Do == OpWalk || op.Do == OpExdev || op.Do == OpWatch {
		return f.do(op, filepath.Join(f.Roots[op.Mount], op.Path))
	}
	back, err := becomes(op.UID, op.GID)
	if err != nil {
		return FileAnswer{}, err
	}
	a, err := f.do(op, filepath.Join(f.Roots[op.Mount], op.Path))
	return a, errors.Join(err, back())
}

// becomes gives the whole process the rights of a user, and back returns those that it had. NFS sends the user with each call.
func becomes(uid, gid uint32) (back func() error, err error) {
	wasUID, wasGID := os.Geteuid(), os.Getegid()
	if int(uid) == wasUID && int(gid) == wasGID {
		return func() error { return nil }, nil
	}
	groups, err := os.Getgroups()
	if err != nil {
		return nil, err
	}
	back = func() error {
		return errors.Join(syscall.Seteuid(wasUID), syscall.Setegid(wasGID), syscall.Setgroups(groups)) // the user first, who may set the rest
	}
	if err := errors.Join(syscall.Setgroups([]int{int(gid)}), syscall.Setegid(int(gid)), syscall.Seteuid(int(uid))); err != nil {
		return nil, errors.Join(err, back())
	}
	return back, nil
}

func (f *Folders) do(op FileOp, path string) (a FileAnswer, err error) {
	switch op.Do {
	case OpSeed:
		err = seedFile(op, path)
	case OpWalk:
		a.Entries, err = walkFiles(path)
	case OpRead:
		a.Data, err = os.ReadFile(path) //nolint:gosec // below a root that the test gave
	case OpWrite:
		err = writeFile(path, op.Data)
	case OpChmod:
		err = os.Chmod(path, fs.FileMode(op.Mode))
	case OpUnlink:
		err = syscall.Unlink(path)
	case OpRmdir:
		err = syscall.Rmdir(path)
	case OpRename:
		if !filepath.IsLocal(op.Target) {
			return a, fmt.Errorf("no such place: %q", op.Target)
		}
		err = os.Rename(path, filepath.Join(f.Roots[op.Mount], op.Target))
	case OpOpen:
		a.Handle, err = f.opens(path)
	case OpHeld, OpClose:
		h := f.open[op.Handle]
		if h == nil {
			return a, fsapi.Stale
		}
		if op.Do == OpHeld {
			a.Data, err = io.ReadAll(io.NewSectionReader(h, 0, 1<<20))
			break
		}
		delete(f.open, op.Handle)
		err = errors.Join(h.Close(), noHidden(filepath.Dir(h.Name())))
	case OpExdev:
		a.Results = CrossMountPOSIX(filepath.Join(f.Roots[0], op.Path), filepath.Join(f.Roots[1], op.Path))
	case OpWatch:
		if !filepath.IsLocal(op.Target) {
			return a, fmt.Errorf("no such place: %q", op.Target)
		}
		a.Data, err = watch(path, filepath.Join(f.Roots[op.Mount], op.Target))
	default:
		err = fmt.Errorf("no operation %q", op.Do)
	}
	return a, err
}

func (f *Folders) opens(path string) (uint64, error) {
	h, err := os.Open(path) //nolint:gosec // below a root that the test gave
	if err != nil {
		return 0, err
	}
	if f.open == nil {
		f.open = map[uint64]*os.File{}
	}
	f.last++
	f.open[f.last] = h
	return f.last, nil
}

// noHidden waits until the client has removed the names that it kept for closed files, which it does behind the close.
func noHidden(dir string) error {
	for end := time.Now().Add(time.Minute); ; time.Sleep(50 * time.Millisecond) {
		names, err := filepath.Glob(filepath.Join(dir, HiddenName+"*"))
		if err != nil || len(names) == 0 {
			return err
		}
		if time.Now().After(end) {
			return fmt.Errorf("still there after the close: %v", names)
		}
	}
}

// What a watched folder has: one thing with the name that MovedName gives a number, which only grows, never two or none, and SavedName, a file that
// others replace by a whole one with a higher number. SavedText is what it says.
const (
	SavedName   = "saved"
	movedPrefix = "moved-"
	savedLines  = 50
)

// MovedName is the name behind move n.
func MovedName(n int) string { return movedPrefix + strconv.Itoa(n) }

// SavedText is the whole file number n.
func SavedText(n int) []byte { return bytes.Repeat(fmt.Appendf(nil, "%08d\n", n), savedLines) }

// readsWhole reads a file that others may replace meanwhile. NFS gives no name to a removed file, so a reader that had it open may be told that it is
// gone (ESTALE; docs/design/Lab-mount.md, "An open file of the other guest"). The name has the new file then, so it asks again, and gone counts that.
func readsWhole(path string) (text []byte, gone int, err error) {
	for ; gone < 10; gone++ {
		if text, err = os.ReadFile(path); !errors.Is(err, syscall.ESTALE) { //nolint:gosec // below a root that the test gave
			break
		}
	}
	return text, gone, err
}

// watch looks at dir until stop is there, and says how often it did and which numbers it saw.
func watch(dir, stop string) ([]byte, error) {
	looks, last, seen, gone, place, moves := 0, -1, 0, 0, -1, 0
	for {
		_, err := os.Lstat(stop)
		over := err == nil // one more look behind the last change
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		var here []string
		for _, e := range entries {
			if at, ok := strings.CutPrefix(e.Name(), movedPrefix); ok {
				here = append(here, at)
			}
		}
		if len(here) != 1 {
			return nil, fmt.Errorf("look %d: a list of the folder shows the places %v of one thing", looks, here)
		}
		at, err := strconv.Atoi(here[0])
		if err != nil || at < place {
			return nil, fmt.Errorf("look %d: place %q behind %d", looks, here[0], place)
		}
		if at > place {
			place, moves = at, moves+1
		}
		text, again, err := readsWhole(filepath.Join(dir, SavedName))
		gone += again
		if err != nil {
			return nil, fmt.Errorf("look %d: a file that is replaced as a whole: %w", looks, err)
		}
		n, err := strconv.Atoi(string(text[:min(8, len(text))]))
		if err != nil || !bytes.Equal(text, SavedText(n)) || n < last {
			return nil, fmt.Errorf("look %d: number %d behind %d, %d bytes: %w", looks, n, last, len(text), err)
		}
		if n > last {
			last, seen = n, seen+1
		}
		if looks++; over {
			return fmt.Appendf(nil, "%d looks, %d places up to %d, %d files up to %d, %d read again", looks, moves, place, seen, last, gone), nil
		}
	}
}

func seedFile(op FileOp, path string) error {
	var err error
	switch op.Kind {
	case fsapi.Directory:
		err = os.Mkdir(path, 0o700)
	case fsapi.Symlink:
		err = os.Symlink(op.Target, path)
	default:
		err = writeFile(path, op.Data)
	}
	if err == nil && (int(op.UID) != os.Geteuid() || int(op.GID) != os.Getegid()) {
		err = os.Lchown(path, int(op.UID), int(op.GID))
	}
	if err == nil && op.Kind != fsapi.Symlink {
		err = os.Chmod(path, fs.FileMode(op.Mode))
	}
	return err
}

func writeFile(path string, data []byte) error {
	w, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600) //nolint:gosec // below a root that the test gave
	if err != nil {
		return err
	}
	_, err = w.Write(data)
	return errors.Join(err, w.Sync(), w.Close())
}

func walkFiles(root string) ([]FileEntry, error) {
	var all []FileEntry
	err := filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
		if err != nil || path == root {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return fmt.Errorf("%s: no stat", path)
		}
		e := FileEntry{Path: strings.TrimPrefix(path, root+"/"), File: st.Ino, UID: st.Uid, GID: st.Gid, Mode: uint16(st.Mode & 0o7777), Nlink: uint64(st.Nlink)} //nolint:unconvert // the widths differ by platform
		switch {
		case info.IsDir():
			e.Kind = fsapi.Directory
		case info.Mode().IsRegular():
			e.Kind = fsapi.Regular
			data, err := os.ReadFile(path) //nolint:gosec // below a root that the test gave
			if err != nil {
				return err
			}
			hash := sha256.Sum256(data)
			e.Hash = hash[:]
		case info.Mode()&fs.ModeSymlink != 0:
			e.Kind, e.Mode = fsapi.Symlink, 0o777 // nothing asks for it, and each system makes one of its own
			if e.Contents, err = os.Readlink(path); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%s: %s", path, info.Mode())
		}
		all = append(all, e)
		return nil
	})
	return all, err
}

// ServeMounts answers each line of in, a FileOp, with a line of out, a FileAnswer, until in ends.
func ServeMounts(m Mounts, in io.Reader, out io.Writer) error {
	lines := json.NewDecoder(in)
	lines.DisallowUnknownFields()
	for {
		var op FileOp
		if err := lines.Decode(&op); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		a, err := m.Do(op)
		if err != nil {
			a = FileAnswer{Error: err.Error()}
		}
		if err := json.NewEncoder(out).Encode(a); err != nil {
			return err
		}
	}
}

// RemoteMounts are the mounts of another machine, at the other end of ServeMounts.
type RemoteMounts struct {
	out *json.Encoder
	in  *json.Decoder
}

// NewRemoteMounts takes the input and the output of a ServeMounts.
func NewRemoteMounts(in io.Writer, out io.Reader) *RemoteMounts {
	return &RemoteMounts{json.NewEncoder(in), json.NewDecoder(bufio.NewReader(out))}
}

// Do is Mounts.
func (r *RemoteMounts) Do(op FileOp) (a FileAnswer, err error) {
	if err := r.out.Encode(op); err != nil {
		return a, err
	}
	if err := r.in.Decode(&a); err != nil {
		return a, fmt.Errorf("the other end of the mounts: %w", err)
	}
	if a.Error != "" {
		return a, errors.New(a.Error)
	}
	return a, nil
}
