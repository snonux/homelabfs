package smokeadapter

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// The health of a storage host before the run puts anything on it. No daemon is there to ask,
// so the adapter asks the host itself, with commands that the login user may run and that
// change nothing.

const (
	// bootQuery prints the kernel's random ID of this boot. The sysctl is 16 raw bytes, which
	// sysctl(8) shows in no other form.
	bootQuery = `sh -c 'sysctl -b kern.boot_id | od -An -v -tx1'`
	// placeQuery prints the file system of a directory, or of the nearest one above it that is
	// there. The directory comes after it.
	placeQuery = `sh -c 'd=$1; until [ -e "${d:-/}" ]; do d=${d%/*}; done; df -PkT "${d:-/}"' hfs-smoke `
	// poolQuery prints two lines: name and state, and the words for a pool without any fault. With
	// a fault, a device error or a known data error, zpool gives a report instead of those words.
	// A disk with larger sectors than the pool was made for is no fault, but zpool-status(8)
	// reports it as one unless it is told not to. The pool comes after it.
	poolQuery = `sh -c 'zpool list -H -o name,health "$1" && ZPOOL_STATUS_NON_NATIVE_ASHIFT_IGNORE=1 zpool status -x "$1"' hfs-smoke `
)

// unknownBefore goes into the evidence of every look: a pass says nothing of these.
var unknownBefore = []string{"other services of the host", "load of the host and how its memory is used", "errors on the disks that no scrub has read yet",
	"services inside the guest", "anything after this look"}

// plainPool is a pool's name that every shell takes literally. A device or a mount of another
// host does not look like it.
var plainPool = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]*$`)

// place is where the run will put a directory.
type place struct {
	Directory  string `json:"directory"`
	Filesystem string `json:"filesystem"`
	MountedOn  string `json:"mounted_on"`
	Pool       string `json:"pool"`
}

type hostHealth struct {
	BootID  string            `json:"boot_id"`
	Places  []place           `json:"places"`
	Pools   map[string]string `json:"pools"` // the state of each
	Unknown []string          `json:"not_known"`
}

// placesOn are the directories below which the run puts what the host name keeps.
func placesOn(p labrunner.Plan, name string) []string {
	places := []string{labrunner.SmokeHostRoot}
	if slices.ContainsFunc(p.Live.Volumes, func(v labrunner.SmokeVolume) bool { return v.Formation != nil && slices.Contains(v.Replicas, name) }) {
		places = append(places, labrunner.SmokeFormedRoot)
	}
	return places
}

// healthBefore looks at the boot of m and at the pools that hold places. It stops at the first
// thing that is not as it must be, and says what it saw so far.
func (t *Transport) healthBefore(ctx context.Context, m Machine, places []string) (hostHealth, error) {
	h := hostHealth{Pools: map[string]string{}, Unknown: unknownBefore}
	out, err := t.read(ctx, m, "boot", bootQuery)
	if err != nil {
		return h, err
	}
	if h.BootID = strings.Join(strings.Fields(out), ""); !bootText.MatchString(h.BootID) || strings.Trim(h.BootID, "0") == "" {
		return h, refused("the host does not say which boot it is: %.100q", out)
	}
	for _, dir := range places {
		at, err := t.placeOf(ctx, m, dir)
		if err != nil {
			return h, err
		}
		h.Places = append(h.Places, at)
		if h.Pools[at.Pool] != "" {
			continue
		}
		h.Pools[at.Pool] = "not known"
		if err := t.poolHealthy(ctx, m, at.Pool); err != nil {
			return h, err
		}
		h.Pools[at.Pool] = "ONLINE"
	}
	return h, nil
}

// placeOf finds the pool that holds dir.
func (t *Transport) placeOf(ctx context.Context, m Machine, dir string) (place, error) {
	at := place{Directory: dir}
	out, err := t.read(ctx, m, "place", placeQuery+dir)
	if err != nil {
		return at, err
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	fields := strings.Fields(lines[len(lines)-1])
	if len(lines) != 2 || len(fields) != 7 {
		return at, refused("file system of %s: %.300q", dir, out)
	}
	at.Filesystem, at.MountedOn = fields[0], fields[6]
	pool, _, _ := strings.Cut(at.Filesystem, "/")
	if fields[1] != "zfs" || !plainPool.MatchString(pool) {
		return at, refused("%s is on %s of type %s, not on a ZFS pool, so nothing tells its health", dir, at.Filesystem, fields[1])
	}
	at.Pool = pool
	return at, nil
}

// poolHealthy says why a pool has a fault or a known error, or nothing.
func (t *Transport) poolHealthy(ctx context.Context, m Machine, pool string) error {
	out, err := t.read(ctx, m, "pool", poolQuery+pool)
	if err != nil {
		return err
	}
	if out != pool+"\tONLINE\n"+"pool '"+pool+"' is healthy\n" {
		return refused("pool %s is not healthy: %.700q", pool, out)
	}
	return nil
}
