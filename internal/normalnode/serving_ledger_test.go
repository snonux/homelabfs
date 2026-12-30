package normalnode

// The steps D3, D4 and C2 at nodes that serve, with the rights of their roles, their own ledger and
// A's issued frontier (T6 slice 6g). Slice 6i puts them behind the door of a real node.

import (
	"context"
	"encoding/hex"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// keptPromises keeps every promise and closes nothing: only the stop closes the rights here.
type keptPromises struct{}

func (keptPromises) Closed(record.NormalAuthority) error { return nil }
func (keptPromises) Promise(context.Context, record.NormalAuthority, record.TransitionPromise, promise.GrantReader) (promise.Result, error) {
	return promise.Result{Outcome: promise.Accepted}, nil
}
func (keptPromises) Floor(promise.Lineage) (promise.Floor, error)                 { return promise.Floor{}, nil }
func (keptPromises) Holds(context.Context, promise.Lineage, []byte) (bool, error) { return true, nil }

// attemptsOf has every attempt over one authority.
type attemptsOf struct{ authority record.NormalAuthority }

func (e attemptsOf) GetAttempt(_ context.Context, id fsapi.UUID) (coord.AttemptRecord, error) {
	hash, err := record.NormalAuthorityHash(e.authority)
	a := coord.Attempt{Attempt: id, Controller: coord.Launch{Node: asker.Node, Incarnation: asker.Incarnation}, Trigger: coord.TriggerSequencer, Predecessors: []string{hex.EncodeToString(hash[:])}}
	for _, v := range e.authority.Volumes {
		a.Members = append(a.Members, v.Volume)
		a.Reserved = append(a.Reserved, coord.MemberReservation{Volume: v.Volume, History: cluster.History{Epoch: 5, CoordinatorTerm: 5}})
	}
	return coord.AttemptRecord{Attempt: a}, err
}

func (attemptsOf) GetReservation(ctx context.Context, v fsapi.UUID) (coord.ReservationRecord, error) {
	attempt, _ := ctx.Value(askedAttempt{}).(record.UUID)
	return coord.ReservationRecord{Reservation: coord.Reservation{Volume: v, Attempt: attempt}}, nil
}

// servingWorld is a role world over shared journals, whose nodes have rights.
type servingWorld struct {
	*simWorld
	b      *roleBus
	disks  [roles]*syncDisk
	shared [roles]*SharedJournals
}

func newServingWorld(t *testing.T) *servingWorld {
	t.Helper()
	s := &servingWorld{}
	s.simWorld, s.b = newRoleWorldWith(t, 7, func(role int, c *RoleConfig) {
		s.disks[role] = newSyncDisk(t)
		s.shared[role] = NewSharedJournals(s.disks[role], sharedLimits)
		c.Journals = s.shared[role]
		at := c.Carrier.(carrier)
		issued := new(sequencer.Issued)
		c.rights = func(a record.NormalAuthority, hash record.Hash) (out []*fence.Participant, err error) {
			for _, key := range participant.Rights(a, hash, at.b.w.nodes[at.from].launch) {
				cfg := fence.ParticipantConfig{Domain: fence.Domain{Key: key}, Predecessor: a, Store: keptPromises{}}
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
	})
	s.install()
	s.b.connectAll()
	return s
}

// steps are those of role, as slice 6i has to make them.
func (s *servingWorld) steps(role int) *participant.Door {
	s.t.Helper()
	r := s.nodes[role].r
	answers, err := participant.OpenStore(s.t.Context(), newSyncDisk(s.t), s.authority.Cluster, r.local.Node)
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { _ = answers.Close() })
	door, err := participant.NewDoor(func() error { return nil }, attemptsOf{s.authority}, time.Minute)
	if err != nil {
		s.t.Fatal(err)
	}
	err = door.Open(participant.Config{Self: r.local, Store: answers, Promises: keptPromises{}, Revision: func() uint64 { return s.authority.RegistryRevision },
		Closures: []participant.Closure{{Authority: s.authority, Rights: r.roles.rights[r.hash], Ledger: streamLedger{s.shared[role], s.authority, r.local.Node, r.roles.cfg.Journal}}}},
		func() error { return nil })
	if err != nil {
		s.t.Fatal(err)
	}
	return door
}

func (s *servingWorld) ask(ctx context.Context, d *participant.Door, role int, step uint16) (participant.Result, error) {
	s.t.Helper()
	r := s.nodes[role].r
	c := participant.Close{Predecessor: r.hash}
	if step == participant.StepRights {
		var err error
		if c.Promise, err = record.EncodeTransitionPromise(record.TransitionPromise{Transition: id(90), PredecessorAuthority: r.hash, RegistryRevision: s.authority.RegistryRevision, Epoch: 5, Term: 5,
			Exclusions: []record.NormalRef{{Stream: originStream(s.authority, r.local.Node, id(6)), Sequence: 1, Creator: r.local, Kind: record.NormalCloseKind, SHA256: record.Hash{2}}}}); err != nil {
			s.t.Fatal(err)
		}
	}
	got, err := askDoor(ctx, d, participant.Request{Cluster: s.authority.Cluster, Key: transition.Key{Attempt: id(90), Code: step, Instance: r.local.Node}, To: r.local, Trigger: transition.TriggerSequencer, Closes: []participant.Close{c}})
	if err != nil {
		return participant.Result{}, err
	}
	a, err := participant.DecodeAnswer(got.Answer)
	if err != nil || len(a.Results) != 1 {
		s.t.Fatalf("step %d: %+v, %v", step, a, err)
	}
	return a.Results[0], nil
}

// frames are those that role has in its own journal, read from the disk, and the highest slot that
// they grant.
func (s *servingWorld) frames(role int) (refs []record.NormalRef, granted uint64) {
	s.t.Helper()
	r := s.nodes[role].r
	stream := originStream(s.authority, r.local.Node, r.roles.cfg.Journal)
	if s.shared[role].opened(stream) == nil {
		return nil, 0
	}
	if err := segment.ScanOriginSource(s.t.Context(), s.disks[role], stream, sharedLimits, func(ref record.NormalRef, raw []byte) error {
		f, err := record.DecodeNormal(raw)
		if g, ok := f.Payload.(record.NormalGrant); ok {
			granted = max(granted, g.Slot.Serial)
		}
		refs = append(refs, ref)
		return err
	}); err != nil {
		s.t.Fatal(err)
	}
	return refs, granted
}

// begin asks A for a write of C, and lets n messages go through. It reports whether none is left.
func (s *servingWorld) begin(name string, n int) (done bool) {
	s.t.Helper()
	q, p := s.b.claim(roleC, name)
	s.b.request(q, p)
	for range n {
		if len(s.b.queue) == 0 {
			return true
		}
		f := s.b.queue[0]
		s.b.queue = s.b.queue[1:]
		if err := f(); err != nil {
			s.t.Fatal(err)
		}
	}
	return len(s.b.queue) == 0
}

// D3, D4 and C2 at A, B and C after each message of a second write. Nothing is pending: every frame
// that a node sent, and every acceptance that A keeps, is in its journal. The last frame is the last
// one there, and A's frontier is the highest slot that has a grant. Nobody but A has one.
func TestTheStepsOfAServingNode(t *testing.T) {
	for cut := 0; ; cut++ {
		s := newServingWorld(t)
		s.begin("first", 1000)
		done := s.begin("second", cut)
		for role, n := range s.nodes {
			door := s.steps(role)
			for _, step := range []uint16{participant.StepGate, participant.StepPreserve, participant.StepRights} {
				got, err := s.ask(t.Context(), door, role, step)
				if err != nil {
					t.Fatalf("role %d after %d messages, step %d: %v", role, cut, step, err)
				}
				refs, granted := s.frames(role)
				switch step {
				case participant.StepPreserve:
					if got.RAM != participant.RAMEmpty || len(got.Frames) != 0 {
						t.Fatalf("role %d after %d messages: %+v", role, cut, got)
					}
					for _, raw := range s.b.sent {
						if ref, err := record.NormalReference(raw); err != nil || ref.Creator == n.launch && !slices.Contains(refs, ref) {
							t.Fatalf("role %d after %d messages: frame %+v was sent and is not in the journal, %v", role, cut, ref, err)
						}
					}
				case participant.StepRights:
					if len(refs) == 0 && (got.LastState != participant.NoLast || got.Last != nil) || len(refs) > 0 && (got.Last == nil || *got.Last != refs[len(refs)-1]) {
						t.Fatalf("role %d after %d messages: last %+v of %v", role, cut, got.Last, refs)
					}
					want := []participant.Right{{Kind: fence.OriginChoice}}
					switch role {
					case roleA:
						if want = append([]participant.Right{{Kind: fence.SequencerGate, Frontier: granted}}, want...); granted < 1 || cut > 0 && granted != 2 {
							t.Fatalf("after %d messages A granted %d", cut, granted)
						}
					case roleB:
						want = append(want, participant.Right{Kind: fence.PartnerMemory})
					}
					if !slices.Equal(got.Rights, want) {
						t.Fatalf("role %d after %d messages: %+v, want %+v", role, cut, got.Rights, want)
					}
				}
			}
			if role != roleA {
				continue
			}
			refs, _ := s.frames(role)
			c, err := n.r.roles.closureFor(n.r.hash)
			if err != nil {
				t.Fatal(err)
			}
			for _, ref := range refs {
				h, _ := c.recipient.Holding(ref)
				for _, a := range h.Accepted {
					if !slices.Contains(refs, a.Ref) {
						t.Fatalf("after %d messages: acceptance %+v is in RAM only", cut, a.Ref)
					}
				}
			}
		}
		if done {
			if cut < 6 {
				t.Fatalf("a write of %d messages", cut)
			}
			return
		}
	}
}

// Every sync of A's disk fails in turn. From then on D4 and C2 give no answer, also when they are
// asked again, and no frontier below a grant that may be on the disk is said to anybody.
func TestNoAnswerAfterAnUncertainFrameOfA(t *testing.T) {
	unknown, known := 0, 0
	for k := 1; ; k++ {
		s := newServingWorld(t)
		s.begin("first", 1000)
		disk := s.disks[roleA]
		disk.failAt = disk.syncs + k
		q, p := s.b.claim(roleC, "second")
		s.b.request(q, p)
		for len(s.b.queue) > 0 {
			f := s.b.queue[0]
			s.b.queue = s.b.queue[1:]
			_ = f() // A refuses from the failure on
		}
		if disk.syncs < disk.failAt {
			if k < 6 || unknown == 0 || known == 0 {
				t.Fatalf("%d syncs, %d of them for a grant and %d for others", k-1, unknown, known)
			}
			return
		}
		door := s.steps(roleA)
		if _, err := s.ask(t.Context(), door, roleA, participant.StepGate); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			for _, step := range []uint16{participant.StepPreserve, participant.StepRights} {
				if got, err := s.ask(t.Context(), door, roleA, step); !errors.Is(err, participant.ErrUncertain) || !errors.Is(err, errUncertainWrite) && !errors.Is(err, sequencer.ErrIssuedUnknown) {
					t.Fatalf("sync %d, step %d: %+v, %v", k, step, got, err)
				}
			}
		}
		issued, err := rightOf(t, s.nodes[roleA].r, fence.SequencerGate).Flusher().Flush(t.Context())
		if _, granted := s.frames(roleA); err == nil && issued < granted {
			t.Fatalf("sync %d: A says %d, and slot %d has a grant", k, issued, granted)
		}
		if err != nil {
			unknown++
		} else {
			known++
		}
	}
}

// D4 waits for the frame that is being written, no longer than its request, and then nothing is
// pending. C2 counts and names it.
func TestTheStepsWaitForARunningGrant(t *testing.T) {
	s := newServingWorld(t)
	s.begin("first", 1000)
	in, out, wrote := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	var once sync.Once
	s.disks[roleA].before = func() { once.Do(func() { close(in); <-out }) }
	q, p := s.b.claim(roleC, "second")
	s.b.request(q, p)
	f := s.b.queue[0]
	s.b.queue = nil
	go func() { wrote <- f() }()
	<-in
	door := s.steps(roleA)
	if _, err := s.ask(t.Context(), door, roleA, participant.StepGate); err != nil {
		t.Fatal(err)
	}
	for _, step := range []uint16{participant.StepPreserve, participant.StepRights} {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		if got, err := s.ask(ctx, door, roleA, step); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("step %d beside the write: %+v, %v", step, got, err)
		}
		cancel()
	}
	close(out)
	if got, err := s.ask(t.Context(), door, roleA, participant.StepPreserve); err != nil || got.RAM != participant.RAMEmpty {
		t.Fatalf("D4: %+v, %v", got, err)
	}
	if err := <-wrote; err != nil {
		t.Fatal(err)
	}
	refs, granted := s.frames(roleA)
	if last := refs[len(refs)-1]; last.Kind != record.NormalGrantKind || granted != 2 {
		t.Fatalf("%+v, slot %d", last, granted)
	}
	if got, err := s.ask(t.Context(), door, roleA, participant.StepRights); err != nil || got.Rights[0] != (participant.Right{Kind: fence.SequencerGate, Frontier: 2}) || *got.Last != refs[len(refs)-1] {
		t.Fatalf("C2: %+v, %v", got, err)
	}
	// A step that has the right and has not reached the journal, or left it, is waited for too.
	s = newServingWorld(t)
	s.begin("first", 1000)
	done, err := rightOf(t, s.nodes[roleA].r, fence.SequencerGate).Admit()
	if err != nil {
		t.Fatal(err)
	}
	door = s.steps(roleA)
	if _, err := s.ask(t.Context(), door, roleA, participant.StepGate); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if got, err := s.ask(ctx, door, roleA, participant.StepPreserve); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("D4 beside a step: %+v, %v", got, err)
	}
	done()
	if _, err := s.ask(t.Context(), door, roleA, participant.StepPreserve); err != nil {
		t.Fatal(err)
	}
}

// The count stays when A's role is released, every right of A in this launch answers from it, and
// no role of A is built on a right without one.
func TestTheCountOutlivesTheRole(t *testing.T) {
	s := newServingWorld(t)
	s.begin("first", 1000)
	r := s.nodes[roleA].r
	right := rightOf(t, r, fence.SequencerGate)
	c, err := r.roles.closureFor(r.hash)
	if err != nil {
		t.Fatal(err)
	}
	c.release()
	if n, err := right.Flusher().Flush(t.Context()); err != nil || n != 1 {
		t.Fatal(n, err)
	}

	h := newHeldNode(t, &TakeoverOptions{})
	n := h.start()
	self := n.Identity()
	h.change(func(a *record.NormalAuthority) {
		a.Sequencer = record.Launch{Node: self.Node, Incarnation: self.Incarnation}
	})
	var counts []fence.Flusher
	for _, closure := range []fsapi.UUID{id(77), id(77), id(78)} {
		h.change(func(a *record.NormalAuthority) { a.Closure = closure })
		hash, err := record.NormalAuthorityHash(h.auth)
		if err != nil {
			t.Fatal(err)
		}
		all, err := n.rightsUnder(h.auth, hash)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range all {
			if (p.Flusher() != nil) != (p.Domain().Kind == fence.SequencerGate) {
				t.Fatalf("%s has the count %v", p.Domain().Kind, p.Flusher())
			}
		}
		gate, err := servingRights(all).of(fence.SequencerGate)
		if err != nil {
			t.Fatal(err)
		}
		counts = append(counts, gate.Flusher())
	}
	if counts[0] != counts[1] || counts[0] == counts[2] {
		t.Fatal("not one count for each authority")
	}

	bare, err := fence.NewParticipant(fence.ParticipantConfig{Domain: right.Domain(), Predecessor: s.authority, Store: keptPromises{}})
	if err != nil {
		t.Fatal(err)
	}
	r.roles.rights[r.hash] = servingRights{bare}
	if err := r.roles.takeGate(c); !errors.Is(err, ErrNotReady) {
		t.Fatal(err)
	}
}
