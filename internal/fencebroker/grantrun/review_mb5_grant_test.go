package grantrun_test

import (
	"bytes"
	"errors"
	"math/rand/v2"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fencebroker/grantrun"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/exclusiontest"
)

// again has the guest fenced with a proof, granted, and started: it runs in a granted launch.
func (b *bench) again() *exclusiontest.Guest {
	b.t.Helper()
	g := b.fenced(true)
	if err := b.grants(b.paper(g, nil)); err != nil {
		b.t.Fatal(err)
	}
	b.starts(g, b.granted(g))
	return g
}

// proves asks for the recorded stop of l as C3 of the next takeover does.
func (b *bench) proves(vm codec.Target) error {
	b.t.Helper()
	run, err := b.Run(b.t.Context(), id(5, 77), vm)
	if err != nil {
		b.t.Fatal(err)
	}
	_, err = b.Broker.RecordedStop(b.t.Context(), codec.StopQuestion{Target: vm, Run: run, Attempt: id(5, 77), Promise: [32]byte{2}, Nonce: [32]byte{1}, LaterStart: true})
	return err
}

// Control for the next one: without the early grant the recorded stop is there.
func TestReviewTheRecordedStopWithoutAnEarlyGrant(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	g := b.again()
	b.fenced(true)
	if err := b.proves(g.Target); err != nil {
		t.Fatal(err)
	}
}

// G1: an approval that calls the launch over which runs would take the proof of its next stop away. Turned round by the author with the cure: the command
// asks the host and refuses, so the stop is proven.
func TestReviewAGrantWhileTheLaunchRuns(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	g := b.again()
	b.refuses(b.paper(g, nil), "hfs-test0 runs")
	b.fenced(true)
	if err := b.proves(g.Target); err != nil {
		t.Errorf("the recorded stop of the launch that the takeover stopped: %v", err)
	}
}

// The way out of G1: only the start of the guest under that grant gives the takeover a proof.
func TestReviewTheStartUnderAnEarlyGrantIsTheProof(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	g := b.again()
	over := g.Target
	b.blind = true // somebody started it by hand
	if err := b.grants(b.paper(g, nil)); err != nil {
		t.Fatal(err)
	}
	next := b.granted(g)
	b.fenced(true)
	if err := b.proves(over); !errors.Is(err, fencebroker.ErrHistory) {
		t.Fatal(err)
	}
	b.starts(g, next)
	if err := b.proves(over); err != nil {
		t.Fatal(err)
	}
}

// Behind the stop a grant takes the first look at the proof away, and the recorded stop stays, as the text says.
func TestReviewAGrantBehindTheStopLeavesTheRecordedOne(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	g := b.fenced(true)
	if err := b.grants(b.paper(g, nil)); err != nil {
		t.Fatal(err)
	}
	if err := b.proves(g.Target); err != nil {
		t.Fatal(err)
	}
}

// G2: a grant stands, and a stop of the guest is open. The guard refuses the launch, and both forms of the command say that it may start.
func TestReviewItMayStartBesideAnOpenStop(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	g := b.again()
	b.blind = true
	paper := b.paper(g, nil)
	if err := b.grants(paper); err != nil {
		t.Fatal(err)
	}
	next := b.granted(g)
	b.opened(g)
	if err := b.permits(g, next); !errors.Is(err, fencebroker.ErrInhibited) {
		t.Fatal(err)
	}
	if err := b.grants(paper); err == nil && strings.Contains(b.out.String(), "may start as") {
		t.Error("with the approval: it may start, and the guard refuses it")
	}
	if strings.Contains(b.shows(), "it may start as") {
		t.Error("the look: it may start, and the guard refuses it")
	}
}

// G3: the launch that ran last was stopped without a proof, and a later request named a launch that never was. What a person has to sign is
// about that one, and nothing says that the end of the real one is unproven.
func TestReviewAStopOfALaunchThatNeverWas(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	g := b.fenced(false)
	real := g.Target
	g.Target.Launch = exclusiontest.Launch(real.Launch.Node, 99)
	g.Running, g.Hangs = true, true
	b.FenceTo(real.Launch.Node, b.old(), fencebroker.Unknown)
	g.Target = real
	if s := b.shows(); !strings.Contains(s, real.Launch.Launch.String()) {
		t.Errorf("the launch that ran is not named:\n%s", s)
	}
}

// G4: a proof given up by one approval, whose run was killed, lets another one through that says "without_proof":false.
func TestReviewAProofThatAnotherApprovalGaveUp(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	g := b.fenced(false)
	b.Store.CrashAfter(1)
	err := b.grants(b.paper(g, without))
	b.Store.Restart()
	if err == nil {
		t.Fatal("not killed")
	}
	if !strings.Contains(b.shows(), "was given up") {
		t.Fatal(b.out.String())
	}
	b.refuses(b.paper(g, nil), "given up")
}

// One approval, whatever white space it gets, is for one launch: over many histories, with kills, stops and replays of each approval.
func TestReviewNoApprovalGivesTwoLaunches(t *testing.T) {
	t.Parallel()
	starts := 0
	for seed := range uint64(300) {
		r := rand.New(rand.NewPCG(seed, 1))
		b := newBench(t)
		g := b.fenced(true)
		var papers [][]byte
		started := map[int]codec.NodeLaunch{}
		for range 14 {
			switch r.IntN(4) {
			case 0:
				papers = append(papers, b.paper(g, func(a *grantrun.Approval) { a.WithoutProof = r.IntN(2) == 0 }))
			case 1:
				if g.Running {
					b.fenced(r.IntN(2) == 0)
				}
			case 2:
				if g.Running && r.IntN(2) == 0 {
					g.Running = false // it ended by itself
				}
			}
			for i, p := range papers {
				if r.IntN(3) == 0 {
					p = append(bytes.Clone(p), bytes.Repeat([]byte(" "), r.IntN(3))...)
				}
				kill := r.IntN(3) == 0
				if kill {
					b.Store.CrashAfter(r.IntN(3))
				}
				err := b.grants(p)
				b.Store.Restart()
				if err != nil || kill || g.Running || r.IntN(2) == 0 {
					continue
				}
				l := b.granted(g)
				if was, ok := started[i]; ok && was != l {
					t.Fatalf("seed %d: approval %d started %v and %v", seed, i, was, l)
				}
				started[i] = l
				b.starts(g, l)
				starts++
			}
		}
	}
	if starts < 100 {
		t.Errorf("only %d starts: this shows nothing", starts)
	}
	t.Log(starts, "starts")
}

// Two runs at once with one approval, and a host that starts again between the grant and the start: one launch each time.
func TestReviewTwoRunsAndAReboot(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	g := b.fenced(true)
	paper := b.paper(g, nil)
	var first codec.NodeLaunch
	b.onOpen = func() {
		b.onOpen = nil
		if err := b.grants(paper); err != nil {
			t.Fatal(err)
		}
		first = b.granted(g)
		b.out.Reset()
	}
	if err := b.grants(paper); err != nil || b.granted(g) != first {
		t.Fatal(err, b.out.String())
	}
	b.PowerCut()
	b.starts(g, first)
	b.PowerCut()
	if err := fencebroker.RecordStart(b.store(), g.Target.VM, first, b.Kernel); err == nil {
		t.Fatal("in another boot")
	}
	b.refuses(paper, "was used")
	if err := b.grants(b.paper(g, nil)); err != nil {
		t.Fatal("wedged: ", err)
	}
	b.starts(g, b.granted(g))
}

// The guard takes a granted launch as often as it is given in one boot: "once" is one launch, and no single start.
func TestReviewOneLaunchStartsMoreThanOnce(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	g := b.again()
	g.Running = false
	b.starts(g, g.Target.Launch)
}

// A guard from before the record of a start: the launch ran, and the command says that it was not started. A start by the present guard ends that.
func TestReviewAStartWithoutARecord(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	g := b.fenced(true)
	paper := b.paper(g, nil)
	if err := b.grants(paper); err != nil {
		t.Fatal(err)
	}
	g.Target.Launch, g.Running = b.granted(g), false
	b.refuses(b.paper(g, nil), "may start already")
	b.starts(g, g.Target.Launch)
	g.Running = false
	if err := b.grants(b.paper(g, nil)); err != nil {
		t.Fatal("wedged: ", err)
	}
}

// The broker of the command writes the grant and its audit record, and nothing of another guest.
func TestReviewWhatIsWritten(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	g := b.fenced(true)
	before, err := b.Store.List("")
	if err != nil {
		t.Fatal(err)
	}
	puts := b.Store.Puts()
	if err := b.grants(b.paper(g, nil)); err != nil {
		t.Fatal(err)
	}
	after, err := b.Store.List("")
	if err != nil || b.Store.Puts() != puts+2 || len(after) != len(before)+1 {
		t.Fatalf("%v, %d puts, %d names more", err, b.Store.Puts()-puts, len(after)-len(before))
	}
}

// No byte of an approval reaches a terminal as a control character.
func TestReviewNoControlCharacters(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	g := b.fenced(true)
	const bad = "\x1b[2J\u202e"
	for _, change := range []func(*grantrun.Approval){
		func(a *grantrun.Approval) { a.ID = bad }, func(a *grantrun.Approval) { a.By = bad }, func(a *grantrun.Approval) { a.Over.VM = bad }, func(a *grantrun.Approval) { a.Over.Launch = bad },
	} {
		if err := b.grants(b.paper(g, change)); err == nil || strings.ContainsAny(err.Error(), "\x1b\u202e") {
			t.Errorf("%q", err)
		}
	}
	if err := b.grants([]byte(`{"\u001b[2J":1}`)); err == nil || strings.Contains(err.Error(), "\x1b") {
		t.Errorf("%q", err)
	}
}

// Second look: the guest starts between the two looks. The one under the lock refuses, and nothing is written.
func TestReviewTheHostIsAskedUnderTheLock(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	g := b.again()
	g.Running = false
	paper, puts := b.paper(g, nil), b.Store.Puts()
	b.onOpen = func() { b.onOpen, g.Running = nil, true }
	if err := b.grants(paper); !errors.Is(err, grantrun.ErrRefused) || b.Store.Puts() != puts {
		t.Fatal(err, b.Store.Puts()-puts)
	}
	g.Running = false
	if err := b.grants(paper); err != nil {
		t.Fatal("wedged: ", err)
	}
}

// Second look: a granted launch is stopped before it ever started. Newest stays the one that ran, so an old approval with other white space is
// for the newest launch again. It gives another launch, and still one start.
func TestReviewAStopOfAGrantThatNeverStarted(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	g := b.fenced(true)
	ran := g.Target
	paper := b.paper(g, nil)
	if err := b.grants(paper); err != nil {
		t.Fatal(err)
	}
	never := b.granted(g)
	g.Target.Launch = never
	b.fenced(true)
	g.Target = ran
	b.refuses(paper, "was used")
	if err := b.grants(append(bytes.Clone(paper), ' ')); err != nil {
		t.Fatal(err)
	}
	if b.permits(g, never) == nil || b.permits(g, b.granted(g)) != nil {
		t.Error("two launches may start")
	}
	b.starts(g, b.granted(g))
	g.Running = false
	b.refuses(append(bytes.Clone(paper), '\n'), "the newest one")
}
