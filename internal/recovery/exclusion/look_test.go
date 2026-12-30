package exclusion_test

// What C3 could never do is found before anybody is stopped (task ad5, T12).

import (
	"crypto/ed25519"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

func TestALookBeforeAnybodyIsStopped(t *testing.T) {
	for what, x := range map[string]struct {
		set  func(*bench)
		want string
	}{
		"nothing is missing":         {func(*bench) {}, ""},
		"the records cannot be read": {func(b *bench) { b.runsOf = errors.New("no answer") }, "discovery"},
		"a writer without a record":  {func(b *bench) { b.wrote = append(b.wrote, launch(nodeC, 88)) }, "discovery"},
		"A has no join record":       {func(b *bench) { b.run(nodeA, func(r *exclusion.Run) { r.Guest = codec.Target{} }) }, waitA},
		"C has no join record":       {func(b *bench) { b.run(nodeC, func(r *exclusion.Run) { r.Guest = codec.Target{} }) }, waitC},
		"an earlier C in the guest of C": {func(b *bench) {
			b.runs = append(b.runs, exclusion.Run{Daemon: launch(nodeC, 88), Guest: target(b, nodeC)})
		}, takeover.NewCommand + id(nodeC).String()},
		"an earlier A in the guest of A": {func(b *bench) {
			b.runs = append(b.runs, exclusion.Run{Daemon: launch(nodeA, 88), Guest: target(b, nodeA)})
		}, ""},
		"A was started again":              {func(b *bench) { b.startedAgain(nodeA, launch(nodeA, 88)) }, takeover.NoRecordedStop + id(nodeA).String()},
		"C was started again":              {func(b *bench) { b.startedAgain(nodeC, launch(nodeC, 88)) }, takeover.NoRecordedStop + id(nodeC).String()},
		"A was, and C has no floor":        {func(b *bench) { b.startedAgain(nodeA, launch(nodeA, 88)); b.floors[id(nodeC)] = b.noFloors() }, "floor-lost:" + id(nodeC).String()},
		"C does not say its floor":         {func(b *bench) { b.away[id(nodeC)] = true }, takeover.FloorUnknown + id(nodeC).String()},
		"the floor of C was never settled": {func(b *bench) { b.floors[id(nodeC)] = b.noFloors() }, "floor-lost:" + id(nodeC).String()},
	} {
		t.Run(what, func(t *testing.T) {
			b := newBench(t)
			x.set(b)
			if err := b.exc.Exclusion().Look(t.Context(), b.auth, [2]record.Launch{daemonB, daemonC}); takeover.WaitReason(err) != x.want || (err == nil) != (x.want == "") {
				t.Fatalf("%q (%v), want %q", takeover.WaitReason(err), err, x.want)
			}
			if len(b.rig.Asked)+len(b.rig.Sent) != 0 {
				t.Error("the broker was asked")
			}
		})
	}
}

// startedAgain: a daemon launch ran in the launch of the guest before the one that it is in now. Which of the two comes first says no
// record, so it does not matter that older is the one in the guest that ended.
func (b *bench) startedAgain(node byte, older record.Launch) {
	was := target(b, node)
	b.rig.Boot(id(node), 41, false)
	b.run(node, func(r *exclusion.Run) { r.Guest = target(b, node) })
	b.runs = append(b.runs, exclusion.Run{Daemon: older, Guest: was})
}

func (b *bench) noFloors() *participant.FloorStore {
	f, err := participant.OpenFloorStore(b.t.Context(), disk(b.t), cluster, b.rig.Key.Public().(ed25519.PublicKey))
	if err != nil {
		b.t.Fatal(err)
	}
	_ = b.floors[id(nodeC)].Close()
	return f
}
