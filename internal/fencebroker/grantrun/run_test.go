package grantrun_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/brokerend"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fencebroker/grantrun"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/approvals"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/exclusiontest"
)

func id(kind, n byte) record.UUID { return record.UUID{0: 0x42, 1: kind, 6: 0x40, 8: 0x80, 15: n} }

// bench is a host with three guests, and the command over the store of its broker.
type bench struct {
	*exclusiontest.Rig
	t      *testing.T
	out    bytes.Buffer
	synced error
	opens  int
	onOpen func()
	papers byte
	blind  bool // the host does not see that a guest runs
}

type held struct{ fencebroker.Store }

func (held) HasCopy() bool { return true }
func (held) Close() error  { return nil }

func newBench(t *testing.T) *bench {
	t.Helper()
	b := &bench{t: t, Rig: exclusiontest.New(t, id(1, 1), id(2, 1), id(2, 2), id(2, 3))}
	b.Volume = id(3, 1)
	return b
}

func (b *bench) store() fencebroker.Store {
	b.t.Helper()
	s, err := fencebroker.WithCopy(b.Store, b.Copy)
	if err != nil {
		b.t.Fatal(err)
	}
	return s
}

func (b *bench) old() record.Authority {
	return record.Authority{Volume: b.Volume, Generation: id(6, 1), Configuration: id(6, 2), Epoch: 4, Owner: id(2, 1), Partner: id(2, 2), Members: []record.UUID{id(2, 1), id(2, 2), id(2, 3)},
		CoordinatorTerm: 7, OwnerIncarnation: id(6, 3), PartnerIncarnation: id(6, 4)}
}

// fenced has the broker stop the guest of the first node, with a proof or without one.
func (b *bench) fenced(proof bool) *exclusiontest.Guest {
	b.t.Helper()
	g := b.Guests[0]
	if g.Hangs = !proof; proof {
		b.Fence(id(2, 1), b.old())
	} else {
		b.FenceTo(id(2, 1), b.old(), fencebroker.Unknown)
	}
	g.Running, g.Hangs = false, false
	return g
}

// paper is a new approval for a guest whose present launch is over.
func (b *bench) paper(g *exclusiontest.Guest, change func(*grantrun.Approval)) []byte {
	b.t.Helper()
	b.papers++
	a := grantrun.Approval{Version: 1, ID: id(8, b.papers).String(), Over: approvals.TargetOf(g.Target), By: "Pat Example"}
	if change != nil {
		change(&a)
	}
	raw, err := json.Marshal(a)
	if err != nil {
		b.t.Fatal(err)
	}
	return raw
}

func without(a *grantrun.Approval) { a.WithoutProof = true }

func (b *bench) grants(paper []byte) error {
	b.t.Helper()
	b.out.Reset()
	return grantrun.Run{Out: &b.out, Clock: b.Clock, Approval: paper, Start: "START",
		Down: func(_ context.Context, t codec.EnrolledTarget) error {
			if g := b.Guests[0]; t.VM != g.Target.VM || g.Running && !b.blind {
				return errors.New(t.Name + " runs")
			}
			return nil
		},
		Synchronized: func() error { return b.synced },
		Read:         func() (fencebroker.Reader, error) { return b.store(), nil },
		Open: func() (brokerend.Store, error) {
			b.opens++
			if b.onOpen != nil {
				b.onOpen()
			}
			return held{b.store()}, nil
		},
		Key: func() (ed25519.PrivateKey, error) { return b.Key, nil },
	}.Do(b.t.Context())
}

// granted is the launch that the command names, for the launch guard and in the file of the guest alike.
func (b *bench) granted(g *exclusiontest.Guest) codec.NodeLaunch {
	b.t.Helper()
	at := regexp.MustCompile(`START -name hfs-test0 -launch (\S+) -incarnation (\S+)\n[^{]*(\{.*\})\n$`).FindStringSubmatch(b.out.String())
	if at == nil {
		b.t.Fatal(b.out.String())
	}
	of, err := exclusion.DecodeGuest([]byte(at[3]), g.Target.Launch.Node)
	if err != nil || of.VM != g.Target.VM || of.Launch.Launch.String() != at[1] || of.Launch.Incarnation.String() != at[2] {
		b.t.Fatal(of, err, b.out.String())
	}
	return of.Launch
}

func (b *bench) permits(g *exclusiontest.Guest, l codec.NodeLaunch) error {
	return fencebroker.PermitLaunch(b.store(), g.Target.VM, l)
}

// starts is the launch guard.
func (b *bench) starts(g *exclusiontest.Guest, l codec.NodeLaunch) {
	b.t.Helper()
	if err := fencebroker.RecordStart(b.store(), g.Target.VM, l, b.Kernel); err != nil {
		b.t.Fatal(err)
	}
	g.Target.Launch, g.Running = l, true
}

func (b *bench) shows() string {
	b.t.Helper()
	b.out.Reset()
	if err := grantrun.Show(&b.out, b.store(), "START"); err != nil {
		b.t.Fatal(err)
	}
	return b.out.String()
}

func (b *bench) refuses(paper []byte, say string) {
	b.t.Helper()
	puts, opens := b.Store.Puts(), b.opens
	if err := b.grants(paper); !errors.Is(err, grantrun.ErrRefused) || !strings.Contains(err.Error(), say) {
		b.t.Errorf("no %q in: %v", say, err)
	}
	if b.Store.Puts() != puts || b.opens != opens || b.out.Len() != 0 {
		b.t.Errorf("%s: something was opened, written or said", say)
	}
}

// A fenced guest starts again only in the launch that a person approved, once. Then it can be stopped and granted again.
func TestAFencedGuestStartsOnceMore(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	if s := b.shows(); strings.Count(s, "never fenced") != 3 {
		t.Fatal(s)
	}
	b.refuses(b.paper(b.Guests[0], nil), "never fenced")
	g := b.fenced(true)
	first := g.Target.Launch
	if s := b.shows(); strings.Count(s, "never fenced") != 2 || strings.Contains(s, "NOTHING PROVES") {
		t.Fatal(s)
	}
	paper := b.paper(g, nil)
	if err := b.grants(paper); err != nil {
		t.Fatal(err)
	}
	next := b.granted(g)
	other := next
	other.Launch[15]++
	if err := b.permits(g, next); err != nil || b.permits(g, first) == nil || b.permits(g, other) == nil {
		t.Fatal("not this launch alone may start: ", err)
	}
	puts := b.Store.Puts()
	if err := b.grants(paper); err != nil || b.granted(g) != next || b.Store.Puts() != puts {
		t.Fatalf("again: %v\n%s", err, b.out.String())
	}
	if s := b.shows(); !strings.Contains(s, "-launch "+next.Launch.String()) {
		t.Error(s)
	}
	b.refuses(b.paper(g, nil), "may start already")
	b.starts(g, next)
	b.refuses(paper, "was used")

	stale := b.paper(&exclusiontest.Guest{Target: codec.Target{VM: g.Target.VM, Launch: first}}, nil)
	b.refuses(stale, "the newest one of hfs-test0 is "+next.Launch.String())
	b.fenced(true)
	b.refuses(paper, "was used")
	if err := b.grants(b.paper(g, nil)); err != nil || b.granted(g) == next {
		t.Fatalf("behind a second stop: %v\n%s", err, b.out.String())
	}
}

// The approval that the command prints is one, once a person puts a name in it.
func TestTheApprovalThatIsShown(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	g := b.fenced(true)
	raw := regexp.MustCompile(`\{"version".*\}`).FindString(b.shows())
	b.refuses([]byte(raw), `"by" has to name the person`)
	if err := b.grants([]byte(strings.Replace(raw, `"by":""`, `"by":"Pat Example"`, 1))); err != nil || b.permits(g, b.granted(g)) != nil {
		t.Fatal(err)
	}
}

// A guest that ended by itself behind a grant was not fenced again. Its next start needs another approval, and proves then that the one before is over.
func TestAGuestThatEndedByItself(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	g := b.fenced(true)
	for range 2 {
		if err := b.grants(b.paper(g, nil)); err != nil {
			t.Fatal(err)
		}
		b.starts(g, b.granted(g))
		g.Running = false
	}
	if s := b.shows(); !strings.Contains(s, "granted and started") || !strings.Contains(s, g.Target.Launch.Launch.String()) {
		t.Error(s)
	}
}

// Without a proof only the word of a person helps, and it is refused where the proof is there.
func TestWithoutAProof(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	g := b.fenced(false)
	if s := b.shows(); !strings.Contains(s, "NOTHING PROVES THAT LAUNCH "+g.Target.Launch.Launch.String()) {
		t.Error(s)
	}
	b.refuses(b.paper(g, nil), "nothing proves")
	if err := b.grants(b.paper(g, without)); err != nil || !strings.Contains(b.out.String(), "is given up by Pat Example") {
		t.Fatal(err, b.out.String())
	}
	b.starts(g, b.granted(g))
	b.fenced(true)
	b.refuses(b.paper(g, without), "a proof that is there")
}

// Whatever is wrong with the approval, the clock or the store grants nothing.
func TestWhatIsRefused(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	g := b.fenced(true)
	for say, change := range map[string]func(*grantrun.Approval){
		"version 2":    func(a *grantrun.Approval) { a.Version = 2 },
		"UUID":         func(a *grantrun.Approval) { a.ID = "x" },
		"name the":     func(a *grantrun.Approval) { a.By = "a\nb" },
		"not enrolled": func(a *grantrun.Approval) { a.Over.VM = id(9, 9).String() },
		"of node":      func(a *grantrun.Approval) { a.Over.Node = id(2, 2).String() },
		"the newest":   func(a *grantrun.Approval) { a.Over.Launch = id(9, 9).String() },
	} {
		b.refuses(b.paper(g, change), say)
	}
	good := b.paper(g, nil)
	b.refuses(nil, "the approval")
	b.refuses(append(good[:len(good)-1:len(good)-1], `,"more":1}`...), "the approval")
	b.refuses([]byte(strings.Replace(string(good), `"without_proof":false,`, "", 1)), "it needs")
	b.synced = errors.New("no source")
	b.refuses(good, "no source")
	b.synced = nil
	b.Clock.Advance(-1e12)
	b.refuses(good, "is behind the newest record")
	b.Clock.Advance(1e12)
	b.onOpen = func() { // somebody grants it another start between the two looks
		b.onOpen = nil
		if err := b.grants(b.paper(g, nil)); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.grants(good); err == nil || !strings.Contains(err.Error(), "may start already") {
		t.Error("under the lock: ", err)
	}
}

// While something is open at any guest no broker starts for a grant.
func TestAnOpenOperationIsEndedFirst(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	g := b.fenced(true)
	x := newBench(t) // the same, killed in the stop of the second guest
	x.fenced(true)
	x.opened(x.Guests[1])
	x.refuses(x.paper(g, nil), "hfs-test1 operation")
	if err := b.grants(b.paper(g, nil)); err != nil {
		t.Fatal(err)
	}
}

// opened leaves a stop of g open.
func (b *bench) opened(g *exclusiontest.Guest) {
	b.t.Helper()
	b.Store.CrashAfter(3)
	if err := b.StopOf(g.Target.Launch.Node, b.old()); !errors.Is(err, fencebroker.ErrCrashed) {
		b.t.Fatal(err)
	}
	b.Store.Restart()
}

// A kill at each write: the same approval again gives one launch, and nothing else may start.
func TestAKillAtEachWrite(t *testing.T) {
	t.Parallel()
	for n := range 10 {
		b := newBench(t)
		g := b.fenced(false)
		paper := b.paper(g, without)
		b.Store.CrashAfter(n)
		err := b.grants(paper)
		b.Store.Restart()
		if err == nil {
			if n < 3 {
				t.Errorf("only %d writes", n)
			}
			return
		}
		if b.out.Len() != 0 && strings.Contains(b.out.String(), "may start") {
			t.Errorf("write %d: it says that it granted\n%s", n, b.out.String())
		}
		if err := b.grants(paper); err != nil {
			t.Errorf("write %d, again: %v", n, err)
			continue
		}
		b.starts(g, b.granted(g))
	}
	t.Fatal("it never ends")
}

// A kill between the store and its copy is an incident until a person finishes the write. Then the same approval gives a launch.
func TestAKillBeforeTheCopy(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	g := b.fenced(true)
	paper := b.paper(g, nil)
	b.Copy.CrashAfter(0)
	if err := b.grants(paper); err == nil {
		t.Fatal("not killed")
	}
	b.Copy.Restart()
	b.refuses(paper, "store-check")
	names, err := b.Store.List("guard/")
	if err != nil || len(names) != 1 {
		t.Fatal(names, err)
	}
	raw, err := b.Store.Get(names[0])
	if err := errors.Join(err, b.Copy.Put(names[0], raw)); err != nil {
		t.Fatal(err)
	}
	if err := b.grants(paper); err != nil {
		t.Fatal(err)
	}
	b.starts(g, b.granted(g))
}
