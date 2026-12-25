// Package oldspace removes the workspaces that earlier starts without trim left behind
// (task fl5; docs/spec/Durability/06-old-workspaces.md).
//
// Such a start builds its workspace from the whole journal and reads no other, so what a
// volume opens from is the journal. An old workspace goes only when all of this holds:
//
//   - its own marker says that it is a workspace of this volume under this very name;
//   - the pointer LAST names another one, from which a start proved that it can serve;
//   - no pointer REUSE is there, which would name the only way into a trimmed volume;
//   - nothing in it is anything else than files and directories of one file system.
//
// The marker is the permission to remove. A start that fails takes it back, so what it left
// stays for whoever looks into the failure, and so does all that has no marker: a workspace
// of an older program, a copy, a directory of a person.
//
// Every function works on the volume's directory of workspaces, and its caller holds the
// volume's lock. Whether the journal is whole the caller must know; nothing here reads it.
package oldspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/keptstore"
	"git.buetow.org/homelabfs/internal/vfs"
)

const (
	// Marker is the name of the marker in a workspace.
	Marker = "WORKSPACE"
	// Pointer names the workspace of the last start that could serve.
	Pointer = "LAST"

	step     = 64 // names that are removed or looked at between two pauses
	maxDepth = 16 // a workspace has 4 levels
	maxFile  = 4 << 10
)

// parts are the directories that a start makes in its workspace.
var parts = []string{"data", "journal", "progress"}

// FS is the directory of workspaces.
type FS interface {
	vfs.FS
	vfs.Discovery
}

// Pause is called after each step with the time that the step took.
type Pause func(context.Context, time.Duration) error

// Kept is a directory that stays, and why.
type Kept struct{ Name, Why string }

// Gone is what a removal gave back.
type Gone struct{ Files, Bytes uint64 }

// note is the whole contents of the marker or the pointer. It is compared and never parsed.
func note(kind, volume, id string) []byte {
	raw, err := json.Marshal(struct {
		Format    int    `json:"format_version"`
		Kind      string `json:"kind"`
		Volume    string `json:"volume_id"`
		Workspace string `json:"workspace_id"`
	}{1, kind, volume, id})
	if err != nil {
		panic(err) // strings and a number
	}
	return append(raw, '\n')
}

func markerOf(volume, id string) []byte  { return note("homelabfs-workspace", volume, id) }
func pointerTo(volume, id string) []byte { return note("homelabfs-last-workspace", volume, id) }

// Mark writes the marker of the new, still empty workspace id, durably.
func Mark(ctx context.Context, f FS, volume, id string) error {
	name := path.Join(id, Marker)
	return vfs.PublishFile(ctx, f, name+".tmp", name, markerOf(volume, id), nil)
}

// Unmark takes the marker back, durably: the workspace is never removed after that.
func Unmark(ctx context.Context, f FS, id string) error {
	if err := f.Unlink(ctx, path.Join(id, Marker)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return f.SyncDir(ctx, id)
}

// Proven makes the pointer name id, from which a start can serve. The names in id are synced
// first; its contents are not, for no start reads them.
func Proven(ctx context.Context, f FS, volume, id string) error {
	for _, d := range append(slices.Clone(parts), ".") {
		if err := f.SyncDir(ctx, path.Join(id, d)); err != nil {
			return err
		}
	}
	return vfs.PublishFile(ctx, f, Pointer+".tmp", Pointer, pointerTo(volume, id), nil)
}

// List says which workspaces may go and which stay. serving is the caller's own, "" before
// it has one; with it the pointer must name that one. The workspace that the pointer names is
// in neither list. An error means that nothing may go.
func List(ctx context.Context, f FS, volume, serving string) (old []string, kept []Kept, err error) {
	last, names, err := look(ctx, f, volume)
	if err != nil {
		return nil, nil, err
	}
	if serving != "" && last != serving {
		return nil, nil, fmt.Errorf("the pointer %s names %q and not the workspace in use, %s", Pointer, last, serving)
	}
	for _, id := range names {
		if id == last {
			continue
		}
		why := ""
		if last == "" {
			why = "no start is known that could serve from another one"
		} else if err := marked(ctx, f, volume, id); err != nil {
			why = err.Error()
		}
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		if why != "" {
			kept = append(kept, Kept{id, why})
			continue
		}
		old = append(old, id)
	}
	return old, kept, nil
}

// look returns the workspace that the pointer names, "" for none, and all directories.
func look(ctx context.Context, f FS, volume string) (last string, names []string, err error) {
	switch _, err := f.Stat(ctx, keptstore.Pointer); {
	case err == nil:
		return "", nil, fmt.Errorf("%s is there: a trimmed volume opens from what it names", keptstore.Pointer)
	case !errors.Is(err, fs.ErrNotExist):
		return "", nil, err
	}
	dir, err := f.OpenDir(ctx, ".")
	if err != nil {
		return "", nil, err
	}
	defer func() { err = errors.Join(err, dir.Close()) }()
	for {
		page, readErr := dir.ReadDir(ctx, step)
		for _, e := range page {
			if e.Info.Mode.IsDir() {
				names = append(names, e.Name)
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return "", nil, readErr
		}
	}
	slices.Sort(names)
	raw, err := read(ctx, f, Pointer)
	if errors.Is(err, fs.ErrNotExist) {
		return "", names, nil
	}
	if err != nil {
		return "", nil, err
	}
	for _, id := range names {
		if string(raw) == string(pointerTo(volume, id)) {
			return id, names, nil
		}
	}
	return "", nil, fmt.Errorf("the pointer %s names no workspace that is there", Pointer)
}

// read returns a small file's contents.
func read(ctx context.Context, f FS, name string) (raw []byte, err error) {
	file, err := f.Open(ctx, name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	raw = make([]byte, maxFile)
	n, err := file.ReadAt(ctx, raw, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return raw[:n], nil
}

// marked returns why id is not a workspace that may go, or nil. It knows id by its marker,
// and the top of it must be what a start makes.
func marked(ctx context.Context, f FS, volume, id string) error {
	if u, err := fsapi.ParseUUID(id); err != nil || u.String() != id {
		return errors.New("its name is not one that a start gives")
	}
	raw, err := read(ctx, f, path.Join(id, Marker))
	if errors.Is(err, fs.ErrNotExist) {
		return errors.New("it has no marker: its start failed, or an older program made it")
	}
	if err != nil {
		return fmt.Errorf("its marker: %w", err)
	}
	if string(raw) != string(markerOf(volume, id)) {
		return errors.New("its marker is of another workspace")
	}
	page, err := entries(ctx, f, id)
	if err != nil {
		return err
	}
	for _, e := range page {
		made := e.Info.Mode.IsDir() && slices.Contains(parts, e.Name) || e.Info.Mode.IsRegular() && (e.Name == Marker || e.Name == Marker+".tmp")
		if !made {
			return fmt.Errorf("%s in it is not of a start", e.Name)
		}
	}
	return nil
}

// entries is the first step names of dir. The first page of a directory is enough for the
// top of a workspace, and for a removal, which begins again after each page.
func entries(ctx context.Context, f FS, dir string) (page []vfs.Entry, err error) {
	d, err := f.OpenDir(ctx, dir)
	if err != nil {
		return nil, err
	}
	page, err = d.ReadDir(ctx, step)
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return page, errors.Join(err, d.Close())
}
