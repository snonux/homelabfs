package exclusion_test

import (
	"crypto/ed25519"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// run changes what is known of the first launch of a node.
func (b *bench) run(node byte, change func(*exclusion.Run)) {
	i := slices.IndexFunc(b.runs, func(r exclusion.Run) bool { return r.Daemon.Node == id(node) })
	change(&b.runs[i])
}

// Two launches of the daemon in one launch of the guest end by one stop, with all that either had.
func TestEveryDaemonLaunchInTheGuest(t *testing.T) {
	b := newBench(t)
	later := exclusion.Run{Daemon: launch(nodeA, 40), Guest: target(b, nodeA), Generations: []record.UUID{id(70)}, Views: []exclusion.View{{ID: viewTwo, Mounted: true}}}
	b.runs = append(b.runs, later)
	b.run(nodeA, func(r *exclusion.Run) { r.Views = []exclusion.View{{ID: viewOne}} })
	b.rig.Guest(id(nodeA)).Views = []record.UUID{viewOne, viewTwo}
	c := b.attempt(9, later.Daemon)
	if len(c.Open) != 5 {
		t.Fatal(c.Open)
	}
	b.finish(c)
	b.counts(1, 1, 1)
	r := decoded(t, b.rig.Sent[0])
	if !slices.Equal(r.Views, []record.UUID{viewOne, viewTwo}) || !slices.Equal(r.ServingGenerations, []record.UUID{generationA, id(70)}) {
		t.Fatalf("%+v", r)
	}
}

// A view that the broker's inventory does not have in this guest may live elsewhere: no stop, no proof.
func TestAViewThatIsNotInTheGuest(t *testing.T) {
	b := newBench(t)
	b.run(nodeA, func(r *exclusion.Run) { r.Views = []exclusion.View{{ID: viewOne}} })
	c := b.attempt(9)
	b.waits(c, 1, waitA, "is stored")
	b.waits(c, 2, waitA, "did not say how the stop ended")
	if b.counts(3, 2, 0); len(b.closed(c)) != 0 { // a question behind each refusal
		t.Fatal("closed")
	}
}

// A view of the guest that no node knows of ends with it, and nothing says that it was closed. A recorded stop is refused
// for it: there the broker holds both lists against each other.
func TestAViewThatNobodyToldOf(t *testing.T) {
	b := newBench(t)
	b.run(nodeA, func(r *exclusion.Run) { r.Views = []exclusion.View{{ID: viewOne}} })
	b.rig.Guest(id(nodeA)).Views = []record.UUID{viewOne, viewTwo}
	c := b.attempt(9)
	b.finish(c)
	if slices.ContainsFunc(b.closed(c), func(k fence.Key) bool { return k.View == viewTwo }) {
		t.Fatal("closed")
	}
	b.end(9)
	b.waits(b.attempt(10), 2, waitA, viewTwo.String()+" is in this launch by the present inventory")
	b.counts(3, 1, 1)
}

// What a stop cannot prove waits by its name, and no guest is stopped before that is right.
func TestNoStopThatWouldNotHelp(t *testing.T) {
	older := launch(nodeC, 88)
	for what, x := range map[string]struct {
		set    func(*bench)
		waits  string
		says   string
		openTo []record.Launch
	}{
		"A has no join record": {func(b *bench) { b.run(nodeA, func(r *exclusion.Run) { r.Guest = codec.Target{} }) }, waitA, "has no join record", nil},
		"A has two that differ": {func(b *bench) {
			r := b.runs[0]
			r.Guest.Launch.Launch = id(98)
			b.runs = append(b.runs, r)
		}, waitA, "or two that differ", nil},
		"B has no join record": {func(b *bench) { b.run(nodeB, func(r *exclusion.Run) { r.Guest = codec.Target{} }) }, waitB, "no join record says in which guest", nil},
		"C has no join record": {func(b *bench) { b.run(nodeC, func(r *exclusion.Run) { r.Guest = codec.Target{} }) }, waitC, "no join record says in which guest", nil},
		"an earlier C in the guest of C": {func(b *bench) { b.runs = append(b.runs, exclusion.Run{Daemon: older, Guest: target(b, nodeC)}) }, takeover.NewCommand + id(nodeC).String(),
			"in which the pair of the attempt lives", []record.Launch{older}},
		"an earlier guest of C without a recorded stop": {func(b *bench) {
			g := target(b, nodeC)
			g.Launch.Incarnation, g.Launch.Launch = id(96), id(97)
			b.runs = append(b.runs, exclusion.Run{Daemon: older, Guest: g})
		}, waitC, "recorded no completed stop", []record.Launch{older}},
		"two launches of the guest of A": {func(b *bench) {
			g := target(b, nodeA)
			g.Launch.Incarnation, g.Launch.Launch = id(96), id(97)
			b.runs = append(b.runs, exclusion.Run{Daemon: launch(nodeA, 40), Guest: g, Generations: []record.UUID{id(70)}})
		}, waitA, "no stop proves both", []record.Launch{launch(nodeA, 40)}},
	} {
		t.Run(what, func(t *testing.T) {
			b := newBench(t)
			x.set(b)
			c := b.attempt(9, x.openTo...)
			b.waits(c, 3, x.waits, x.says)
			b.counts(len(b.rig.Asked), 0, 0)
		})
	}
}

// Both launches of the guest are proven, whichever comes first: the one that ended by what the broker recorded.
func TestTwoLaunchesOneOfThemRecorded(t *testing.T) {
	for _, first := range []bool{false, true} {
		b := newBench(t)
		b.finish(b.attempt(9))
		b.end(9)
		b.rig.Boot(id(nodeA), 40, true)
		later := exclusion.Run{Daemon: launch(nodeA, 40), Guest: target(b, nodeA), Generations: []record.UUID{id(70)}}
		if b.runs = append(b.runs, later); first {
			slices.Reverse(b.runs)
		}
		c := b.attempt(10, later.Daemon)
		if ev := b.finish(c); len(ev) != 2 {
			t.Fatal(ev)
		}
		if b.rig.Stops(id(nodeA)) != 2 {
			t.Fatal("stops")
		}
	}
}

// An earlier guest of C whose stop is recorded is closed by that, and before A is touched.
func TestAnEarlierGuestOfC(t *testing.T) {
	b := newBench(t)
	was := target(b, nodeC)
	c := b.attempt(8)
	c.Pair = [2]record.Launch{daemonB, daemonA}
	c.Open = slices.DeleteFunc(b.request(8, daemonC).Open, func(d fence.Domain) bool { return d.Launch != daemonC })
	for range 2 { // another attempt stopped C
		b.rig.Clock.Advance(2 * time.Hour)
		_, _ = b.exc.Exclude(t.Context(), c, id(nodeC))
	}
	if b.rig.Stops(id(nodeC)) != 1 {
		t.Fatal("C runs")
	}
	b.end(8)
	b.rig.Boot(id(nodeC), 41, true)
	old := launch(nodeC, 88)
	b.run(nodeC, func(r *exclusion.Run) { r.Guest = target(b, nodeC) })
	b.runs = append(b.runs, exclusion.Run{Daemon: old, Guest: was})
	asked := len(b.rig.Asked)
	c = b.attempt(9, old)
	b.finish(c)
	if q := b.rig.Asked[asked]; q.Target != was {
		t.Fatalf("%+v", q)
	}
	if b.rig.Stops(id(nodeC)) != 1 || b.rig.Stops(id(nodeA)) != 1 || b.rig.Stops(id(nodeB)) != 0 {
		t.Fatal("stops")
	}
}

// Domains is an error whenever a launch can be missing in it.
func TestDomainsSayWhenTheyCannotTell(t *testing.T) {
	for what, set := range map[string]func(*bench){
		"no list":                  func(b *bench) { b.runsOf = errAway },
		"no A":                     func(b *bench) { b.runs = b.runs[1:] },
		"no B":                     func(b *bench) { b.runs = slices.Delete(b.runs, 1, 2) },
		"a creator that is no run": func(b *bench) { b.wrote = append(b.wrote, launch(nodeC, 88)) },
		"a node that is not admitted": func(b *bench) {
			b.runs = append(b.runs, exclusion.Run{Daemon: launch(77, 88)})
		},
		"a guest of another node":    func(b *bench) { b.run(nodeA, func(r *exclusion.Run) { r.Guest = target(b, nodeC) }) },
		"a guest that is not listed": func(b *bench) { b.run(nodeA, func(r *exclusion.Run) { r.Guest.VM = id(99) }) },
	} {
		b := newBench(t)
		c := b.attempt(9)
		set(b)
		if out, err := b.exc.Domains(t.Context(), b.auth, [2]record.Launch{daemonB, daemonC}); err == nil {
			t.Error(what, out)
		}
		b.waits(c, 2, "discovery", "exclusion: ")
		b.counts(0, 0, 0)
		if _, _, err := b.exc.Proofs(t.Context(), c); err == nil {
			t.Error(what, "gives proofs")
		}
	}
}

// The floor is the highest one of the two nodes, and none of them may be missing.
func TestFloors(t *testing.T) {
	lost := func(b *bench, node byte) {
		_ = b.floors[id(node)].Close()
		b.disks[id(node)] = disk(b.t)
		var err error
		if b.floors[id(node)], err = participant.OpenFloorStore(b.t.Context(), b.disks[id(node)], cluster, b.rig.Key.Public().(ed25519.PublicKey)); err != nil {
			b.t.Fatal(err)
		}
	}
	vm := target(newBench(t), nodeA).VM
	b := newBench(t)
	b.finish(b.attempt(9))
	b.end(9)
	c := b.attempt(10)
	lost(b, nodeC)
	b.waits(c, 2, "floor-lost:"+id(nodeC).String(), "is lost")
	b.away[id(nodeC)] = true
	b.waits(c, 2, "floor-unknown:"+id(nodeC).String(), "no answer")
	b.away[id(nodeC)] = false
	if b.counts(1, 1, 1); len(b.closed(c)) != 0 {
		t.Fatal("closed")
	}
	// Somebody who puts zero there does not hide what the other one has.
	if err := b.floors[id(nodeC)].Settle(t.Context(), vm, [2][]byte{}); err != nil {
		t.Fatal(err)
	}
	b.finish(c)
	if q := b.rig.Asked[1]; q.Floor.Guard().Revision != 1 {
		t.Fatalf("%+v", q)
	}
	one, err := b.floors[id(nodeB)].Floor(t.Context(), vm)
	two, bad := b.floors[id(nodeC)].Floor(t.Context(), vm)
	if err != nil || bad != nil || digest(one) != digest(two) || len(one) == 0 {
		t.Fatal(err, bad)
	}
	b.end(10)
	lost(b, nodeC)
	forged := signed(t, b.rig.Key, b.firstProof(), nil, func(a *codec.AttestationBody) { a.Guard.SHA256 = record.Hash{8} })
	if err := b.floors[id(nodeC)].Settle(t.Context(), vm, [2][]byte{forged, nil}); err != nil {
		t.Fatal(err)
	}
	b.waits(b.attempt(11), 2, "floor-conflict:"+id(nodeB).String(), "contradict")
	b.counts(2, 1, 1)
}

// firstProof is the first attestation that the broker made.
func (b *bench) firstProof() []byte {
	b.t.Helper()
	res, err := b.rig.Broker.Submit(b.t.Context(), b.rig.Sent[0])
	if err != nil {
		b.t.Fatal(err)
	}
	return res.Attestation
}
