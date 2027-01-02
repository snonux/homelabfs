//go:build linux

package daemoncli

// Attacks of the review of slice 5 (docs/design/Fourth-node.md): a takeover takes a fourth node in. RV_SEED repeats a run.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// rv5 is a lab of three nodes and a place.
type rv5 struct {
	*coldAgain
	third record.Hash
}

func rv5Of(l *wholeLab) *rv5 {
	return &rv5{coldAgain: &coldAgain{from: 1, to: 2, coldLab: &coldLab{wholeLab: l, root: l.p.root(2)}}}
}

func newRv5(t *testing.T, more ...func(*serveOptions)) *rv5 { return rv5Of(prepared(t, more...)) }

// takes gives the command at node at and brings it to its end. lost has to be down.
func (l *rv5) takes(at, lost int, hash record.Hash, more ...string) {
	l.t.Helper()
	l.mu.Lock()
	l.at, l.lost = at, l.node(lost)
	l.mu.Unlock()
	attempt, last := "", ""
	l.p.await("a command that is taken", func() bool {
		r, _, err := l.give(at, "takeover-start", append([]string{"--volume", l.configs[at].VolumeID, "--lost-node", l.configs[lost].NodeID, "--authority", hexHash(hash)}, more...)...)
		if s := fmt.Sprintf("%+v %v", r.Refused, err); s != last {
			last = s
			l.t.Log(s)
		}
		attempt = r.Attempt
		return err == nil && attempt != ""
	})
	l.approvesEach(attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		l.t.Fatalf("%+v", c)
	}
}

func (l *rv5) d() string { return l.configs[3].NodeID }

func (l *rv5) firstWrite(m int) {
	l.t.Helper()
	l.p.await("the first write", func() bool { return l.serves[m].node.Replication().FirstWriteWait() == nil })
}

// comesIn brings D, on an empty disk, what takeover-base --new-disk wrote at node from, and starts it.
func (l *rv5) comesIn(from int) {
	l.t.Helper()
	l.brings5(from)
	l.startsHere(3)
	l.underNow(3, from)
}

// brings5 copies the files for a new disk to D, however many there are.
func (l *rv5) brings5(from int) (names []string) {
	l.t.Helper()
	r, _, err := l.give(from, "takeover-base", "--volume", l.configs[from].VolumeID, "--new-disk")
	if err != nil {
		l.t.Fatal(err)
	}
	for _, name := range r.Files {
		raw, err := os.ReadFile(name)
		to := filepath.Join(l.configs[3].ControlDir, filepath.Base(name))
		if err = errors.Join(err, os.WriteFile(to, raw, 0o600)); err != nil {
			l.t.Fatal(err)
		}
		names = append(names, to)
	}
	return names
}

func (l *rv5) underNow(m, as int) {
	l.t.Helper()
	_, hash, _ := l.serves[as].node.Replication().InstalledAuthority()
	l.p.await("node "+itoa(m)+" under the authority of now", func() bool {
		_, has, ok := l.serves[m].node.Replication().InstalledAuthority()
		return ok && has == hash
	})
}

// The static files and the allowlist of the nodes name D, and the policy in etcd does not: it has the three nodes alone, or another fourth one. D may
// not be taken in then. The next takeover compares the nodes of the policy with those of the authority, so the volume would have none any more, for good.
func TestRv5Policy(t *testing.T) {
	for _, what := range []string{"three", "another"} {
		t.Run(what, func(t *testing.T) {
			ofThreeAndAPlace(t)
			w := newWholeLabBetween(t, nil, labSteps{start: func(l *wholeLab) {
				ctl := l.e.client(coord.Operator)
				s, err := ctl.GetPolicy(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				nodes := s.Policy.Registry.Nodes[:3]
				if what == "another" {
					nodes = append(slices.Clone(nodes), cluster.Node{ID: uuidN(88), Admission: cluster.Admitted, Addresses: []netip.Addr{netip.MustParseAddr("127.0.1.99")}})
				}
				s.Policy.Registry.Nodes = nodes
				l.p.revision = l.put(map[string]any{"policy": s.Policy})
			}})
			w.p.write(1, 2)
			l := rv5Of(w)
			l.stopOne(0)
			r, _, err := l.give(2, "takeover-start", l.admits(0)...)
			if errors.Is(err, errTakeoverRefused) && r.Attempt == "" && slices.Contains(planNamesOf(r.Refused), takeover.BlockAdmit) {
				return
			}
			t.Errorf("D is taken in, and etcd does not know it: %+v, %v", r, err)
			if err != nil {
				return
			}
			l.approvesEach(r.Attempt)
			c := l.isOver()
			t.Logf("%s %s", c.Step, c.State)
			l.p.ends()
			l.firstWrite(1)
			second := l.authorityIs(1, 2)
			l.comesBackFrom(2, 0, second)
			l.stopOne(1)
			p := l.plan(0, "--volume", l.configs[0].VolumeID, "--lost-node", l.configs[1].NodeID, "--authority", hexHash(second))
			t.Errorf("the next takeover: %+v", p.Blocks)
		})
	}
}

// D never comes behind the takeover that took it in. The former A comes back, B is lost, and the next takeover waits for nothing of D. D comes only then,
// for the first time in its life, and serves. Each write is there.
func TestRv5Never(t *testing.T) {
	l := newRv5(t)
	p := l.p
	l.stopOne(0)
	l.takes(2, 0, l.hash, "--admit", l.d())
	p.ends()
	l.firstWrite(1)
	second := l.authorityIs(1, 2)
	l.writesAt(2, "without D", 100)
	l.comesBackFrom(2, 0, second)
	for _, m := range []int{1, 2} {
		p.await("the copy of daemon "+itoa(m)+" at A", func() bool { return p.behind(m, 0) == 0 })
	}
	l.stopOne(1)
	l.takes(0, 1, second)
	l.nowStops(1, 1, 0, 0)
	third := l.authorityIs(2, 0)
	l.admittedAre(0, 0, 1, 2, 3)
	l.firstWrite(2)
	l.writesAt(0, "third", 100)
	l.comesIn(0)
	l.writesAt(3, "of D", 100)
	l.comesBackFrom(0, 1, third)
	for _, m := range []int{0, 2} {
		p.await("the copy of daemon "+itoa(m)+" at B", func() bool { return p.behind(m, 1) == 0 })
	}
	l.writesAt(3, "last", 5)
	l.stopOne(2)
	l.takes(1, 2, third)
	l.nowStops(1, 1, 1, 1)
	l.firstWrite(0)
	l.writesAt(1, "fourth", 3)
	if got := p.reads(1, "last"); got != "write 4" {
		t.Errorf("the last file of D has %q", got)
	}
}

// All four were down, D's daemon too, which ran and had nothing to do. The cold start takes D in.
func TestRv5Cold(t *testing.T) {
	l := newRv5(t)
	l.p.starts(3)
	l.stopOne(3)
	l.allDown()
	l.rises(1, 41)
	l.rises(2, 42)
	l.settled(1, 2)
	l.leads(2)
	if c := l.goesThroughIt(l.cold(2, "--admit", l.d())); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	l.admittedAre(2, 0, 1, 2, 3)
	l.servesAgain()
	l.comesIn(2)
	l.writesAt(3, "of D", 5)
	if got := l.p.reads(2, "of D"); got != "write 4" {
		t.Errorf("C reads %q", got)
	}
}

// The daemon of D runs while the takeover takes it in, and a person copies the files of takeover-base --new-disk to it while it runs, one after the
// other, in two orders. It has no right before its next start, or serves as the one launch that it is. What is told is there.
func TestRv5Live(t *testing.T) {
	for _, back := range []bool{false, true} {
		t.Run(fmt.Sprint(back), func(t *testing.T) {
			l := newRv5(t)
			p := l.p
			p.starts(3)
			l.stopOne(0)
			l.takes(2, 0, l.hash, "--admit", l.d())
			p.ends()
			l.firstWrite(1)
			r, _, err := l.give(2, "takeover-base", "--volume", l.configs[2].VolumeID, "--new-disk")
			if err != nil {
				t.Fatal(err)
			}
			if back {
				slices.Reverse(r.Files)
			}
			for _, name := range r.Files {
				raw, err := os.ReadFile(name)
				if err = errors.Join(err, os.WriteFile(filepath.Join(l.configs[3].ControlDir, filepath.Base(name)), raw, 0o600)); err != nil {
					t.Fatal(err)
				}
				time.Sleep(1500 * time.Millisecond)
				_, err = p.call(3, clientRoot, createCommand(p.root(2), "early"))
				_, _, ok := l.serves[3].node.Replication().InstalledAuthority()
				t.Logf("behind %s: an authority %v; a write: %v; %+v", strings.TrimPrefix(filepath.Base(name), "authority"), ok, err, l.serves[3].node.AdminNotInstalled())
			}
			time.Sleep(3 * time.Second)
			_, _, ok := l.serves[3].node.Replication().InstalledAuthority()
			t.Logf("D that ran on has an authority: %v", ok)
			if ok {
				l.writesAt(3, "of the one that ran", 5)
			} else {
				l.stopOne(3)
				l.startsHere(3)
				l.underNow(3, 2)
				l.writesAt(3, "of the next one", 5)
			}
			l.writesAt(2, "of C", 5)
			if ok { // a second launch under the same authority
				l.stopOne(3)
				l.startsHere(3)
				l.underNow(3, 2)
				if _, err := p.call(3, clientRoot, createCommand(p.root(2), "second")); !errors.Is(err, fsapi.Unsupported) {
					t.Errorf("a client of D's second launch: %v", err)
				}
			}
		})
	}
}

// D gets the files of an older takeover. Those of one that did not take it in give it nothing. Those of the one that did, behind a later one: it
// keeps out and says so, also with the files of now beside them or on top of them, or it serves with these.
func TestRv5Older(t *testing.T) {
	l := newRv5(t)
	p := l.p
	l.stopOne(0)
	l.takes(2, 0, l.hash)
	p.ends()
	l.firstWrite(1)
	second := l.authorityIs(1, 2)
	l.brings5(2)
	l.startsHere(3)
	time.Sleep(3 * time.Second)
	if _, err := p.call(3, clientRoot, createCommand(p.root(2), "too early")); err == nil {
		t.Error("D takes a write, and no authority admits it")
	}
	t.Logf("with files that do not admit it: %+v", l.serves[3].node.AdminNotInstalled())
	l.stopOne(3)
	l.comesBackFrom(2, 0, second)
	for _, m := range []int{1, 2} {
		p.await("the copy of daemon "+itoa(m)+" at A", func() bool { return p.behind(m, 0) == 0 })
	}
	l.stopOne(1)
	l.takes(0, 1, second, "--admit", l.d())
	third := l.authorityIs(2, 0)
	l.firstWrite(2)
	l.brings5(0) // beside the older ones
	l.startsHere(3)
	time.Sleep(5 * time.Second)
	_, has, ok := l.serves[3].node.Replication().InstalledAuthority()
	t.Logf("with both: %v, of now %v, %+v", ok, has == third, l.serves[3].node.AdminNotInstalled())
	if !ok || has != third {
		l.stopOne(3)
		l.losesDisk(3)
		l.comesIn(0)
	}
	l.writesAt(3, "of D", 5)
	l.stopOne(3)

	l.comesBackFrom(0, 1, third)
	for _, m := range []int{0, 2} {
		p.await("the copy of daemon "+itoa(m)+" at B", func() bool { return p.behind(m, 1) == 0 })
	}
	l.losesDisk(3)
	l.brings5(0) // and nobody starts it
	l.stopOne(2)
	l.takes(1, 2, third)
	l.firstWrite(0)
	l.startsHere(3)
	time.Sleep(5 * time.Second)
	if _, err := p.call(3, clientRoot, createCommand(p.root(1), "stale")); err == nil {
		t.Error("D takes a write under an authority that is over")
	}
	t.Logf("with the files of before: %+v", l.serves[3].node.AdminNotInstalled())
	l.brings5(0)
	time.Sleep(5 * time.Second)
	l.underNow(3, 0) // it takes them while it runs, and is the first launch of it under this authority
	l.writesAt(3, "again", 5)
	if got := p.reads(1, "of D"); got != "write 4" {
		t.Errorf("B reads %q", got)
	}
}

// The daemon of C ends behind a step of the attempt that takes D in, before the commit. The next command names that attempt, and takes D in or not: the
// other way round than the first. It finishes, and the authority has the nodes that the last command says.
func TestRv5Superseded(t *testing.T) {
	for _, first := range []bool{true, false} {
		for _, step := range map[bool][]string{true: {"C1", "M3", "I2"}, false: {"S4", "I2"}}[first] { // D5 and each of the others passed in both ways in the review
			t.Run(fmt.Sprint(step, first), func(t *testing.T) { rv5Superseded(t, step, first) })
		}
	}
}

func rv5Superseded(t *testing.T, step string, first bool) {
	admits := func(l *rv5, yes bool) []string {
		if yes {
			return []string{"--admit", l.d()}
		}
		return nil
	}
	l := newRv5(t)
	l.goesDown(2)
	l.p.ends()
	dead := l.risesUntil(2, 42, step)
	l.joined2(2)
	l.goesDown(0)
	l.leads(2)
	attempt := ""
	l.p.await("the start", func() bool {
		r, _, err := l.give(2, "takeover-start", append(append(l.named(), "--stops-recorded"), admits(l, first)...)...)
		if err != nil {
			t.Logf("%+v", r.Refused)
			time.Sleep(200 * time.Millisecond)
		}
		attempt = r.Attempt
		return err == nil
	})
	done := map[int]bool{}
	l.p.await("the end at "+step, func() bool {
		if c := l.controller(2); c.Approval != nil && !done[int(c.Approval.Number)] {
			done[int(c.Approval.Number)] = true
			l.approves(c.Approval, attempt)
		}
		return dead.Load()
	})
	l.goesDown(2)
	l.rises(2, 43)
	l.joined2(2)
	old := attempt
	said := ""
	l.p.await("the next one", func() bool {
		r, _, err := l.give(2, "takeover-start", append(append(l.named(), "--stops-recorded", "--supersede", old), admits(l, !first)...)...)
		if now := fmt.Sprintf("%+v", r.Refused); err != nil && now != said {
			t.Log(now)
			said = now
		}
		if err != nil {
			time.Sleep(200 * time.Millisecond)
		}
		attempt = r.Attempt
		return err == nil
	})
	if c := l.goesThroughIt(attempt); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	if first {
		l.admittedAre(2, 0, 1, 2)
	} else {
		l.admittedAre(2, 0, 1, 2, 3)
	}
	l.servesAgain()
	if !first {
		l.comesIn(2)
		l.writesAt(3, "of D", 5)
	}
}

// Everything goes down behind the commit of the takeover that takes D in, and nobody served yet. B and C start again, the former A comes back, and a cold
// start goes on from there. D, which was brought its files in between, never had a right, and serves behind the one that is now.
func TestRv5Committed(t *testing.T) {
	for _, step := range []string{"I4", "V1"} {
		t.Run(step, func(t *testing.T) {
			l := newRv5(t)
			l.names = []string{"of1", "of2"}
			l.allDown()
			l.rises(1, 41)
			dead := l.risesUntil(2, 42, step)
			l.settled(1, 2)
			l.leads(2)
			l.stopsAt(2, step, l.cold(2, "--admit", l.d()), dead)
			l.endsHere(1)
			l.endsHere(2)
			l.rises(1, 51)
			l.rises(2, 52)
			l.settled2(1, 2)
			l.brings5(2)
			l.startsHere(3)
			l.joins(0, 2, 60)
			time.Sleep(2 * time.Second)
			if _, err := l.p.call(3, clientRoot, createCommand(l.root, "too early")); err == nil {
				t.Error("D takes a write while nobody serves")
			}
			t.Logf("D: %+v", l.serves[3].node.AdminNotInstalled())
			l.stopOne(3)
			second := l.second
			l.takes(0, 1, second, "--cold")
			l.has(0)
			l.admittedAre(0, 0, 1, 2, 3)
			l.losesDisk(3)
			l.comesIn(0)
			l.writesAt(3, "of D", 70)
		})
	}
}

// The life of a volume with a prepared place and without D: more writes than A has room for without its checkpoints, B given up beside an A that stays,
// B back, then C given up, then C back on a new disk. The plans have no block. Then A is lost, and that takeover takes D in.
func TestRv5Before(t *testing.T) {
	l := newRv5(t)
	p := l.p
	p.ends()
	l.writesAt(2, "zero", 150)
	l.stopOne(1)
	l.takes(0, 1, l.hash, "--owner-stays")
	second := l.authorityIs(0, 2)
	l.admittedAre(0, 0, 1, 2)
	l.writesAt(2, "one", 150)
	l.comesBackFrom(0, 1, second)
	for _, m := range []int{0, 2} {
		p.await("the copy of daemon "+itoa(m)+" at B", func() bool { return p.behind(m, 1) == 0 })
	}
	l.stopOne(1)
	l.takes(0, 1, second, "--owner-stays") // B is the third node now, and is given up as that
	third := l.authorityIs(0, 2)
	l.admittedAre(2, 0, 1, 2)
	l.writesAt(2, "two", 150)
	l.losesDisk(1)
	r, _, err := l.give(2, "takeover-base", "--volume", l.configs[2].VolumeID, "--new-disk")
	if err != nil {
		t.Fatal(err)
	}
	l.bringsNewDisk(2, 1, len(r.Files))
	p.ontoCopy(1)
	l.startsUnder(1, third)
	for _, m := range []int{0, 2} {
		p.await("the copy of daemon "+itoa(m)+" at B", func() bool { return p.behind(m, 1) == 0 })
	}
	l.writesAt(2, "three", 150)
	l.hasFloors(1, []string{"--volume", l.configs[0].VolumeID, "--lost-node", l.configs[0].NodeID, "--authority", hexHash(third)})
	l.stopOne(0)
	l.takes(1, 0, third, "--admit", l.d())
	l.admittedAre(1, 0, 1, 2, 3)
	l.firstWrite(2)
	l.comesIn(1)
	l.writesAt(3, "of D", 90)
	for _, name := range []string{"zero", "one", "two", "three"} {
		if got := p.reads(3, name); got != "write 149" {
			t.Errorf("%s at D: %q", name, got)
		}
	}
}

// D was taken in and writes beside C, its links flap, and its last writes are at B alone, or at C alone. Then D and the sequencer B are lost at once, while
// the former A is back as a keeper. Each write that a client was told of is there, and D comes back.
func TestRv5Flap(t *testing.T) {
	for _, how := range []string{"A-only", "C-only"} {
		t.Run(how, func(t *testing.T) {
			r := rand.New(rand.NewPCG(reviewSeed(t), 5))
			ofThreeAndAPlace(t)
			c := newReviewCuts(t)
			c.p.limit = 60 * time.Second
			c.p.write(1, 2)
			l := rv5Of(c.wholeLab)
			l.stopOne(0)
			l.takes(2, 0, l.hash, "--admit", l.d())
			c.p.ends()
			l.firstWrite(1)
			second := l.authorityIs(1, 2)
			l.comesIn(2)
			l.writesAt(3, "d", 3)
			w := c.makes("x", 2, 3)
			w.moves(3)
			c.flaps(r, time.Duration(1000+r.IntN(2000))*time.Millisecond)
			l.comesBackFrom(2, 0, second) // under load
			for p := range 3 {
				c.cut(3, p, false)
			}
			w.moves(3)
			off := 2
			if how == "C-only" {
				off = 0
			}
			c.cut(3, off, true)
			w.moves(3)
			c.isolates(1)
			c.isolates(3)
			c.stopOne(3)
			c.stopOne(1)
			w.ends()
			c.next(0, 1, second)
			c.takesAt(0, "third")
			w.kept(0)
			for a := range 4 {
				for b := range a {
					c.cut(a, b, false)
				}
			}
			c.comesBackFrom(0, 3, c.authorityIs(2, 0))
			c.writesAt(3, "again", 80)
			w.kept(3)
		})
	}
}

// Nobody compares the keys of D with those of the others: authority-first --spare does not see them. A D without the keys of the fence broker, or without
// any key of a takeover, gets no right behind the admission, and holds up neither the writes of the others nor the next takeover. With its keys it serves
// then.
func TestRv5Misfit(t *testing.T) {
	for name, set := range map[string]func(*Config){
		"fence": func(c *Config) { c.AllOriginTakeoverFenceDir, c.AllOriginTakeoverGuestLaunch = "", "" },
		"takeover": func(c *Config) {
			c.AllOriginTakeoverFenceDir, c.AllOriginTakeoverGuestLaunch, c.AllOriginTakeover, c.AllOriginEtcdGate, c.AllOriginRetirement, c.AllOriginTakeoverEtcdCert, c.AllOriginTakeoverEtcdKey = "", "", false, false, false, "", ""
		},
		"gate": func(c *Config) { c.AllOriginEtcdGate = false },
	} {
		t.Run(name, func(t *testing.T) {
			l := newRv5(t)
			p := l.p
			l.stopOne(0)
			l.takes(2, 0, l.hash, "--admit", l.d())
			p.ends()
			l.firstWrite(1)
			second := l.authorityIs(1, 2)
			l.brings5(2)
			good := l.configs[3]
			l.set(3, set)
			ctx, end := context.WithCancel(t.Context())
			loaded, err := loadConfig(ctx, configName(l.configs[3]))
			if err != nil {
				t.Logf("the config is refused: %v", err)
				end()
				return
			}
			d, err := startReplicationServe(ctx, loaded, slog.New(slog.DiscardHandler), l.opts())
			if err != nil {
				t.Logf("the start is refused: %v", err)
				end()
				return
			}
			done := make(chan error, 1)
			go func() { done <- d.run(ctx) }()
			time.Sleep(5 * time.Second)
			q := fsapi.NewRequest(clientRoot)
			err = d.node.Client().Dispatch(ctx, q, createCommand(p.root(2), "misfit"))
			_, _, has := d.node.Replication().InstalledAuthority()
			t.Logf("D has an authority: %v; a write: %v; %+v", has, err, d.node.AdminNotInstalled())
			if err == nil {
				t.Error("a D without its keys serves")
			}
			l.writesAt(2, "beside", 150)
			end()
			<-done
			l.comesBackFrom(2, 0, second)
			for _, m := range []int{1, 2} {
				p.await("the copy of daemon "+itoa(m)+" at A", func() bool { return p.behind(m, 0) == 0 })
			}
			l.configs[3] = good
			l.set(3, func(*Config) {})
			l.startsHere(3)
			time.Sleep(3 * time.Second)
			_, err = p.call(3, clientRoot, createCommand(p.root(2), "fitting"))
			t.Logf("with its keys: %v", err)
			l.stopOne(3)
			l.stopOne(1)
			l.takes(0, 1, second)
			l.firstWrite(2)
			l.writesAt(0, "third", 3)
		})
	}
}

// A volume with a mount and a prepared place. D is taken in, and its export opens in its first start: a guest mounts there, sees what the others
// wrote, and writes beside them. It had no export before.
func TestRv5Mount(t *testing.T) {
	ofThreeAndAPlace(t)
	l := newFourMounts(t, true)
	p := l.p
	r := rv5Of(l.wholeLab)
	p.starts(3)
	atC := l.mountAt(2, "c")
	l.writes("changes at C", more(3, atC), atC)
	if c, err := net.DialTimeout("tcp", l.configs[3].AllOriginNFSLabListen, time.Second); err == nil {
		_ = c.Close()
		t.Error("D has an export before it is in")
	}
	l.stopOne(3)
	l.stopOne(0)
	r.takes(2, 0, l.hash, "--admit", r.d())
	second := l.authorityIs(1, 2)
	r.comesIn(2)
	atD := l.mountAt(3, "d")
	l.writes("changes at C and D", more(5, atC, atD), atC, atD)
	atD.has(atC.files)
	if state, why := l.says(3); state != "SERVING" {
		t.Errorf("D says %s, %s", state, why)
	}
	l.comesBackFrom(2, 0, second)
	for _, m := range []int{1, 2} {
		p.await("the copy of daemon "+itoa(m)+" at A", func() bool { return p.behind(m, 0) == 0 })
	}
	l.stopOne(3)
	l.stopOne(1)
	r.takes(0, 1, second)
	at := l.mountAt(0, "a")
	at.has(atC.files)
	at.has(atD.files)
}

// guests3 is the allowlist of the lab without the guest of D.
func (l *rv5) guests3() []byte {
	l.t.Helper()
	a, err := codec.DecodeAllowlist(l.rig.Allowlist)
	if err != nil {
		l.t.Fatal(err)
	}
	a.Targets = slices.DeleteFunc(slices.Clone(a.Targets), func(x codec.EnrolledTarget) bool { return x.Node == l.node(3) })
	raw, err := codec.EncodeAllowlist(a)
	if err != nil {
		l.t.Fatal(err)
	}
	return raw
}

// One of the pair does not know D: its allowlist has no guest of it, or its static cluster file has three nodes. The command is refused for that node
// before anything is stopped, at C and at B. The same takeover without D goes through.
func TestRv5OneOfThePair(t *testing.T) {
	for _, what := range []string{"allowlist", "registry"} {
		for _, wrong := range []int{1, 2} {
			t.Run(what+itoa(wrong), func(t *testing.T) {
				ofThreeAndAPlace(t)
				w := newWholeLabBetween(t, nil, labSteps{start: func(w *wholeLab) {
					if what == "allowlist" {
						raw := (&rv5{coldAgain: &coldAgain{coldLab: &coldLab{wholeLab: w}}}).guests3()
						if err := os.WriteFile(filepath.Join(w.dirs[wrong], "allowlist"), raw, 0o600); err != nil {
							t.Fatal(err)
						}
						return
					}
					all, name := w.configs, filepath.Join(t.TempDir(), "three.json")
					w.configs = all[:3]
					raw := w.clusterJSON(serveAddress)
					w.configs = all
					if err := os.WriteFile(name, raw, 0o600); err != nil {
						t.Fatal(err)
					}
					w.set(wrong, func(c *Config) { c.AllOriginCluster = name })
				}})
				w.p.write(1, 2)
				l := rv5Of(w)
				l.stopOne(0)
				for at, more := range map[int][]string{2: nil, 1: {"--on-b"}} {
					r, _, err := l.give(at, "takeover-start", l.admits(0, more...)...)
					if !errors.Is(err, errTakeoverRefused) || r.Attempt != "" || !slices.Equal(planNamesOf(r.Refused), []string{takeover.BlockAdmit}) || !strings.Contains(r.Refused[0].Reason, l.configs[wrong].NodeID) {
						t.Errorf("at %d: %+v, %v", at, r, err)
					}
				}
				if what == "allowlist" && wrong == 2 { // the broker takes no request of a node with another allowlist
					l.takes(1, 0, l.hash, "--on-b")
					return
				}
				l.takes(2, 0, l.hash) // without D it goes on
			})
		}
	}
}

// The command at B, with D's daemon up, and B is the controller of the admission.
func TestRv5OnB(t *testing.T) {
	l := newRv5(t)
	l.p.starts(3)
	l.stopOne(0)
	l.takes(1, 0, l.hash, "--on-b", "--admit", l.d())
	l.p.ends()
	l.admittedAre(1, 0, 1, 2, 3)
	l.stopOne(3)
	l.firstWrite(1)
	l.comesIn(1)
	l.writesAt(3, "of D", 5)
	for m := range 4 {
		if n := len(l.logs[m].String()); n > 64<<10 { // a D that nobody admits does not fill the logs
			t.Errorf("the log of %s has %d bytes", nameOf(m), n)
		}
	}
}

// The allowlist of the former A has three guests. D is taken in all the same, as A is down, and writes. A comes back with that file, B is lost, and the
// command at A says what is wrong before anything is stopped: the join record of D names a guest that A does not know.
func TestRv5FormerA(t *testing.T) {
	ofThreeAndAPlace(t)
	w := newWholeLabBetween(t, nil, labSteps{start: func(w *wholeLab) {
		raw := (&rv5{coldAgain: &coldAgain{coldLab: &coldLab{wholeLab: w}}}).guests3()
		if err := os.WriteFile(filepath.Join(w.dirs[0], "allowlist"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}})
	w.p.write(1, 2)
	l := rv5Of(w)
	p := l.p
	l.stopOne(0)
	l.takes(2, 0, l.hash, "--admit", l.d())
	p.ends()
	l.firstWrite(1)
	second := l.authorityIs(1, 2)
	l.comesIn(2)
	l.writesAt(3, "of D", 5)
	l.comesBackFrom(2, 0, second)
	for _, m := range []int{1, 2} {
		p.await("the copy of daemon "+itoa(m)+" at A", func() bool { return p.behind(m, 0) == 0 })
	}
	l.stopOne(1)
	time.Sleep(3 * time.Second)
	named := []string{"--volume", l.configs[0].VolumeID, "--lost-node", l.configs[1].NodeID, "--authority", hexHash(second)}
	r, _, err := l.give(0, "takeover-start", named...)
	if !errors.Is(err, errTakeoverRefused) || r.Attempt != "" || !slices.ContainsFunc(r.Refused, func(b admin.PlanLine) bool { return strings.Contains(b.Reason, "no enrolled guest") }) {
		t.Errorf("a command at a node that cannot have D stopped: %+v, %v", r, err)
	}
}
