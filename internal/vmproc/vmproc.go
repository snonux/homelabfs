// Package vmproc observes the host's process that runs a guest VM: bhyve, on
// FreeBSD. It names one run of that process so that no other process, also none that
// gets the same PID and none after a reboot of the host, has the same name, and it
// says later whether that run is over (task xb5, docs/spec/CSI-records.md).
//
// It also proves that this VM is the export's NFS client (client.go, task cc5): the name
// is the operator's word, and the end of another VM would free a guest that runs.
//
// It only reads: the kernel's process table, the names of the network interfaces, and what
// arp and ifconfig print. It starts
// nothing but those two, and signals and stops nothing of the host's.
// Whatever it cannot see completely and without contradiction is an error, never
// "over": the caller frees a guest's publication on that word.
package vmproc

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"time"
)

var (
	// ErrUnsupported means that this system has no observer.
	ErrUnsupported = errors.New("vmproc: the guest's VM process can be observed on FreeBSD/amd64 only")
	// ErrNone means that no process runs the VM.
	ErrNone = errors.New("vmproc: no process runs the VM")
	// ErrUnclear means that the process table does not give one certain answer.
	ErrUnclear = errors.New("vmproc: unclear")
)

// host is one boot of one machine.
type host struct {
	uuid string // kern.hostuuid
	boot [16]byte
}

// process is one entry of the process table. started is the time since the host's
// boot. It is not the wall clock: that can be set, and a process that lives on would
// then seem to be another one.
type process struct {
	pid            int
	started        time.Duration
	uid, ruid, sid uint32 // effective, real, saved
	zombie         bool
	comm           string
}

func (p process) root() bool { return p.uid == 0 && p.ruid == 0 && p.sid == 0 }

// system is the kernel's answer. Tests replace it.
type system interface {
	// look returns every process of the host. It fails if the caller may not see
	// some of them.
	look(ctx context.Context) (host, []process, error)
	// title is the process's title or command line, its words separated by NUL.
	title(pid int) (string, error)
	// absent asks for that PID alone and is true only if the kernel has none.
	absent(pid int) (bool, error)
}

// Observer looks for one VM's process. It implements csihost.Launches.
type Observer struct {
	vm     string
	client netip.Addr // the only address that the export serves
	sys    system
	run    runner
	// interfaces are the names of all network interfaces that the kernel has.
	interfaces func(context.Context) ([]string, error)
}

var (
	validVM = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	// helperName is what bhyve's Casper helpers put in place of a VM's name in their
	// titles: "bhyve: system.pwd". They run no guest.
	helperName = regexp.MustCompile(`^(system\..*|zygote|casper)$`)
)

// New makes an observer of the VM with that name, as bhyve(8) got it. client is the
// address that the export serves; Client proves that the VM has it.
func New(vm string, client netip.Addr) (*Observer, error) {
	if !validVM.MatchString(vm) {
		return nil, fmt.Errorf("vmproc: VM name %q", vm)
	}
	if helperName.MatchString(vm) {
		return nil, fmt.Errorf("vmproc: %q is the name of a helper process of bhyve, not of a VM", vm)
	}
	if !client.Is4() {
		return nil, fmt.Errorf("vmproc: the client %s has no IPv4 address: only ARP is looked at", client)
	}
	sys, err := newSystem()
	if err != nil {
		return nil, err
	}
	return &Observer{vm: vm, client: client, sys: sys, run: command, interfaces: interfaceNames}, nil
}

// launch is what names a run. init is the start of PID 1: it must not change within
// one boot of the host, or the start times are not what this package takes them for.
type launch struct {
	vm string
	host
	init    time.Duration
	pid     int
	started time.Duration
}

const launchFormat = "bhyve/1 %s %s %s %d %d %d"

func (l launch) String() string {
	return fmt.Sprintf(launchFormat, l.vm, l.uuid, hex.EncodeToString(l.boot[:]), l.init, l.pid, l.started)
}

func parseLaunch(s string) (l launch, err error) {
	var boot string
	if _, err := fmt.Sscanf(s, launchFormat, &l.vm, &l.uuid, &boot, &l.init, &l.pid, &l.started); err != nil {
		return l, fmt.Errorf("%w: launch %q", ErrUnclear, s)
	}
	raw, err := hex.DecodeString(boot)
	if err != nil || copy(l.boot[:], raw) != len(l.boot) || l.String() != s || !validVM.MatchString(l.vm) || l.check() != nil || l.pid <= 1 || l.started <= 0 {
		return l, fmt.Errorf("%w: launch %q", ErrUnclear, s)
	}
	return l, nil
}

var validUUID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// sharedUUIDs are defaults that boards of several makers report, as FreeBSD's own
// /etc/rc.d/hostid lists them (15.1-RELEASE-p2). With one of them the records of another
// host cannot be told from this host's own before its reboot. No list is complete, so
// the hosts' UUIDs must be compared before the first use.
var sharedUUIDs = map[string]bool{
	"00020003-0004-0005-0006-000700080009": true,
	"03000200-0400-0500-0006-000700080009": true,
	"07090201-0103-0301-0807-060504030201": true,
	"11111111-1111-1111-1111-111111111111": true,
	"11111111-2222-3333-4444-555555555555": true,
	"12345678-1234-5678-90ab-cddeefaabbcc": true,
	"4c4c4544-0000-2010-8020-80c04f202020": true,
	"58585858-5858-5858-5858-585858585858": true,
	"890e2d14-cacd-45d1-ae66-bc80e8bfeb0f": true,
	"8e275844-178f-44a8-aceb-a7d7e5178c63": true,
	"dc698397-fa54-4cf2-82c8-b1b5307a6a7f": true,
	"fefefefe-fefe-fefe-fefe-fefefefefefe": true,
}

// sharedUUID also refuses the list's pattern *-ffff-ffff-ffff-ffffffffffff, and every
// UUID that is one byte repeated.
func sharedUUID(uuid string) bool {
	digits := strings.ReplaceAll(uuid, "-", "")
	return sharedUUIDs[uuid] || strings.HasSuffix(uuid, "-ffff-ffff-ffff-ffffffffffff") || digits == strings.Repeat(digits[:2], len(digits)/2)
}

func (h host) check() error {
	if !validUUID.MatchString(h.uuid) || sharedUUID(h.uuid) || h.boot == ([16]byte{}) {
		return fmt.Errorf("%w: the host's UUID %q or boot ID %x", ErrUnclear, h.uuid, h.boot)
	}
	return nil
}

// table is one checked look.
type table struct {
	host
	init time.Duration
	pids map[int]process
}

func (o *Observer) look(ctx context.Context) (t table, err error) {
	if err := ctx.Err(); err != nil {
		return t, err
	}
	h, all, err := o.sys.look(ctx)
	if err != nil {
		return t, fmt.Errorf("%w: %w", ErrUnclear, err)
	}
	if err := h.check(); err != nil {
		return t, err
	}
	t = table{host: h, pids: make(map[int]process, len(all))}
	for _, p := range all {
		if _, twice := t.pids[p.pid]; twice {
			return t, fmt.Errorf("%w: PID %d twice", ErrUnclear, p.pid)
		}
		t.pids[p.pid] = p
	}
	// Who does not see init, root's and the host's own, does not see bhyve either.
	first, ok := t.pids[1]
	if !ok || !first.root() || first.comm != "init" {
		return t, fmt.Errorf("%w: init is not visible", ErrUnclear)
	}
	t.init = first.started
	return t, nil
}

// Mine reports whether name is a launch of this VM.
func (o *Observer) Mine(name string) bool {
	l, err := parseLaunch(name)
	return err == nil && l.vm == o.vm
}

// Current names the process that runs the VM now.
func (o *Observer) Current(ctx context.Context) (string, error) {
	t, err := o.look(ctx)
	if err != nil {
		return "", err
	}
	var found []process
	for _, p := range t.pids {
		// Another user's process can call itself anything. A zombie runs no guest.
		if p.comm != "bhyve" || !p.root() || p.zombie {
			continue
		}
		title, err := o.sys.title(p.pid)
		if err != nil {
			return "", fmt.Errorf("%w: title of PID %d: %w", ErrUnclear, p.pid, err)
		}
		vm, ok := titleVM(title)
		if !ok {
			// It starts, ends or is the monitor of another: which VM is not known.
			return "", fmt.Errorf("%w: bhyve process %d names no VM", ErrUnclear, p.pid)
		}
		if vm == o.vm {
			found = append(found, p)
		}
	}
	switch {
	case len(found) == 0:
		return "", fmt.Errorf("%w: %s", ErrNone, o.vm)
	case len(found) > 1:
		return "", fmt.Errorf("%w: %d processes run %s", ErrUnclear, len(found), o.vm)
	}
	p := found[0]
	// The title was read after the table: it must still be the same process.
	again, err := o.look(ctx)
	if err != nil {
		return "", err
	}
	if again.host != t.host || again.init != t.init || again.pids[p.pid] != p || p.pid <= 1 || p.started <= 0 {
		return "", fmt.Errorf("%w: PID %d changed meanwhile", ErrUnclear, p.pid)
	}
	return launch{vm: o.vm, host: t.host, init: t.init, pid: p.pid, started: p.started}.String(), nil
}

// titleVM is the VM in bhyve's own title, "bhyve: NAME". A Casper helper's title has
// the same form with a service for the name: it counts as another VM's.
func titleVM(title string) (string, bool) {
	for len(title) > 0 && title[len(title)-1] == 0 {
		title = title[:len(title)-1]
	}
	const prefix = "bhyve: "
	if len(title) <= len(prefix) || title[:len(prefix)] != prefix {
		return "", false
	}
	vm := title[len(prefix):]
	return vm, validVM.MatchString(vm)
}

// Ended reports whether the run is over: the host booted since, no process has its
// PID, or one that started later has. A zombie is not over yet.
func (o *Observer) Ended(ctx context.Context, name string) (bool, error) {
	l, err := parseLaunch(name)
	if err != nil {
		return false, err
	}
	if l.vm != o.vm {
		return false, fmt.Errorf("%w: the launch is of the VM %s, not %s", ErrUnclear, l.vm, o.vm)
	}
	t, err := o.look(ctx)
	if err != nil {
		return false, err
	}
	switch p, present := t.pids[l.pid]; {
	case t.uuid != l.uuid:
		// The records were copied to another machine. The process may run on the first.
		return false, fmt.Errorf("%w: the launch is of host %s, this is %s", ErrUnclear, l.uuid, t.uuid)
	case t.boot != l.boot:
		return true, nil
	case t.init != l.init:
		return false, fmt.Errorf("%w: init's start changed within one boot", ErrUnclear)
	case present && p.started == l.started:
		return false, nil
	case present && p.started < l.started:
		return false, fmt.Errorf("%w: PID %d has a process older than the launch", ErrUnclear, l.pid)
	case present:
		return true, nil
	}
	// A second question, for that PID alone, before absence counts.
	if gone, err := o.sys.absent(l.pid); err != nil || !gone {
		return false, errors.Join(fmt.Errorf("%w: PID %d is not in the table, but not absent", ErrUnclear, l.pid), err)
	}
	return true, nil
}
