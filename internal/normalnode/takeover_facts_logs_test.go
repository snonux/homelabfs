package normalnode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// Damage in the log of the asks can hide a launch. It is a block that names the directory, also in the short form for another node.
func TestOwnFactsWithADamagedLogOfTheAsks(t *testing.T) {
	h := gateAnswered(t)
	dir := participant.AskDirectory + "/" + id(1).String() + "/" + id(81).String()
	at := filepath.Join(h.cfg.ControlDir, dir)
	if err := errors.Join(os.MkdirAll(at, 0o700), os.WriteFile(filepath.Join(at, "a00000000000000000001.hfsnask"), []byte("no record"), 0o600)); err != nil {
		t.Fatal(err)
	}
	n := h.start()
	f := h.facts(n)
	i := slices.IndexFunc(f.Blocks, func(b takeover.Line) bool { return b.Name == takeover.BlockAskLog })
	if i < 0 || !strings.Contains(f.Blocks[i].Needs, "move the directory "+dir) {
		t.Fatalf("%+v", f.Blocks)
	}
	if m := f.Message(id(1)).Blocks; !slices.ContainsFunc(m, func(b record.FactsBlock) bool {
		return b.Name == takeover.BlockAskLog && strings.Contains(b.Reason, dir)
	}) {
		t.Fatalf("%+v", m)
	}
	if err := os.RemoveAll(at); err != nil {
		t.Fatal(err)
	}
	if f := h.facts(n); !slices.Equal(factNames(f), noJournals) {
		t.Fatalf("%+v", f.Blocks)
	}
}

// A node with a controller asks that one, and reads nothing itself. An attempt without its pair is a wait with words of its own.
func TestOwnFactsAskTheControllerForItsLogs(t *testing.T) {
	var says error
	known := record.Launch{Node: id(4), Incarnation: id(62)}
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond, Begun: func(_ context.Context, volume record.UUID, authority record.Hash) ([]record.Launch, error) {
		return []record.Launch{known, {Node: volume, Incarnation: record.UUID(authority[:16])}}, says
	}})
	n := h.start()
	f := h.facts(n)
	if v := h.auth.Volumes[0].Volume; !slices.Contains(f.Launches, known) || !slices.ContainsFunc(f.Launches, func(l record.Launch) bool { return l.Node == v }) {
		t.Fatal(f.Launches)
	}
	says = transition.ErrNoPair
	if f := h.facts(n); !slices.ContainsFunc(f.Blocks, func(b takeover.Line) bool { return b.Name == BlockDiscovery && b.Needs == takeover.NeedsNoPair }) {
		t.Fatalf("%+v", f.Blocks)
	}
}

// What holds a node besides the door decides: with one thing that does not pass it stays a block.
func TestTheDoorHidesNothing(t *testing.T) {
	passes := func(reason string) bool { return byAttempt(reason) }
	for _, x := range []struct {
		main      string
		also      []string
		only, met bool
	}{
		{HeldGates, nil, true, false}, {HeldGates, []string{HeldAsked}, true, true}, {HeldAsked, nil, true, true}, {HeldInstalling, []string{HeldStartupFloor}, true, true},
		{HeldAsked, []string{HeldEarlierData}, false, true}, {HeldClosed, []string{HeldAsked}, false, false}, {HeldStartupFloor, []string{HeldAsked}, false, false},
	} {
		h, met := &admin.NotInstalled{Reason: x.main}, false
		for _, r := range x.also {
			h.Also = append(h.Also, admin.HeldAlso{Reason: r})
		}
		if only := heldOnly(h, passes, &met); only != x.only || met != x.met {
			t.Errorf("%+v: %v %v", x, only, met)
		}
	}
	if heldOnly(nil, passes, new(bool)) {
		t.Error("nothing holds it")
	}
}

// A block tells one reason. What an earlier attempt did comes first in the status, and it is not what the next command waits for.
func TestTheBlockTellsWhatDoesNotPass(t *testing.T) {
	passes := func(reason string) bool { return byAttempt(reason) || reason == HeldClosed }
	for _, x := range []struct {
		main string
		also []string
		want string
	}{
		{HeldClosed, []string{HeldGates, HeldJoin}, HeldJoin}, {HeldClosed, []string{HeldGates, HeldStartupFloor, HeldAsked, HeldEarlierData, HeldJoin}, HeldEarlierData},
		{HeldAsked, []string{HeldEarlierData}, HeldEarlierData}, {HeldRetired, []string{HeldJoin}, HeldRetired}, {HeldStartupFloor, nil, HeldStartupFloor},
	} {
		h := &admin.NotInstalled{Reason: x.main, Error: x.main + " error", Needs: x.main + " needs"}
		for _, r := range x.also {
			h.Also = append(h.Also, admin.HeldAlso{Reason: r, Error: r + " error", Needs: r + " needs"})
		}
		got := heldMost(h, passes)
		if got.Reason != x.want || got.Error != x.want+" error" || got.Needs != x.want+" needs" || len(got.Also) != len(x.also) || h.Reason != x.main {
			t.Errorf("%+v: %+v", x, got)
		}
	}
}
