//go:build linux

package nodemount

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

const (
	busyText = "umount.nfs: /x: device is busy"
	port     = 20490
	rootID   = 14868532337183084562 // above 1<<63, as a real fileid was
)

// rootFS is the guest's local filesystem. Only tests that need it put it into
// the table.
var rootFS = mountEntry{ID: 1, Device: "8:1", Root: "/", Target: "/", FSType: "xfs", Source: "/dev/vda1",
	Options: []string{"rw"}, SBOptions: []string{"rw"}}

// fakeKernel stands for the guest: its mounts, its clock, its children. It
// outlives a Manager, so reopening one is a driver restart.
type fakeKernel struct {
	t    *testing.T
	base time.Time

	mu       sync.Mutex
	boot     string
	table    []mountEntry
	other    []mountEntry // in other mount namespaces only
	alive    []superblock // NFS superblocks without a mount
	nextID   int
	inode    uint64
	argv     [][]string
	at       []time.Duration // start time of each umount
	running  map[string]*child
	peak     int
	umounts  []step        // outcome of the next umounts; default: works at once
	mounting []step        // the same for mounts
	statGate chan struct{} // while set, stat of a mounted target blocks
	mutate   func(*mountEntry)
	state    ExportState
	stateErr error
	asked    int
	onAsk    func() // runs once, during the next question to the host
	device   string // what stat says instead of the mount's device
}

// step is what one child does.
type step struct {
	code int
	out  string
	hold chan struct{} // run until closed
	took time.Duration
	keep bool // exits 0 without effect
	// The driver dies (a panic with errDied) before or after the child exists.
	dieBefore, dieAfter bool
	fail                error // the child cannot be started
}

func newKernel(t *testing.T) *fakeKernel {
	return &fakeKernel{t: t, base: time.Now(), boot: "boot-1", nextID: 100, inode: rootID, running: map[string]*child{},
		state: ExportState{Answer: AnswerServing, Authority: "inc1/1", Stop: StopUnknown}}
}

func (k *fakeKernel) system() system {
	return system{
		mounts:    func() ([]mountEntry, error) { return k.list(false), nil },
		allMounts: func() ([]mountEntry, error) { return k.list(true), nil },
		superblocks: func() ([]superblock, error) {
			k.mu.Lock()
			defer k.mu.Unlock()
			return slices.Clone(k.alive), nil
		},
		stat:      k.stat,
		boottime:  func() time.Duration { return time.Since(k.base) + time.Hour },
		bootID:    func() (string, error) { return k.boot, nil },
		prepare:   func(string) error { return nil },
		placement: func() error { return nil },
	}
}

func (k *fakeKernel) list(all bool) []mountEntry {
	k.mu.Lock()
	defer k.mu.Unlock()
	if all {
		return slices.Concat(k.table, k.other)
	}
	return slices.Clone(k.table)
}

func (k *fakeKernel) stat(path string) (string, uint64, error) {
	k.mu.Lock()
	here, gate, device := at(k.table, path), k.statGate, k.device
	k.mu.Unlock()
	if len(here) == 0 {
		return "8:1", 2, nil
	}
	if gate != nil {
		<-gate
	}
	if device == "" {
		device = here[0].Device
	}
	return device, k.inode, nil
}

func (k *fakeKernel) ExportState(context.Context, Identity) (ExportState, error) {
	k.mu.Lock()
	hook := k.onAsk
	k.onAsk = nil
	k.mu.Unlock()
	if hook != nil {
		hook()
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.asked++
	return k.state, k.stateErr
}

func (k *fakeKernel) serve(answer Answer, authority string, stop StopKind) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.state = ExportState{Answer: answer, Authority: authority, Stop: stop}
}

func (k *fakeKernel) start(key string, argv []string) (*child, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.running[key] != nil {
		return nil, errRunning
	}
	umount := filepath.Base(argv[0]) == "umount"
	queue := &k.mounting
	if umount {
		queue = &k.umounts
	}
	var s step
	if len(*queue) > 0 {
		s, *queue = (*queue)[0], (*queue)[1:]
	}
	if s.dieBefore {
		panic(errDied)
	}
	if s.fail != nil {
		return nil, s.fail
	}
	k.argv = append(k.argv, argv)
	if umount {
		k.at = append(k.at, time.Since(k.base))
	}
	c := &child{done: make(chan struct{}), known: true, code: s.code, output: s.out}
	k.running[key] = c
	k.peak = max(k.peak, len(k.running))
	finish := func() {
		k.mu.Lock()
		defer k.mu.Unlock()
		if s.code == 0 && !s.keep {
			k.effect(argv)
		}
		c.finished = time.Since(k.base) + time.Hour
		delete(k.running, key)
		close(c.done)
	}
	go func() {
		time.Sleep(s.took)
		if s.hold != nil {
			<-s.hold
		}
		finish()
	}()
	if s.dieAfter {
		panic(errDied)
	}
	return c, nil
}

// adopt gives a second view of a running child, as the real runner does: the
// exit status is lost.
func (k *fakeKernel) adopt(key string) (*child, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	c := k.running[key]
	if c == nil {
		return nil, nil
	}
	a := &child{done: make(chan struct{})}
	go func() {
		<-c.done
		a.finished, a.output = c.finished, c.output
		close(a.done)
	}()
	return a, nil
}

// mountFlags are the options that the kernel keeps for each mount, not for the
// superblock.
func mountFlags(opts []string) []string {
	flags := []string{"rw"}
	if slices.Contains(opts, "ro") {
		flags[0] = "ro"
	}
	for _, o := range []string{"nosuid", "nodev"} {
		if slices.Contains(opts, o) {
			flags = append(flags, o)
		}
	}
	return flags
}

func (k *fakeKernel) effect(argv []string) {
	target := argv[len(argv)-1]
	if filepath.Base(argv[0]) == "umount" {
		k.table = slices.DeleteFunc(k.table, func(e mountEntry) bool { return e.Target == target })
		return
	}
	k.nextID++
	e := mountEntry{ID: k.nextID, Device: "0:26", Root: "/", Target: target, FSType: "nfs", Source: argv[len(argv)-2]}
	if argv[1] == "-t" {
		opts := strings.Split(argv[4], ",")
		e.Options = append(mountFlags(opts), "relatime")
		// The kernel shows two of the options in another form.
		seen := strings.NewReplacer("nosuid,", "", "nodev,", "", "actimeo=1", "acregmin=1,acregmax=1,acdirmin=1,acdirmax=1", "lookupcache=positive", "lookupcache=pos").Replace(argv[4])
		e.SBOptions = append(strings.Split(seen, ","), "local_lock=all", "addr=10.9.0.1")
	} else {
		// Without a mount there, bind takes the local directory.
		from := mountEntry{Device: rootFS.Device, Root: argv[3], FSType: rootFS.FSType, Source: rootFS.Source,
			Options: rootFS.Options, SBOptions: rootFS.SBOptions}
		if staged := at(k.table, argv[3]); len(staged) > 0 {
			from = staged[0]
		}
		e.Device, e.Root, e.FSType = from.Device, from.Root, from.FSType
		e.Source, e.SBOptions, e.Options = from.Source, from.SBOptions, from.Options
		// Other options are a remount, which replaces those of the copied mount.
		if opts := strings.Split(argv[2], ","); len(opts) > 1 {
			e.Options = append(mountFlags(opts), "relatime")
		}
	}
	if k.mutate != nil {
		k.mutate(&e)
	}
	k.table = append(k.table, e)
}

// set changes the guest while children may run.
func (k *fakeKernel) set(change func()) {
	k.mu.Lock()
	defer k.mu.Unlock()
	change()
}

func (k *fakeKernel) umountCount() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.at)
}

type rig struct {
	*fakeKernel
	dir   string
	m     *Manager
	waits []Wait // from Config.Observe
}

func newRig(t *testing.T) *rig {
	r := &rig{fakeKernel: newKernel(t), dir: t.TempDir()}
	r.open()
	return r
}

func (r *rig) open() {
	r.t.Helper()
	m, err := open(Config{StateDir: r.dir, Server: netip.MustParseAddr("10.9.0.1"), Export: r.fakeKernel,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Observe: func(_ Record, w Wait) { r.waits = append(r.waits, w) }},
		r.system(), r.fakeKernel)
	if err != nil {
		r.t.Fatal(err)
	}
	r.m = m
}

// restart is a driver restart: a new Manager on the same directory and guest.
func (r *rig) restart() {
	r.t.Helper()
	if err := r.m.Close(); err != nil {
		r.t.Fatal(err)
	}
	r.open()
}

const (
	stagePath = "/kubelet/stage"
	podPath   = "/kubelet/pod"
)

func stageID(s uint64) Identity { return Identity{Volume: "vol-a", View: "music-writer", Stage: s} }
func podID(s, g uint64) Identity {
	id := stageID(s)
	id.Publication = g
	return id
}
func stageReq(s uint64) StageRequest {
	return StageRequest{ID: stageID(s), Target: stagePath, Port: port, FileID: rootID}
}
func podReq(s, g uint64) PublishRequest {
	return PublishRequest{ID: podID(s, g), Staged: stagePath, Target: podPath}
}

func (r *rig) stage(s uint64) Record {
	r.t.Helper()
	rec, err := r.m.Stage(r.t.Context(), stageReq(s))
	if err != nil {
		r.t.Fatal(err)
	}
	return rec
}

func (r *rig) unmount(s uint64) (Record, error) {
	return r.m.Unmount(r.t.Context(), stagePath, stageID(s))
}

var errDied = errors.New("the driver died")

// dies makes an unmount during which the driver dies, then starts a new driver
// after down.
func (r *rig) dies(s uint64, down time.Duration) {
	r.t.Helper()
	func() {
		defer func() {
			if e := recover(); e != errDied {
				r.t.Fatalf("the driver did not die: %v", e)
			}
		}()
		_, err := r.unmount(s)
		r.t.Errorf("unmount returned %v", err)
	}()
	time.Sleep(down)
	r.restart()
}

func (r *rig) last() Wait {
	r.t.Helper()
	rec, _ := r.m.Lookup(stagePath)
	if len(rec.Waits) == 0 {
		r.t.Fatal("no wait recorded")
	}
	return rec.Waits[len(rec.Waits)-1]
}

func wantReason(t *testing.T, err error, code Code, reason string) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Code != code || e.Reason != reason {
		t.Fatalf("error %v, want %s %s", err, code, reason)
	}
}

func bubble(t *testing.T, f func(*testing.T, *rig)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		defer time.Sleep(time.Hour) // of fake time: timed children end, also after a failure
		f(t, newRig(t))
	})
}

func busySteps(n int) []step {
	return slices.Repeat([]step{{code: 16, out: busyText}}, n)
}

func recordFiles(t *testing.T, dir string) int {
	t.Helper()
	f, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	return len(f)
}

func seconds(d time.Duration) string { return fmt.Sprintf("%.0f", d.Seconds()) }
