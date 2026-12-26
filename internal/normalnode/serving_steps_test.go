package normalnode

// D3 and D4 at a node that serves, at every message and every step of a disk (T6 slice 6i-5b, task ad5;
// docs/spec/Takeover/16-the-steps-at-a-serving-node.md). The node is one of a whole life: writes of B and C,
// a denial, reads, a session that is lost, a snapshot and a checkpoint.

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

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// stopLife is a life in which one node, the victim, is asked at the at-th thing that happens at it: a message
// that it sends or gets, or a step of one of its disks. Its journals and its answers lose at a crash what is
// not synced. No node has the snapshot gate and checkpoints beside clients, so there are two kinds of life.
type stopLife struct {
	*clientWorld
	checkpoints *retireWorld // nil in a life with a snapshot
	victim, at  int
	gate        bool // a D3 first, and the D4 behind its answer
	power       bool // the journal of the victim takes nothing more from the answer to D4 on

	journals [roles]*gcDisk
	link     SnapshotLink
	rights   []*fence.Participant
	hash     record.Hash
	answers  *gcDisk
	store    *participant.Store
	door     *participant.Door
	told     chan struct{}

	mu       sync.Mutex
	seen     int
	fourth   bool              // D4 was asked: the next step at the disk of the answers begins its answer
	sent     []transport.Frame // of the victim
	mark     int               // how many of them there were when that answer was begun, -1 before
	next     uint64            // the first frame of the victim's journal behind it
	current  record.Hash       // the checkpoint that A had then
	raw      map[uint16][]byte // the answers
	fourthIs participant.Result
	failed   error
}

func newStopLife(t *testing.T, seed uint64, snapshot bool, victim, at int, gate, power bool) *stopLife {
	t.Helper()
	s := &stopLife{victim: victim, at: at, gate: gate, power: power, told: make(chan struct{}), mark: -1, raw: map[uint16][]byte{}}
	role := 0
	edit := func(c *RoleConfig) {
		disk := &gcDisk{faultDisk: &faultDisk{Simulator: c.Journals.(SegmentJournals).Backend.(*vfs.Simulator)}}
		disk.inTrim.Store(true) // each step runs the hook
		s.journals[role] = disk
		c.Journals = NewSharedJournals(disk, sharedLimits)
		carrier := c.Carrier.(*SessionCarrier)
		if snapshot && role != roleC {
			carrier.repl.attachSnapshotGate(carrier, nil)
		}
		s.givesRights(c, carrier.repl.local)
		role++
	}
	if snapshot {
		s.clientWorld = newLedgerWorld(t, seed, 1000, edit)
		s.snapshots()
	} else {
		s.checkpoints = newRetireWorld(t, seed, 3, edit)
		s.clientWorld = s.checkpoints.clientWorld
	}
	s.nodes[roleA].r.OnSessionClose(func(id record.UUID) { // as the end of a socket does
		for _, i := range []int{roleB, roleC} {
			go s.nodes[i].r.CloseSession(id)
		}
	})
	r := s.nodes[victim].r
	s.hash, s.rights = r.hash, r.roles.rights[r.hash]
	s.answers = newStoreDisk(t, vfs.Config{})
	s.store, s.door = s.doorOf(r.local, s.rights, true)
	s.hooks()
	return s
}

// snapshots opens the gate of A, and gives B a store that has everything.
func (s *stopLife) snapshots() {
	a := s.nodes[roleA].r
	in, _ := a.SnapshotInstalled()
	a.AdmitSnapshots(in.Generation)
	s.link = a.SnapshotLink(in)
	s.nodes[roleB].r.AnswerSnapshots(func(_ context.Context, ask record.SnapshotAsk, authority func() (record.NormalAuthority, error)) (record.SnapshotAnswer, error) {
		_, err := authority()
		return record.SnapshotAnswer{Nonce: ask.Nonce, State: record.SnapshotOK}, err
	})
}

// givesRights gives a role the rights of a node with ReplicationConfig.Takeover, over a floor that is open.
func (s *stopLife) givesRights(c *RoleConfig, self record.Launch) {
	issued := new(sequencer.Issued)
	c.rights = func(a record.NormalAuthority, hash record.Hash) (out []*fence.Participant, err error) {
		for _, key := range participant.Rights(a, hash, self) {
			cfg := fence.ParticipantConfig{Domain: fence.Domain{Key: key}, Predecessor: a, Store: openFloor{}}
			if key.Kind == fence.SequencerGate {
				cfg.Flush = issuedFrontier{issued}
			}
			p, err := fence.NewParticipant(cfg)
			if err != nil {
				return nil, err
			}
			out = append(out, p)
		}
		return out, nil
	}
}

// doorOf is the door of launch self at the victim, over the ledger that the node has for its steps.
func (s *stopLife) doorOf(self record.Launch, rights []*fence.Participant, serves bool) (*participant.Store, *participant.Door) {
	s.t.Helper()
	store, err := participant.OpenStore(s.t.Context(), s.answers, s.authority.Cluster, self.Node)
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { _ = store.Close() })
	door, err := participant.NewDoor(func() error { return nil }, attemptsOf{s.authority}, gcWait)
	if err != nil {
		s.t.Fatal(err)
	}
	if err := door.Open(participant.Config{Self: self, Store: store, Promises: keptPromises{}, Revision: func() uint64 { return s.authority.RegistryRevision },
		Closures: []participant.Closure{{Authority: s.authority, Rights: rights, Ledger: s.hosts[s.victim].ledgerFor(s.authority, self)}}},
		func() error { return nil }); err != nil {
		s.t.Fatal(err)
	}
	if serves {
		door.Served(s.hash)
	}
	return store, door
}

func (s *stopLife) request(step uint16) participant.Request {
	self := s.nodes[s.victim].launch
	c := participant.Close{Predecessor: s.hash}
	if step == participant.StepPromise || step == participant.StepRights {
		var err error
		if c.Promise, err = record.EncodeTransitionPromise(record.TransitionPromise{Transition: id(90), PredecessorAuthority: s.hash, RegistryRevision: s.authority.RegistryRevision, Epoch: 5, Term: 5,
			Exclusions: []record.NormalRef{{Stream: originStream(s.authority, self.Node, id(6)), Sequence: 1, Creator: self, Kind: record.NormalCloseKind, SHA256: record.Hash{2}}}}); err != nil {
			s.t.Error(err)
		}
	}
	return participant.Request{Cluster: s.authority.Cluster, Key: transition.Key{Attempt: id(90), Code: step, Instance: self.Node}, To: self, Trigger: transition.TriggerSequencer, Closes: []participant.Close{c}}
}

// hooks see everything that happens at the victim.
func (s *stopLife) hooks() {
	self := s.nodes[s.victim].launch.Node
	s.net.refuse.set(func(f transport.Frame) error {
		if f.Source == self || f.Destination == self {
			s.happens()
		}
		if f.Source == self {
			s.mu.Lock()
			s.sent = append(s.sent, f)
			s.mu.Unlock()
		}
		return nil
	})
	journal := func(string) error {
		s.happens()
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.power && s.mark >= 0 {
			return errInjected
		}
		return nil
	}
	s.journals[s.victim].step.Store(&journal)
	answer := func(string) error { s.answering(); return nil }
	s.answers.step.Store(&answer)
	if s.victim != roleA || s.checkpoints == nil {
		return
	}
	checkpoint := func(string) error { s.happens(); return nil }
	s.checkpoints.disk.step.Store(&checkpoint)
}

// pointed is the checkpoint that A's pointer names, if A is the victim, and zero for none: the first open of the
// store writes a pointer too, to nothing.
func (s *stopLife) pointed() (out record.Hash) {
	if s.checkpoints == nil || s.victim != roleA {
		return out
	}
	m, raw, err := closurestore.ReadCurrent(context.Background(), s.checkpoints.disk, s.authority.Cluster, s.authority.Closure)
	if err == nil && raw != nil {
		out, err = record.ClosureCheckpointDigest(m)
	}
	if err != nil {
		s.t.Error(err)
	}
	return out
}

func (s *stopLife) happens() {
	s.mu.Lock()
	s.seen++
	now := s.seen == s.at
	s.mu.Unlock()
	if now {
		s.stop()
	}
}

// answering runs at the first step of the answer to D4: from here on somebody may hear it.
func (s *stopLife) answering() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.fourth || s.mark >= 0 {
		return
	}
	s.mark, s.next, s.current = len(s.sent), 1, s.pointed()
	r := s.nodes[s.victim].r
	if j := r.roles.cfg.Journals.(*SharedJournals).opened(originStream(s.authority, r.local.Node, r.roles.cfg.Journal)); j != nil {
		var err error
		if s.next, err = j.NextWithin(context.Background()); err != nil {
			s.failed = errors.Join(s.failed, err)
		}
	}
}

// stop asks in the middle of what happens. When it returns every right is stopped, and D4 runs beside.
func (s *stopLife) stop() {
	if s.gate {
		s.ask(participant.StepGate)
		s.admitsNothing()
	}
	s.mu.Lock()
	s.fourth = true
	s.mu.Unlock()
	go func() {
		defer close(s.told)
		s.ask(participant.StepPreserve)
	}()
	for _, r := range s.rights {
		select {
		case <-r.Stopped():
		case <-s.told: // it says why
		}
	}
}

func (s *stopLife) ask(step uint16) {
	got, err := askDoor(context.Background(), s.door, s.request(step))
	var a participant.Answer
	if err == nil {
		a, err = participant.DecodeAnswer(got.Answer)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case err != nil || len(a.Results) != 1:
		s.failed = errors.Join(s.failed, fmt.Errorf("step %s: %+v: %w", stepNames[step], a, err))
	case step == participant.StepPreserve:
		s.fourthIs = a.Results[0]
	}
	s.raw[step] = got.Answer
}

func (s *stopLife) admitsNothing() {
	for _, r := range s.rights {
		if leave, err := r.Admit(); err == nil {
			leave()
			s.t.Errorf("%s is given behind the answer", r.Domain().Kind)
		}
	}
}

// refusesPromises: this launch served, so it gives no C1 and no C2, and nothing of them has an effect.
func (s *stopLife) refusesPromises(when string) {
	s.t.Helper()
	for _, step := range promiseSteps {
		if r, err := askDoor(s.t.Context(), s.door, s.request(step)); !errors.Is(err, participant.ErrServed) || r.Answer != nil {
			s.t.Fatalf("%s, %s: %v", when, stepNames[step], err)
		}
	}
}

// opens gives A the sessions again that a refusal ended.
func (s *stopLife) opens() {
	s.net.settle()
	for _, i := range []int{roleB, roleC} {
		at := [2]int{roleA, i}
		if now := s.net.b.sessions[at]; !s.nodes[roleA].r.SessionReady(now) || !s.nodes[i].r.SessionReady(now) {
			s.away(i, now)
			s.net.open(roleA, i)
		}
	}
	s.ac = s.net.b.sessions[[2]int{roleA, roleC}]
}

// does says how a call of the client of node i ended.
func (s *stopLife) does(i int, command fsapi.Command) fsapi.Errno {
	s.t.Helper()
	s.opens()
	command.Parent = s.rootOf(i)
	r, err := s.dispatch(i, command)
	var code fsapi.Errno
	switch {
	case err == nil:
		code = s.code(r)
	case !errors.As(err, &code):
		code = fsapi.Unavailable // it was not taken
	}
	s.net.settle()
	return code
}

func (s *stopLife) writes(i int, name string) fsapi.Errno {
	return s.does(i, fsapi.Command{Operation: fsapi.Create, Name: name, Mode: 0o644, Flags: clientFlags})
}

func (s *stopLife) reads(i int) fsapi.Errno {
	s.clients[i].timeout = s.patience()
	return s.does(i, fsapi.Command{Operation: fsapi.Lookup, Name: "one", Unreferenced: true})
}

// life runs the same calls whatever becomes of them. It says how each ended.
func (s *stopLife) life() (ends []string) {
	say := func(what string, how any) { ends = append(ends, fmt.Sprint(what, " ", how)) }
	say("one", s.writes(roleC, "one"))
	if s.checkpoints == nil {
		set := sim.UUID(s.seed, "set")
		_, err := s.link.Place(s.t.Context(), set, record.SnapshotBarrier{Closure: s.authority.Closure, Set: set, Phase: record.SnapshotRequested, Request: record.Hash{1}, GateMS: 1, CutMS: 1, HoldMS: 1})
		say("place", err)
		ctx, cancel := context.WithTimeout(s.t.Context(), s.patience())
		_, err = s.link.Ask(ctx, record.SnapshotAsk{Op: record.SnapshotDecide, Body: []byte("end")})
		cancel()
		say("ask", err)
		say("two", s.writes(roleB, "two"))
		return ends
	}
	say("two", s.writes(roleB, "two"))
	say("again", s.writes(roleC, "one"))
	say("read", s.reads(roleC))
	s.away(roleC, s.ac)
	say("three", s.writes(roleC, "three"))
	s.checkpoints.copies.feedAll()
	say("checkpoint", s.checkpoints.p.pass(s.t.Context()))
	say("read", s.reads(roleB))
	return ends
}

// patience is how long a call waits for a peer: not long once that may be a stopped one.
func (s *stopLife) patience() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fourth {
		return 50 * time.Millisecond
	}
	return time.Second
}

// needsNoRight are the bodies that a node may still send behind its answer (part 14): they grant, choose, accept
// and publish nothing. A READ_REPLY is none of them, and judged beside.
func needsNoRight(body []byte) bool {
	if c, err := record.DecodeControl(body); err == nil {
		switch p := c.Payload.(type) {
		case record.RequestReply:
			return p.State == 2 || p.State == replyBusy // denied
		case record.CancelReply:
			return p.State == 1 || p.State == 3 // withdrawn, unknown
		case record.SessionManifest, record.SessionReady, record.Cancel, record.ReadRequest, record.SnapshotAnswer:
			return true
		}
		return strings.HasSuffix(fmt.Sprintf("%T", c.Payload), ".EarlierDataChecked")
	}
	return declines(body)
}

func declines(body []byte) bool {
	r, err := record.DecodeNormal(body)
	c, ok := r.Payload.(record.OriginChoice)
	return err == nil && ok && c.Choice == 2
}

// judge holds the life against the answer to D4, and then the disk after a crash.
func (s *stopLife) judge() {
	s.t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failed != nil {
		s.t.Fatal(s.failed)
	}
	if got := s.fourthIs; got.RAM != participant.RAMEmpty || len(got.Frames) != 0 || s.mark < 0 {
		s.t.Fatalf("D4 says %+v", got)
	}
	replies := 0
	for _, f := range s.sent[s.mark:] {
		if c, err := record.DecodeControl(f.Body); err == nil {
			if _, ok := c.Payload.(record.ReadReply); ok {
				replies++ // made under the right and sent after it (C51)
				continue
			}
		}
		if !needsNoRight(f.Body) {
			s.t.Errorf("%s was sent behind the answer", bodyName(f.Body))
		}
	}
	if now := s.pointed(); replies > 1 || now != s.current {
		s.t.Errorf("behind the answer: %d answers to reads, and checkpoint %x after %x", replies, now[:4], s.current[:4])
	}
	s.crashes()
}

// crashes cuts the power of the victim. What it had told anybody by the answer is on its disk, and behind the
// answer is no frame that needs a right.
func (s *stopLife) crashes() {
	s.t.Helper()
	self, disk := s.nodes[s.victim].r, s.journals[s.victim]
	disk.step.Store(nil)
	disk.Crash()
	stream := originStream(s.authority, self.local.Node, self.roles.cfg.Journal)
	var refs []record.NormalRef
	if self.roles.cfg.Journals.(*SharedJournals).opened(stream) != nil {
		if err := segment.ScanOriginSource(s.t.Context(), disk, stream, sharedLimits, func(ref record.NormalRef, raw []byte) error {
			if refs = append(refs, ref); ref.Sequence >= s.next && !declines(raw) {
				s.t.Errorf("%s was written behind the answer", bodyName(raw))
			}
			return nil
		}); err != nil {
			s.t.Fatal(err)
		}
	}
	sent := s.sent
	if s.power {
		sent = sent[:s.mark]
	}
	for _, f := range sent {
		if ref, err := record.NormalReference(f.Body); f.Kind == transport.Data && (err != nil || ref.Creator == self.local && !slices.Contains(refs, ref)) {
			s.t.Errorf("%s was sent and is not on the disk: %v", bodyName(f.Body), err)
		}
	}
}

// starts is the next launch of the victim: it knows of the stop, and says what the old one said.
func (s *stopLife) starts() {
	s.t.Helper()
	if err := s.store.Close(); err != nil {
		s.t.Fatal(err)
	}
	s.answers.step.Store(nil)
	s.answers.Crash()
	self := record.Launch{Node: s.nodes[s.victim].launch.Node, Incarnation: sim.UUID(s.seed, "the next launch")}
	rights := RoleConfig{}
	s.givesRights(&rights, self)
	again, err := rights.rights(s.authority, s.hash)
	if err != nil {
		s.t.Fatal(err)
	}
	store, door := s.doorOf(self, again, false)
	if err := store.Held(s.hash); !errors.Is(err, participant.ErrGatesStopped) || errors.Is(err, participant.ErrGatesUnanswered) {
		s.t.Fatal("the next launch may install it: ", err)
	}
	for step, raw := range s.raw {
		if got, err := askDoor(s.t.Context(), door, s.request(step)); err != nil || !bytes.Equal(got.Answer, raw) {
			s.t.Fatalf("%s at the next launch: %v", stepNames[step], err)
		}
	}
	for _, r := range again {
		if _, err := r.Admit(); err == nil {
			s.t.Fatalf("the next launch has %s", r.Domain().Kind)
		}
	}
}

// runs is one life with its judgement.
func (s *stopLife) runs() {
	s.t.Helper()
	s.refusesPromises("before")
	s.life()
	s.mu.Lock()
	missed := s.seen < s.at
	s.mu.Unlock()
	if missed {
		s.stop() // this life was shorter: it is asked at its end
	}
	select {
	case <-s.told:
	case <-time.After(gcWait):
		s.t.Fatal("D4 gets no answer")
	}
	s.admitsNothing()
	s.refusesPromises("after")
	by := []int{s.victim}
	if s.victim == roleA {
		by = []int{roleB, roleC}
	}
	for _, i := range by {
		if code := s.writes(i, "last"); code == fsapi.OK {
			s.t.Error("a write of a stopped node is done")
		}
		if code := s.reads(i); s.victim == roleA && code != fsapi.Unavailable {
			s.t.Error("a stopped A answers a read: ", code)
		}
	}
	s.judge()
	if !s.t.Failed() {
		s.starts()
	}
}

// Each node is asked at each point of its life, once a D3 whose answer is there before that point goes on, with
// the D4 behind it, and once a D4 alone.
func TestD3AndD4AtEveryPointOfALife(t *testing.T) {
	for _, l := range []struct {
		name     string
		victim   int
		snapshot bool
		least    int
	}{{"A", roleA, false, 60}, {"B", roleB, false, 20}, {"C", roleC, false, 40}, {"A with a snapshot", roleA, true, 40}, {"B with a snapshot", roleB, true, 20}} {
		whole := newStopLife(t, 9900, l.snapshot, l.victim, 0, true, false)
		ends := whole.life()
		for _, end := range ends {
			if !strings.HasSuffix(end, " "+fsapi.OK.Error()) && !strings.HasSuffix(end, " <nil>") && end != "again "+fsapi.Exists.Error() {
				t.Fatalf("nobody asked: %v", ends)
			}
		}
		if t.Logf("%s: %d points", l.name, whole.seen); whole.seen < l.least {
			t.Fatalf("%s has a life of %d points", l.name, whole.seen)
		}
		if !l.snapshot && l.victim == roleA && whole.pointed() == (record.Hash{}) {
			t.Fatal("a life without a checkpoint")
		}
		for at := 1; at <= whole.seen; at++ {
			for _, gate := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s/%d/gate=%v", l.name, at, gate), func(t *testing.T) {
					t.Parallel()
					// Each point has both, a power cut at the answer and a life that goes on.
					newStopLife(t, 10000+uint64(at), l.snapshot, l.victim, at, gate, (at%2 == 0) == gate).runs()
				})
			}
		}
	}
}
