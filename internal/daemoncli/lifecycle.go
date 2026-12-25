package daemoncli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/fuseadapter"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
	"golang.org/x/sys/unix"
)

type localService struct {
	service *fsservice.Service
	paths   []string
	roots   []*vfs.OS
	lock    *os.File
	start   keptStart      // how it treated the kept workspace (trim.go)
	old     *oldWorkspaces // nil where nothing removes them (oldworkspaces.go)
	faults  *testFaults
	// frontend reports whether nfs-serve's front end admits volume calls;
	// nil elsewhere. Only the metrics sampler reads it (task p15).
	frontend func() bool
	// guestRefused reports that the last CSI Stage was refused for its guest; nil
	// without guest_vm. Only the metrics sampler reads it (task cc5).
	guestRefused func() bool
	// self is what this daemon says of its use and its host (selfreport.go), nil while
	// nobody can ask.
	self *selfReport
}

type readyMessage struct {
	Profile           string `json:"profile"`
	Mountpoint        string `json:"mountpoint"`
	VolumeID          string `json:"volume_id"`
	Generation        string `json:"generation"`
	Session           string `json:"session"`
	NormalPublication bool   `json:"normal_publication"`
	Trim              bool   `json:"trim,omitempty"` // task rc5; absent when off
}

func openLocal(ctx context.Context, c Config) (_ *localService, retErr error) {
	return openLocalMode(ctx, c, false, fsservice.Limits{})
}

func openLocalMode(ctx context.Context, c Config, controlled bool, limits fsservice.Limits) (_ *localService, retErr error) {
	return openLocalWith(ctx, c, func(v volumeIdentity) (fsservice.Config, error) {
		fc, err := serviceConfig(v)
		if err == nil && controlled {
			fc.RequireControlledViews = true
			fc.Limits = limits
		}
		return fc, err
	})
}

// openLocalWith opens the volume with the service configuration config
// builds from its identity: serviceConfig for serve, mount and the
// controlled runtime (openLocalMode), nfsServiceConfig for nfs-serve.
func openLocalWith(ctx context.Context, c Config, config func(volumeIdentity) (fsservice.Config, error)) (_ *localService, retErr error) {
	v, err := inspectVolume(c)
	if err != nil {
		return nil, err
	}
	local := &localService{faults: &testFaults{}}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, local.closeAfter(retErr))
		}
	}()
	if local.lock, err = lockVolume(c); err != nil {
		return nil, err
	}
	fc, err := config(v)
	if err != nil {
		return nil, err
	}
	fc.Pass.Interval = time.Duration(c.PassPeriodMS) * time.Millisecond
	fc.ReportHistory = c.Metrics // the only reader that warns anybody (task ec5)
	fc.TightSpace = c.tightStart
	if local.start, err = chooseStart(ctx, c, sourcePath(c), fc); err != nil {
		return nil, err
	}
	if local.old, err = openOldWorkspaces(ctx, c, fc, local.start); err != nil {
		return nil, err
	}
	if local.start.kept == "" {
		if err = startRoom(ctx, c, fc, local.old); err != nil {
			return nil, err
		}
	}
	if local.start.trim {
		if err = dropUnusedJournal(c); err != nil {
			return nil, err
		}
	}
	generation, err := freshID()
	if err != nil {
		return nil, err
	}
	workspace, isNew := generation.String(), local.start.kept == ""
	if !isNew {
		workspace = local.start.kept
	}
	base := filepath.Join(workspacesDir(c), workspace)
	if isNew {
		if err = createWorkspace(c, workspace, func() error { return local.old.mark(ctx, workspace) }); err != nil {
			return nil, err
		}
	}
	local.paths, _ = workspacePaths(c, workspace)
	if err = local.openRoots(ctx, local.paths); err != nil {
		return nil, err
	}
	fc.Source, fc.Reservations = local.roots[0], local.roots[1]
	fc.Workspace = local.workspace(generation)
	local.keepWorkspace(c, local.start, workspace, &fc)
	local.old.watch(&fc, workspace)
	if c.EnableTestHooks {
		fc.Segment.Failpoint = local.faults.journal
	}
	local.service, err = fsservice.New(ctx, fc)
	if err != nil {
		return nil, fmt.Errorf("recover genesis into retained workspace %s: %w", base, err)
	}
	local.old.start()
	return local, nil
}

// lockVolume takes the lock that keeps a second daemon out, and makes the names of
// the identities durable before anything is made or acknowledged under it.
func lockVolume(c Config) (*os.File, error) {
	lock, err := flockVolume(c)
	if err != nil {
		return nil, err
	}
	// An init that was killed after it renamed volume.json or node.json did not
	// sync the name (task 2d5). A power cut would take it, and with volume.json
	// the only key to the journal, after this start has acknowledged writes.
	for _, dir := range []string{c.ControlDir, c.VolumeDir} {
		if err := syncDir(dir); err != nil {
			return nil, errors.Join(fmt.Errorf("make the identity in %s durable: %w", dir, err), lock.Close())
		}
	}
	return lock, nil
}

// flockVolume takes the lock alone and writes nothing.
func flockVolume(c Config) (_ *os.File, retErr error) {
	fd, err := unix.Open(filepath.Join(c.VolumeDir, "volume.json"), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	lock := os.NewFile(uintptr(fd), "volume lifecycle lock")
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, lock.Close())
		}
	}()
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return nil, fmt.Errorf("exclusive volume lifecycle: %w", segment.LockRefused(lock, err))
	}
	return lock, nil
}

func (l *localService) close() error { return l.closeAfter(nil) }

// closeAfter is close after a start that failed with cause. The volume's lock
// stays while an undo of the journal still runs (segment.CloseLock).
func (l *localService) closeAfter(cause error) error {
	var err error
	cleanly := false
	if l.service != nil {
		err = l.service.Close()
		cleanly = err == nil && l.service.StoppedCleanly()
		l.service = nil
	}
	if l.old != nil { // after the service, which can still fail, and before the lock goes
		err = errors.Join(err, l.old.close(cause, cleanly))
		l.old = nil
	}
	for i := len(l.roots) - 1; i >= 0; i-- {
		err = errors.Join(err, l.roots[i].Close())
	}
	l.roots = nil
	if l.lock != nil {
		err = errors.Join(err, segment.CloseLock(l.lock, errors.Join(cause, err)))
		l.lock = nil
	}
	return err
}

func serve(ctx context.Context, c Config, selfTest bool, output io.Writer, logger *slog.Logger) (retErr error) {
	if err := privateDir(c.Mountpoint); err != nil {
		return err
	}
	entries, err := os.ReadDir(c.Mountpoint)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return fmt.Errorf("mountpoint must be empty")
	}
	credentials, err := newSelfCredentials()
	if err != nil {
		return err
	}
	local, err := openLocal(ctx, c)
	if err != nil {
		return err
	}
	lifetime := &mountLifetime{local: local}
	defer func() { retErr = errors.Join(retErr, lifetime.close()) }()
	administration, err := startAdmin(ctx, c, local, nil)
	if err != nil {
		return err
	}
	lifetime.admin = administration
	a, err := fuseadapter.New(fuseadapter.Config{Service: local.service, Validation: local.service.FrontendInfo().Validation, Credentials: credentials})
	if err != nil {
		return err
	}
	// The native adapter may retain admission even when Mount returns an error.
	lifetime.retained = true
	m, err := a.Mount(c.Mountpoint)
	if err != nil {
		local.service.BlockAdmission("native-mount-uncertain")
		return fmt.Errorf("mount failed; resources and admin status retained at %s until process exit/inspection: %w", c.VolumeDir, err)
	}
	defer func() {
		if err := lifetime.unmount(m.Unmount); err != nil {
			logger.Error("normal unmount failed; preserve mount and volume for inspection", "mountpoint", c.Mountpoint, "volume_dir", c.VolumeDir, "error", err)
			retErr = errors.Join(retErr, err)
			return
		}
		logger.Info("validation mount normally unmounted", "mountpoint", c.Mountpoint)
	}()
	if err := fuseadapter.CheckMount(c.Mountpoint, a.Identity()); err != nil {
		return fmt.Errorf("mounted identity check failed: %w", err)
	}
	logger.Info("disposable self-client mount ready", "mountpoint", c.Mountpoint, "volume", c.VolumeID, "normal_publication", false, "mmap", false)
	local.logTrim(logger)
	identity := a.Identity()
	if err := json.NewEncoder(output).Encode(readyMessage{Profile: validationName, Mountpoint: c.Mountpoint, VolumeID: identity.Volume.String(), Generation: identity.Generation.String(), Session: identity.Session.String(), Trim: c.Trim}); err != nil {
		return err
	}
	if selfTest {
		if err := exerciseClient(c.Mountpoint); err != nil {
			return fmt.Errorf("self-client I/O (resources preserved): %w", err)
		}
		logger.Info("bounded self-client I/O passed", "bytes", len("synthetic HomelabFS CLI validation\n"))
		return nil
	}
	<-ctx.Done()
	logger.Info("stopping validation mount", "reason", ctx.Err())
	return nil
}

func exerciseClient(mountpoint string) (retErr error) {
	id, err := freshID()
	if err != nil {
		return err
	}
	name := filepath.Join(mountpoint, "cli-validation-"+id.String())
	f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	data := []byte("synthetic HomelabFS CLI validation\n")
	if n, err := f.Write(data); err != nil || n != len(data) {
		return errors.Join(err, io.ErrShortWrite)
	}
	if err := f.Sync(); err != nil {
		return err
	}
	got := make([]byte, len(data))
	n, err := f.ReadAt(got, 0)
	if err != nil {
		return fmt.Errorf("readback: %w", err)
	}
	if n != len(data) || string(got) != string(data) {
		return fmt.Errorf("readback mismatch")
	}
	if err := os.Rename(name, name+"-verified"); err != nil {
		return err
	}
	return syncDir(mountpoint)
}

// Prevent accidentally replacing the service with a filesystem that bypasses
// its admission, permission and journal gates.
var _ fsapi.Filesystem = (*fsservice.Service)(nil)
