package daemoncli

// The trim key (task rc5; docs/Trim-runbook.md), off by default, for serve, mount
// and nfs-serve. With it the journal drops what a checkpoint covers, so a volume
// does not fill up with its history; without it nothing is ever dropped.
//
//   - Off, and never on before: the start is the one without the key. It reads
//     no kept workspace and writes no pointer.
//   - On: the start goes on from the workspace that workspaces/REUSE names, or
//     builds one from the whole journal, and makes the pointer durable before
//     the first trim.
//   - Off again, and a trim has dropped the journal's beginning: only the kept
//     workspace opens the volume, so the start still goes on from it, and still
//     takes the checkpoints that keep the next start possible (fsservice
//     pacesRedo). It drops nothing.
//   - Off again, and nothing was dropped yet: as if it had never been on. The
//     pointer goes, because the workspace it names falls behind from here on.
//
// Trim and replication exclude each other, also when only the data of an
// earlier replication are there: a partner that catches up needs the frames that
// a trim drops.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math"
	"os"
	"path/filepath"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/keptstore"
	"git.buetow.org/homelabfs/internal/reuseptr"
	"git.buetow.org/homelabfs/internal/vfs"
)

// trimFailpoints are the test points of the store, nil outside tests.
var trimFailpoints *failpoint.Registry

// errTrimControlled refuses the controlled runtime, which reads the complete
// journal (K9).
var errTrimControlled = errors.New("trim is set: the controlled runtime needs the complete journal, which a trim shortens; refusing to serve")

func workspacesDir(c Config) string { return filepath.Join(c.VolumeDir, "workspaces") }

// checkTrimKey refuses trim together with replication. onDisk is loadConfigMode's:
// only a caller that may look at every directory looks for what an earlier
// replication, or an earlier trim, left.
func checkTrimKey(ctx context.Context, c Config, onDisk int) error {
	if c.Trim && c.AllOrigin {
		return fmt.Errorf("trim and all_origin exclude each other: a partner that catches up needs the journal that a trim drops")
	}
	if onDisk < 3 {
		return nil
	}
	return checkTrimData(ctx, c)
}

// checkTrimData is checkTrimKey's look at the disk. A start with trim repeats it
// under the volume's lock, and once more after it wrote REUSE; replication-serve,
// which takes no lock of the volume, repeats it after it made normal-journal. Each
// so makes its own mark before it looks for the other's, and of two that start at
// the same time at least one sees the other and stops.
func checkTrimData(ctx context.Context, c Config) error {
	switch {
	case c.Trim:
		// replication-serve makes both, and nothing else does. They belong to the
		// node: one of its volumes was replicated, and which one they do not say.
		for _, name := range []string{"normal-journal", "incarnations"} {
			path := filepath.Join(c.ControlDir, name)
			if unused := name == "normal-journal" && emptyDir(path); present(path) && !unused {
				return replicationData(path)
			}
		}
	case c.AllOrigin:
		if path := filepath.Join(workspacesDir(c), keptstore.Pointer); present(path) {
			return fmt.Errorf("all_origin is set, and %s says that this volume ran with trim: its journal may lack the frames a partner needs. Leave all_origin out; do not remove the file", path)
		}
		return checkWholeJournal(ctx, c)
	}
	return nil
}

func replicationData(path string) error {
	return fmt.Errorf("trim is set, and %s holds the data of a replication (all_origin is off now): a partner that catches up needs the journal that a trim drops. Leave trim out, or use a node that never replicated; do not remove the data", path)
}

// checkWholeJournal refuses replication for a volume whose journal does not go
// back to its beginning, whatever became of REUSE. A node without the volume, or
// before volume-init, has no journal to look at. What cannot be read is refused.
func checkWholeJournal(ctx context.Context, c Config) error {
	if !present(sourcePath(c)) {
		return nil
	}
	refuse := func(err error) error {
		return fmt.Errorf("all_origin is set, and the journal of %s cannot be shown to go back to its beginning, which a partner needs: %w", c.VolumeDir, err)
	}
	var v volumeIdentity
	if err := readJSON(filepath.Join(c.VolumeDir, "volume.json"), &v); err != nil {
		return refuse(unfinishedVolume(c, err))
	}
	fc, err := serviceConfig(v)
	if err != nil {
		return refuse(err)
	}
	// Only the first name counts, so the volume's own limits do not matter.
	first, err := firstRetained(ctx, sourcePath(c), fc.Stream, segment.Limits{Segments: math.MaxInt32, Bytes: math.MaxInt64})
	if err != nil {
		return refuse(err)
	}
	if first != 1 {
		return fmt.Errorf("all_origin is set, and the journal of %s starts at frame %d, not at its beginning: a trim dropped frames that a partner needs. Leave all_origin out, and remove nothing in the volume", c.VolumeDir, first)
	}
	return nil
}

func firstRetained(ctx context.Context, source string, stream segment.Stream, limits segment.Limits) (uint64, error) {
	root, err := vfs.NewOS(ctx, source)
	if err != nil {
		return 0, err
	}
	first, err := segment.FirstRetained(ctx, root, stream, limits)
	return first, errors.Join(err, root.Close())
}

// present reports whether path is there, or cannot be shown to be missing.
func present(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}

// keptStart is how a start treats the kept workspace.
type keptStart struct {
	reuse, trim bool
	kept        string // the workspace to go on from, "" for a new one
	forget      bool   // the pointer goes once this start can serve
}

// chooseStart decides between the four cases above. source is the journal's root
// and fc the volume's configuration. It changes nothing.
func chooseStart(ctx context.Context, c Config, source string, fc fsservice.Config) (keptStart, error) {
	if c.layout != nil {
		return keptStart{}, nil // the fixture's configuration never has the key
	}
	if err := checkTrimData(ctx, c); err != nil {
		return keptStart{}, err
	}
	kept, err := keptstore.Read(workspacesDir(c))
	if err != nil {
		return keptStart{}, fmt.Errorf("%s: %w; keep the volume and do not remove or edit the file: without the workspace it names a trimmed volume cannot start (docs/Trim-runbook.md)", filepath.Join(workspacesDir(c), keptstore.Pointer), err)
	}
	if c.Trim || kept == "" {
		return keptStart{reuse: c.Trim, trim: c.Trim, kept: kept}, nil
	}
	first, err := firstRetained(ctx, source, fc.Stream, fc.Segment.Recovery.Limits)
	if err != nil {
		return keptStart{}, err
	}
	if first == 1 {
		return keptStart{forget: true}, nil
	}
	return keptStart{reuse: true, kept: kept}, nil
}

// keepWorkspace sets what a start needs to go on from a kept workspace, or to
// forget it. id is the workspace this start opened.
func (l *localService) keepWorkspace(c Config, s keptStart, id string, fc *fsservice.Config) {
	if s.forget {
		// Only now: until this start could serve, the kept workspace may be the
		// only way in.
		fc.WorkspaceReady = func(context.Context) error { return reuseptr.Remove(workspacesDir(c), syncDir) }
	}
	if !s.reuse {
		return
	}
	fc.Storage.Reuse, fc.Storage.Trim, fc.Storage.Failpoints = true, s.trim, trimFailpoints
	fc.FreshWorkspace = func(ctx context.Context) (fsservice.Workspace, error) {
		fresh, err := freshID()
		if err != nil {
			return fsservice.Workspace{}, err
		}
		if err = createWorkspace(c, fresh.String(), nil); err != nil {
			return fsservice.Workspace{}, err
		}
		id = fresh.String()
		l.paths, _ = workspacePaths(c, id)
		if err = l.openRoots(ctx, l.paths[2:]); err != nil { // behind those of the refused one
			return fsservice.Workspace{}, err
		}
		return l.workspace(fresh), nil
	}
	fc.WorkspaceReady = func(ctx context.Context) error {
		if fp := trimFailpoints; fp != nil {
			if err := fp.Hit(ctx, failpoint.NFSDevReusePointer); err != nil {
				return err
			}
		}
		if err := reuseptr.Write(workspacesDir(c), id, syncDir); err != nil {
			return err
		}
		// A replication may have started meanwhile. This start removed an unused
		// normal-journal, so one that is there now is new, and counts also if empty.
		if path := filepath.Join(c.ControlDir, "normal-journal"); c.Trim && present(path) {
			return replicationData(path)
		}
		return checkTrimData(ctx, c)
	}
}

// createWorkspace makes the directories of a workspace. mark, if set, runs before anything is in it.
func createWorkspace(c Config, id string, mark func() error) error {
	paths, parents := workspacePaths(c, id)
	for _, name := range parents {
		if err := createPrivate(name); err != nil {
			return err
		}
	}
	if mark != nil {
		if err := mark(); err != nil {
			return err
		}
	}
	for _, name := range paths[2:] {
		if err := createPrivate(name); err != nil {
			return err
		}
	}
	return nil
}

func (l *localService) openRoots(ctx context.Context, paths []string) error {
	for _, name := range paths {
		root, err := vfs.NewOS(ctx, name)
		if err != nil {
			return err
		}
		l.roots = append(l.roots, root)
	}
	return nil
}

// workspace is the workspace opened last, served as generation id.
func (l *localService) workspace(id fsapi.UUID) fsservice.Workspace {
	r := l.roots[len(l.roots)-3:]
	return fsservice.Workspace{ID: id, Data: r[0], Journal: r[1], Progress: r[2]}
}

// logTrim says in the log which way a start treats the journal, and nothing for
// a volume that never had the key.
func (l *localService) logTrim(logger *slog.Logger) {
	switch s := l.start; {
	case s.trim:
		logger.Info("the journal drops what a checkpoint covers", "trim", true)
	case s.reuse:
		logger.Warn(trimOffAgain, "trim", false)
	}
}

const trimOffAgain = "trim is off, and an earlier trim dropped the beginning of the journal: the start went on from the kept workspace, and nothing more is dropped"
