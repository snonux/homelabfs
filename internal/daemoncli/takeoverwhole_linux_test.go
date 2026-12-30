//go:build linux

package daemoncli

// One takeover-start runs a whole takeover (task ad5, T12): three daemons, a real etcd with its access control, clients that write,
// and a fence broker that is the real state machine and signatures behind files, over a host that only pretends to have guests
// (exclusiontest). It shows nothing about a real host.

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/approvals"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/brokerfiles"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/exclusiontest"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// wholeLab is a volume that serves, with the keys of the fence broker at every node.
type wholeLab struct {
	*commandLab
	p    *proof
	rig  *exclusiontest.Rig
	dirs [3]string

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

func newWholeLab(t *testing.T) *wholeLab {
	t.Helper()
	l := &wholeLab{commandLab: newCommandLab(t)}
	l.settings = record.SettingsManifest(false)
	l.retirement(true)
	l.gated()
	l.rig = exclusiontest.New(t, uuidN(1), l.node(0), l.node(1), l.node(2))
	l.rig.Volume = uuidN(7)
	for m := range l.configs {
		l.dirs[m] = l.fenced(m)
	}
	l.p = &proof{catchUpCluster: l.catchUpCluster, e: l.e, stop: make(chan struct{})}
	l.p.revision = livePolicy(t, l.e.client(coord.Operator), l.serveCluster)
	l.up(l.opts())
	for m := range l.p.lives {
		l.p.lives[m] = append(l.p.lives[m], launchOf(l.serves[m]))
	}
	g, a := l.first(l.p.revision)
	l.p.granted = l.put(map[string]any{grantKey: g, activationKey: a})
	l.opens()
	l.p.ctl = l.p.attemptsAt("controller", l.e.endpoints[0])
	l.p.write(1, 2)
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
	raw, err := json.Marshal(approvals.TargetOf(l.rig.Guest(l.node(m)).Target))
	if err = errors.Join(err, os.Mkdir(dir, 0o700), os.WriteFile(filepath.Join(dir, "allowlist"), l.rig.Allowlist, 0o600), os.WriteFile(guest, raw, 0o600)); err != nil {
		l.t.Fatal(err)
	}
	l.set(m, func(c *Config) { c.AllOriginTakeoverFenceDir, c.AllOriginTakeoverGuestLaunch = dir, guest })
	return dir
}

// opts is the released daemon with a quicker clock for C3.
func (l *wholeLab) opts() serveOptions {
	opts := released()
	floors := l.floors()
	opts.takeoverSeams.fence = func(c *exclusion.Config) {
		c.Clock = quickly{c.Clock}
		c.Runs = func(context.Context, record.NormalAuthority) (out []exclusion.Run, _ error) {
			for m := range l.configs {
				out = append(out, exclusion.Run{Daemon: l.p.launch(m), Guest: l.rig.Guest(l.node(m)).Target, Generations: []record.UUID{uuidN(byte(70 + m))}})
			}
			return out, nil
		}
		c.Creators = func(context.Context, record.NormalAuthority) ([]record.Launch, error) { return nil, nil }
		c.Floors = floors
	}
	return opts
}

// floors are those of the three nodes, which a person has begun.
func (l *wholeLab) floors() func(record.UUID) (exclusion.Floors, error) {
	stores := map[record.UUID]*participant.FloorStore{}
	for m := range l.configs {
		root, err := vfs.NewOS(l.t.Context(), l.t.TempDir())
		if err != nil {
			l.t.Fatal(err)
		}
		s, err := participant.OpenFloorStore(l.t.Context(), root, uuidN(1), l.rig.Key.Public().(ed25519.PublicKey))
		if err != nil {
			l.t.Fatal(err)
		}
		l.t.Cleanup(func() { _ = errors.Join(s.Close(), root.Close()) })
		for _, g := range l.rig.Guests {
			if err := s.Settle(l.t.Context(), g.Target.VM, [2][]byte{}); err != nil {
				l.t.Fatal(err)
			}
		}
		stores[l.node(m)] = s
	}
	return func(n record.UUID) (exclusion.Floors, error) { return stores[n], nil }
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
				if _, err := brokerfiles.Serve(ctx, l.dirs[2], l.rig.Client()); err != nil && ctx.Err() == nil {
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
	run, err := l.rig.Run(l.t.Context(), id, l.rig.Guests[0].Target)
	l.mu.Unlock()
	if err != nil {
		l.t.Fatal(err)
	}
	raw, err := json.Marshal(approvals.Approval{Version: 1, Attempt: attempt, Number: want.Number, Run: run.String(), PlanSHA256: hex.EncodeToString(exclusiontest.PlanDigest[:]),
		Target: approvals.Target{VM: want.VM, Node: want.Node, Incarnation: want.Incarnation, Launch: want.Launch}})
	name := filepath.Join(l.dirs[2], want.File)
	if err = errors.Join(err, os.WriteFile(name+".new", raw, 0o600), os.Rename(name+".new", name)); err != nil {
		l.t.Fatal(err)
	}
}

// waitsForAPerson is the approval that the status of C names for the stop of the guest of A.
func (l *wholeLab) waitsForAPerson() *admin.TakeoverApproval {
	l.t.Helper()
	c := l.comesTo(2, "the wait for a person", func(c *admin.TakeoverController) bool { return c.Approval != nil })
	target := approvals.TargetOf(l.rig.Guest(l.node(0)).Target)
	if a := c.Approval; c.State != "WAITING("+takeover.WaitsForApproval+l.configs[0].NodeID+")" || c.Step != "C3" || a.VM != target.VM || a.Node != target.Node || a.Incarnation != target.Incarnation ||
		a.Launch != target.Launch || a.File != "approval/"+c.Attempt+"-1" || !strings.Contains(c.Needs, "approval/") || !c.Runs || c.Over {
		l.t.Fatalf("%+v, %+v", c, a)
	}
	return c.Approval
}

// isOver waits for the end of the attempt at C: with the race detector each look at the whole disk takes long.
func (l *wholeLab) isOver() (c *admin.TakeoverController) {
	l.t.Helper()
	for end := time.Now().Add(5 * time.Minute); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if c = l.controller(2); c.Over {
			return c
		}
	}
	l.t.Fatalf("the attempt has no end: %+v", c)
	return nil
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
// has each one that a client was told of. The broker stopped the guest of A, once, and no other.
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
	c := l.isOver()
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
