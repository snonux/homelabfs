package filestore

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
)

// ErrInstall: the store is not installed as the spec requires.
var ErrInstall = errors.New("filestore: installation check failed")

// Finding is one result of the installation check. Err is nil when it passed.
type Finding struct {
	What string
	Err  error
}

// Mount is the file system that holds a path.
type Mount struct {
	Type    string // "zfs"
	Dataset string // zroot/var/db/fence
	Point   string // where it is mounted
}

// Host answers the check's questions about the machine, read-only.
type Host struct {
	Mount func(path string) (Mount, error)
	// Properties returns the named properties of a dataset.
	Properties func(ctx context.Context, dataset string, names []string) (map[string]string, error)
	// Devices returns the devices that a pool lies on, with their full paths.
	Devices func(ctx context.Context, pool string) ([]string, error)
}

// SystemHost asks the running system.
func SystemHost() Host { return Host{Mount: mountOf, Properties: zfsProperties, Devices: poolDevices} }

// CheckInstallation reports whether the store at dir and its external
// tombstone copy at copyDir are installed as the spec requires, and whether
// their records agree. It reads only and takes no lock, so it may run beside a
// broker. It installs and repairs nothing and never opens the attestation key:
// the broker compares that with the allowlist when it starts.
func CheckInstallation(ctx context.Context, dir, copyDir string, h Host) []Finding {
	return install{dir: dir, copyDir: copyDir, pause: readPause, host: h}.check(ctx)
}

type install struct {
	dir, copyDir string
	uid          int
	pause        time.Duration
	host         Host
}

func (i install) check(ctx context.Context) (out []Finding) {
	add := func(what string, err error) { out = append(out, Finding{what, err}) }
	places := []struct {
		name, dir string
		dirs      []string
	}{{"store", i.dir, layoutDirs}, {"copy", i.copyDir, copyDirs}}
	mounts := make([]Mount, len(places))
	for n, p := range places {
		if err := checkPath(p.dir); err != nil {
			add(p.name+": path", err)
			continue
		}
		add(p.name+": directories above it", checkParents(p.dir, i.uid))
		add(p.name+": root directory", i.stat(p.dir, unix.S_IFDIR, 0o700))
		for _, d := range p.dirs {
			add(p.name+": directory "+d, i.stat(filepath.Join(p.dir, d), unix.S_IFDIR, 0o700))
		}
		add(p.name+": "+fencebroker.AllowlistPath, i.stat(filepath.Join(p.dir, fencebroker.AllowlistPath), unix.S_IFREG, 0o400))
		m, err := i.dataset(p.dir)
		mounts[n] = m
		add(fmt.Sprintf("%s: own dataset (%s)", p.name, m.Dataset), err)
		if err == nil {
			add(p.name+": dataset properties", i.properties(ctx, m.Dataset))
		}
	}
	add("copy: on another pool than the store", i.otherPool(ctx, mounts[0], mounts[1]))
	add("store: permits is emptied by a boot", i.permits())
	add("store: directory key", i.stat(filepath.Join(i.dir, "key"), unix.S_IFDIR, 0o700))
	add("store: key/attest.ed25519 (not opened)", i.stat(filepath.Join(i.dir, "key/attest.ed25519"), unix.S_IFREG, 0o400))
	return append(out, i.records()...)
}

// stat demands the exact mode; the store itself accepts a little more.
func (i install) stat(name string, kind, mode uint32) error {
	var st unix.Stat_t
	if err := unix.Lstat(name, &st); err != nil {
		return err
	}
	if err := checkStat(name, &st, kind, i.uid); err != nil {
		return err
	}
	if got := uint32(st.Mode) & 0o7777; got != mode {
		return fmt.Errorf("%w: mode %o, want %o", ErrUnsafe, got, mode)
	}
	if kind == unix.S_IFREG && (st.Nlink != 1 || st.Size == 0) {
		return fmt.Errorf("%w: %d links, %d bytes", ErrUnsafe, st.Nlink, st.Size)
	}
	return nil
}

// dataset demands a ZFS dataset mounted exactly at dir and outside the boot
// environments, which are the siblings of the root file system: activating an
// older one would bring back old tombstones.
func (i install) dataset(dir string) (Mount, error) {
	m, err := i.host.Mount(dir)
	if err != nil {
		return m, err
	}
	root, err := i.host.Mount("/")
	if err != nil {
		return m, err
	}
	switch {
	case m.Type != "zfs" || m.Dataset == "":
		return m, fmt.Errorf("%w: file system %q is not ZFS", ErrInstall, m.Type)
	case m.Point != dir:
		return m, fmt.Errorf("%w: part of the dataset mounted at %s", ErrInstall, m.Point)
	case root.Type != "zfs" || strings.Count(root.Dataset, "/") < 2:
		return m, fmt.Errorf("%w: cannot tell the boot environments from root file system %q", ErrInstall, root.Dataset)
	case strings.HasPrefix(m.Dataset+"/", path.Dir(root.Dataset)+"/"):
		return m, fmt.Errorf("%w: inside the boot environments %s", ErrInstall, path.Dir(root.Dataset))
	}
	return m, nil
}

// permits demands a file system in memory where the launch guard puts its permits: on the disk one would outlive a power cut.
func (i install) permits() error {
	dir := filepath.Join(i.dir, "permits")
	if err := i.stat(dir, unix.S_IFDIR, 0o700); err != nil {
		return err
	}
	m, err := i.host.Mount(dir)
	if err == nil && (m.Type != "tmpfs" || m.Point != dir) {
		err = fmt.Errorf("%w: %s is part of %s (%s), want a tmpfs of its own", ErrInstall, dir, m.Point, m.Type)
	}
	return err
}

func (i install) properties(ctx context.Context, dataset string) error {
	want := map[string]string{"sync": "standard", "canmount": "on", "readonly": "off"}
	got, err := i.host.Properties(ctx, dataset, []string{"canmount", "readonly", "sync"})
	if err != nil {
		return err
	}
	for _, name := range []string{"canmount", "readonly", "sync"} {
		if got[name] != want[name] {
			err = errors.Join(err, fmt.Errorf("%w: %s=%s, want %s", ErrInstall, name, got[name], want[name]))
		}
	}
	return err
}

// otherPool demands two pools with no disk in common: a second pool on a partition
// of the same disk, or on a file, would be lost together with the first.
func (i install) otherPool(ctx context.Context, store, copied Mount) error {
	a, _, _ := strings.Cut(store.Dataset, "/")
	b, _, _ := strings.Cut(copied.Dataset, "/")
	if a == "" || b == "" || a == b {
		return fmt.Errorf("%w: pools %q and %q", ErrInstall, a, b)
	}
	of, err := i.disks(ctx, a)
	if err != nil {
		return err
	}
	also, err := i.disks(ctx, b)
	if err != nil {
		return err
	}
	for _, d := range also {
		if slices.Contains(of, d) {
			return fmt.Errorf("%w: pools %q and %q are both on disk %s", ErrInstall, a, b, d)
		}
	}
	return nil
}

// diskPattern is a disk of FreeBSD or a partition of it. A label, a file, a memory
// disk and everything else does not show which disk it is on.
var diskPattern = regexp.MustCompile(`^/dev/((?:ada|da|nda|nvd)[0-9]+)(?:p[0-9]+|s[0-9]+[a-h]?)?(?:\.eli)?$`)

// disks returns the disks under a pool, or fails if one cannot be told.
func (i install) disks(ctx context.Context, pool string) (out []string, err error) {
	devices, err := i.host.Devices(ctx, pool)
	if err != nil {
		return nil, err
	}
	for _, d := range devices {
		m := diskPattern.FindStringSubmatch(d)
		if m == nil {
			return nil, fmt.Errorf("%w: pool %q: cannot tell the disk of %q", ErrInstall, pool, d)
		}
		out = append(out, m[1])
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: pool %q shows no device", ErrInstall, pool)
	}
	return out, nil
}

func poolDevices(ctx context.Context, pool string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/sbin/zpool", "list", "-H", "-v", "-L", "-P", "-o", "name", pool) //nolint:gosec // the pool of a mounted dataset
	cmd.Env = []string{}
	b, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("zpool list: %w", err)
	}
	return parseDevices(pool, string(b))
}

var vdevGroup = regexp.MustCompile(`^(mirror|raidz[1-3])-[0-9]+$`)

// parseDevices reads "zpool list -H -v -P -o name": the pool, then each vdev after
// a tab. It knows disks, mirrors and raidz. Anything else, such as a log or cache
// device, a spare or a missing disk, which is shown as a number, is an error.
func parseDevices(pool, text string) (out []string, err error) {
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if lines[0] != pool {
		return nil, fmt.Errorf("%w: zpool list of %q begins with %q", ErrInstall, pool, lines[0])
	}
	for _, line := range lines[1:] {
		name, ok := strings.CutPrefix(line, "\t")
		switch {
		case ok && strings.HasPrefix(name, "/"):
			out = append(out, name)
		case !ok || !vdevGroup.MatchString(name):
			return nil, fmt.Errorf("%w: pool %q: unknown device line %q", ErrInstall, pool, line)
		}
	}
	return out, nil
}

// records checks the allowlists and what the store and copy say about each
// enrolled VM. Unlike Read it goes on when they differ, to say how.
func (i install) records() []Finding {
	store, copied, err := reader{dir: i.dir, copyDir: i.copyDir, uid: i.uid, pause: i.pause}.settle(func(s, c snapshot) error {
		_, err := agreed(s, c)
		return err
	})
	if store == nil {
		return []Finding{{"records: readable", err}}
	}
	_, err = fencebroker.ReadWithCopy(store, copied)
	out := []Finding{{"records: readable", nil}, {"records: same allowlist in store and copy", err}}
	allow, err := codec.DecodeAllowlist(store[fencebroker.AllowlistPath])
	for _, t := range allow.Targets {
		if err == nil && !slices.Contains(codec.EnrolledNames, t.Name) {
			err = fmt.Errorf("%s is no guest of this host", t.Name)
		}
	}
	out = append(out, Finding{"records: allowlist", err})
	if err != nil {
		return out
	}
	known := map[string]bool{}
	for _, t := range allow.Targets {
		known[fencebroker.TombstonePath(t.VM)] = true
		out = append(out, Finding{"records: " + t.Name, fencebroker.CheckRecords(store, t.VM)},
			Finding{"records: tombstone copy of " + t.Name, fencebroker.InspectCopy(store, copied, t.VM)})
	}
	for _, s := range []snapshot{store, copied} {
		names, _ := s.List("guard/")
		if j := slices.IndexFunc(names, func(n string) bool { return !known[n] }); j >= 0 {
			out = append(out, Finding{"records: tombstones of enrolled VMs only", fmt.Errorf("%w: %s", fencebroker.ErrIncident, names[j])})
		}
	}
	return out
}

func zfsProperties(ctx context.Context, dataset string, names []string) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/sbin/zfs", "get", "-Hp", "-o", "property,value", strings.Join(names, ","), dataset)
	cmd.Env = []string{}
	b, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("zfs get: %w", err)
	}
	out := map[string]string{}
	for line := range strings.Lines(string(b)) {
		if name, value, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "\t"); ok {
			out[name] = value
		}
	}
	return out, nil
}
