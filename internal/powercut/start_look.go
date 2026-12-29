package powercut

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"git.buetow.org/homelabfs/internal/keptstore"
	"git.buetow.org/homelabfs/internal/oldspace"
)

// Space is one directory in the volume's workspaces.
type Space struct {
	ID string `json:"id"`
	// Marker is the name of its marker, "" for none; Number is what stands in it.
	Marker string `json:"marker"`
	Number uint64 `json:"number"`
	// Progress: it has the empty directory whose absence says that a removal began.
	Progress bool `json:"progress"`
	// Files and Bytes are all that is in it but its marker.
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
}

// Look is what lies in the workspaces while no daemon runs.
type Look struct {
	Last  string `json:"last"`  // the workspace that LAST names, "" for none
	Reuse string `json:"reuse"` // the one that REUSE names
	// First is the first frame that the journal still has.
	First  uint64  `json:"first"`
	Spaces []Space `json:"spaces"`
}

func (l Look) of(id string) (Space, bool) {
	i := slices.IndexFunc(l.Spaces, func(s Space) bool { return s.ID == id })
	if i < 0 {
		return Space{}, false
	}
	return l.Spaces[i], true
}

var markers = []string{oldspace.Starting, oldspace.Marker, oldspace.Stopped, oldspace.Removing}

func workspacesOf(dir string) string { return filepath.Join(daemonVolume(dir), "workspaces") }

// lookAt reads the workspaces of the volume of a daemon in dir. It opens nothing for writing.
func lookAt(dir string) (l Look, err error) {
	at := workspacesOf(dir)
	if l.Last, err = lastOf(dir); err != nil {
		return l, err
	}
	raw, err := os.ReadFile(filepath.Join(at, keptstore.Pointer))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return l, err
	}
	l.Reuse = strings.TrimSpace(string(raw))
	if l.First, err = firstFrame(daemonVolume(dir)); err != nil {
		return l, err
	}
	entries, err := os.ReadDir(at)
	for _, e := range entries {
		if e.IsDir() {
			s, bad := spaceAt(at, e.Name())
			err = errors.Join(err, bad)
			l.Spaces = append(l.Spaces, s)
		}
	}
	return l, err
}

func spaceAt(at, id string) (s Space, err error) {
	s.ID = id
	dir := filepath.Join(at, id)
	err = filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		in, _ := filepath.Rel(dir, p)
		if e.IsDir() {
			s.Progress = s.Progress || in == "progress"
			return nil
		}
		if slices.Contains(markers, in) {
			s.Marker = strings.TrimPrefix(s.Marker+"+"+in, "+")
			s.Number, err = numberOf(p)
			return err
		}
		info, err := e.Info()
		if err == nil {
			s.Files++
			s.Bytes += info.Size()
		}
		return err
	})
	return s, err
}

// markOf is what a marker and LAST hold.
type markOf struct {
	Workspace string `json:"workspace_id"`
	Number    uint64 `json:"start"`
}

func numberOf(path string) (uint64, error) {
	var m markOf
	raw, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(raw, &m)
	}
	return m.Number, err
}

// lastOf is the workspace that LAST names, "" without one.
func lastOf(dir string) (string, error) {
	var m markOf
	raw, err := os.ReadFile(filepath.Join(workspacesOf(dir), oldspace.Pointer))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err == nil {
		err = json.Unmarshal(raw, &m)
	}
	return m.Workspace, err
}

// has says whether a name is in the volume's workspaces.
func has(dir string, name ...string) bool {
	_, err := os.Lstat(filepath.Join(append([]string{workspacesOf(dir)}, name...)...))
	return err == nil
}

// objects counts the objects of a workspace, and the groups in which they lie. What goes or
// comes meanwhile is in the count or not.
func objects(dir, id string) (n, groups int) {
	at := filepath.Join(workspacesOf(dir), id, "data", "objects")
	in, _ := os.ReadDir(at)
	for _, g := range in {
		names, _ := os.ReadDir(filepath.Join(at, g.Name()))
		n += len(names)
	}
	return n, len(in)
}

// fresh is the directory that is in the workspaces and was not in before, "" if none is.
func fresh(dir string, before Look) string {
	in, _ := os.ReadDir(workspacesOf(dir))
	for _, e := range in {
		if _, old := before.of(e.Name()); e.IsDir() && !old {
			return e.Name()
		}
	}
	return ""
}

// indexHead is the beginning of a workspace's index: its two meta pages, of which each
// commit writes one.
func indexHead(dir, id string) []byte {
	f, err := os.Open(filepath.Join(workspacesOf(dir), id, "data", "index.db"))
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	b := make([]byte, 2*os.Getpagesize())
	n, _ := f.ReadAt(b, 0)
	return b[:n]
}

// indexCommitted says that the index has a commit that head does not have.
func indexCommitted(dir, id string, head []byte) bool {
	now := indexHead(dir, id)
	return len(now) > 0 && !bytes.Equal(now, head)
}

// inode tells a file from the one that took its name.
func inode(path string) uint64 {
	info, err := os.Lstat(path)
	if err != nil {
		return 0
	}
	return uint64(info.Sys().(*syscall.Stat_t).Ino)
}
