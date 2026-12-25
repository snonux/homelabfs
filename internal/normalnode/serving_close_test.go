package normalnode

// C1 and C2 at a node that serves: the power goes between the promise, the close and the answer, and what a
// successor finds behind them (T6 slice 6i-6, task ad5; docs/spec/Takeover/16-the-steps-at-a-serving-node.md).

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
)

// leftBehind is what the next launch finds on the control disk of a node: a stored answer, and a kept promise.
type leftBehind struct{ answered, promised bool }

func (h *heldNode) leaves(n *Node, disk *gcDisk) (out leftBehind) {
	h.t.Helper()
	gates, err := participant.Look(h.t.Context(), disk, id(1), n.Identity().Node)
	if err != nil {
		h.t.Fatal(err)
	}
	store, err := promise.Open(h.t.Context(), disk, promise.Config{Cluster: h.auth.Cluster, Generation: h.auth.RecoveryGeneration})
	if err != nil {
		h.t.Fatal(err)
	}
	shut := store.Shut(h.auth)
	if shut != nil && !errors.Is(shut, promise.ErrClosed) {
		h.t.Fatal(shut)
	}
	return leftBehind{errors.Is(gates.Held(h.hash()), participant.ErrGatesStopped), shut != nil}
}

// The power goes at each step of the control disk while A, B or C keeps its promise and stores its answer, C1 or C2,
// or only the process ends there, so that what was not synced may stay. Whoever got the answer finds both there. The
// promise comes first, so an answer is never there without it. The rights are stopped at each point, and the status
// says nothing that the next start does not find.
func TestTheEndBetweenPromiseCloseAndAnswer(t *testing.T) {
	saw := map[string]int{}
	for role := range roleNames {
		for _, step := range promiseSteps {
			for _, power := range []bool{true, false} {
				for at := 1; endsAt(t, role, step, at, power, saw); at++ {
				}
			}
		}
	}
	if t.Log(saw); len(saw) < 5 {
		t.Fatal("not each kind of end was seen")
	}
}

// endsAt asks for one step whose control disk fails from its at-th change on, and says whether there is such a one.
func endsAt(t *testing.T, role int, step uint16, at int, power bool, saw map[string]int) bool {
	t.Helper()
	h, n, disk := servesOn(t, role)
	seen := 0
	hook := func(string) error {
		if seen++; seen >= at {
			return errInjected
		}
		return nil
	}
	disk.step.Store(&hook)
	_, err := askDoor(t.Context(), n.takeover.door, h.ask(n, step))
	where := fmt.Sprintf("%s%s, power %v, point %d", roleNames[role], stepNames[step], power, at)
	for _, r := range n.rights[h.hash()] {
		if _, err := r.Admit(); err == nil {
			t.Fatalf("%s: %s is given", where, r.Domain().Kind)
		}
	}
	status := n.AdminTakeover().Stopped
	if status == nil {
		t.Fatalf("%s: the status says nothing", where)
	}
	disk.step.Store(nil)
	if power {
		disk.Crash()
	} else if err := n.takeover.answers.Close(); err != nil { // its lock goes with the process
		t.Fatal(err)
	}
	left := h.leaves(n, disk)
	wrong := err == nil && left != leftBehind{true, true} || left.answered && !left.promised
	switch status.Reason {
	case HeldClosed:
		wrong = wrong || !left.promised
	case HeldStoreFailed: // only the disk knows
	default:
		wrong = true
	}
	if wrong {
		t.Fatalf("%s: answered %v, the status said %s, and the next start finds %+v", where, err, status.Reason, left)
	}
	saw[fmt.Sprintf("told=%v %s %+v", err == nil, status.Reason, left)]++
	return seen >= at
}

// An attempt closes all three nodes at a point of the life of one of them, that one first. From the answers and the
// disks alone a successor recovers, while the old nodes live and their clients go on: the cut that is selected ends at
// the frontier that A gave, has every write that a client was told is done, and stays the same whatever the old ones
// still do. So no slot is lost, and none is given a second time by a successor that begins behind it.
func TestASuccessorRecoversWhileTheOldNodesLive(t *testing.T) {
	for _, l := range []struct {
		name     string
		victim   int
		snapshot bool
	}{{"A", roleA, false}, {"B", roleB, false}, {"C", roleC, false}, {"A with a snapshot", roleA, true}} {
		whole := newStopLife(t, 9900, l.snapshot, l.victim, 0, everyStep, false)
		whole.life()
		for at := 1; at <= whole.seen; at++ {
			t.Run(fmt.Sprintf("%s/%d", l.name, at), func(t *testing.T) {
				t.Parallel()
				newStopLife(t, 40000+uint64(at), l.snapshot, l.victim, at, everyStep[at%2*2:], false).isSucceeded(at%4 < 2)
			})
		}
	}
}

// isSucceeded is one life. The two other nodes are closed as soon as the victim is, or only when it has ended.
func (s *stopLife) isSucceeded(atOnce bool) {
	s.t.Helper()
	var others sync.WaitGroup
	closed := map[int]participant.Result{}
	closes := func() {
		<-s.told
		for role := range roles {
			if role != s.victim {
				closed[role] = s.closesToo(role)
			}
		}
	}
	if atOnce {
		others.Go(closes)
	}
	s.life()
	if s.missed() {
		s.stop()
	}
	if !atOnce {
		closes()
	}
	others.Wait()
	if s.failed != nil || s.t.Failed() {
		s.t.Fatal(s.failed)
	}
	closed[s.victim] = s.finalIs
	s.net.settle()
	cut := s.selects(closed[roleA].Rights[0].Frontier)
	for _, i := range []int{roleB, roleC} { // the old ones live on
		if s.writes(i, "late") == fsapi.OK || s.reads(i) == fsapi.OK {
			s.t.Error("somebody serves behind the close of all")
		}
	}
	if s.checkpoints != nil {
		_ = s.checkpoints.p.pass(s.t.Context())
	}
	s.net.settle()
	for _, disk := range s.journals {
		disk.step.Store(nil)
		disk.Crash()
	}
	if again := s.selects(uint64(len(cut))); !slices.EqualFunc(cut, again, func(a, b selection.Slot) bool {
		return a.Serial == b.Serial && a.Grant == b.Grant && a.Outcome == b.Outcome
	}) {
		s.t.Errorf("the old nodes changed the cut:\n%+v\n%+v", cut, again)
	}
}

// closesToo is the C2 of a node that is not the victim, whose door is made for it.
func (s *stopLife) closesToo(role int) participant.Result {
	r := s.nodes[role].r
	_, door := s.doorOf(role, r.local, r.roles.rights[s.hash], s.floors[role])
	got, err := askDoor(context.Background(), door, s.request(role, participant.StepRights))
	var a participant.Answer
	if err == nil {
		a, err = participant.DecodeAnswer(got.Answer)
	}
	if err != nil || len(a.Results) != 1 || a.Results[0].Outcome != participant.Done {
		s.t.Errorf("C2 at %s: %+v, %v", roleNames[role], a, err)
		return participant.Result{Rights: make([]participant.Right, 1)}
	}
	return a.Results[0]
}

// selects surveys the disks of all three nodes, as a successor does. The cut has each slot up to frontier and none
// behind it, and every write that is done.
func (s *stopLife) selects(frontier uint64) []selection.Slot {
	s.t.Helper()
	p, err := record.DecodeTransitionPromise(s.request(roleA, participant.StepRights).Closes[0].Promise)
	if err != nil {
		s.t.Fatal(err)
	}
	var reports []survey.Report
	for role, n := range s.nodes {
		d := survey.Disk{Reporter: n.launch, Lifetimes: []record.Launch{n.launch}}
		stream := originStream(s.authority, n.launch.Node, n.r.roles.cfg.Journal)
		if n.r.roles.cfg.Journals.(*SharedJournals).opened(stream) != nil {
			j := survey.Journal{Stream: stream}
			if err := segment.ScanOriginSource(s.t.Context(), s.journals[role], stream, sharedLimits, func(_ record.NormalRef, raw []byte) error {
				j.Frames = append(j.Frames, bytes.Clone(raw))
				return nil
			}); err != nil {
				s.t.Fatal(err)
			}
			d.Journals = append(d.Journals, j)
		}
		report, err := survey.Seal(s.authority, p, d)
		if err != nil || report.Disk.Unread != "" {
			s.t.Fatalf("the disk of %s: %v, %s", roleNames[role], err, report.Disk.Unread)
		}
		reports = append(reports, report)
	}
	d, err := survey.Decide(survey.Attempt{Authority: s.authority, Promise: p}, reports)
	if err != nil || !d.Ready() {
		s.t.Fatalf("no cut: %v, %+v", err, d.Blocks)
	}
	if uint64(len(d.Cut)) != frontier || frontier > 0 && (d.Cut[0].Serial != 1 || d.Cut[frontier-1].Serial != frontier) {
		s.t.Fatalf("A closed at %d, and the cut is %+v", frontier, d.Cut)
	}
	names := map[string]bool{}
	for _, k := range s.everyClaim() {
		if serial := k.Stage.Slot.Serial; k.Evidence != nil {
			names[k.Stage.Operations[0].Entries[0].After.Name] = true
			if serial > frontier || d.Cut[serial-1].Outcome != selection.OutcomeCommit {
				s.t.Errorf("slot %d is published, and the successor has no commit of it", serial)
			}
		}
	}
	for name := range s.done {
		if !names[name] {
			s.t.Errorf("the write of %s is done, and nobody has it", name)
		}
	}
	return d.Cut
}
