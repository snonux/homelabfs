package smokeadapter

import (
	"cmp"
	"context"
	"errors"
	"regexp"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/labrunner"
)

// What the daemon says of the volume's use and of its host, held to the plan and to what it
// said after create. The adapter asks for it only under live.daemon_facts. The meaning of
// each number: docs/spec/Observability-daemon-wiring.md, "What the daemon says of its use and
// its host".

const (
	noUsedBytes = "the plan does not set live.daemon_facts, so nobody asks for the used bytes of the volume"
	noFacts     = "the plan does not set live.daemon_facts, so nobody compares what the daemon knows of its host"

	noFloor = "the plan does not set live.min_free_bytes, the space that must be left"

	// How old an answer of the disk may be. The daemon asks for its file system every 10 s
	// and looks at the volume's directories every minute.
	maxFSAge, maxDiskAge = 60, 180
	// maxLooks is how often health asks again for a new look at the file system: with the
	// pauses more than two of the daemon's periods.
	maxLooks = 12
)

// unknownToDaemon goes into the evidence of every comparison: a pass says nothing of these.
var unknownToDaemon = []string{"other services of the host", "health of the pool and its disks", "memory and load of the host beside this daemon",
	"who used or freed the space", "on three nodes, whether node B still follows the others", "anything from before the daemon's first start", "what happened and passed between the two answers"}

var errSameLook = errors.New("the daemon has not looked at its file system again since create")

var bootText = regexp.MustCompile(`^[0-9a-f]{32}$`)

// hostBefore is what the daemon said after create. A daemon of one node has a new generation
// at every start. One of three has that of the authority, so for these Asked is there too: when
// the controller began to ask.
type hostBefore struct {
	Generation string      `json:"daemon_generation"`
	Host       *admin.Host `json:"host"`
	Asked      time.Time   `json:"asked,omitzero"`
}

type hostCompared struct {
	Before *hostBefore `json:"before"`
	After  hostBefore  `json:"after"`
	// The loss that the plan allows, and what must be left.
	MaxLessBytes int64    `json:"max_less_free_bytes"`
	MinFreeBytes int64    `json:"min_free_bytes"`
	Unknown      []string `json:"not_known"`
	// Passed is, for a node of three, the time from Before.Asked to the later answer, rounded up.
	Passed *int64 `json:"seconds_passed,omitempty"`
	node   string // its name, or empty for the owner of a volume of one node
}

// hostKnown says what is missing in a daemon's answer about its host, or nothing.
func hostKnown(h *admin.Host) error {
	switch {
	case h == nil:
		return refused("the daemon says nothing of its host")
	case !bootText.MatchString(h.BootID):
		return refused("the daemon does not know the boot: %.100q", h.BootID)
	case h.FSTotalBytes == nil || h.FSFreeBytes == nil || h.FSAgeSeconds == nil:
		return refused("the daemon does not know its file system")
	case *h.FSAgeSeconds > maxFSAge:
		return refused("the daemon's file system last answered %d seconds ago", *h.FSAgeSeconds)
	}
	return nil
}

// hostUnchanged is health: the same boot, the same run of the daemon, which still serves, no
// more space gone than the whole run may use, and as much left as the plan wants. It waits a
// little for a look at the file system that is not the one of create.
func (a adapter) hostUnchanged(ctx context.Context, t *Transport, v labrunner.SmokeVolume) (any, error) {
	m, err := readMade(t.req)
	if err != nil {
		return hostCompared{Unknown: unknownToDaemon}, err
	}
	if v.Formation != nil {
		return a.nodesUnchanged(ctx, t, v, m)
	}
	for n := 0; ; n++ {
		c, err := t.compareHost(ctx, v, m)
		if !errors.Is(err, errSameLook) || n == maxLooks || !pauseFor(ctx, a.pause) {
			return c, err
		}
	}
}

func (t *Transport) compareHost(ctx context.Context, v labrunner.SmokeVolume, m made) (hostCompared, error) {
	c := t.since(m.Before)
	daemon, err := t.daemon(ctx, v)
	if err != nil {
		return c, err
	}
	c.After.Host = daemon.NFS.Host
	if err := errors.Join(daemon.ready(v), daemon.mine(m)); err != nil {
		return c, err
	}
	c.After.Generation = daemon.Status.Volumes[0].Generation
	return c, errors.Join(c.sameRun(), c.space())
}

func (t *Transport) since(before *hostBefore) hostCompared {
	return hostCompared{Before: before, Unknown: unknownToDaemon, MaxLessBytes: t.req.Plan.Budget.DiskBytes, MinFreeBytes: t.req.Plan.Live.MinFreeBytes}
}

// sameRun says why both answers are not from one run of host and daemon.
func (c hostCompared) sameRun() error {
	if c.Before == nil {
		return refused("create did not record what the daemon knew of its host")
	}
	if err := hostKnown(c.Before.Host); err != nil {
		return refused("after create: %w", err)
	}
	if err := hostKnown(c.After.Host); err != nil {
		return err
	}
	if c.After.Host.BootID != c.Before.Host.BootID {
		return refused("the host was started again since create")
	}
	if c.Before.Generation == "" || c.After.Generation != c.Before.Generation || c.After.Host.UptimeSeconds < c.Before.Host.UptimeSeconds {
		return refused("the daemon was started again since create")
	}
	if c.Passed != nil && c.After.Host.UptimeSeconds < uint64(*c.Passed) { //nolint:gosec // never negative
		return refused("the daemon was started again since create: it runs for %d s, and %d s have passed", c.After.Host.UptimeSeconds, *c.Passed)
	}
	return nil
}

// space judges the free space, if both answers are known. The later look must have begun
// after create's answer. All times are cut to whole seconds, so the same look can seem to be
// a second younger than the time between the answers, but not two.
func (c hostCompared) space() error {
	if c.MinFreeBytes <= 0 {
		return refused("%s", noFloor)
	}
	if c.sameRun() != nil {
		return nil // said already
	}
	node := cmp.Or(c.node, "the owner")
	was, is := *c.Before.Host.FSFreeBytes, *c.After.Host.FSFreeBytes
	switch {
	case *c.After.Host.FSAgeSeconds+2 > c.After.Host.UptimeSeconds-c.Before.Host.UptimeSeconds:
		return refused("%w", errSameLook)
	case is < uint64(c.MinFreeBytes):
		return refused("the file system of %s has %d bytes free, the plan wants %d left", node, is, c.MinFreeBytes)
	case was > is && was-is > uint64(c.MaxLessBytes):
		return refused("the file system of %s has %d bytes less free than after create, the plan's budget is %d", node, was-is, c.MaxLessBytes)
	}
	return nil
}

// resources is L09's evidence. The look at the disk can be older than the probe; its age
// says so.
type resources struct {
	Before          *admin.Usage `json:"before,omitempty"` // only of the owner
	After           admin.Usage  `json:"after"`
	MemoryPeakBytes uint64       `json:"daemon_memory_peak_bytes"`
	MaxUsedBytes    int64        `json:"max_used_bytes"`
	MaxDiskBytes    int64        `json:"max_disk_bytes"` // the volume's share of the plan's budget
	MaxMemoryBytes  int64        `json:"max_memory_bytes"`
}

func resourcesOf(p labrunner.Plan, v labrunner.SmokeVolume, before, after daemonFacts) (resources, error) {
	r := useOf(p, v, after)
	r.Before = &before.NFS.Usage
	return r, r.within(after.NFS.UsedBytes)
}

func useOf(p labrunner.Plan, v labrunner.SmokeVolume, d daemonFacts) resources {
	r := resources{After: d.NFS.Usage, MaxUsedBytes: v.MaxBytes, MaxDiskBytes: p.Budget.DiskBytes / int64(len(p.Live.Volumes)), MaxMemoryBytes: p.Budget.HostHeadroomBytes}
	if h := d.NFS.Host; h != nil {
		r.MemoryPeakBytes = h.MemoryPeakBytes
	}
	return r
}

// within says why the volume, with used bytes, or its daemon goes beyond the limits, or nothing.
func (r resources) within(used *uint64) error {
	u := r.After
	if used == nil || u.DiskBytes == nil || u.HistoryDiskBytes == nil || u.DiskAgeSeconds == nil || r.MemoryPeakBytes == 0 {
		return refused("the daemon does not know all of its use")
	}
	if *u.DiskAgeSeconds > maxDiskAge {
		return refused("the daemon last looked at the disk %d seconds ago", *u.DiskAgeSeconds)
	}
	limit := uint64(r.MaxDiskBytes)
	if *used > uint64(r.MaxUsedBytes) || *u.DiskBytes > limit || *u.HistoryDiskBytes > limit-*u.DiskBytes || r.MemoryPeakBytes > uint64(r.MaxMemoryBytes) {
		return refused("the volume or its daemon uses more than the plan allows")
	}
	return nil
}

// lastUsed asks for the used bytes after the last client is gone and before the daemon is
// stopped. Nobody can ask later.
func (t *Transport) lastUsed(ctx context.Context, v labrunner.SmokeVolume, m made, atRest bool) (*uint64, error) {
	if !t.req.Plan.Live.DaemonFacts {
		return nil, refused(noUsedBytes)
	}
	if atRest {
		return nil, refused("the daemon had ended before it was asked for the used bytes")
	}
	if v.Formation != nil {
		return t.lastUsedAtA(ctx, v, m)
	}
	daemon, err := t.daemon(ctx, v)
	if err != nil {
		return nil, err
	}
	// A blocked volume keeps its last number, which need not be that of its next start.
	if err := errors.Join(daemon.ready(v), daemon.mine(m)); err != nil {
		return nil, err
	}
	return usedWithin(daemon.NFS.UsedBytes, v)
}

func usedWithin(used *uint64, v labrunner.SmokeVolume) (*uint64, error) {
	if used == nil {
		return nil, refused("the daemon does not know the used bytes")
	}
	if *used > uint64(v.MaxBytes) {
		return nil, refused("%d used bytes are more than the plan's %d", *used, v.MaxBytes)
	}
	return used, nil
}
