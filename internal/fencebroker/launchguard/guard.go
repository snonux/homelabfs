package launchguard

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fencebroker/filestore"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// InstalledStore and InstalledCopy are the only store and tombstone copy that a
// real launch believes. Any other place could be a clone from before a fence:
// it agrees with itself and has locks of its own.
const (
	InstalledStore = "/var/db/homelabfs-fence"
	InstalledCopy  = "/var/db/homelabfs-fence-copy"
)

var (
	// ErrPlace: not the installed store and copy.
	ErrPlace = errors.New("launchguard: not the installed store and copy")
	// ErrTarget: the name is no enrolled guest of the allowlist.
	ErrTarget = errors.New("launchguard: not an enrolled guest")
	// ErrBusy: the helper's lock could not be taken.
	ErrBusy = errors.New("launchguard: no exclusion")
	// ErrHost: the guest is not down, or not the enrolled one.
	ErrHost = errors.New("launchguard: host state refused")
	// ErrPermit: the guest's permit file could not be made or removed.
	ErrPermit = errors.New("launchguard: permit file")
	// ErrKernel: the kernel does not say which machine this is, or in which boot.
	ErrKernel = errors.New("launchguard: machine or boot unknown")
	// ErrStart: the launch command did not run at all.
	ErrStart = errors.New("launchguard: launch command did not run")
)

const (
	lookPause = time.Second
	// reportEvery looks without a bhyve, the guard says again that it waits.
	reportEvery = 60
)

// Facts is what the host helper shows of one guest. Node and Cluster are not
// known to the host and stay zero.
type Facts struct {
	Target  codec.EnrolledTarget
	Stopped bool   // vm-bhyve says Stopped
	PID     string // of the running bhyve, or empty
	// Others are the PIDs of all processes that name the guest, without the
	// guard's own. Beside "Stopped" one can be a start that has no bhyve yet.
	Others  []string
	Context bool // the kernel has a vmm context of the guest
	// Closed: the guest's configuration lets it start only with the guard's
	// permit file, and not again by itself.
	Closed bool
}

// Host is the lab host. The guard holds the helper's lock during both calls.
type Host interface {
	// Look reads the guest as the helper sees it. It refuses, among others,
	// while Rocky runs.
	Look(name string) (Facts, error)
	// Start runs vm-bhyve's start of the guest and waits for that command,
	// not for the guest. ran is false only if the command never ran.
	Start(name string) (ran bool, err error)
}

// Identity names one launch. The zero Identity stands for a fresh random one,
// which a VM with a tombstone never permits.
type Identity struct{ Incarnation, Launch record.UUID }

// Guard starts guests under the exclusion. Store and Copy must be InstalledStore
// and InstalledCopy; only tests of this package can use other places. The
// helper's lock is in Store.
type Guard struct {
	Store, Copy string
	Host        Host
	Say         func(format string, args ...any)

	// Tests only.
	uid      int
	exclude  func(dir, copyDir string) (*filestore.Exclusion, error)
	sleep    func(time.Duration)
	kernel   func() (fencebroker.Kernel, error)
	volatile func(dir string) error
}

// Started is a launch whose bhyve is visible.
type Started struct {
	Launch codec.NodeLaunch
	PID    string
}

// Launch starts the enrolled guest name as launch id, or refuses. In this
// order: it takes the helper's lock and the store's, which keep the helper and
// any broker out; looks at the host; reads the store; has fencebroker.RecordStart
// permit the launch, as alone may, and record it with the boot of this machine; and starts the guest beside its
// permit file. When the new bhyve is visible it removes that file and only then
// lets go of the locks.
//
// Every error before the start means that nothing was started. From the start
// on there is no error and no time limit: a guest that comes up late must not
// come up after a broker was let in. So if no bhyve appears, Launch keeps both
// locks, says so, and does not return. ctx counts only before the start.
func (g Guard) Launch(ctx context.Context, name string, id Identity) (out Started, retErr error) {
	if !slices.Contains(codec.EnrolledNames, name) {
		return out, fmt.Errorf("%w: %q", ErrTarget, name)
	}
	if g.exclude == nil {
		if g.Store != InstalledStore || g.Copy != InstalledCopy {
			return out, fmt.Errorf("%w: %q and %q", ErrPlace, g.Store, g.Copy)
		}
		g.exclude, g.sleep, g.kernel, g.volatile = filestore.Exclude, time.Sleep, ReadKernel, emptiedByBoot
	}
	lock, err := lockHelper(filepath.Join(g.Store, "lock"), g.uid, g.sleep)
	if err != nil {
		return out, err
	}
	defer func() { retErr = errors.Join(retErr, lock.Close()) }()
	held, err := g.exclude(g.Store, g.Copy)
	if err != nil {
		return out, err
	}
	defer func() { retErr = errors.Join(retErr, held.Close()) }()

	// The exclusion is held, so a permit that is here belongs to a dead guard.
	if err := g.takePermit(name); err != nil {
		return out, err
	}
	if err := g.volatile(g.permits()); err != nil {
		return out, fmt.Errorf("%w: %s: %w", ErrPermit, name, err)
	}
	target, err := g.permitted(held, name, id)
	if err != nil {
		return out, err
	}
	out.Launch = target.Launch
	if err := ctx.Err(); err != nil {
		return out, err
	}
	g.Say("%s: launch %v incarnation %v permitted", name, out.Launch.Launch, out.Launch.Incarnation)
	if err := g.givePermit(name, target); err != nil {
		return out, err
	}
	ran, err := g.Host.Start(name)
	if !ran {
		return out, errors.Join(fmt.Errorf("%w: %s: %w", ErrStart, name, err), g.takePermit(name))
	}
	if err != nil {
		g.Say("%s: the launch command failed: %v; a guest may still come up", name, err)
	}
	out.PID = g.visible(name)
	// bhyve has read the permit: it takes its name, by which it is seen, later.
	for n := 1; ; n++ {
		if err = g.takePermit(name); err == nil {
			return out, nil
		}
		if n%reportEvery == 1 {
			g.Say("%s runs, but its permit stays: %v; both locks stay held, see docs/lab/Fence-store.md", name, err)
		}
		g.sleep(lookPause)
	}
}

// permitted returns the launch that may start now, and that is recorded. That comes
// last, after the slower look at the host.
func (g Guard) permitted(held *filestore.Exclusion, name string, id Identity) (t codec.Target, err error) {
	facts, err := g.Host.Look(name)
	if err != nil {
		return t, fmt.Errorf("%w: %s: %w", ErrHost, name, err)
	}
	if !facts.Stopped || facts.PID != "" {
		return t, fmt.Errorf("%w: %s is not Stopped", ErrHost, name)
	}
	// Left by a guard that was killed after its start, for example.
	if len(facts.Others) != 0 || facts.Context {
		return t, fmt.Errorf("%w: %s is Stopped, but processes %v name it, vmm context %v: it may still come up", ErrHost, name, facts.Others, facts.Context)
	}
	if !facts.Closed {
		return t, fmt.Errorf("%w: the configuration of %s lets others start it", ErrHost, name)
	}
	records, err := held.Read()
	if err != nil {
		return t, err
	}
	target, err := enrolled(records, name)
	if err != nil {
		return t, err
	}
	facts.Target.Node, facts.Target.Cluster = target.Node, target.Cluster
	if !reflect.DeepEqual(facts.Target, target) {
		return t, fmt.Errorf("%w: UUID, configuration, datasets or disks of %s are not the enrolled ones", ErrHost, name)
	}
	if id == (Identity{}) {
		id = Identity{Incarnation: randomUUID(), Launch: randomUUID()}
	}
	kernel, err := g.kernel()
	if err != nil {
		return t, fmt.Errorf("%w: %w", ErrKernel, err)
	}
	l := codec.NodeLaunch{Node: target.Node, Incarnation: id.Incarnation, Launch: id.Launch}
	before, err := fencebroker.StartedBefore(records, l)
	if err != nil {
		return t, err
	}
	if err := held.RecordStart(target.VM, l, kernel); err != nil {
		return t, err
	}
	if before != 0 { // no refusal: a start that failed is made again in this way
		g.Say("%s: launch %v was started before (audit %d), and nothing proves that the daemons of that run ended. A takeover can wait for that, until the guest is started with new identities, which have to be granted if it was fenced",
			name, l.Launch, before)
	}
	return codec.Target{VM: target.VM, Launch: l}, nil
}

// enrolled finds name in the store's allowlist. The VM UUID comes from there,
// never from the caller.
func enrolled(s fencebroker.Reader, name string) (codec.EnrolledTarget, error) {
	raw, err := s.Get(fencebroker.AllowlistPath)
	if err != nil {
		return codec.EnrolledTarget{}, err
	}
	allow, err := codec.DecodeAllowlist(raw)
	if err != nil {
		return codec.EnrolledTarget{}, err
	}
	if i := slices.IndexFunc(allow.Targets, func(t codec.EnrolledTarget) bool { return !slices.Contains(codec.EnrolledNames, t.Name) }); i >= 0 {
		return codec.EnrolledTarget{}, fmt.Errorf("%w: the allowlist has %s, which is no guest of this host", ErrTarget, allow.Targets[i].Name)
	}
	i := slices.IndexFunc(allow.Targets, func(t codec.EnrolledTarget) bool { return t.Name == name })
	if i < 0 {
		return codec.EnrolledTarget{}, fmt.Errorf("%w: %s is not in the allowlist", ErrTarget, name)
	}
	return allow.Targets[i], nil
}

// visible returns the PID of the guest's bhyve once the helper sees it. A look
// that fails says nothing about the guest.
func (g Guard) visible(name string) string {
	for n := 1; ; n++ {
		f, err := g.Host.Look(name)
		if err == nil && f.PID != "" {
			return f.PID
		}
		if n%reportEvery == 0 {
			g.Say("%s: still no bhyve after %d looks (last error: %v); both locks stay held, see docs/lab/Fence-store.md", name, n, err)
		}
		g.sleep(lookPause)
	}
}

// randomUUID is a version 4 UUID.
func randomUUID() (u record.UUID) {
	_, _ = rand.Read(u[:]) // never fails (crypto/rand)
	u[6], u[8] = u[6]&0x0f|0x40, u[8]&0x3f|0x80
	return u
}
