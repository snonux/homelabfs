package normalnode

// Review of T6 slice 6i-6 (777a4bba): C1 and C2 at a node that serves or served. See REVIEW-ad5-t6-5.md, part 22.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The node loses its authority to an install that fails, in the middle of a life with writes, and only then C2 comes.
// The author's tests of a lost authority have no frame on the disk and a frontier of 0. Here the answer is held
// against the journal behind a power cut: the frontier is the highest grant, the last frame is there, and nothing that
// needs a right comes behind the answer, though the roles that wrote were released. What a client was told is done is in
// what a successor selects.
func TestReviewT66i6ALostAuthorityWithItsWrites(t *testing.T) {
	life := func(s *stopLife, roots map[int]fsapi.ObjectID) { // what stopLife.life does beside writes needs an authority at each node
		for i, name := range []string{"file-one", "file-two", "file-three", "file-four"} {
			node := []int{roleC, roleB}[i%2]
			s.opens()
			s.clients[node].timeout = s.patience()
			for _, c := range []fsapi.Command{{Operation: fsapi.Create, Parent: roots[node], Name: name, Mode: 0o644, Flags: clientFlags}, {Operation: fsapi.Lookup, Parent: roots[node], Name: name, Unreferenced: true}} {
				if r, err := s.dispatch(node, c); err == nil && s.code(r) == fsapi.OK && c.Operation == fsapi.Create {
					s.done[name] = true
				}
				s.net.settle()
			}
		}
	}
	rootsOf := func(s *stopLife) map[int]fsapi.ObjectID {
		return map[int]fsapi.ObjectID{roleB: s.rootOf(roleB), roleC: s.rootOf(roleC)}
	}
	for victim, name := range roleNames {
		whole := newStopLife(t, 30000, false, victim, 0, everyStep, false)
		life(whole, rootsOf(whole))
		var most atomic.Uint64
		var writes atomic.Int64
		t.Run(name, func(t *testing.T) {
			for at := 1; at <= whole.seen; at++ {
				t.Run(fmt.Sprint(at), func(t *testing.T) {
					t.Parallel()
					s := newStopLife(t, 30000+uint64(at), false, victim, 0, everyStep[3:], false)
					r := s.nodes[victim].r
					bad := s.authority
					bad.Volumes = slices.Clone(bad.Volumes)
					bad.Volumes[0].Volume, bad.ManifestVersion = id(77), bad.ManifestVersion+1
					var lost atomic.Bool
					roots := rootsOf(s)
					s.net.closed = lost.Load
					var once sync.Once
					loses := func() {
						lost.Store(true)
						go func() { // as another caller: what happens now holds locks of the node
							if err := r.Install(bad); err == nil || r.Installed() {
								t.Error("it keeps an authority: ", err)
							}
							s.stop()
						}()
					}
					var seen atomic.Int64
					happens := func() {
						if seen.Add(1) == int64(at) {
							once.Do(loses)
						}
					}
					self := s.nodes[victim].launch.Node
					s.net.refuse.set(func(f transport.Frame) error {
						if f.Source == self || f.Destination == self {
							happens()
						}
						if f.Source == self {
							s.mu.Lock()
							s.sent = append(s.sent, f)
							s.mu.Unlock()
						}
						return nil
					})
					step := func(string) error { happens(); return nil }
					s.journals[victim].step.Store(&step)
					life(s, roots)
					once.Do(loses)
					select {
					case <-s.told:
					case <-time.After(gcWait):
						t.Fatal("no answer")
					}
					s.net.settle()
					results := map[int]participant.Result{victim: s.finalIs}
					for role := range roleNames {
						if role != victim {
							results[role] = s.closesToo(role)
						}
					}
					s.net.settle()
					if s.failed != nil || t.Failed() {
						t.Fatal(s.failed)
					}
					if victim == roleA {
						for f := s.finalIs.Rights[0].Frontier; f > most.Load(); {
							most.Store(f)
						}
					}
					s.journals[victim].step.Store(nil)
					s.crashes()
					done := s.done
					s.done = nil // selects looks for them in the view of A, which goes with the authority
					cut := s.selects(results[roleA].Rights[0].Frontier)
					for name := range done {
						if !s.commits(cut, name) {
							t.Errorf("the write of %s is done, and the cut has no commit of it", name)
						}
					}
					writes.Add(int64(len(done)))
				})
			}
		})
		if t.Logf("%s: %d points, the highest frontier of A %d, %d writes were told done", name, whole.seen, most.Load(), writes.Load()); victim == roleA && most.Load() < 2 {
			t.Fatal("no frontier over writes was seen")
		}
	}
}

// commits says whether the journal of A has a grant for a file of this name whose slot is a commit in cut.
func (s *stopLife) commits(cut []selection.Slot, name string) (found bool) {
	s.t.Helper()
	a := s.nodes[roleA].r
	if err := segment.ScanOriginSource(s.t.Context(), s.journals[roleA], originStream(s.authority, a.local.Node, a.roles.cfg.Journal), sharedLimits, func(_ record.NormalRef, raw []byte) error {
		serial := grantOf(raw)
		found = found || serial != 0 && serial <= uint64(len(cut)) && cut[serial-1].Outcome == selection.OutcomeCommit && bytes.Contains(raw, []byte(name))
		return nil
	}); err != nil {
		s.t.Fatal(err)
	}
	return found
}

// Two writers at once and the C2 of all three nodes at the same moment, at each point of the life of A. What any
// client was told is done, whenever it was told, is in what a successor selects from the disks.
func TestReviewT66i6AllThreeAtOnceBesideTwoWriters(t *testing.T) {
	life := func(t *testing.T, seed uint64, at int) (points int, told, late int) {
		c := &toldClients{endless: at == 0, stopLife: newStopLife(t, seed, false, roleA, at, everyStep[3:], false), open: map[string]*fsapi.Request{}, late: map[string]bool{}, code: map[string]fsapi.Errno{}}
		closed := make(chan struct{})
		var others sync.WaitGroup
		begin := sync.OnceFunc(func() { close(closed) })
		for _, role := range []int{roleB, roleC} {
			others.Go(func() {
				<-closed
				if at > 0 {
					c.closesToo(role)
				}
			})
		}
		inner := *c.journals[roleA].step.Load()
		look := func(op string) error { // the point of A is reached in inner: the others begin with it
			c.mu.Lock()
			now := at > 0 && c.seen+1 >= at
			c.mu.Unlock()
			if now {
				begin()
			}
			return inner(op)
		}
		c.journals[roleA].step.Store(&look)
		var both sync.WaitGroup
		both.Go(func() { c.writer(roleB, "b1", "b2", "b3") })
		both.Go(func() { c.writer(roleC, "c1", "c2", "c3") })
		both.Wait()
		c.net.settle()
		c.mu.Lock()
		points = c.seen
		short := points < at
		if short {
			c.at = -1
		}
		c.mu.Unlock()
		begin()
		if at == 0 {
			others.Wait()
			return points, 0, 0
		}
		if short {
			c.stop()
		}
		<-c.told
		others.Wait()
		c.net.settle()
		if c.failed != nil || t.Failed() {
			t.Fatal(c.failed)
		}
		for name, code := range c.code {
			if code == fsapi.OK {
				c.done[name] = true
				told++
			}
		}
		c.selects(c.finalIs.Rights[0].Frontier)
		return points, told, len(c.code) - told
	}
	points, _, _ := life(t, 31000, 0)
	var done, not atomic.Int64
	t.Run("at", func(t *testing.T) {
		for at := 1; at <= points; at++ {
			t.Run(fmt.Sprint(at), func(t *testing.T) {
				t.Parallel()
				_, a, b := life(t, 31000+uint64(at), at)
				done.Add(int64(a))
				not.Add(int64(b))
			})
		}
	})
	t.Logf("%d points: %d writes were told done, %d not", points, done.Load(), not.Load())
}

// The power goes, or only the process ends, at each step of the disk between promise, close and answer. Then the other
// attempt asks the next launch, with higher counters or with lower ones. The kept promise decides: a lower one is
// superseded and never Done, a higher one is Done. The next launch of A never speaks for the sequencer: that right was
// of the launch that is over, and so was its frontier.
func TestReviewT66i6ASecondAskerBehindTheEnd(t *testing.T) {
	saw := map[string]int{}
	for role := range roleNames {
		for _, step := range promiseSteps {
			for _, low := range []bool{false, true} { // whether the second one is the lower one
				for at := 1; secondBehindTheEnd(t, role, step, low, at, saw); at++ {
				}
			}
		}
	}
	if t.Log(saw); len(saw) < 4 {
		t.Fatal("not each kind was seen")
	}
}

func (h *heldNode) askOf(n *Node, step uint16, attempt record.UUID) participant.Request {
	r := h.ask(n, step)
	r.Key.Attempt = attempt
	r.Closes = []participant.Close{{Predecessor: h.hash(), Promise: h.promiseOf(attempt, countersOf(attempt), h.auth.RegistryRevision)}}
	return r
}

func secondBehindTheEnd(t *testing.T, role int, step uint16, low bool, at int, saw map[string]int) bool {
	t.Helper()
	h, n, disk := servesOn(t, role)
	first, second := id(90), laterAttempt
	if low {
		first, second = second, first
	}
	seen := 0
	hook := func(string) error {
		if seen++; seen >= at {
			return errInjected
		}
		return nil
	}
	disk.step.Store(&hook)
	ask := h.askOf(n, step, first)
	said, err := askDoor(t.Context(), n.takeover.door, ask)
	disk.step.Store(nil)
	if at%2 == 0 {
		disk.Crash()
	} else if err := n.takeover.answers.Close(); err != nil { // its lock goes with the process
		t.Fatal(err)
	}
	h.grants.say(errAway) // so that it installs nothing before its answers are on this disk
	next := h.restarted(n)
	alone(t, next)
	h.answersAt(next, disk)
	h.grants.say(nil)
	kept := errors.Is(next.promises.Shut(h.auth), promise.ErrClosed)
	installed, _ := next.InstallAuthority()
	where := fmt.Sprintf("%s%s low=%v at %d: answered %v, kept %v, installed %v", roleNames[role], stepNames[step], low, at, err == nil, kept, installed)
	if err == nil && !kept || kept && installed {
		t.Fatal(where)
	}
	got, err2 := askDoor(t.Context(), next.takeover.door, h.askOf(next, step, second))
	if err2 != nil {
		t.Fatalf("%s: the second: %v", where, err2)
	}
	a, err2 := participant.DecodeAnswer(got.Answer)
	if err2 != nil || len(a.Results) != 1 || a.Launch != next.repl.local {
		t.Fatal(where, a, err2)
	}
	res := a.Results[0]
	if want := map[bool]participant.Outcome{true: participant.Superseded, false: participant.Done}[low && kept]; res.Outcome != want {
		t.Fatalf("%s: the second is told %+v, want %v", where, res, want)
	}
	if slices.ContainsFunc(res.Rights, func(r participant.Right) bool { return r.Kind != fence.OriginChoice }) {
		t.Fatalf("%s: a launch speaks for a right that it never had: %+v", where, res.Rights)
	}
	// The first one again: its stored answer, byte for byte, or nothing under the name of a launch that is over.
	back, err2 := askDoor(t.Context(), next.takeover.door, ask)
	if err == nil && (err2 != nil || string(back.Answer) != string(said.Answer)) || err != nil && err2 != nil && !errors.Is(err2, participant.ErrOtherLaunch) {
		t.Fatalf("%s: the first again: %v", where, err2)
	}
	for _, r := range next.rights[h.hash()] {
		if _, err := r.Admit(); err == nil {
			t.Fatalf("%s: %s is given", where, r.Domain().Kind)
		}
	}
	saw[fmt.Sprintf("low=%v kept=%v outcome=%v", low, kept, res.Outcome)]++
	return seen >= at
}

// Work that a role began hangs. C1 waits for nothing and is answered beside it. C2 is not: no frontier is read, and
// nothing is stored, also when its time is over, and the status says CLOSED, as the promise is kept. Then the work
// ends, and with it one more grant is counted: the repeat has it in its frontier.
func TestReviewT66i6WorkThatHangsBehindC2(t *testing.T) {
	for role, name := range roleNames {
		for k := range 2 {
			h, n, _ := serves(t, role)
			rights := n.repl.roles.rights[h.hash()]
			if k >= len(rights) {
				continue
			}
			leave, err := rights[k].Admit()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := askDoor(t.Context(), n.takeover.door, h.ask(n, participant.StepPromise)); err != nil {
				t.Fatalf("%s: C1 waits for work: %v", name, err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			ended := make(chan error, 1)
			ask := h.ask(n, participant.StepRights)
			go func() {
				_, err := askDoor(ctx, n.takeover.door, ask)
				ended <- err
			}()
			for _, r := range rights {
				<-r.Stopped()
			}
			cancel()
			if err := <-ended; err == nil {
				t.Fatalf("%s: C2 beside work of %s", name, rights[k].Domain().Kind)
			}
			h.tells(n, "C2 ended", HeldClosed)
			leave()
			for {
				_, err := askDoor(t.Context(), n.takeover.door, ask)
				if err == nil {
					break
				}
				if !errors.Is(err, participant.ErrBusy) && !errors.Is(err, participant.ErrNotYet) {
					t.Fatal(err)
				}
				time.Sleep(time.Millisecond)
			}
		}
	}
}

// Transactions, which no daemon has. The close of A comes at each step of its journal while a rename runs, over a floor
// that closes the authority by itself. The frontier is the highest slot that a grant of any kind has on the disk, a
// phase grant too, also behind what the old A still does.
func TestReviewT66i6TheFrontierWithTransactions(t *testing.T) {
	phases, unknown := atomic.Int64{}, atomic.Int64{}
	run := func(t *testing.T, seed uint64, at int64) int64 {
		var seen atomic.Int64
		var disk *gcDisk
		began := make(chan struct{})
		w := newRunWorldWith(t, seed, func(role int, c *RoleConfig) {
			control := newStoreDisk(t, vfs.Config{})
			floor := &liveFloor{t: t, root: control, changed: func() {}}
			issued := new(sequencer.Issued)
			self := c.Carrier
			c.rights = func(a record.NormalAuthority, hash record.Hash) (out []*fence.Participant, err error) {
				l := map[int]record.Launch{roleA: a.Sequencer, roleB: a.OwnerPartner}[role]
				if l == (record.Launch{}) {
					l = self.(*SessionCarrier).repl.local
				}
				for _, key := range participant.Rights(a, hash, l) {
					p, err := fence.NewParticipant(fence.ParticipantConfig{Domain: fence.Domain{Key: key}, Predecessor: a, Store: floor, Grants: &noGrant{}, Flush: issued})
					if err != nil {
						return nil, err
					}
					out = append(out, p)
				}
				return out, nil
			}
			if role == roleA {
				disk = newStoreDisk(t, vfs.Config{})
				c.Journals = NewSharedJournals(disk, segment.OriginLimits{})
			}
		})
		w.net.open(roleA, roleB)
		w.net.open(roleA, roleC)
		w.create("one")
		w.create("other")
		w.closure().drive(t.Context())
		w.net.settle()
		defer func() { // what watches the rights ends with them, and lets go of this world
			for _, n := range w.nodes {
				for _, r := range n.r.roles.rights[n.r.hash] {
					r.Stop()
				}
			}
		}()
		service := w.closure().runs.service
		q, err := fsapi.NewSessionRequest(w.session, roleOwner)
		if err != nil {
			t.Fatal(err)
		}
		answered(w, service.RegisterSession(q))
		hook := func(string) error {
			if seen.Add(1) == at {
				close(began)
				for _, r := range w.nodes[roleA].r.roles.rights[w.nodes[roleA].r.hash] {
					r.Stop()
				}
			}
			return nil
		}
		disk.step.Store(&hook)
		drive := func(c *fsapi.Completion[fsapi.TransactionOutcome]) {
			for deadline := time.Now().Add(gcWait); ; {
				select {
				case <-c.Done():
					return
				default:
				}
				if time.Now().After(deadline) {
					t.Fatal("a transaction never ends")
				}
				_ = w.closure().checkHolder(time.Now, time.Hour)
				w.net.settle()
			}
		}
		rename := w.rename(1, "one", "two")
		if at == 0 {
			drive(rename)
			return seen.Load()
		}
		type closed struct {
			reply fence.Reply
			err   error
		}
		done := make(chan closed, 1)
		go func() {
			<-began
			s := &stopLife{clientWorld: &clientWorld{simWorld: w.simWorld}, hash: w.nodes[roleA].r.hash}
			p, err := record.DecodeTransitionPromise(s.request(roleA, participant.StepRights).Closes[0].Promise)
			if err != nil {
				done <- closed{err: err}
				return
			}
			reply, err := rightOf(t, w.nodes[roleA].r, fence.SequencerGate).Close(context.Background(), p)
			done <- closed{reply, err}
		}()
		drive(rename)
		if seen.Load() < at {
			for seen.Load() < at {
				_ = hook("")
			}
		}
		got := <-done
		drive(w.rename(2, "two", "three"))
		w.net.settle()
		disk.step.Store(nil)
		disk.Crash()
		a := w.nodes[roleA].r
		highest := uint64(0)
		if err := segment.ScanOriginSource(t.Context(), disk, originStream(w.authority, a.local.Node, a.roles.cfg.Journal), segment.OriginLimits{}, func(_ record.NormalRef, raw []byte) error {
			highest = max(highest, grantOf(raw))
			r, err := record.DecodeNormal(raw)
			if err != nil {
				return err
			}
			if _, fragment := r.Payload.(record.OriginFragment); fragment {
				return nil
			}
			if h, phase := phaseSlot(r.Payload); phase {
				phases.Add(1)
				highest = max(highest, h.Serial)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if errors.Is(got.err, sequencer.ErrIssuedUnknown) {
			unknown.Add(1)
		} else if got.err != nil || got.reply.Answer != fence.AnswerClosed || got.reply.Frontier != highest {
			t.Errorf("at %d A closes with %+v, %v, and the highest grant on its disk is %d", at, got.reply, got.err, highest)
		}
		return seen.Load()
	}
	points := run(t, 32000, 0)
	t.Run("at", func(t *testing.T) {
		for at := int64(1); at <= points; at++ {
			t.Run(fmt.Sprint(at), func(t *testing.T) { t.Parallel(); run(t, 32000+uint64(at), at) })
		}
	})
	if t.Logf("%d points, %d phase grants, %d without an answer", points, phases.Load(), unknown.Load()); phases.Load() == 0 {
		t.Fatal("no phase grant was seen")
	}
}

// Two attempts ask C2 of a node that serves at the same moment, with other counters. The higher one ends Done. The lower
// one is Done, if it was first, or Superseded: never the reverse. Both that are Done have the same frontier and last
// frame, and nobody waits for ever.
func TestReviewT66i6TwoAskersAtOnce(t *testing.T) {
	saw := map[participant.Outcome]int{}
	for round := range 8 {
		for role, name := range roleNames {
			h, n, _ := serves(t, role)
			attempts := []record.UUID{id(90), laterAttempt}
			if round%2 == 1 {
				slices.Reverse(attempts)
			}
			results := map[record.UUID]participant.Result{}
			var mu sync.Mutex
			var both sync.WaitGroup
			begin := make(chan struct{})
			for _, attempt := range attempts {
				ask := h.askOf(n, participant.StepRights, attempt)
				both.Go(func() {
					<-begin
					for {
						r, err := askDoor(t.Context(), n.takeover.door, ask)
						if errors.Is(err, participant.ErrBusy) || errors.Is(err, participant.ErrNotYet) {
							time.Sleep(time.Millisecond)
							continue
						}
						if err != nil {
							t.Errorf("%s: %v", name, err)
							return
						}
						a, err := participant.DecodeAnswer(r.Answer)
						if err != nil || len(a.Results) != 1 {
							t.Errorf("%s: %+v, %v", name, a, err)
							return
						}
						mu.Lock()
						results[attempt] = a.Results[0]
						mu.Unlock()
						return
					}
				})
			}
			close(begin)
			both.Wait()
			if t.Failed() {
				return
			}
			low, high := results[id(90)], results[laterAttempt]
			if high.Outcome != participant.Done || low.Outcome != participant.Done && low.Outcome != participant.Superseded {
				t.Fatalf("%s: %+v and %+v", name, low, high)
			}
			if low.Outcome == participant.Done && (!slices.Equal(low.Rights, high.Rights) || low.LastState != high.LastState) {
				t.Fatalf("%s: two answers, %+v and %+v", name, low, high)
			}
			saw[low.Outcome]++
		}
	}
	t.Log(saw)
}

// At a real A: over installs that fail and one of the same authority again, the roles, the steps and the count behind a
// closure stay the very same objects. Two maps keep them, at the node and at the roles.
func TestReviewT66i6OneSetOfRightsPerLaunch(t *testing.T) {
	h, n, _ := serves(t, roleA)
	hash := h.hash()
	first := slices.Clone(n.repl.roles.rights[hash])
	same := func(when string) {
		t.Helper()
		steps, err := n.stepsUnder(h.auth, hash)
		if err != nil || len(first) != 2 || !slices.Equal(steps.Closures[0].Rights, first) || !slices.Equal(n.repl.roles.rights[hash], first) {
			t.Fatalf("%s: other rights, %v", when, err)
		}
		if !n.repl.Installed() {
			return
		}
		c, err := n.repl.roles.closureFor(hash)
		if err != nil || c.issued == nil || c.issued != grantsOf(rightOf(t, n.repl, fence.SequencerGate)) || c.serial.gate != rightOf(t, n.repl, fence.SequencerGate) {
			t.Fatalf("%s: another count, %v", when, err)
		}
	}
	same("it serves")
	for range 2 {
		h.loses(n)
		same("it lost it")
		if err := n.repl.Install(h.auth); err != nil {
			t.Fatal(err)
		}
		same("it serves again")
	}
	h.loses(n)
	h.closes(n, 0)
	same("it is closed")
	if err := n.repl.Install(h.auth); err == nil {
		t.Fatal("a closed authority is installed")
	}
}
