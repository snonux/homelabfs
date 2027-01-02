//go:build linux

package daemoncli

// One takeover-start runs a whole takeover (task ad5, T12): three daemons, a real etcd with its access control, clients that write,
// and a fence broker that is the real state machine and signatures behind files, over a host that only pretends to have guests
// (exclusiontest). It shows nothing about a real host.

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/approvals"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/brokerfiles"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/exclusiontest"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/transport"
)

// wholeLab is a volume that serves, with the keys of the fence broker at every node.
type wholeLab struct {
	*commandLab
	p    *proof
	rig  *exclusiontest.Rig
	dirs [4]string
	at   int         // the daemon whose controller works
	lost record.UUID // the node that it takes the role of

	mu   sync.Mutex // of the rig, which is made for one goroutine
	away bool       // nobody answers for the broker
}

// quickly is a clock on which C3 waits for a call of the broker a second instead of a minute, and between two questions as good as not.
type quickly struct{ transport.Clock }

func (c quickly) Now() time.Time {
	now := c.Clock.Now()
	return now.Add(now.Sub(wholeBegan) * 600)
}

func (c quickly) WithTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	return c.Clock.WithTimeout(ctx, d/60)
}

var wholeBegan = time.Now()

// labHolder gives every daemon of a wholeLab the snapshot barrier. With HFS_TAKEOVER_HOLDER each test of a takeover runs beside it.
var labHolder = os.Getenv("HFS_TAKEOVER_HOLDER")

// labTransactions gives every daemon of a wholeLab all_origin_transactions. With HFS_TAKEOVER_TRANSACTIONS=1 each test of a takeover runs with
// it, but those of a cold start, which such a volume refuses, and of what the key excludes.
var labTransactions = os.Getenv("HFS_TAKEOVER_TRANSACTIONS") == "1"

// labNodes is how many nodes a lab has. The fourth one keeps no copy of the volume (takeoverfourth_linux_test.go).
var labNodes = 3

func besideTheBarrier(t *testing.T) {
	t.Helper()
	holder, limits := labHolder, evidenceLimits
	labHolder, evidenceLimits = testHolder, retentionServeOptions.journals
	t.Cleanup(func() { labHolder, evidenceLimits = holder, limits })
}

func newWholeLab(t *testing.T) *wholeLab {
	t.Helper()
	l := newWholeLabWith(t, nil)
	l.p.write(1, 2)
	return l
}

// newWholeLabWith has nobody who writes. set may change each config before the start.
func newWholeLabWith(t *testing.T, set func(m int, c *Config), more ...func(*serveOptions)) *wholeLab {
	t.Helper()
	return newWholeLabBetween(t, set, labSteps{}, more...)
}

// labSteps are what a test does while a lab begins.
type labSteps struct {
	start     func(*wholeLab)                                        // before the first start
	installed func(*wholeLab)                                        // the authority is on each disk, and nobody is READY yet
	first     func(m int, below transport.Network) transport.Network // the network of the first launch of each daemon
	set       func(m int, c *Config)                                 // more settings of a lab with a mount
}

func newWholeLabBetween(t *testing.T, set func(m int, c *Config), do labSteps, more ...func(*serveOptions)) *wholeLab {
	t.Helper()
	l := &wholeLab{commandLab: newCommandLab(t), at: 2}
	l.lost = l.node(0)
	l.retirement(true)
	l.gated()
	var nodes []record.UUID
	for m := range l.configs {
		nodes = append(nodes, l.node(m))
	}
	l.rig = exclusiontest.New(t, uuidN(1), nodes...)
	l.rig.Volume = uuidN(7)
	for m := range l.configs {
		l.dirs[m] = l.fenced(m)
		l.set(m, func(c *Config) { c.AllOriginSnapshotHolder = labHolder })
		if set != nil {
			l.set(m, func(c *Config) { set(m, c) })
		}
		if labTransactions {
			l.set(m, func(c *Config) { withTransactionsInstead(m, c) })
		}
		l.set(m, func(c *Config) {
			c.AllOriginReplicaInspect = !c.AllOriginNamelessEnd && c.AllOriginSnapshotHolder == "" && !c.AllOriginTransactions
		}) // it excludes both
	}
	l.settings = record.SettingsManifest(l.configs[0].AllOriginNamelessEnd)
	if l.configs[0].AllOriginTransactions {
		l.settings = record.RunsManifest()
		if l.configs[0].AllOriginNamelessEnd {
			l.settings = record.RunsNamelessManifest()
		}
	}
	l.p = &proof{catchUpCluster: l.catchUpCluster, e: l.e, stop: make(chan struct{})}
	l.p.revision = livePolicy(t, l.e.client(coord.Operator), l.serveCluster)
	opts := l.opts()
	for _, set := range more {
		set(&opts)
	}
	if do.start != nil {
		do.start(l)
	}
	if do.installed != nil {
		l.behindInstall = func() { do.installed(l) }
	}
	l.up(opts)
	for m := range l.admitted() {
		l.p.lives[m] = append(l.p.lives[m], launchOf(l.serves[m]))
	}
	g, a := l.first(l.p.revision)
	l.p.granted = l.put(map[string]any{grantKey: g, activationKey: a})
	l.opens()
	l.floors()
	l.p.ctl = l.p.attemptsAt("controller", l.e.endpoints[0])
	l.broker()
	return l
}

func (l *wholeLab) node(m int) record.UUID {
	id, err := fsapi.ParseUUID(l.configs[m].NodeID)
	if err != nil {
		l.t.Fatal(err)
	}
	return id
}

// fenced gives node m the keys and what the host hands in.
func (l *wholeLab) fenced(m int) string {
	l.t.Helper()
	dir := filepath.Join(l.t.TempDir(), "fence")
	guest := filepath.Join(l.t.TempDir(), "guest-launch")
	if err := errors.Join(os.Mkdir(dir, 0o700), os.WriteFile(filepath.Join(dir, "allowlist"), l.rig.Allowlist, 0o600)); err != nil {
		l.t.Fatal(err)
	}
	l.boots(m, guest)
	l.set(m, func(c *Config) { c.AllOriginTakeoverFenceDir, c.AllOriginTakeoverGuestLaunch = dir, guest })
	return dir
}

// boots is the host, which says to the guest of node m which launch it is.
func (l *wholeLab) boots(m int, guest string) {
	l.t.Helper()
	raw, err := exclusion.EncodeGuest(l.rig.Guest(l.node(m)).Target)
	if err = errors.Join(err, os.WriteFile(guest, raw, 0o600)); err != nil {
		l.t.Fatal(err)
	}
}

// opts is the released daemon with a quicker clock for C3.
func (l *wholeLab) opts() serveOptions {
	opts := released()
	opts.takeoverSeams.fence = func(c *exclusion.Config) { c.Clock = quickly{c.Clock} }
	if l.configs[0].AllOriginTransactions {
		patient(&opts)
	}
	return opts
}

// floors is the person of a new cluster, at each node once. Until then the plan of the node is blocked by it.
func (l *wholeLab) floors() {
	l.t.Helper()
	for m := range l.configs[:3] { // one without a copy is of no pair
		if got := planNamesOf(l.plan(m, l.named()...).Blocks); !slices.Contains(got, blockNoFloor) {
			l.t.Fatalf("the plan of daemon %d says nothing of a floor: %v", m, got)
		}
		if _, _, err := l.give(m, "takeover-floors", "--volume", l.configs[m].VolumeID); m == 0 && err == nil {
			l.t.Fatal("nobody said that the guests are new")
		}
		if _, _, err := l.give(m, "takeover-floors", "--volume", l.configs[m].VolumeID, "--new-guests"); err != nil {
			l.t.Fatal(err)
		}
		if got := planNamesOf(l.plan(m, l.named()...).Blocks); slices.Contains(got, blockNoFloor) || slices.Contains(got, takeover.BlockCannotServe) {
			l.t.Fatalf("daemon %d: %v", m, got)
		}
	}
}

// broker answers at the directory of C until the test ends.
func (l *wholeLab) broker() {
	ctx, cancel := context.WithCancel(l.t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			l.mu.Lock()
			if !l.away {
				if _, err := brokerfiles.Serve(ctx, l.dirs[l.at], l.rig.Client()); err != nil && ctx.Err() == nil {
					l.t.Errorf("the broker: %v", err)
				}
			}
			l.mu.Unlock()
			time.Sleep(5 * time.Millisecond)
		}
	}()
	l.t.Cleanup(func() { cancel(); <-done })
}

func (l *wholeLab) isAway(away bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.away = away
}

// approves is a person who writes what the status of C asks for. The plan of the run is at the broker by then.
func (l *wholeLab) approves(want *admin.TakeoverApproval, attempt string) {
	l.t.Helper()
	id, err := fsapi.ParseUUID(attempt)
	if err != nil {
		l.t.Fatal(err)
	}
	l.mu.Lock()
	run, err := l.rig.Run(l.t.Context(), id, l.rig.Guest(l.lost).Target)
	l.mu.Unlock()
	if err != nil {
		l.t.Fatal(err)
	}
	raw, err := json.Marshal(approvals.Approval{Version: 1, Attempt: attempt, Number: want.Number, Run: run.String(), PlanSHA256: hex.EncodeToString(exclusiontest.PlanDigest[:]),
		Target: approvals.Target{VM: want.VM, Node: want.Node, Incarnation: want.Incarnation, Launch: want.Launch}})
	name := filepath.Join(l.dirs[l.at], want.File)
	if err = errors.Join(err, os.WriteFile(name+".new", raw, 0o600), os.Rename(name+".new", name)); err != nil {
		l.t.Fatal(err)
	}
}

// waitsForAPerson is the approval that the status of the controller names for the stop of the guest of the lost node.
func (l *wholeLab) waitsForAPerson() *admin.TakeoverApproval {
	l.t.Helper()
	c := l.comesTo(l.at, "the wait for a person", func(c *admin.TakeoverController) bool {
		return c.Approval != nil && c.State != "RUNNING("+c.Step+")" // the file is asked for a moment before the step says that it waits
	})
	target := approvals.TargetOf(l.rig.Guest(l.lost).Target)
	if a := c.Approval; c.State != "WAITING("+takeover.WaitsForApproval+l.lost.String()+")" || c.Step != "C3" || a.VM != target.VM || a.Node != target.Node || a.Incarnation != target.Incarnation ||
		a.Launch != target.Launch || a.File != "approval/"+c.Attempt+"-1" || !strings.Contains(c.Needs, "approval/") || !c.Runs || c.Over {
		l.t.Fatalf("%+v, %+v", c, a)
	}
	return c.Approval
}

// isOver waits for the end of the attempt: with the race detector each look at the whole disk takes long.
func (l *wholeLab) isOver() (c *admin.TakeoverController) {
	l.t.Helper()
	said := ""
	for end := time.Now().Add(5 * time.Minute); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		c = l.controller(l.at)
		if now := c.State + " " + c.Detail + c.LastError; now != said {
			said, end = now, time.Now().Add(5*time.Minute) // for each step: how many there are says nothing about one that hangs
			l.t.Logf("%s: %s", c.Step, now)
		}
		if c.Over && !c.Runs { // it is over a moment before its work ends
			return c
		}
	}
	l.t.Fatalf("the attempt has no end: %+v", c)
	return nil
}

// returns starts the guest of node m again and the daemon in it, and waits until both others refused its join record. An A with published
// claims never gives the locks of its disk back within one process, so the daemon runs on a copy of the disk, as after a crash.
func (l *wholeLab) returns(m int) {
	l.t.Helper()
	l.mu.Lock()
	l.rig.Boot(l.node(m), 40, true)
	raw, err := exclusion.EncodeGuest(l.rig.Guest(l.node(m)).Target)
	l.mu.Unlock()
	if err = errors.Join(err, os.WriteFile(l.configs[m].AllOriginTakeoverGuestLaunch, raw, 0o600)); err != nil {
		l.t.Fatal(err)
	}
	was, now := filepath.Dir(l.configs[m].ControlDir), l.t.TempDir()
	config, err := json.Marshal(l.configs[m])
	if err = errors.Join(err, exec.CommandContext(l.t.Context(), "cp", "-a", was+"/.", now).Run()); err != nil {
		l.t.Fatal(err)
	}
	if err := json.Unmarshal(bytes.ReplaceAll(config, []byte(was+"/"), []byte(now+"/")), &l.configs[m]); err != nil {
		l.t.Fatal(err)
	}
	l.set(m, func(*Config) {})
	l.startOne(m, l.opts())
	l.p.await("the refusal of its join record", func() bool {
		held, ok := l.serves[m].node.Held()
		return ok && strings.Contains(held.Err.Error(), "JOINS_CLOSED")
	})
}

func (l *wholeLab) nobodyServes() {
	l.t.Helper()
	for _, m := range []int{1, 2} {
		if _, err := l.p.call(m, clientRoot, createCommand(l.p.root(m), "too-early-"+itoa(m))); err == nil {
			l.t.Fatalf("daemon %d takes a write", m)
		}
		if st := l.serves[m].etcdGate.keeper.Status(); st.State == etcdgate.Open {
			l.t.Fatalf("the gate of daemon %d is open: %+v", m, st)
		}
	}
	if n := l.rig.Stops(l.node(1)) + l.rig.Stops(l.node(2)); n != 0 {
		l.t.Fatalf("a guest of the pair was stopped %d times", n)
	}
}

// A is lost. The one command at C, and the one approval that its status asks for, bring the volume back: C takes writes again and
// has each one that a client was told of. The broker stopped the guest of A, once, and no other. The guest of A and its daemon are started
// again behind the commit point: it gets no right under the old authority, and nobody waits for it.
func TestOneCommandRunsAWholeTakeover(t *testing.T) {
	l := newWholeLab(t)
	l.stopOne(0)
	attempt := l.begins(2)
	want := l.waitsForAPerson()
	l.nobodyServes()
	if n := l.rig.Stops(l.node(0)); n != 0 {
		t.Fatalf("the guest of A was stopped %d times without an approval", n)
	}
	l.approves(want, attempt)
	l.comesTo(2, "the survey", func(c *admin.TakeoverController) bool { return strings.HasPrefix(c.Step, "S") })
	l.isAway(true)
	l.comesTo(2, "the question of I5", func(c *admin.TakeoverController) bool {
		return c.Step == "I5" && c.State == "WAITING(close:"+l.configs[0].NodeID+")"
	})
	l.returns(0)
	l.isAway(false)
	c := l.isOver()
	if held, ok := l.serves[0].node.Held(); !ok || l.serves[0].node.Replication().Installed() {
		t.Fatalf("the daemon of A has a right: %+v", held)
	}
	l.p.ends()
	if c.State != "FINISHED" || c.Attempt != attempt || c.Approval != nil || c.Runs || len(c.Stopped) != 0 {
		t.Fatalf("%+v", c)
	}
	l.nowStops(1, 0, 0)
	x := &activated{surveying: &surveying{lead: &lead{controller: &controller{t: t, s: l.serveCluster}, p: l.p}}}
	l.p.await("the pair READY", func() bool {
		return l.serves[1].node.Replication().Ready() == nil && l.serves[2].node.Replication().Ready() == nil
	})
	l.p.await("the first write", func() bool { return l.serves[1].node.Replication().FirstWriteWait() == nil })
	x.goesOn()
	x.kept()
}

// An approval for another launch is none, and the status says so. With the right one and no broker the attempt waits for the broker by
// name. Nothing is served and no guest is stopped by either. Then the broker is back, and the attempt goes on without a command.
func TestAWholeTakeoverWaitsForThePersonAndTheBroker(t *testing.T) {
	l := newWholeLab(t)
	l.stopOne(0)
	attempt := l.begins(2)
	want := l.waitsForAPerson()
	other := *want
	other.Launch = uuidN(99).String()
	l.approves(&other, attempt)
	c := l.comesTo(2, "the refusal of an approval", func(c *admin.TakeoverController) bool { return c.Approval != nil && c.Approval.Refused != "" })
	if a := c.Approval; a.Number != 2 || a.File != "approval/"+attempt+"-2" || !a.Stop || a.Launch != want.Launch || !strings.Contains(a.Refused, other.Launch) || c.State != "WAITING("+takeover.WaitsForApproval+l.configs[0].NodeID+")" {
		t.Fatalf("%+v, %+v", c, a)
	}
	l.nobodyServes()
	if p := l.plan(2, l.named()...); !slices.ContainsFunc(p.NotKnown, func(u admin.PlanLine) bool { // it would break into the session of the attempt
		return u.Name == normalnode.UnknownSpace && strings.Contains(u.Reason, "an attempt of this node runs")
	}) {
		t.Fatalf("a plan beside the attempt: %+v", p.NotKnown)
	}
	l.isAway(true)
	l.approves(c.Approval, attempt)
	c = l.comesTo(2, "the wait for the broker", func(c *admin.TakeoverController) bool { return strings.HasPrefix(c.State, "WAITING(close:") })
	if c.State != "WAITING(close:"+l.configs[0].NodeID+")" || c.Approval != nil || !c.Runs || c.Over || c.Detail == "" {
		t.Fatalf("%+v", c)
	}
	l.nobodyServes()
	l.nowStops(0, 0, 0)
	l.isAway(false)
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	l.p.ends()
	l.nowStops(1, 0, 0)
}

func (l *wholeLab) nowStops(want ...int) {
	l.t.Helper()
	for m, n := range want {
		if got := l.rig.Stops(l.node(m)); got != n {
			l.t.Errorf("the guest of daemon %d was stopped %d times, want %d", m, got, n)
		}
	}
}
