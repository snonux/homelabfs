package smokeadapter

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/labrunner"
	"git.buetow.org/homelabfs/internal/nodemount"
)

// What the adapter reads on the two machines. Every command here changes nothing.

const (
	// daemonBinary is where the deployed daemon is installed (deploy/nfs-supervise).
	daemonBinary = "/usr/local/bin/homelabfs"
	// hostRunDir holds the host directories of all smoke volumes.
	hostRunDir = "/var/run"
)

// readEnds are the statuses after which a read has ended: 1 and 2 are failures of the
// programs used here, 127 is a program that is not there.
var readEnds = []int{0, 1, 2, 127}

// read runs a command that changes nothing and returns what it printed. Any status but
// 0 is a known failure or, if it is not in readEnds, uncertain.
func (t *Transport) read(ctx context.Context, m Machine, name, line string) (string, error) {
	r, err := t.run(ctx, m, command{name: name, line: line, ends: readEnds}, nil)
	if err != nil {
		return "", err
	}
	if r.Exit != 0 {
		return "", refused("%s on the %s: status %d: %q", name, m, r.Exit, r.Stderr[max(0, len(r.Stderr)-500):])
	}
	return string(r.Stdout), nil
}

// readLine is read for a command that prints exactly one line.
func (t *Transport) readLine(ctx context.Context, m Machine, name, line string) (string, error) {
	out, err := t.read(ctx, m, name, line)
	if err != nil {
		return "", err
	}
	text, whole := strings.CutSuffix(out, "\n")
	if !whole || text == "" || strings.ContainsAny(text, "\r\n") {
		return "", refused("%s on the %s did not print one line: %.200q", name, m, out)
	}
	return text, nil
}

// guestVersions are the guest's kernel and a digest of its package manifest.
type guestVersions struct {
	Kernel         string `json:"kernel"`
	PackagesSHA256 string `json:"packages_sha256"`
	Packages       int    `json:"packages"`
}

// packageQuery prints one line for each installed package. A plan's target names the
// SHA-256 of these lines in byte order (docs/Live-smoke-runner.md).
const packageQuery = `rpm -qa --qf '%{NAME}-%{EPOCHNUM}:%{VERSION}-%{RELEASE}.%{ARCH}\n'`

func (t *Transport) guestVersions(ctx context.Context, want labrunner.Target) (guestVersions, error) {
	var v guestVersions
	var err error
	if v.Kernel, err = t.readLine(ctx, Guest, "kernel", "uname -r"); err != nil {
		return v, err
	}
	out, err := t.read(ctx, Guest, "packages", packageQuery)
	if err != nil {
		return v, err
	}
	lines := strings.SplitAfter(out, "\n")
	if lines[len(lines)-1] != "" || len(lines) < 2 {
		return v, refused("the guest's package list is empty or cut")
	}
	lines = lines[:len(lines)-1]
	slices.Sort(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "")))
	v.PackagesSHA256, v.Packages = hex.EncodeToString(sum[:]), len(lines)
	if v.Kernel != want.Kernel || v.PackagesSHA256 != want.Packages {
		return v, refused("the guest runs kernel %q with packages %s, the plan names %q and %q", v.Kernel, v.PackagesSHA256, want.Kernel, want.Packages)
	}
	return v, nil
}

// hostVersions are the owner's kernel and the installed daemon. That says nothing
// about a daemon that is running: it can have been started from an earlier file.
type hostVersions struct {
	Kernel       string `json:"kernel"`
	Binary       string `json:"binary"`
	BinarySHA256 string `json:"binary_sha256"`
	Version      string `json:"version"`
}

func (t *Transport) hostVersions(ctx context.Context, want labrunner.Artifact) (hostVersions, error) {
	v := hostVersions{Binary: daemonBinary}
	var err error
	for _, q := range []struct {
		to         *string
		name, line string
	}{
		{&v.Kernel, "kernel", "uname -r"},
		{&v.BinarySHA256, "binary", "sha256 -q " + daemonBinary},
		{&v.Version, "version", daemonBinary + " -version"},
	} {
		if *q.to, err = t.readLine(ctx, Host, q.name, q.line); err != nil {
			return v, err
		}
		// Do not start a binary that is not the candidate, not even for its version.
		if q.to == &v.BinarySHA256 && v.BinarySHA256 != want.SHA256 {
			return v, refused("the owner's %s has SHA-256 %s, the candidate has %s", daemonBinary, v.BinarySHA256, want.SHA256)
		}
	}
	if v.Version != want.Version {
		return v, refused("the owner's daemon says version %q, the candidate is %q", v.Version, want.Version)
	}
	return v, nil
}

// headroom is what the owner has free. Only free pages count: inactive pages and the
// ARC can be reclaimed, but not at once.
type headroom struct {
	FreeMemoryBytes int64  `json:"free_memory_bytes"`
	Filesystem      string `json:"filesystem"` // of hostRunDir
	FreeDiskBytes   int64  `json:"free_disk_bytes"`
}

func (t *Transport) headroom(ctx context.Context, want labrunner.Budget) (headroom, error) {
	var h headroom
	out, err := t.read(ctx, Host, "memory", "sysctl -n hw.pagesize vm.stats.vm.v_free_count")
	if err != nil {
		return h, err
	}
	n, err := numbers(strings.Split(strings.TrimSuffix(out, "\n"), "\n"), 2)
	if err != nil {
		return h, refused("memory of the owner: %w", err)
	}
	h.FreeMemoryBytes = n[0] * n[1]
	out, err = t.read(ctx, Host, "disk", "df -Pk "+hostRunDir)
	if err != nil {
		return h, err
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	fields := strings.Fields(lines[len(lines)-1])
	if len(lines) != 2 || len(fields) != 6 {
		return h, refused("disk of the owner: %.300q", out)
	}
	if n, err = numbers(fields[3:4], 1); err != nil {
		return h, refused("disk of the owner: %w", err)
	}
	h.Filesystem, h.FreeDiskBytes = fields[0], n[0]<<10
	if h.FreeMemoryBytes < want.HostHeadroomBytes || h.FreeDiskBytes < want.DiskBytes {
		return h, refused("the owner has %d bytes of memory and %d of disk free, the plan needs %d and %d", h.FreeMemoryBytes, h.FreeDiskBytes, want.HostHeadroomBytes, want.DiskBytes)
	}
	return h, nil
}

// numbers reads want plain decimal numbers, each small enough that a product of two or
// a multiple of 1024 does not overflow.
func numbers(text []string, want int) ([]int64, error) {
	if len(text) != want {
		return nil, fmt.Errorf("%d values, want %d: %.200q", len(text), want, text)
	}
	var out []int64
	for i, s := range text {
		n, err := strconv.ParseUint(s, 10, 63)
		if err != nil || i == 0 && want == 2 && n > 1<<20 || n >= 1<<42 {
			return nil, fmt.Errorf("not a plausible number: %.40q", s)
		}
		out = append(out, int64(n))
	}
	return out, nil
}

// guestMounts lists every mount at the volume's guest mount point, from the table
// alone: nothing touches the mount, which could block. The caller judges the count.
func (t *Transport) guestMounts(ctx context.Context, v labrunner.SmokeVolume) ([]nodemount.GuestMount, error) {
	table, err := t.read(ctx, Guest, "mounts", "cat /proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	if !strings.HasSuffix(table, "\n") {
		return nil, refused("the guest's mount table is empty or cut")
	}
	found, err := nodemount.MountsAt(table, v.GuestMount)
	if err != nil {
		return nil, refused("%w", err)
	}
	return found, nil
}

// daemonFacts are the answers of the daemon that serves a volume (NFS and Status) and
// the identity in its volume directory (Volume).
type daemonFacts struct {
	NFS    admin.NFS    `json:"nfs_status"`
	Status admin.Status `json:"status"`
	Volume struct {
		NodeID     string `json:"node_id"`
		VolumeID   string `json:"volume_id"`
		Generation string `json:"generation"`
	} `json:"inspect"`
}

// plainID is what a shell takes literally in a path.
var plainID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)

// daemon asks the daemon of v. Its configuration is config.json in v's host directory,
// and the login user must be the daemon's own: the commands check that.
func (t *Transport) daemon(ctx context.Context, v labrunner.SmokeVolume) (daemonFacts, error) {
	var d daemonFacts
	if !plainID.MatchString(v.ID) || v.HostDir != hostRunDir+"/homelabfs/smoke/"+v.ID {
		return d, refused("not a smoke volume's host directory: %q", v.HostDir)
	}
	for _, q := range []struct {
		command string
		to      any
	}{{"nfs-status", &d.NFS}, {"status", &d.Status}, {"inspect", &d.Volume}} {
		out, err := t.read(ctx, Host, q.command, fmt.Sprintf("%s %s --config %s/config.json", daemonBinary, q.command, v.HostDir))
		if err != nil {
			return d, err
		}
		if _, err := exactObject([]byte(out)); err != nil {
			return d, refused("%s: %w", q.command, err)
		}
		if err := json.NewDecoder(bytes.NewReader([]byte(out))).Decode(q.to); err != nil {
			return d, refused("%s: %w", q.command, err)
		}
	}
	return d, nil
}

// ready says why the daemon does not serve v as approved, or nothing.
func (d daemonFacts) ready(v labrunner.SmokeVolume) error {
	if !d.NFS.Enabled || !d.NFS.Serving || d.NFS.DomainClosed {
		return refused("the daemon's NFS front end does not serve: %+v", d.NFS)
	}
	if want := fmt.Sprintf("%s:%d", v.NFSServer, v.NFSPort); d.NFS.Listen != want {
		return refused("the daemon listens on %q, the plan names %q", d.NFS.Listen, want)
	}
	if d.NFS.Epoch != v.Epoch {
		return refused("the daemon serves epoch %d, the plan names %d", d.NFS.Epoch, v.Epoch)
	}
	if len(d.Status.Volumes) != 1 {
		return refused("the daemon has %d volumes", len(d.Status.Volumes))
	}
	s := d.Status.Volumes[0]
	if s.State != "SERVING" || s.WritesRefused != "" {
		return refused("the volume is %q, waits for %q, refuses writes for %q", s.State, s.WaitReason, s.WritesRefused)
	}
	if d.Status.TestHooksEnabled || len(d.Status.EnabledFaults) != 0 {
		return refused("the daemon has test hooks or faults enabled")
	}
	if d.Volume.VolumeID == "" || d.Volume.VolumeID != s.VolumeID || d.Volume.Generation != s.Generation || d.Volume.NodeID != d.Status.NodeID {
		return refused("the running daemon and its volume directory name different volumes")
	}
	return nil
}
