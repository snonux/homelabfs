//go:build linux

// Package walk drives two CSI node services on one claim store through random
// calls and faults, as kubelet would, and checks what must hold after every step
// (the reviewer's walks of task va5). Only tests import it.
package walk

import (
	"context"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"git.buetow.org/homelabfs/internal/csidriver"
	"git.buetow.org/homelabfs/internal/csidriver/fakehost"
	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/nodemount"
)

// Guest is one worker's guest with its mount library.
type Guest interface {
	// Open is a start of the driver: it returns the library on its old records.
	Open(csidriver.Export) csidriver.Mounts
	Mounts() []string // the targets that are mounted
	Break(*rand.Rand) // lets one of the next mounts or umounts go wrong
	Heal()
	Reboot()
}

// Setup makes the two guests of one walk, for hosts with this address.
type Setup struct {
	Server netip.Addr
	Dir    string // an empty directory
	Guests [2]Guest
	// Daemon, if set, makes a worker's real backend, which serves one view of each
	// volume: OneView.
	Daemon func(claims *csirecord.MemoryClaims, worker int) fakehost.Daemon
}

// OneView has every volume's only view under a real backend.
var OneView = map[csirecord.ID]string{fakehost.ID(10): "music-writer", fakehost.ID(11): "sync-data", fakehost.ID(12): "idle"}

type worker struct {
	name      string
	host      *fakehost.Host
	guest     Guest
	mounts    csidriver.Mounts
	node      *csidriver.Node
	dir       string
	state     string
	boot      byte
	filterErr error
	// What this worker's kubelet believes.
	device  map[string]belief
	pod     map[string]belief
	podName map[string]string // the pod that wants or has the view
}

type belief int

const (
	none belief = iota
	uncertain
	there
)

type walk struct {
	t       testing.TB
	r       *rand.Rand
	views   []string
	workers []*worker
	pods    int
	faults  int // percent of the steps
	trace   []string
	done    map[string]int
}

var quiet = slog.New(slog.DiscardHandler)

var (
	volumes = []csirecord.ID{fakehost.ID(10), fakehost.ID(11)}
	views   = []string{volumes[0].String() + "/music-writer", volumes[0].String() + "/music-state", volumes[1].String() + "/sync-data"}
	idle    = fakehost.ID(12).String() + "/idle" // never staged: a contact, nothing else
)

// Many makes walks one after another in four parallel parts, each with its own
// seeds, and logs what was reached. HFS_CSI_WALKS sets another number for a
// longer search, which then has no time limit.
func Many(t *testing.T, walks int, limit time.Duration, one func(t *testing.T, seed uint64) map[string]int) {
	if s := os.Getenv("HFS_CSI_WALKS"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil {
			t.Fatal(err)
		}
		walks, limit = n, 24*time.Hour
	}
	const parts = 4
	for part := range parts {
		t.Run(strconv.Itoa(part), func(t *testing.T) {
			t.Parallel()
			total, began, n := map[string]int{}, time.Now(), 0
			for seed := part; seed < walks && time.Since(began) < limit; seed += parts {
				for k, c := range one(t, uint64(seed)) {
					total[k] += c
				}
				n++
			}
			t.Logf("%d walks: %v", n, total)
		})
	}
}

// Run makes one walk of steps steps and then lets everything end. It returns how
// often each kind of step was taken or succeeded.
func Run(t testing.TB, seed uint64, steps int, s Setup) map[string]int {
	t.Helper()
	w := &walk{t: t, r: rand.New(rand.NewPCG(seed, 1)), views: views, done: map[string]int{}}
	if s.Daemon != nil {
		w.views = []string{views[0], views[2]}
	}
	w.faults = 3 + w.r.IntN(33)
	claims := fakehost.Claims(t, volumes[0], volumes[1], fakehost.ID(12))
	for i, name := range []string{"r0", "r1"} {
		x := &worker{name: name, host: fakehost.New(t, claims, name, byte(2+i), s.Server), guest: s.Guests[i], boot: byte(20 + 100*i),
			dir: fmt.Sprintf("%s/%s", s.Dir, name), state: fmt.Sprintf("%s/%s-intents", s.Dir, name)}
		if err := os.MkdirAll(x.state, 0o700); err != nil {
			t.Fatal(err)
		}
		if s.Daemon != nil {
			x.host.Use(s.Daemon(claims, i))
		}
		w.workers = append(w.workers, x)
		w.forget(x)
		w.start(x)
	}
	defer func() {
		if t.Failed() {
			t.Logf("seed %d:\n%s", seed, strings.Join(w.trace, "\n"))
		}
	}()
	for range steps {
		w.step(w.workers[w.r.IntN(2)])
		w.check()
	}
	w.finish()
	return w.done
}

func (w *walk) note(x *worker, format string, args ...any) {
	w.trace = append(w.trace, x.name+" "+fmt.Sprintf(format, args...))
}

func (w *walk) bad(format string, args ...any) {
	w.t.Helper()
	w.t.Fatalf(format, args...)
}

func (w *walk) forget(x *worker) {
	x.device, x.pod, x.podName = map[string]belief{}, map[string]belief{}, map[string]string{}
}

func (w *walk) start(x *worker) {
	w.t.Helper()
	x.mounts = x.guest.Open(csidriver.Export{Host: x.host})
	var err error
	x.node, err = csidriver.NewNode(csidriver.NodeConfig{Worker: x.name, Boot: fakehost.ID(x.boot), Host: x.host, Mounts: x.mounts, StateDir: x.state, KubeletDir: x.dir,
		GuestFilter: func(context.Context) error { return x.filterErr }, Log: quiet})
	if err != nil {
		w.t.Fatal(err)
	}
}

func (w *walk) chance(percent int) bool { return w.r.IntN(100) < percent }

// step is one fault, one event or one call.
func (w *walk) step(x *worker) {
	ops := []csihostapi.Operation{csihostapi.OpStatus, csihostapi.OpStage, csihostapi.OpUnstage, csihostapi.OpPublish, csihostapi.OpUnpublish}
	if w.chance(w.faults) {
		o, f := ops[w.r.IntN(len(ops))], []fakehost.Fault{fakehost.Lost, fakehost.Reply, fakehost.Late, fakehost.Running}[w.r.IntN(4)]
		w.note(x, "fault %s %d", o, f)
		x.host.Fail(o, f)
	}
	if w.chance(w.faults / 3) {
		w.note(x, "guest fault")
		x.guest.Break(w.r)
	}
	switch n := w.r.IntN(100); {
	case n < 12:
		if late := x.host.Waiting(); late > 0 {
			i := w.r.IntN(late)
			w.note(x, "deliver %d of %d", i, late)
			x.host.DeliverOne(i)
			w.done["late"]++
		}
	case n < 18:
		w.note(x, "driver restart")
		w.start(x)
		w.done["driver restart"]++
	case n < 21:
		w.note(x, "daemon restart")
		x.host.Restart()
		w.done["daemon restart"]++
	case n < 24:
		w.note(x, "authority change")
		x.host.Transition()
		w.done["authority change"]++
	case n < 26:
		w.note(x, "guest reboot")
		x.guest.Reboot()
		x.boot++
		w.forget(x)
		w.start(x)
		w.done["reboot"]++
	case n < 29:
		w.note(x, "the host sees the old VM gone")
		x.host.EndOtherBoots(fakehost.ID(x.boot))
	case n < 33 && w.chance(w.faults*2):
		reasons := []csihostapi.Reason{"", "", csihostapi.ReasonRecovering, csihostapi.ReasonEnforcement}
		reason := reasons[w.r.IntN(len(reasons))]
		w.note(x, "ready %q", reason)
		x.host.SetReady(reason)
	case n < 36:
		x.filterErr = nil
		if w.chance(40) {
			x.filterErr = fmt.Errorf("no table")
		}
		w.note(x, "filter %v", x.filterErr)
	case n < 38:
		w.note(x, "the next revocation fails")
		x.host.Interrupt()
	case n < 40:
		answers := []csihostapi.Answer{"", "", csihostapi.AnswerWaiting}
		a := answers[w.r.IntN(len(answers))]
		w.note(x, "answer %q", a)
		x.host.SetAnswer(a)
	default:
		w.call(x, w.views[w.r.IntN(len(w.views))])
	}
}

// call lets kubelet do for the view what fits its belief, or repeat itself.
func (w *walk) call(x *worker, v string) {
	switch {
	case x.pod[v] == none && x.device[v] != none && w.chance(35):
		w.unstage(x, v)
	case x.pod[v] != none && w.chance(50):
		w.unpublish(x, v)
	case x.device[v] == there && w.chance(80):
		w.publish(x, v)
	default:
		w.stage(x, v)
	}
}

func (x *worker) staging(v string) string {
	return x.dir + "/plugins/kubernetes.io/csi/" + v[len(v)-6:]
}
func (x *worker) target(v string) string {
	return x.dir + "/pods/" + x.podName[v] + "/volumes/kubernetes.io~csi/pv/mount"
}

func capability() *csi.VolumeCapability {
	return &csi.VolumeCapability{AccessMode: &csi.VolumeCapability_AccessMode{Mode: csi.VolumeCapability_AccessMode_SINGLE_NODE_WRITER},
		AccessType: &csi.VolumeCapability_Mount{Mount: &csi.VolumeCapability_MountVolume{}}}
}

func (w *walk) result(x *worker, what, v string, err error) {
	w.note(x, "%s %s: %v", what, v[len(v)-6:], err)
	if err == nil {
		w.done[what]++
	}
}

// believe is kubelet's rule (docs/spec/CSI-driver.md): a final code makes it
// forget what was uncertain, never what it knows to be mounted.
func believe(old belief, err error) belief {
	switch status.Code(err) {
	case codes.OK:
		return there
	case codes.Canceled, codes.DeadlineExceeded, codes.Unavailable, codes.ResourceExhausted, codes.Aborted:
		return max(old, uncertain)
	}
	if old == there {
		return there
	}
	return none
}

func (w *walk) stage(x *worker, v string) {
	w.t.Helper()
	_, err := x.node.NodeStageVolume(context.Background(), &csi.NodeStageVolumeRequest{VolumeId: v, StagingTargetPath: x.staging(v), VolumeCapability: capability()})
	w.result(x, "stage", v, err)
	x.device[v] = believe(x.device[v], err)
	if err == nil && !slices.Contains(x.guest.Mounts(), x.staging(v)) {
		w.bad("stage succeeded without a mount")
	}
	if x.device[v] == none {
		volume, view, _ := strings.Cut(v, "/")
		for _, id := range volumes {
			if s := x.host.Current(id); s != nil && id.String() == volume && s.View == view && s.Boot == fakehost.ID(x.boot) {
				w.bad("kubelet forgets %s after %v, but the host has stage %d", v, err, s.Generation)
			}
		}
	}
}

func (w *walk) unstage(x *worker, v string) {
	w.t.Helper()
	_, err := x.node.NodeUnstageVolume(context.Background(), &csi.NodeUnstageVolumeRequest{VolumeId: v, StagingTargetPath: x.staging(v)})
	w.result(x, "unstage", v, err)
	if err != nil {
		return
	}
	x.device[v] = none
	if slices.Contains(x.guest.Mounts(), x.staging(v)) {
		w.bad("unstage succeeded and the mount is there")
	}
}

func (w *walk) publish(x *worker, v string) {
	w.t.Helper()
	if x.pod[v] == none && (x.podName[v] == "" || w.chance(60)) { // otherwise the same pod comes again
		w.pods++
		x.podName[v] = fmt.Sprintf("pod-%d", w.pods)
	}
	_, err := x.node.NodePublishVolume(context.Background(), &csi.NodePublishVolumeRequest{VolumeId: v, StagingTargetPath: x.staging(v), TargetPath: x.target(v),
		VolumeCapability: capability(), VolumeContext: map[string]string{"csi.storage.k8s.io/pod.uid": x.podName[v]}})
	w.result(x, "publish", v, err)
	x.pod[v] = believe(x.pod[v], err)
	if m := x.guest.Mounts(); err == nil && (!slices.Contains(m, x.target(v)) || !slices.Contains(m, x.staging(v))) {
		w.bad("publish succeeded without a mount")
	}
	if x.pod[v] == none && slices.Contains(x.guest.Mounts(), x.target(v)) {
		w.bad("kubelet forgets %s after %v, but it is mounted", x.target(v), err)
	}
}

func (w *walk) unpublish(x *worker, v string) {
	w.t.Helper()
	_, err := x.node.NodeUnpublishVolume(context.Background(), &csi.NodeUnpublishVolumeRequest{VolumeId: v, TargetPath: x.target(v)})
	w.result(x, "unpublish", v, err)
	if err != nil {
		return
	}
	x.pod[v] = none
	if slices.Contains(x.guest.Mounts(), x.target(v)) {
		w.bad("unpublish succeeded and the mount is there")
	}
}

// check: every mount has a record, and its volume's claim names its stage.
func (w *walk) check() {
	w.t.Helper()
	for _, x := range w.workers {
		for _, target := range x.guest.Mounts() {
			r, ok := x.mounts.Lookup(target)
			if !ok {
				w.bad("%s: no record explains the mount at %s", x.name, target)
			}
			for _, id := range volumes {
				if id.String() != r.ID.Volume {
					continue
				}
				c, s := x.host.Claim(id), x.host.Current(id)
				if c.Worker != x.name || c.Stage != r.ID.Stage {
					w.bad("%s: %s is mounted under stage %d, but the claim is %q stage %d", x.name, target, r.ID.Stage, c.Worker, c.Stage)
				}
				if g := r.ID.Publication; g != 0 && r.Phase == nodemount.PhaseMounted && (s == nil || !slices.ContainsFunc(s.Publications, func(p csirecord.Publication) bool { return p.Generation == g })) {
					w.bad("%s: publication %d is bound at %s, but the host does not list it", x.name, g, target)
				}
			}
		}
	}
}

// finish: calls stop failing, kubelet ends what it knows of, the late requests
// arrive at some point, and any other call follows. Then nothing may be left.
func (w *walk) finish() {
	w.t.Helper()
	deliver := func() {
		for _, x := range w.workers {
			w.note(x, "everything late arrives")
			x.host.Deliver()
			x.host.EndOtherBoots(fakehost.ID(x.boot))
		}
		w.check()
	}
	for _, x := range w.workers {
		w.note(x, "healed")
		x.host.Heal()
		x.guest.Heal()
		x.filterErr = nil
	}
	early := w.chance(50)
	if early {
		deliver()
	}
	for _, x := range w.workers {
		for _, v := range w.views {
			for try := 0; x.pod[v] != none || x.device[v] != none; try++ {
				if try == 20 {
					w.bad("%s: %s cannot be ended", x.name, v)
				}
				if x.pod[v] != none {
					w.unpublish(x, v)
				} else {
					w.unstage(x, v)
				}
				w.check()
				if try > 3 {
					time.Sleep(time.Second)
				}
			}
		}
	}
	if !early {
		deliver()
	}
	for _, x := range w.workers {
		if w.chance(50) {
			w.note(x, "driver restart")
			w.start(x)
		}
		for range 2 { // the first contact may only learn that the host answers again
			if _, err := x.node.NodeUnstageVolume(context.Background(), &csi.NodeUnstageVolumeRequest{VolumeId: idle, StagingTargetPath: x.staging(idle)}); err != nil {
				w.t.Fatal(err)
			}
		}
		if m := x.guest.Mounts(); len(m) != 0 {
			w.bad("%s: mounts are left: %v", x.name, m)
		}
	}
	for _, id := range volumes {
		if c := w.workers[0].host.Claim(id); c.Worker != "" && c.Stage != 0 {
			w.bad("nobody ends the claim of %s stage %d", c.Worker, c.Stage)
		}
	}
}
