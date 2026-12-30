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
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/guestmount"
	"git.buetow.org/homelabfs/internal/labrunner"
)

// What the adapter reads on the two machines. Every command here changes nothing.

const (
	// daemonBinary is where the deployed daemon is installed (deploy/nfs-supervise).
	daemonBinary = "/usr/local/bin/homelabfs"
	// maxText is how much of a machine's output goes into one reason of a message, and
	// maxSeen how much structured evidence one check may have. The driver takes a receipt
	// beyond its evidence limit for an uncertain end.
	maxText, maxSeen = 1000, 16 << 10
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
	v.PackagesSHA256, v.Packages = "sha256:"+hex.EncodeToString(sum[:]), len(lines)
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
	return t.versionsOn(ctx, Host, want)
}

func (t *Transport) versionsOn(ctx context.Context, m Machine, want labrunner.Artifact) (hostVersions, error) {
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
		if *q.to, err = t.readLine(ctx, m, q.name, q.line); err != nil {
			return v, err
		}
		// Do not start a binary that is not the candidate, not even for its version.
		if q.to == &v.BinarySHA256 && v.BinarySHA256 != want.SHA256 {
			return v, refused("the %s's %s has SHA-256 %s, the candidate has %s", m, daemonBinary, v.BinarySHA256, want.SHA256)
		}
	}
	if v.Version != want.Version {
		return v, refused("the %s's daemon says version %q, the candidate is %q", m, v.Version, want.Version)
	}
	if t.candidate == nil {
		t.candidate = map[Machine]bool{}
	}
	t.candidate[m] = true
	return v, nil
}

// headroom is what a storage host has free. Only free pages count. The ARC gives memory
// back too, but nothing says how much for certain, so a healthy ZFS host may fail.
type headroom struct {
	FreeMemoryBytes int64  `json:"free_memory_bytes"`
	Filesystem      string `json:"filesystem"` // of labrunner.SmokeHostRoot
	FreeDiskBytes   int64  `json:"free_disk_bytes"`
	// Journals is the same of labrunner.SmokeFormedRoot, which can be a file system of its own,
	// for a volume on three nodes.
	Journals *diskRoom `json:"journals,omitempty"`
}

type diskRoom struct {
	Filesystem string `json:"filesystem"`
	FreeBytes  int64  `json:"free_bytes"`
}

// floor is what must be left when the run has used all that its budget allows, or 0.
func (t *Transport) headroom(ctx context.Context, m Machine, want labrunner.Budget, floor int64, formed bool) (headroom, error) {
	var h headroom
	out, err := t.read(ctx, m, "memory", "sysctl -n hw.pagesize vm.stats.vm.v_free_count")
	if err != nil {
		return h, err
	}
	n, err := numbers(strings.Split(strings.TrimSuffix(out, "\n"), "\n"), 2)
	if err != nil {
		return h, refused("memory of the %s: %w", m, err)
	}
	h.FreeMemoryBytes = n[0] * n[1]
	disk, err := t.room(ctx, m, "df -Pk ", labrunner.SmokeHostRoot, 0)
	h.Filesystem, h.FreeDiskBytes = disk.Filesystem, disk.FreeBytes
	if err != nil {
		return h, err
	}
	free := h.FreeDiskBytes
	if formed {
		journals, err := t.room(ctx, m, placeQuery, labrunner.SmokeFormedRoot, 1)
		h.Journals = &journals
		if err != nil {
			return h, err
		}
		free = min(free, journals.FreeBytes)
	}
	if h.FreeMemoryBytes < want.HostHeadroomBytes || free < want.DiskBytes {
		return h, refused("the %s has %d bytes of memory and %d of disk free, the plan needs %d and %d", m, h.FreeMemoryBytes, free, want.HostHeadroomBytes, want.DiskBytes)
	}
	if free-want.DiskBytes < floor {
		return h, refused("the %s has %d bytes of disk free; after the plan's %d it could not keep live.min_free_bytes, %d", m, free, want.DiskBytes, floor)
	}
	return h, nil
}

// room asks for the file system of dir with a df that prints more columns before the sizes than
// df -Pk does.
func (t *Transport) room(ctx context.Context, m Machine, query, dir string, more int) (d diskRoom, err error) {
	out, err := t.read(ctx, m, "disk", query+dir)
	if err != nil {
		return d, err
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	fields := strings.Fields(lines[len(lines)-1])
	if len(lines) != 2 || len(fields) != 6+more {
		return d, refused("disk of the %s: %.300q", m, out)
	}
	n, err := numbers(fields[3+more:4+more], 1)
	if err != nil {
		return d, refused("disk of the %s: %w", m, err)
	}
	d = diskRoom{fields[0], n[0] << 10}
	if d.Filesystem == "tmpfs" || strings.HasPrefix(d.Filesystem, "/dev/md") {
		return d, refused("%s of the %s is on a memory disk: %s", dir, m, d.Filesystem)
	}
	return d, nil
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
func (t *Transport) guestMounts(ctx context.Context, v labrunner.SmokeVolume) ([]guestmount.GuestMount, error) {
	table, err := t.read(ctx, Guest, "mounts", "cat /proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	if !strings.HasSuffix(table, "\n") {
		return nil, refused("the guest's mount table is empty or cut")
	}
	found, err := guestmount.MountsAt(table, v.GuestMount)
	if err != nil {
		return nil, refused("%w", err)
	}
	for _, m := range found {
		if len(fmt.Sprint(m)) > maxSeen/4 {
			return nil, refused("the guest's mount at %s has a line that is too long", v.GuestMount)
		}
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
	// asked and answered are the controller's times before and after nfs-status.
	asked, answered time.Time
}

// said are the names without which an answer is refused: decoded, a missing one looks
// like false or empty. The daemon itself leaves out writes_refused if nothing is refused,
// and binary_sha256 until it knows it.
var said = map[string][]string{
	"nfs-status":      {"enabled", "listen", "epoch", "serving", "domain_closed", "root_file_id"},
	"status":          {"node_id", "volumes", "enabled_faults", "test_hooks_enabled"},
	"volume":          {"volume_id", "state", "wait_reason", "source_position"},
	"position":        {"volume", "generation"},
	"inspect":         {"node_id", "volume_id", "generation"},
	"replica-inspect": {"node", "volume", "slot", "certificate", "received", "durable", "applied", "digest"},
}

// says checks that raw is one object with every name of said[what], spelled so.
func says(what string, raw []byte) (map[string]json.RawMessage, error) {
	object, err := exactObject(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	for _, name := range said[what] {
		if value, ok := object[name]; !ok || string(value) == "null" {
			return nil, fmt.Errorf("%s: the answer does not say %s", what, name)
		}
	}
	return object, nil
}

// saysAll is says for an answer of the daemon and, in status, for its volumes.
func saysAll(command string, raw []byte) error {
	object, err := says(command, raw)
	if err != nil || command != "status" {
		return err
	}
	var volumes []json.RawMessage
	if err := json.Unmarshal(object["volumes"], &volumes); err != nil {
		return err
	}
	for _, v := range volumes {
		volume, err := says("volume", v)
		if err == nil {
			_, err = says("position", volume["source_position"])
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// plainID is what a shell takes literally in a path.
var plainID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)

// plainHostDir says why v's host directory is not the one of this run, which any shell takes
// literally, or nothing.
func (t *Transport) plainHostDir(v labrunner.SmokeVolume) error {
	run := t.req.Plan.RunID
	if !plainID.MatchString(run) || !plainID.MatchString(v.ID) || v.HostDir != labrunner.SmokeHostDir(run, v.ID) {
		return refused("not a smoke volume's host directory: %q", v.HostDir)
	}
	return nil
}

// daemon asks the daemon of v. Its configuration is config.json in v's host directory,
// and the login user must be the daemon's own: the commands check that.
func (t *Transport) daemon(ctx context.Context, v labrunner.SmokeVolume) (daemonFacts, error) {
	return t.daemonOn(ctx, Host, v)
}

// daemonOn is daemon on any node of v. Only the owner is asked for status: the daemon of node B
// shows no volume there, and so the command fails.
func (t *Transport) daemonOn(ctx context.Context, m Machine, v labrunner.SmokeVolume) (daemonFacts, error) {
	d := daemonFacts{asked: time.Now()}
	if err := t.plainHostDir(v); err != nil {
		return d, err
	}
	for _, q := range []struct {
		command string
		to      any
	}{{"nfs-status", &d.NFS}, {"status", &d.Status}, {"inspect", &d.Volume}} {
		if q.command == "status" && m != Host {
			continue
		}
		out, err := t.read(ctx, m, q.command, fmt.Sprintf("%s %s --config %s/config.json", daemonBinary, q.command, v.HostDir))
		if err != nil {
			return d, err
		}
		if err := saysAll(q.command, []byte(out)); err != nil {
			return d, refused("%w", err)
		}
		if err := json.NewDecoder(bytes.NewReader([]byte(out))).Decode(q.to); err != nil {
			return d, refused("%s: %w", q.command, err)
		}
		if d.answered.IsZero() {
			d.answered = time.Now()
		}
	}
	return d, nil
}

// build says why the running daemon is not known to be the candidate, or nothing. The
// digest is of the program that runs, so an installed file that was replaced later does
// not matter.
func (d daemonFacts) build(want labrunner.Artifact) error {
	if d.NFS.BinarySHA256 == "" {
		return refused("not proven yet: the running daemon does not say which binary it runs; it needs a moment after its start, and an older one never does")
	}
	if d.NFS.BinarySHA256 != want.SHA256 {
		return refused("the running daemon runs a binary with SHA-256 %q, the candidate has %s", d.NFS.BinarySHA256, want.SHA256)
	}
	return nil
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
	// The generation of status itself is new at every start; the volume's own is in its
	// source position.
	at := s.SourcePosition
	if at == nil || d.Volume.VolumeID == "" || d.Volume.VolumeID != s.VolumeID || d.Volume.VolumeID != at.Volume ||
		d.Volume.Generation == "" || d.Volume.Generation != at.Generation || d.Volume.NodeID == "" || d.Volume.NodeID != d.Status.NodeID {
		return refused("the running daemon and its volume directory name different volumes")
	}
	return nil
}
