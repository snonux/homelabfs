package normalnode

// Attacks of the review of the cures (task ad5; docs/reviews/REVIEW-ad5-t18.md, "The cures"). A test with Shows in its name
// passes while the finding is there; the cure turns it round.

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
)

// A C that was started again behind its answer tries to install every five seconds. One such try beside the write of the
// promise of C1 finds the store in use. Until the next try the node says a wait for it, which ends no attempt.
func TestReviewCuresATryBesideC1EndsNoAttempt(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	disk := newStoreDisk(t, vfs.Config{})
	h.cfg.Replication.Promises.root = disk
	h.grants.say(errAway)
	n := h.start()
	h.grants.say(nil)
	if _, err := askDoor(t.Context(), h.steps(n), h.ask(n, participant.StepGate)); err != nil {
		t.Fatal(err)
	}
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	n = h.start()
	h.held(n, HeldGates, FloorComplete)
	if f := h.facts(n); !slices.Equal(factNames(f), noJournals) {
		t.Fatal(factNames(f))
	}
	tried := false
	hook := func(string) error {
		if !tried {
			tried = true
			if ok, err := n.InstallAuthority(); ok || !errors.Is(err, participant.ErrAsked) {
				t.Errorf("%v %v", ok, err)
			}
		}
		return nil
	}
	disk.step.Store(&hook)
	if _, err := askDoor(t.Context(), h.steps(n), h.ask(n, participant.StepPromise)); err != nil || !tried {
		t.Fatal(err, tried)
	}
	f := h.facts(n)
	if i := slices.IndexFunc(f.Blocks, saysTheDoor); i < 0 || f.Blocks[i].Name != BlockDiscovery || f.Blocks[i].Needs != "nothing; it passes" || !slices.Equal(factNames(f), noJournals) {
		t.Fatalf("%+v", f.Blocks)
	}
	if ok, err := n.InstallAuthority(); ok || err == nil {
		t.Fatal(ok, err)
	}
	if f = h.facts(n); !slices.Equal(factNames(f), noJournals) || slices.ContainsFunc(f.Blocks, saysTheDoor) {
		t.Fatalf("after the next try: %+v", f.Blocks)
	}
}

func saysTheDoor(b takeover.Line) bool {
	return strings.Contains(b.Reason, "the last try to install met")
}

// A person moves the damaged log of an attempt away at the node that is not the controller, as its facts say. Its log of the asks
// still has the pair, as rule 14 of 9b says, and the facts read it too, so the controller at the other node is told of that launch.
func TestReviewCuresAMovedAttemptLogKeepsThePairAtTheOtherNode(t *testing.T) {
	h := gateAnswered(t)
	root, err := vfs.NewOS(t.Context(), h.cfg.ControlDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	store, err := transition.NewStore(root, id(1))
	if err != nil {
		t.Fatal(err)
	}
	by, lost := record.Launch{Node: id(2), Incarnation: id(61)}, record.Launch{Node: id(4), Incarnation: id(62)}
	x, volume := id(81), h.auth.Volumes[0].Volume
	if _, err = store.Create(t.Context(), x, by, transition.AttemptHeader{Trigger: transition.TriggerSequencer, Members: []record.UUID{volume}, Predecessors: []record.Hash{h.hash()}}, by, lost); err != nil {
		t.Fatal(err)
	}
	asks, err := participant.OpenAskStore(t.Context(), root, id(1), by)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(asks.Found(t.Context(), x, participant.AskFound{Controller: by, Revision: 1, Trigger: transition.TriggerSequencer, Members: []record.UUID{volume},
		Predecessors: []record.Hash{h.hash()}, Pair: [2]record.Launch{lost, by}, Activations: []uint64{1}}), asks.Close()); err != nil {
		t.Fatal(err)
	}
	n := h.start()
	if f := h.facts(n); !slices.Contains(f.Launches, lost) {
		t.Fatal(f.Launches)
	}
	dir := filepath.Join(h.cfg.ControlDir, transition.Directory, id(1).String(), "attempts", x.String())
	if err := os.Rename(dir, filepath.Join(t.TempDir(), "kept")); err != nil {
		t.Fatal(err)
	}
	if f := h.facts(n); !slices.Contains(f.Launches, lost) || !slices.Contains(f.Launches, by) || !slices.Equal(factNames(f), noJournals) {
		t.Fatalf("%v %v", f.Launches, factNames(f))
	}
}

// Etcd refuses the certificate of a C that was started again behind its answer. That is a wait like an etcd that is away, and it says
// what helps: etcd did answer.
func TestReviewCuresADeniedFloorSaysSo(t *testing.T) {
	h := gateAnswered(t)
	h.grants.say(errDenied)
	n := h.start()
	h.held(n, HeldGates, FloorDenied)
	f := h.facts(n)
	if i := slices.IndexFunc(f.Blocks, func(b takeover.Line) bool { return strings.Contains(b.Reason, FloorDenied) }); i < 0 || f.Blocks[i].Name != BlockDiscovery || f.Blocks[i].Needs != "put this node's certificate or its role in etcd right" {
		t.Fatalf("%+v", f.Blocks)
	}
	if slices.Contains(factNames(f), BlockNotInstalled) {
		t.Fatalf("%+v", f.Blocks)
	}
}

// Two volumes, both closed by the promise of an answered attempt, which is no block. Then only the second one has a grant above
// it, or its floor is damaged: the first one, which stops the look at the floors, hides neither.
func TestReviewCuresTheSecondVolumeIsNotHidden(t *testing.T) {
	for what, bend := range map[string]func(*heldNode, *Node) *Node{
		"nothing": func(h *heldNode, n *Node) *Node { return n },
		"a grant above": func(h *heldNode, n *Node) *Node {
			l := promise.Lineage{Cluster: h.auth.Cluster, Generation: h.auth.RecoveryGeneration, Volume: id(23)}
			g := &epochGrants{epoch: map[record.UUID]uint64{id(23): 9}}
			if st, err := n.promises.TryStartup(t.Context(), l, nil, g); err != nil || st != promise.StartupRecoveryOnly {
				t.Fatal(st, err)
			}
			return n
		},
		"damage": func(h *heldNode, n *Node) *Node {
			if err := n.Close(); err != nil {
				t.Fatal(err)
			}
			files, err := filepath.Glob(filepath.Join(h.cfg.ControlDir, "promise-v1", "*", "*", id(23).String(), "p*"))
			if err != nil || len(files) != 1 {
				t.Fatal(files, err)
			}
			if err := os.WriteFile(files[0], []byte("damage"), 0o600); err != nil {
				t.Fatal(err)
			}
			return h.start()
		},
	} {
		t.Run(what, func(t *testing.T) {
			g := &epochGrants{epoch: map[record.UUID]uint64{}}
			h := twoVolumes(t, g)
			g.away = map[record.UUID]bool{id(13): true, id(23): true}
			n := h.start()
			g.away = nil
			if err := n.completeFloor(t.Context(), h.auth); err != nil {
				t.Fatal(err)
			}
			ask := h.ask(n, participant.StepPromise)
			p, err := record.DecodeTransitionPromise(ask.Closes[0].Promise)
			if err != nil {
				t.Fatal(err)
			}
			second := p.Exclusions[0]
			second.Stream.Volume, second.Stream.Generation, second.Stream.Configuration = id(23), id(24), id(25)
			p.Exclusions = append(p.Exclusions, second)
			if ask.Closes[0].Promise, err = record.EncodeTransitionPromise(p); err != nil {
				t.Fatal(err)
			}
			if _, err := askDoor(t.Context(), h.steps(n), ask); err != nil {
				t.Fatal(err)
			}
			n = bend(h, n)
			_, _ = n.InstallAuthority()
			f := h.facts(n)
			blocked := slices.Contains(factNames(f), BlockNotInstalled) || slices.Contains(factNames(f), BlockStopped)
			if blocked != (what != "nothing") {
				t.Fatalf("%+v", f.Blocks)
			}
		})
	}
}
