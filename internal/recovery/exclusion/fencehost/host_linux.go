// Package fencehost is a fence host for the QEMU VMs of tools/cloud/vm.sh, for tests only: the real broker
// (internal/fencebroker, with its store in files) over VMs that really run and really end. It starts each VM with a launch
// identity of its own, holds the process from then on, and sees by the kernel's word that it ended.
//
// What it is not: the broker process of the lab, its ssh way or its launch guard on f3. Its inventory is that of the lab only
// with a Statements in its Config. Its key is made in the run
// and stays in memory. Who starts a VM of it by vm.sh goes round its guard; it then proves nothing about that VM any more.
package fencehost

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fencebroker/filestore"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Member is the node that lives in a VM.
type Member struct {
	Node  record.UUID
	Roles []fencebroker.Role // what the plan names on it, and what the inventory finds
}

// Config is a fence host. Dir is an empty folder for its records.
type Config struct {
	Dir    string
	VMs    string            // the folder of vm.sh (HFS_VMS)
	Script string            // vm.sh
	Names  []string          // of the VMs, three at most
	Clock  fencebroker.Clock // nil is the clock of this machine
	Call   time.Duration     // for one call to QEMU, zero is the broker's own limit
	Say    func(format string, args ...any)
	// Open opens the store of the broker. This package names no way that skips the checks of a real broker's store: a test hands it in.
	Open func(dir, copyDir string) (*filestore.Copied, error)
	// Read reads that store without its lock. Only Run needs it.
	Read func(dir, copyDir string) (fencebroker.Reader, error)
	// Standing says that the guests run already and that somebody else started them, as on the lab. This host then only draws the names of
	// launches, and never starts, stops, pauses or slows one: each call for that fails. So nothing it says proves an end.
	Standing bool
	// Inventory is what the broker looks at before it stops a guest. Nil finds what the members of the enrolment say.
	Inventory fencebroker.Collateral
}

// Host runs the broker and supervises the VMs.
type Host struct {
	cfg       Config
	key       ed25519.PrivateKey
	allowlist []byte
	kernel    atomic.Pointer[fencebroker.Kernel] // the machine and its boot: at first the true one, and one that is drawn behind each PowerCut
	guests    []*guest

	mu       sync.Mutex // of what follows
	broker   *fencebroker.Broker
	store    *filestore.Copied
	plans    []fencebroker.Plan
	approved map[record.Hash]*Approval // by the digest of its paper
}

// Approval is what a person wrote about one stop.
type Approval struct {
	Run, Attempt record.UUID
	Target       codec.Target
	nonce        record.Hash // of the one request that used it
}

// errStanding is the answer to each call that would do something to a guest of somebody else.
var errStanding = errors.New("fencehost: these guests are not this host's to start, stop, pause or slow")

// New takes VMs that are off: an end that nobody watched from the start is never proven.
func New(cfg Config) (*Host, error) {
	h := &Host{cfg: cfg, approved: map[record.Hash]*Approval{}}
	if h.cfg.Clock == nil {
		h.cfg.Clock = wall{}
	}
	if h.cfg.Call == 0 {
		h.cfg.Call = fencebroker.RPCBudget
	}
	if h.cfg.Say == nil {
		h.cfg.Say = func(string, ...any) {}
	}
	if cfg.Open == nil {
		return nil, errors.New("fencehost: nothing opens the store")
	}
	if len(cfg.Names) == 0 || len(cfg.Names) > len(codec.EnrolledNames) {
		return nil, fmt.Errorf("fencehost: %d VMs", len(cfg.Names))
	}
	boot, err := hostBoot()
	if err != nil {
		return nil, err
	}
	// The machine gets a name of this run: a host of tests need not have one in its firmware.
	name := draw()
	h.kernel.Store(&fencebroker.Kernel{Host: sha256.Sum256(name[:]), Boot: boot})
	for _, name := range cfg.Names {
		g := &guest{name: name, dir: filepath.Join(cfg.VMs, name), id: draw()}
		if running, err := g.processes(); !cfg.Standing && (err != nil || len(running) != 0) {
			return nil, errors.Join(fmt.Errorf("fencehost: %s runs already: %v", name, running), err)
		}
		h.guests = append(h.guests, g)
	}
	return h, nil
}

// Enrol says who lives in the VMs, in their order. It makes the key, the allowlist and the store of the broker, once. The VMs that run
// were started by this host in this boot, and only now has their node a name, so the record of their starts comes here.
func (h *Host) Enrol(cluster record.UUID, members ...Member) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.key != nil || len(members) != len(h.guests) {
		return fmt.Errorf("fencehost: %d members for %d VMs, or a second enrolment", len(members), len(h.guests))
	}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	a := codec.Allowlist{HostKeySHA256: record.Hash{1}, Datastore: codec.Datastore, Root: codec.DatastoreRoot, AttestationKey: [32]byte(pub)}
	for i, g := range h.guests {
		g.mu.Lock()
		g.member = members[i]
		g.mu.Unlock()
		// The names are those of the lab, as the allowlist knows no other ones.
		a.Targets = append(a.Targets, codec.EnrolledTarget{Name: codec.EnrolledNames[i], VM: g.id, Node: members[i].Node, Cluster: cluster, ConfigPath: g.dir + "/port",
			ConfigSHA256: sha256.Sum256([]byte(g.name)), Datasets: []uint64{uint64(i + 1)}, Disks: []record.Hash{sha256.Sum256([]byte(g.disk()))}})
	}
	if h.allowlist, err = codec.EncodeAllowlist(a); err != nil {
		return err
	}
	for _, d := range []string{"store/attest", "store/audit", "store/guard", "store/ops", "copy/guard"} {
		if err := os.MkdirAll(filepath.Join(h.cfg.Dir, d), 0o700); err != nil {
			return err
		}
	}
	for _, d := range []string{"store", "copy"} {
		if err := os.WriteFile(filepath.Join(h.cfg.Dir, d, fencebroker.AllowlistPath), h.allowlist, 0o400); err != nil {
			return err
		}
	}
	h.key = key
	for _, g := range h.guests {
		g.mu.Lock()
		runs, t := g.over != nil && !g.isOver(), g.target()
		g.mu.Unlock()
		if !runs {
			continue
		}
		if err := h.recordStart(t); err != nil {
			return err
		}
	}
	return nil
}

// recordStart records a start as the launch guard of the lab does. h.mu is held, and no broker has the store.
func (h *Host) recordStart(t codec.Target) error {
	s, err := h.open()
	if err != nil {
		return err
	}
	return errors.Join(fencebroker.RecordStart(s, t.VM, t.Launch, *h.kernel.Load()), s.Close())
}

// PowerCut is the power cut of the host: all VMs lose their power at once, and the host and its broker start again. Nobody saw how a
// VM ended, so no stop of these launches is ever proven. That the host started again is what proves their end.
func (h *Host) PowerCut() error {
	if h.cfg.Standing {
		return errStanding
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, g := range h.guests {
		if err := g.loses(); err != nil {
			return err
		}
	}
	h.kernel.Store(&fencebroker.Kernel{Host: h.kernel.Load().Host, Boot: draw()})
	h.cfg.Say("fence host: the power was cut, and this is boot %v", h.kernel.Load().Boot)
	if h.store == nil {
		return nil
	}
	return h.restart()
}

// Allowlist are the bytes that the nodes get.
func (h *Host) Allowlist() []byte { return slices.Clone(h.allowlist) }

// Plan approves a run: any of the VMs may be stopped in it, with the roles that the members have. The broker process starts again with it.
func (h *Host) Plan(run, recovery record.UUID, plan record.Hash) error {
	if h.cfg.Standing {
		return errStanding
	}
	p := fencebroker.Plan{Run: run, Recovery: recovery, Form: codec.Form1, PlanSHA256: plan}
	for _, g := range h.guests {
		p.Targets = append(p.Targets, fencebroker.PlanTarget{VM: g.id, Collateral: g.member.Roles})
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.plans = append(h.plans, p)
	return h.restart()
}

// Approve lets one request name this paper, by its digest, for the stop that a says. The same paper again changes nothing.
func (h *Host) Approve(paper []byte, a Approval) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if d := sha256.Sum256(paper); h.approved[d] == nil {
		h.approved[d] = &a
	}
}

// Restart is another broker process over the same records.
func (h *Host) Restart() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.restart()
}

func (h *Host) restart() error {
	if h.store != nil {
		if err := h.store.Close(); err != nil {
			return err
		}
		h.store, h.broker = nil, nil
	}
	s, err := h.open()
	if err != nil {
		return err
	}
	b, err := h.over(s)
	if err != nil {
		return errors.Join(err, s.Close())
	}
	h.store, h.broker = s, b
	return nil
}

// over is a broker over the open store s. h.mu is held.
func (h *Host) over(s *filestore.Copied) (*fencebroker.Broker, error) {
	k := *h.kernel.Load()
	return fencebroker.New(fencebroker.Config{Profile: fencebroker.ProfileNative, Store: s, Executor: executor{h}, Collateral: h.inventory(), Authorizer: authorizer{h},
		Clock: h.cfg.Clock, Key: h.key, HostBoot: k.Boot, Kernel: func() (fencebroker.Kernel, error) { return k, nil }, Boot: draw(), Plans: h.plans})
}

func (h *Host) inventory() fencebroker.Collateral {
	if h.cfg.Inventory == nil {
		return inventory{h}
	}
	return h.cfg.Inventory
}

func (h *Host) open() (s *filestore.Copied, err error) {
	// A program that this process starts at the same moment has a copy of the lock's file until its exec.
	for until := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		s, err = h.cfg.Open(filepath.Join(h.cfg.Dir, "store"), filepath.Join(h.cfg.Dir, "copy"))
		if !errors.Is(err, filestore.ErrLocked) || !time.Now().Before(until) {
			return s, err
		}
	}
}

// Broker is the broker process that runs now, or an error before the first plan.
func (h *Host) Broker() (*fencebroker.Broker, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.broker == nil {
		return nil, errors.New("fencehost: no broker runs: no run was approved")
	}
	return h.broker, nil
}

// Close ends the broker and lets go of the VMs. They run on.
func (h *Host) Close() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	var err error
	if h.store != nil {
		err = h.store.Close()
	}
	h.store, h.broker = nil, nil
	for _, g := range h.guests {
		g.mu.Lock()
		err = errors.Join(err, g.release())
		g.mu.Unlock()
	}
	return err
}

// Start starts a VM in a new launch, watches its process, and waits until vm.sh says that it is up. A VM that the
// broker fenced gets a grant for the launch first.
func (h *Host) Start(ctx context.Context, name string) (codec.Target, error) {
	g, err := h.guest(func(g *guest) bool { return g.name == name })
	if err != nil {
		return codec.Target{}, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if h.cfg.Standing {
		if g.launch.Launch != (record.UUID{}) {
			return codec.Target{}, errStanding // it runs in the launch of the first call
		}
		g.launch = codec.NodeLaunch{Node: g.member.Node, Incarnation: draw(), Launch: draw()}
		return g.target(), nil
	}
	if _, err := os.Stat(g.dir + "/seeded"); err != nil {
		return codec.Target{}, fmt.Errorf("fencehost: start it once by vm.sh, as its first start is two: %w", err)
	}
	if running, err := g.processes(); err != nil || len(running) != 0 {
		return codec.Target{}, errors.Join(fmt.Errorf("fencehost: %s runs already: %v", g.name, running), err)
	}
	l := codec.NodeLaunch{Node: g.member.Node, Incarnation: draw(), Launch: draw()}
	l, err = h.permit(ctx, g, l)
	if err != nil {
		return codec.Target{}, err
	}
	if err := g.release(); err != nil {
		return codec.Target{}, err
	}
	g.launch = l
	c := exec.CommandContext(ctx, h.cfg.Script, "start", g.name) //nolint:gosec // the script and the names of who runs the test
	c.Env = append(os.Environ(), "HFS_VMS="+h.cfg.VMs, "HFS_VM_ARGS="+strings.TrimSpace(os.Getenv("HFS_VM_ARGS")+" "+g.arguments()))
	var said strings.Builder
	out := &locked{w: &said}
	c.Stdout, c.Stderr, c.WaitDelay = out, out, time.Second // the VM can hold the pipe
	if err := c.Run(); err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return codec.Target{}, fmt.Errorf("fencehost: start %s: %w\n%s", g.name, err, out.String())
	}
	if err := g.watch(h.cfg.Clock); err != nil {
		return codec.Target{}, err
	}
	h.cfg.Say("fence host: %s runs in launch %v, process %d", g.name, l.Launch, g.pid)
	return g.target(), nil
}

// permit is what the launch guard asks of the broker. Only nil permits the start, and then the start is recorded.
func (h *Host) permit(ctx context.Context, g *guest, l codec.NodeLaunch) (codec.NodeLaunch, error) {
	h.mu.Lock()
	b := h.broker
	if b == nil { // no broker holds the store: none was approved a run, or each run of Run was a process of its own
		defer h.mu.Unlock()
		if h.key == nil {
			return l, nil // Enrol records it
		}
		s, err := h.open()
		if err != nil {
			return l, err
		}
		n, err := fencebroker.NextStartOf(s, g.id)
		if err == nil && n != nil && n.Granted != nil && n.Started == 0 {
			l = *n.Granted // by Grant; without one the guest does not start
		}
		if err == nil {
			err = fencebroker.RecordStart(s, g.id, l, *h.kernel.Load())
		}
		return l, errors.Join(err, s.Close())
	}
	h.mu.Unlock()
	return l, grants(ctx, b, g, l)
}

func grants(ctx context.Context, b *fencebroker.Broker, g *guest, l codec.NodeLaunch) error {
	err := b.CheckLaunch(g.id, l)
	if err == nil {
		return b.RecordStart(g.id, l)
	}
	if !errors.Is(err, fencebroker.ErrInhibited) {
		return err
	}
	grant := record.Artifact{Kind: 6, ID: draw(), Length: 1, SHA256: sha256.Sum256(l.Launch[:])}
	if err := b.AuthorizeRecoveryLaunch(ctx, g.id, l, grant); err != nil {
		return err
	}
	return b.RecordStart(g.id, l)
}

// Target is the launch of a VM, the last one if it ended.
func (h *Host) Target(name string) (codec.Target, error) {
	g, err := h.guest(func(g *guest) bool { return g.name == name })
	if err != nil {
		return codec.Target{}, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.target(), nil
}

// SlowDisk lets the second disk of a VM, which holds its pool, do only so many reads and writes in a second; 0 is no limit.
func (h *Host) SlowDisk(ctx context.Context, name string, each int) error {
	g, err := h.guest(func(g *guest) bool { return g.name == name })
	if err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if h.cfg.Standing {
		return errStanding
	}
	return tell(ctx, g.socket(), h.cfg.Call, fmt.Sprintf(`{"execute":"block_set_io_throttle","arguments":{"device":"virtio1","bps":0,"bps_rd":0,"bps_wr":0,"iops":%d,"iops_rd":0,"iops_wr":0}}`, each))
}

func (h *Host) guest(is func(*guest) bool) (*guest, error) {
	i := slices.IndexFunc(h.guests, is)
	if i < 0 {
		return nil, errors.New("fencehost: no such VM")
	}
	return h.guests[i], nil
}

func draw() (u record.UUID) {
	_, _ = rand.Read(u[:]) // never fails
	u[6], u[8] = u[6]&0x0f|0x40, u[8]&0x3f|0x80
	return u
}

func hostBoot() (u record.UUID, err error) {
	raw, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return u, err
	}
	b, err := hex.DecodeString(strings.ReplaceAll(strings.TrimSpace(string(raw)), "-", ""))
	if err != nil || len(b) != len(u) {
		return u, fmt.Errorf("fencehost: boot id %q: %w", raw, err)
	}
	return record.UUID(b), nil
}

type wall struct{}

func (wall) Now() time.Time { return time.Now() }

func (wall) Sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// locked is a writer that a process may still use after its command was given up.
type locked struct {
	mu sync.Mutex
	w  *strings.Builder
}

func (l *locked) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.w.Write(p) }
func (l *locked) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.w.String() }
