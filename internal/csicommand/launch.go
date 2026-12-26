//go:build linux

package csicommand

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/csidriver"
	"git.buetow.org/homelabfs/internal/csirecord"
)

const (
	// guestInstallDir is what --install-dir is on the guest.
	guestInstallDir = "/usr/local/libexec/homelabfs-csi"
	unitPrefix      = "homelabfs-csi-node-"
	installTemp     = ".homelabfs-csi.new"

	poll = time.Second
	// stopWait is longer than the unit's TimeoutStopSec and shorter than the pod's
	// grace period.
	stopWait = 75 * time.Second
)

// lockDir opens the directory of the binaries and keeps a second launcher on this
// node out until it is closed.
func lockDir(path string) (*os.File, error) {
	dir, err := openDir(path, false)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return nil, errors.Join(fmt.Errorf("another launcher works in %s: %w", path, err), dir.Close())
	}
	return dir, nil
}

// install copies the binary into dir under a name with its SHA-256, in place of
// whatever has that name.
func install(dir *os.File, binary io.Reader) (name string, err error) {
	sum := sha256.New()
	err = place(dir, installTemp, 0o500, io.TeeReader(binary, sum), func() string {
		name = "homelabfs-csi-" + hex.EncodeToString(sum.Sum(nil))
		return name
	})
	if err != nil {
		return "", fmt.Errorf("install: %w", err)
	}
	return name, nil
}

// place writes a file under a temporary name and puts it, whole and durable, in
// place of whatever has the name that is asked for after the content was read. A
// temporary file that a killed process left is replaced.
func place(dir *os.File, temp string, mode os.FileMode, content io.Reader, name func() string) error {
	at := int(dir.Fd())
	if err := unix.Unlinkat(at, temp, 0); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", temp, err)
	}
	fd, err := unix.Openat(at, temp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o200)
	if err != nil {
		return fmt.Errorf("make %s: %w", temp, err)
	}
	f := os.NewFile(uintptr(fd), temp)
	_, err = io.Copy(f, content)
	if err = errors.Join(err, f.Chmod(mode), f.Sync(), f.Close()); err == nil {
		err = unix.Renameat(at, temp, at, name())
	}
	if err != nil {
		_ = unix.Unlinkat(at, temp, 0)
		return err
	}
	return dir.Sync()
}

// nodeArgv is the driver's command line on the guest. An empty metrics or kubelet
// is the driver's default.
func nodeArgv(binary string, cluster csirecord.ID, n nodeEntry, metrics, kubelet string) []string {
	argv := []string{guestInstallDir + "/" + binary, "node",
		"--endpoint=unix://" + cmp.Or(kubelet, defaultKubelet) + "/plugins/" + csidriver.DriverName + "/csi.sock",
		"--cluster=" + cluster.String(), "--worker=" + n.Worker, hostArgument(n),
		"--credentials=/etc/homelabfs-csi", "--state=/var/lib/homelabfs-csi"}
	if n.DistinctServerCAs {
		argv = append(argv, "--"+distinctArg+"=true")
	}
	if metrics != "" {
		argv = append(argv, "--"+metricsArg+"="+metrics)
	}
	if kubelet != "" {
		argv = append(argv, "--"+kubeletArg+"="+kubelet)
	}
	return argv
}

// hostArgument names the host's one API, or that of each volume.
func hostArgument(n nodeEntry) string {
	if len(n.HostAPIs) == 0 {
		return "--" + hostArg + "=" + n.HostAPI
	}
	var list []string
	for _, x := range n.HostAPIs {
		list = append(list, x.Volume.String()+"="+x.HostAPI)
	}
	return "--" + hostsArg + "=" + strings.Join(list, ",")
}

func unitName() (string, error) {
	var b [8]byte
	_, err := rand.Read(b[:])
	return unitPrefix + hex.EncodeToString(b[:]) + ".service", err
}

// launch runs the driver as a unit of the guest until ctx ends, and then stops
// it. A driver that ends by itself is an error.
func launch(ctx context.Context, u units, argv []string, log *slog.Logger) error {
	old, err := u.list(ctx, unitPrefix+"*.service")
	if err != nil {
		return err
	}
	for _, x := range old {
		if x.ended() {
			continue
		}
		log.Info("stopping an earlier driver", "unit", x.name)
		if err := stopUnit(ctx, u, x.name); err != nil {
			return err
		}
	}
	name, err := unitName()
	if err != nil {
		return err
	}
	stop := func() error {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopWait)
		defer cancel()
		return stopUnit(ctx, u, name)
	}
	if err := u.start(ctx, name, argv); err != nil {
		return errors.Join(err, stop()) // it can have been started all the same
	}
	log.Info("driver started; its log is in the guest's journal", "unit", name)
	for {
		select {
		case <-ctx.Done():
			log.Info("stopping the driver", "unit", name)
			return stop()
		case <-time.After(poll):
		}
		if ended, err := hasEnded(ctx, u, name); ctx.Err() != nil {
			continue
		} else if err != nil {
			// Nobody would watch it. If the bus stays dead it goes on until the next
			// launcher stops it.
			return errors.Join(err, stop())
		} else if ended {
			return fmt.Errorf("the driver ended by itself; see unit %s in the guest's journal", name)
		}
	}
}

// stopUnit asks for the stop and waits until the unit has ended.
func stopUnit(ctx context.Context, u units, name string) error {
	ctx, cancel := context.WithTimeout(ctx, stopWait)
	defer cancel()
	if err := u.stop(ctx, name); err != nil {
		return err
	}
	for {
		if ended, err := hasEnded(ctx, u, name); err != nil || ended {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("unit %s has not ended: %w", name, ctx.Err())
		case <-time.After(poll):
		}
	}
}

func hasEnded(ctx context.Context, u units, name string) (bool, error) {
	now, err := u.list(ctx, name)
	return len(now) == 0 || now[0].ended(), err
}
