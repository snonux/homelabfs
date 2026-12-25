package normalnode

// Review of T6 slice 6i-5b (b23b29d9): D3 and D4 at a node that serves. See REVIEW-ad5-t6-5.md, part 21.
// "Shows" in a name: it passes while its finding is open.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/vfs"
)

// toldClients is a life with a writer at B and one at C at the same time.
type toldClients struct {
	*stopLife
	mine    sync.Mutex
	endless bool // there is no step in this life
	open    map[string]*fsapi.Request
	late    map[string]bool // not completed when the first answer was begun
	code    map[string]fsapi.Errno
}

// waits is how long the read of a call waits for A. Without a step A answers each one, however slow the machine is.
func (c *toldClients) waits() time.Duration {
	if c.endless {
		return gcWait
	}
	return c.patience()
}

// writer creates names one after the other. A denies the later one of two whose plans met (sequencer/frames.go),
// with no effect. Then the client tries again, under a new name to keep both ends, as long as nobody stopped anything.
func (c *toldClients) writer(node int, names ...string) {
	for _, name := range names {
		for c.creates(node, name) == fsapi.Unavailable && !c.stopping() {
			name += "+"
		}
	}
}

func (c *toldClients) stopping() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stops
}

func (c *toldClients) creates(node int, name string) fsapi.Errno {
	c.clients[node].timeout = c.waits() // the call before it has ended
	code := fsapi.Unavailable           // no session with A: the call is not taken
	if r, err := c.create(node, name); err == nil {
		c.mine.Lock()
		c.open[name] = r
		c.mine.Unlock()
		code = c.stopLife.code(r)
	}
	c.mine.Lock()
	defer c.mine.Unlock()
	c.code[name] = code
	return code
}

// The author's life runs its calls whatever becomes of them. Here each call of a client that was in flight when a
// D3 or D4 came to A, B or C, at each message and disk step, ends, and what it was told is what A has: OK only
// with a published slot, Unavailable only without a claim, also after the others went on.
func TestReviewT66i5bWhatTheClientsWereTold(t *testing.T) {
	whatTheClientsWereTold(t, [2][]uint16{everyStep[:2], everyStep[1:2]})
}

// The same with a C2, behind a C1 and alone (T6 slice 6i-6).
func TestWhatTheClientsWereToldBesideC2(t *testing.T) {
	whatTheClientsWereTold(t, [2][]uint16{everyStep[2:], everyStep[3:]})
}

func whatTheClientsWereTold(t *testing.T, rows [2][]uint16) {
	t.Helper()
	for victim, name := range roleNames {
		run := func(t *testing.T, seed uint64, at int) (points int, told map[fsapi.Errno]int, lateOK int) {
			c := &toldClients{endless: at == 0, stopLife: newStopLife(t, seed, false, victim, at, rows[at%2], false), open: map[string]*fsapi.Request{}, late: map[string]bool{}, code: map[string]fsapi.Errno{}}
			var first sync.Once
			hook := func(op string) error {
				if !ofAnAnswer(op) {
					return nil
				}
				first.Do(func() {
					c.mine.Lock()
					defer c.mine.Unlock()
					for n, r := range c.open {
						select {
						case <-r.Completion().Done():
						default:
							c.late[n] = true
						}
					}
				})
				c.answering()
				return nil
			}
			c.answers.step.Store(&hook)
			var both sync.WaitGroup
			both.Go(func() { c.writer(roleB, "b1", "b2", "b3") })
			both.Go(func() { c.writer(roleC, "c1", "c2", "c3") })
			both.Wait()
			c.net.settle()
			c.mu.Lock()
			points = c.seen
			short := points < at
			if short {
				c.at = -1 // a late message does not stop too
			}
			c.mu.Unlock()
			if at > 0 {
				if short {
					c.stop()
				}
				select {
				case <-c.told:
				case <-time.After(gcWait):
					t.Fatal("no answer")
				}
				if c.failed != nil {
					t.Fatal(c.failed)
				}
				c.opens()
				other := roleB
				if victim == roleB {
					other = roleC
				}
				c.writer(other, "after")
				if got := c.code["after"]; victim == roleA && got == fsapi.OK {
					t.Fatal("a stopped A publishes")
				}
			}
			c.net.settle()
			slots := map[string]bool{}
			for _, k := range c.everyClaim() {
				slots[k.Stage.Operations[0].Entries[0].After.Name] = k.Evidence != nil
			}
			told = map[fsapi.Errno]int{}
			for n, code := range c.code {
				told[code]++
				published, claimed := slots[n]
				if code == fsapi.OK && !published || code == fsapi.Unavailable && claimed {
					t.Errorf("point %d: %s was told %v; claimed %v, published %v", at, n, code, claimed, published)
				}
				own := map[byte]int{'b': roleB, 'c': roleC}[n[0]]
				if code == fsapi.OK && c.late[n] && own == victim && n != "after" {
					lateOK++
				}
			}
			return points, told, lateOK
		}
		points, _, _ := run(t, 20000, 0)
		if points < 60 {
			t.Fatalf("%s has a life of %d points", name, points)
		}
		var mu sync.Mutex
		all, late := map[fsapi.Errno]int{}, 0
		t.Run(name, func(t *testing.T) {
			for at := 1; at <= points; at++ {
				t.Run(fmt.Sprint(at), func(t *testing.T) {
					t.Parallel()
					_, told, n := run(t, 20000+uint64(at), at)
					mu.Lock()
					defer mu.Unlock()
					late += n
					for code, k := range told {
						all[code] += k
					}
				})
			}
		})
		t.Logf("%s: %d points, the clients were told %v; %d of the victim's own were told OK behind the begin of the answer", name, points, all, late)
		if late > 0 {
			t.Errorf("%s: a client of the stopped node was told that its write is done behind the answer", name)
		}
	}
}

// pickyEtcd is attemptsOver with something wrong.
type pickyEtcd struct {
	attemptsOver
	attempt     func(*coord.AttemptRecord) error
	reservation func(*coord.ReservationRecord) error
}

func (p *pickyEtcd) GetAttempt(ctx context.Context, id fsapi.UUID) (coord.AttemptRecord, error) {
	r, err := p.attemptsOver.GetAttempt(ctx, id)
	if err == nil && p.attempt != nil {
		err = p.attempt(&r)
	}
	return r, err
}

func (p *pickyEtcd) GetReservation(ctx context.Context, v fsapi.UUID) (coord.ReservationRecord, error) {
	r, err := p.attemptsOver.GetReservation(ctx, v)
	if err == nil && p.reservation != nil {
		err = p.reservation(&r)
	}
	return r, err
}

// Nobody who is not entitled stops anything of a node that serves, with any of the four steps, in any role. The same steps and
// rights are behind this door as behind the node's own.
func TestReviewT66i5bNothingBeforeTheRightOfTheAsker(t *testing.T) {
	type wrong struct {
		etcd      pickyEtcd
		from      record.Launch
		ask       func(*participant.Request)
		emergency error
		over      bool
	}
	cases := map[string]wrong{
		"another node":           {from: record.Launch{Node: id(4), Incarnation: asker.Incarnation}},
		"another launch":         {from: record.Launch{Node: asker.Node, Incarnation: id(99)}},
		"no attempt":             {etcd: pickyEtcd{attempt: func(*coord.AttemptRecord) error { return coord.ErrNotFound }}},
		"etcd away":              {etcd: pickyEtcd{attempt: func(*coord.AttemptRecord) error { return errAway }}},
		"etcd away later":        {etcd: pickyEtcd{reservation: func(*coord.ReservationRecord) error { return errAway }}},
		"etcd denies":            {etcd: pickyEtcd{reservation: func(*coord.ReservationRecord) error { return errDenied }}},
		"no reservation":         {etcd: pickyEtcd{reservation: func(*coord.ReservationRecord) error { return coord.ErrNotFound }}},
		"reserved by another":    {etcd: pickyEtcd{reservation: func(r *coord.ReservationRecord) error { r.Reservation.Attempt = id(98); return nil }}},
		"not this predecessor":   {etcd: pickyEtcd{attempt: func(r *coord.AttemptRecord) error { r.Attempt.Predecessors = []string{"00"}; return nil }}},
		"not this volume":        {etcd: pickyEtcd{attempt: func(r *coord.AttemptRecord) error { r.Attempt.Members = nil; return nil }}},
		"nothing reserved":       {etcd: pickyEtcd{attempt: func(r *coord.AttemptRecord) error { r.Attempt.Reserved = nil; return nil }}},
		"another trigger":        {ask: func(r *participant.Request) { r.Trigger = 2 }},
		"another launch of ours": {ask: func(r *participant.Request) { r.To.Incarnation = id(97) }},
		"another predecessor":    {ask: func(r *participant.Request) { r.Closes[0].Predecessor[0]++ }},
		"another closure":        {ask: func(r *participant.Request) { r.Closure = id(96) }},
		"an emergency":           {emergency: errors.New("emergency")},
		"its time is over":       {over: true},
	}
	for role := range roleNames {
		h, n, _ := serves(t, role)
		steps, err := n.stepsUnder(h.auth, h.hash())
		if err != nil {
			t.Fatal(err)
		}
		for name, c := range cases {
			etcd := c.etcd
			etcd.attemptsOver = attemptsOver{h}
			door, err := participant.NewDoor(func() error { return c.emergency }, &etcd, gcWait)
			if err != nil {
				t.Fatal(err)
			}
			if err := door.Open(steps, func() error { return nil }); err != nil {
				t.Fatal(err)
			}
			for _, step := range everyStep {
				r := h.ask(n, step)
				if c.ask != nil {
					c.ask(&r)
				}
				from := asker
				if c.from != (record.Launch{}) {
					from = c.from
				}
				ctx, cancel := context.WithCancel(context.WithValue(t.Context(), askedAttempt{}, r.Key.Attempt))
				if c.over {
					cancel()
				}
				got, err := door.Ask(ctx, from, r)
				cancel()
				if err == nil || got.Answer != nil {
					t.Fatalf("%s, %s: it is answered", name, stepNames[step])
				}
				if slices.ContainsFunc(n.repl.roles.rights[h.hash()], stoppedRight) || n.takeover.answers.Held(h.hash()) != nil {
					t.Fatalf("%s, %s: refused, and something is stopped: %v", name, stepNames[step], err)
				}
				h.tells(n, name, "")
			}
		}
	}
}

// The answer to a step is lost at each step of the disk: whoever asked is gone. Another attempt comes in the middle
// and gets BUSY. The repeat gets the answer, byte for byte the same from then on, and the other one gets its own.
func TestReviewT66i5bALostAnswerAndASecondAsker(t *testing.T) {
	for role := range roleNames {
		for _, step := range []uint16{participant.StepGate, participant.StepPreserve} {
			for at := 1; ; at++ {
				h, n := inRole(t, role)
				alone(t, n)
				disk := newStoreDisk(t, vfs.Config{})
				h.answersAt(n, disk)
				h.grants.say(nil)
				if ok, err := n.InstallAuthority(); !ok || err != nil {
					t.Fatal(ok, err)
				}
				door, ask := n.takeover.door, h.ask(n, step)
				other := ask
				other.Key.Attempt = id(93)
				ctx, cancel := context.WithCancel(t.Context())
				seen := 0
				hook := func(string) error {
					if seen++; seen == at {
						if _, err := askDoor(t.Context(), door, other); !errors.Is(err, participant.ErrBusy) {
							t.Errorf("a second asker: %v", err)
						}
						cancel()
					}
					return nil
				}
				disk.step.Store(&hook)
				_, err := askDoor(ctx, door, ask)
				cancel()
				if seen < at {
					if err != nil || at < 8 {
						t.Fatal(at, err)
					}
					break
				}
				if err == nil {
					t.Fatalf("point %d: who is gone gets an answer", at)
				}
				if err := door.End(); err != nil { // the step has ended; a door that is at its end is asked no more
					t.Fatal(err)
				}
				disk.step.Store(nil)
				again, err := participant.NewDoor(func() error { return nil }, &attemptsOver{h}, gcWait)
				if err != nil {
					t.Fatal(err)
				}
				steps, err := n.stepsUnder(h.auth, h.hash())
				if err == nil {
					err = again.Open(steps, func() error { return nil })
				}
				if err != nil {
					t.Fatal(err)
				}
				var asks sync.WaitGroup
				var mu sync.Mutex
				got := map[record.UUID][][]byte{}
				for i := range 8 {
					r := []participant.Request{ask, other}[i%2]
					asks.Go(func() {
						for {
							a, err := askDoor(t.Context(), again, r)
							if errors.Is(err, participant.ErrBusy) || errors.Is(err, participant.ErrNotYet) {
								time.Sleep(time.Millisecond)
								continue
							}
							if err != nil {
								t.Errorf("point %d: the repeat: %v", at, err)
								return
							}
							mu.Lock()
							got[r.Key.Attempt] = append(got[r.Key.Attempt], a.Answer)
							mu.Unlock()
							return
						}
					})
				}
				asks.Wait()
				for attempt, all := range got {
					if len(all) != 4 || slices.ContainsFunc(all, func(b []byte) bool { return !bytes.Equal(b, all[0]) }) {
						t.Fatalf("point %d: attempt %v got %d answers, not all the same", at, attempt, len(all))
					}
				}
				if len(got) != 2 {
					t.Fatal("not both attempts are answered")
				}
				h.tells(n, "both are answered", HeldGates)
			}
		}
	}
}

// The power goes at each step of the disk while a node that serves stores its answer. Whoever got the answer finds
// the node held at its next start. Where the status said that no answer is stored, there is none.
func TestReviewT66i5bThePowerGoesWhileItAnswers(t *testing.T) {
	saw := map[string]int{}
	for _, step := range []uint16{participant.StepGate, participant.StepPreserve} {
		for at := 1; ; at++ {
			h, n := inRole(t, roleC)
			alone(t, n)
			disk := newStoreDisk(t, vfs.Config{})
			h.answersAt(n, disk)
			h.grants.say(nil)
			if ok, err := n.InstallAuthority(); !ok || err != nil {
				t.Fatal(ok, err)
			}
			seen := 0
			hook := func(string) error {
				if seen++; seen >= at {
					return errInjected
				}
				return nil
			}
			disk.step.Store(&hook)
			_, err := askDoor(t.Context(), n.takeover.door, h.ask(n, step))
			told := err == nil
			status := n.AdminTakeover().Stopped
			if status == nil {
				t.Fatalf("point %d: the rights are stopped, and the status says nothing", at)
			}
			disk.step.Store(nil)
			disk.Crash()
			gates, err := participant.Look(t.Context(), disk, id(1), n.Identity().Node)
			if err != nil {
				t.Fatal(err)
			}
			held := gates.Held(h.hash())
			if told && !errors.Is(held, participant.ErrGatesStopped) || status.Reason == HeldUnanswered && held != nil || status.Reason == HeldGates && held == nil {
				t.Fatalf("%s, point %d: answered %v, the status said %s, and the next start finds %v", stepNames[step], at, told, status.Reason, held)
			}
			saw[fmt.Sprintf("%s held=%v", status.Reason, held != nil)]++
			if seen < at {
				break
			}
		}
	}
	if t.Log(saw); len(saw) < 3 {
		t.Fatal("not each kind of end was seen")
	}
}

// My note in part 20 said that A writes its reserve before its closure is there. It does not: the reserve is a
// count in RAM. A build that fails behind it leaves an empty journal, is not served, and D4 says so.
func TestReviewT66i5bABuildThatFailsBehindItsReserve(t *testing.T) {
	w := newRunWorldUninstalled(t, 30100, func(role int, c *RoleConfig) {
		withRunRights(c)
		if role != roleA {
			return
		}
		c.Journals = NewSharedJournals(newStoreDisk(t, vfs.Config{}), sharedLimits)
		c.room = nil // the Machine is refused, which is built behind the reserve
	})
	r := w.nodes[roleA].r
	hash, err := record.NormalAuthorityHash(w.authority)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Install(w.authority); !errors.Is(err, fsapi.Unsupported) || !strings.Contains(err.Error(), "room") {
		t.Fatal("not the failure behind the reserve: ", err)
	}
	if _, none := r.roles.closureFor(hash); none == nil {
		t.Fatal("it is served")
	}
	ledger := (&Node{repl: r}).ledgerFor(w.authority, r.local)
	frames, ram, err := ledger.Preserve(t.Context())
	if err != nil || len(frames) != 0 || ram != participant.RAMEmpty {
		t.Fatal(frames, ram, err)
	}
	last, state, err := ledger.Last(t.Context())
	if err != nil || last != nil || state != participant.NoLast {
		t.Fatal("a frame is there: my note was right")
	}
}

// Finding 85, cured with C87 and turned round. A step at A or B stops, and no answer is stored. The authority names
// the very launches of A and B: the next one installs it, and may do nothing under it but make a choice, which nobody
// asks for. So the volume gets no A back by a restart, and the status says that before it and after it. Only at C a
// restart ends the stop, and there nothing is said behind it.
func TestReviewT66i5bARestartGivesNoABack(t *testing.T) {
	for role, name := range roleNames {
		h, n, root := serves(t, role)
		root.fail = participant.Directory // the first directory of the answers cannot be made
		if _, err := askDoor(t.Context(), n.takeover.door, h.ask(n, participant.StepGate)); err == nil {
			t.Fatal("it is answered")
		}
		s := n.AdminTakeover().Stopped
		if s == nil || s.Reason != HeldUnanswered || !strings.Contains(s.Needs, "restart this daemon") {
			t.Fatalf("%s: %+v", name, s)
		}
		if says := strings.Contains(s.Needs, "node of "+name+": no restart makes it "+name+" again, so the volume needs a successor"); says != (role != roleC) {
			t.Fatalf("%s: %q", name, s.Needs)
		}
		next := h.restarted(n)
		if ok, err := next.InstallAuthority(); !ok || err != nil {
			t.Fatal(ok, err)
		}
		if permitted(next) != (role == roleC) || next.AdminNotInstalled() != nil {
			t.Fatalf("%s: permitted %v, not installed %+v", name, permitted(next), next.AdminNotInstalled())
		}
		s = next.AdminTakeover().Stopped
		if role == roleC {
			if s != nil {
				t.Fatalf("C: %+v", s)
			}
			continue
		}
		if s == nil || s.Reason != HeldEarlierLaunch || !strings.Contains(s.Error, "as "+name) || !strings.Contains(s.Needs, "successor") || !strings.Contains(s.Needs, "no restart helps") {
			t.Fatalf("%s behind the restart: %+v", name, s)
		}
		var kinds []fence.Kind
		for _, r := range next.repl.roles.rights[h.hash()] {
			kinds = append(kinds, r.Domain().Kind)
		}
		if !slices.Equal(kinds, []fence.Kind{fence.OriginChoice}) {
			t.Fatalf("%s has %v", name, kinds)
		}
	}
}

// Somebody stops a node that serves and never comes back. Each start holds it, with the key and without, whoever has
// the reservation by then. The status names the attempt, and after ten minutes says that nobody asks.
func TestReviewT66i5bStoppedByOneWhoNeverComesBack(t *testing.T) {
	for role := range roleNames {
		h, n := inRole(t, role)
		alone(t, n)
		h.grants.say(nil)
		if ok, err := n.InstallAuthority(); !ok || err != nil {
			t.Fatal(ok, err)
		}
		ask := h.ask(n, participant.StepGate)
		if _, err := askDoor(t.Context(), n.takeover.door, ask); err != nil {
			t.Fatal(err)
		}
		says := func(n *Node, marks string) {
			t.Helper()
			s := n.AdminTakeover()
			if len(s.Attempts) != 1 || s.Attempts[0].Attempt != ask.Key.Attempt.String() || strings.Join(s.Attempts[0].Marks, ",") != marks || !slices.Equal(s.Attempts[0].Answered, []string{"D3"}) {
				t.Fatalf("%+v", s)
			}
		}
		h.tells(n, "stopped", HeldGates)
		says(n, "")
		if err := n.Close(); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			roles := *h.cfg.Replication.Roles
			roles.Journals = NewSharedJournals(roles.Journals.(*SharedJournals).backend, sharedLimits)
			h.cfg.Replication.Roles = &roles
			n = h.start()
			alone(t, n)
			h.held(n, HeldGates, FloorComplete)
			n.takeover.started = time.Now().Add(-nobodyAsks - time.Minute)
			says(n, markNobodyAsks)
			if err := n.Close(); err != nil {
				t.Fatal(err)
			}
		}
		h.cfg.Replication.Takeover = nil
		h.without(participant.ErrGatesStopped)
	}
}

// Work that a role began before D4 hangs, for each right by itself. While it does, D4 is not answered and nothing
// is stored, also when the time of the ask is over. The repeat behind the end of the work is answered.
func TestReviewT66i5bWorkThatHangsBehindD4(t *testing.T) {
	for role, name := range roleNames {
		for k := range 2 {
			h, n, _ := serves(t, role)
			rights := n.repl.roles.rights[h.hash()]
			if k >= len(rights) {
				continue // C has one
			}
			leave, err := rights[k].Admit()
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			ended := make(chan error, 1)
			ask := h.ask(n, participant.StepPreserve)
			go func() {
				_, err := askDoor(ctx, n.takeover.door, ask)
				ended <- err
			}()
			for _, r := range rights {
				<-r.Stopped()
			}
			cancel()
			if err := <-ended; err == nil {
				t.Fatalf("%s: answered beside work of %s", name, rights[k].Domain().Kind)
			}
			h.tells(n, "the ask ended", HeldUnanswered)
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
			h.tells(n, "the work has ended", HeldGates)
		}
	}
}
