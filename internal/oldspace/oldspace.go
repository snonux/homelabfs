// Package oldspace removes the workspaces that earlier starts without trim left behind
// (task fl5; docs/spec/Durability/06-old-workspaces.md).
//
// Such a start builds its workspace from the whole journal and reads no other, so what a
// volume opens from is the journal. An old workspace goes only when all of this holds:
//
//   - its own marker says that it is a workspace of this volume under this very name;
//   - the pointer LAST names another one, from which a start proved that it can serve;
//   - its marker's name says that it ended well: it stopped cleanly, or never served. One that
//     was killed while it served stays until a later one stopped cleanly or was killed too, or
//     until a start has no room;
//   - no pointer REUSE is there, which would name the only way into a trimmed volume;
//   - nothing in it is anything else than files and directories of one mount.
//
// The marker is the permission to remove. A start that fails takes it back, so what it left
// stays for whoever looks into the failure, and so does all that has no marker: a workspace
// of an older program, a copy, a directory of a person.
//
// Every function works on the volume's directory of workspaces, and its caller holds the
// volume's lock. Whether the journal is whole, and whether it has all that an old workspace
// knows, the caller must ask; nothing here reads it.
package oldspace

import (
	"bytes"
	"cmp"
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

// The marker of a workspace is one file, whose name says how far the workspace came. It
// changes by a rename, so there is always exactly one. A full disk can refuse that; how a
// removal begins then, see begin.
const (
	// Starting: its start has not served yet.
	Starting = "STARTING"
	// Marker: it serves, or it ended without a clean stop: killed, a panic, a hang.
	Marker = "WORKSPACE"
	// Stopped: its daemon stopped, and nothing failed until the very end.
	Stopped = "STOPPED"
	// Removing: all questions were answered, and its removal began. It is also the state of a
	// workspace whose marker has another name and that has no directory "progress".
	Removing = "REMOVING"
)

const (
	// Pointer names the workspace of the last start that could serve.
	Pointer = "LAST"

	markerKind  = "homelabfs-workspace"
	pointerKind = "homelabfs-last-workspace"

	// sign is the part in which no start ever puts anything, so that it goes in one step, for
	// which a full disk needs no space. Without it a marked workspace is one whose removal began.
	sign = "progress"

	step     = 64 // names that are removed or looked at between two pauses
	maxDepth = 16 // a workspace has 4 levels
	maxFile  = 4 << 10
)

var (
	// parts are the directories that a start makes in its workspace.
	parts  = []string{"data", "journal", sign}
	states = []string{Starting, Marker, Stopped, Removing}
)

// FS is the directory of workspaces.
type FS interface {
	vfs.FS
	vfs.Discovery
	vfs.Places
}

// Pause is called after each step with the time that the step took.
type Pause func(context.Context, time.Duration) error

// Workspace is a marked one. Number counts the starts of the volume, so a later one has the
// higher number.
type Workspace struct {
	ID     string
	State  string // the name of its marker, or Removing when its removal began without the rename
	Number uint64
}

// Kept is a directory that stays, and why.
type Kept struct{ Name, Why string }

// Gone is what a removal gave back.
type Gone struct {
	Files, Bytes uint64
	Begun        bool // a name in it changed; what still has its marker goes on with the next removal
}

// Plan says what may go, oldest first, and what stays.
type Plan struct {
	Free []Workspace
	// Killed did not stop cleanly, and nothing has freed it yet: it goes only for a start that
	// has no room. Empty for a caller that serves.
	Killed []Workspace
	Kept   []Kept
}

// note is the contents of the marker and the pointer.
type note struct {
	Format    int    `json:"format_version"`
	Kind      string `json:"kind"`
	Volume    string `json:"volume_id"`
	Workspace string `json:"workspace_id"`
	Number    uint64 `json:"start"`
}

func (n note) bytes() []byte {
	raw, err := json.Marshal(n)
	if err != nil {
		panic(err) // strings and numbers
	}
	return append(raw, '\n')
}

// numberIn returns the number of a note about id, and false for all that is not exactly such a
// note: another volume or name, a torn one, one more byte.
func numberIn(raw []byte, kind, volume, id string) (uint64, bool) {
	var n note
	if json.Unmarshal(raw, &n) != nil || n.Number == 0 {
		return 0, false
	}
	return n.Number, bytes.Equal(raw, note{1, kind, volume, id, n.Number}.bytes())
}

// Mark writes the marker of the new, still empty workspace id, durably, with a higher number
// than all that are there.
func Mark(ctx context.Context, f FS, volume, id string) error {
	return mark(ctx, f, volume, id, Starting)
}

// MarkStopped is StoppedCleanly for an id that lost its marker because the disk refused to
// change it, and not for a failure.
func MarkStopped(ctx context.Context, f FS, volume, id string) error {
	return mark(ctx, f, volume, id, Stopped)
}

func mark(ctx context.Context, f FS, volume, id, state string) error {
	number, err := nextNumber(ctx, f, volume)
	if err != nil {
		return err
	}
	return vfs.PublishFile(ctx, f, path.Join(id, Starting+".tmp"), path.Join(id, state), note{1, markerKind, volume, id, number}.bytes(), nil)
}

func nextNumber(ctx context.Context, f FS, volume string) (uint64, error) {
	names, err := directories(ctx, f)
	if err != nil {
		return 0, err
	}
	// A pointer that cannot be read is no reason not to start; the start writes it anew.
	last, _ := pointed(ctx, f, volume, names)
	high := last.Number
	for _, id := range names {
		// One that cannot be read never goes, so its number does not matter.
		if w, err := inspect(ctx, f, volume, id); err == nil {
			high = max(high, w.Number)
		}
	}
	return high + 1, ctx.Err()
}

// Unmark takes the marker back, durably: the workspace is never removed after that.
func Unmark(ctx context.Context, f FS, id string) error {
	for _, state := range []string{Starting, Marker, Stopped} {
		if err := f.Unlink(ctx, path.Join(id, state)); err != nil && !missing(err) {
			return err
		}
	}
	return f.SyncDir(ctx, id)
}

// Proven makes the pointer name id, from which a start can serve. The names in id are synced
// first; its contents are not, for no start reads them.
func Proven(ctx context.Context, f FS, volume, id string) error {
	w, err := inspect(ctx, f, volume, id)
	if err != nil {
		return err
	}
	for _, d := range append(slices.Clone(parts), ".") {
		if err := f.SyncDir(ctx, path.Join(id, d)); err != nil {
			return err
		}
	}
	return vfs.PublishFile(ctx, f, Pointer+".tmp", Pointer, note{1, pointerKind, volume, id, w.Number}.bytes(), nil)
}

// Serves says durably that id serves from now on. It comes after Proven, also after one that
// failed: then a later start sees a workspace that served and is newer than the pointer's, and
// removes nothing. If it fails, Unmark must follow: Starting would say that id never served.
func Serves(ctx context.Context, f FS, id string) error { return rename(ctx, f, id, Starting, Marker) }

// StoppedCleanly frees id. Only a stop without any failure may call it.
func StoppedCleanly(ctx context.Context, f FS, id string) error {
	return rename(ctx, f, id, Marker, Stopped)
}

func rename(ctx context.Context, f FS, id, from, to string) error {
	if err := f.Rename(ctx, path.Join(id, from), path.Join(id, to)); err != nil {
		return err
	}
	return f.SyncDir(ctx, id)
}

// List says which workspaces may go and which stay. serving is the caller's own, "" before
// it has one; with it the pointer must name that one. The workspace that the pointer names is
// in no list. An error means that nothing may go.
func List(ctx context.Context, f FS, volume, serving string) (p Plan, err error) {
	last, names, err := look(ctx, f, volume)
	if err != nil {
		return p, err
	}
	if serving != "" && last.ID != serving {
		return p, fmt.Errorf("the pointer %s names %q and not the workspace in use, %s", Pointer, last.ID, serving)
	}
	var marked []Workspace
	stopped := uint64(0) // the last start that is known to have stopped cleanly
	for _, id := range names {
		w, err := inspect(ctx, f, volume, id)
		if ctx.Err() != nil {
			return Plan{}, ctx.Err()
		}
		if err == nil && w.State == Stopped {
			stopped = max(stopped, w.Number)
		}
		switch {
		case id == last.ID:
		case last.ID == "":
			p.Kept = append(p.Kept, Kept{id, "no start is known that could serve from another one"})
		case err != nil:
			p.Kept = append(p.Kept, Kept{id, err.Error()})
		case serving == "" && w.Number >= last.Number && (w.State == Marker || w.State == Stopped):
			return Plan{}, fmt.Errorf("%s served after the workspace that %s names, %s: which one served last is not known for sure", id, Pointer, last.ID)
		default:
			marked = append(marked, w)
		}
	}
	slices.SortFunc(marked, func(a, b Workspace) int { return cmp.Compare(a.Number, b.Number) })
	p.sort(marked, stopped, serving != "")
	return p, nil
}

// sort divides the marked ones. A killed one is free once a later one stopped cleanly. Beside
// a daemon that serves only the newest of the others stays, which bounds what a node leaves
// that is killed again and again; before a start they are named apart.
func (p *Plan) sort(marked []Workspace, stopped uint64, serving bool) {
	newest := uint64(0)
	for _, w := range marked {
		if w.State == Marker {
			newest = max(newest, w.Number)
		}
	}
	for _, w := range marked {
		switch {
		case w.State != Marker || w.Number < stopped || serving && w.Number < newest:
			p.Free = append(p.Free, w)
		case serving:
			p.Kept = append(p.Kept, Kept{w.ID, "it did not stop cleanly: evidence until a later start has stopped cleanly or was killed too, or has no room"})
		default:
			p.Killed = append(p.Killed, w)
		}
	}
}

// look returns the workspace that the pointer names, none without a pointer, and the names of
// all directories.
func look(ctx context.Context, f FS, volume string) (last Workspace, names []string, err error) {
	switch _, err := f.Stat(ctx, keptstore.Pointer); {
	case err == nil:
		return last, nil, fmt.Errorf("%s is there: a trimmed volume opens from what it names", keptstore.Pointer)
	case !errors.Is(err, fs.ErrNotExist):
		return last, nil, err
	}
	if names, err = directories(ctx, f); err != nil {
		return last, nil, err
	}
	last, err = pointed(ctx, f, volume, names)
	return last, names, err
}

func directories(ctx context.Context, f FS) (names []string, err error) {
	dir, err := f.OpenDir(ctx, ".")
	if err != nil {
		return nil, err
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
			slices.Sort(names)
			return names, nil
		}
		if readErr != nil {
			return nil, readErr
		}
	}
}

// pointed is what the pointer names: its name and number.
func pointed(ctx context.Context, f FS, volume string, names []string) (w Workspace, err error) {
	file, err := f.Open(ctx, Pointer, os.O_RDONLY, 0)
	if missing(err) {
		return w, nil
	}
	raw, err := contents(ctx, file, err)
	if err != nil {
		return w, err
	}
	for _, id := range names {
		if n, ok := numberIn(raw, pointerKind, volume, id); ok {
			return Workspace{ID: id, Number: n}, nil
		}
	}
	return w, fmt.Errorf("the pointer %s names no workspace that is there", Pointer)
}

// contents reads and closes a small file. openErr is what opening it gave.
func contents(ctx context.Context, file vfs.File, openErr error) (raw []byte, err error) {
	if openErr != nil {
		return nil, openErr
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	raw = make([]byte, maxFile)
	n, err := file.ReadAt(ctx, raw, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return raw[:n], nil
}

// inspect knows id by its marker. An error says why it is not a workspace that may ever go.
func inspect(ctx context.Context, f FS, volume, id string) (w Workspace, err error) {
	root, err := f.Place(ctx)
	if err != nil {
		return w, err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	if u, err := fsapi.ParseUUID(id); err != nil || u.String() != id {
		return w, errors.New("its name is not one that a start gives")
	}
	top, err := root.Enter(ctx, id)
	if err != nil {
		return w, err
	}
	defer func() { err = errors.Join(err, top.Close()) }()
	return inspectTop(ctx, top, volume, id)
}

// inspectTop reads the marker in top, which must hold nothing but what a start makes.
func inspectTop(ctx context.Context, top vfs.Place, volume, id string) (w Workspace, err error) {
	page, err := entries(ctx, top)
	if err != nil {
		return w, fmt.Errorf("its marker cannot be looked for: %w", err)
	}
	for _, e := range page {
		switch {
		case e.Info.Mode.IsRegular() && slices.Contains(states, e.Name):
			if w.State != "" {
				return w, fmt.Errorf("it has two markers, %s and %s", w.State, e.Name)
			}
			w.State = e.Name
		case e.Info.Mode.IsRegular() && e.Name == Starting+".tmp":
		case e.Info.Mode.IsDir() && slices.Contains(parts, e.Name):
		default:
			return w, fmt.Errorf("%s in it is not of a start", e.Name)
		}
	}
	if w.State == "" {
		return w, errors.New("it has no marker: its start failed, or an older program made it")
	}
	file, err := top.Open(ctx, w.State)
	raw, err := contents(ctx, file, err)
	if err != nil {
		return w, fmt.Errorf("its marker: %w", err)
	}
	n, ok := numberIn(raw, markerKind, volume, id)
	if !ok {
		return w, errors.New("its marker is of another workspace")
	}
	if !slices.ContainsFunc(page, func(e vfs.Entry) bool { return e.Name == sign }) {
		w.State = Removing
	}
	w.ID, w.Number = id, n
	return w, nil
}

// entries is the first step names of dir. The first page of a directory is enough for the
// top of a workspace, and for a removal, which begins again after each page.
func entries(ctx context.Context, dir vfs.Place) (page []vfs.Entry, err error) {
	d, err := dir.OpenDir(ctx)
	if err != nil {
		return nil, err
	}
	page, err = d.ReadDir(ctx, step)
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return page, errors.Join(err, d.Close())
}

func missing(err error) bool { return errors.Is(err, fs.ErrNotExist) }
