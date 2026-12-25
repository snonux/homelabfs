package normalnode

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// runWorld is the carrier world whose roles have runs, as RoleConfig.runs switches them on.
type runWorld struct {
	*simWorld
	a       *watchedCarrier // A's
	net     *memNet
	session fsapi.SessionID
}

// watchedCarrier is A's carrier. It counts how often B is offered certificates, and keeps
// the grants for A itself, which no session carries.
type watchedCarrier struct {
	*SessionCarrier
	self   record.Launch
	ahead  atomic.Int64
	grants [][]byte
}

func (c *watchedCarrier) CertificatesAhead(ctx context.Context, b record.Launch) error {
	c.ahead.Add(1)
	return c.SessionCarrier.CertificatesAhead(ctx, b)
}

func (c *watchedCarrier) Grant(ctx context.Context, to record.Launch, frame []byte) error {
	if to != c.self {
		return c.SessionCarrier.Grant(ctx, to, frame)
	}
	c.grants = append(c.grants, slices.Clone(frame))
	return nil
}

func (c *watchedCarrier) Control(ctx context.Context, to record.Launch, m record.NormalControl) error {
	if to == c.self {
		return nil // the REQUEST of A's own origin
	}
	return c.SessionCarrier.Control(ctx, to, m)
}

func newRunWorld(t *testing.T, seed uint64) *runWorld {
	t.Helper()
	return newRunWorldWith(t, seed, func(int, *RoleConfig) {})
}

func newRunWorldWith(t *testing.T, seed uint64, edit func(role int, c *RoleConfig)) *runWorld {
	t.Helper()
	r := newRunWorldUninstalled(t, seed, edit)
	r.install()
	return r
}

func newRunWorldUninstalled(t *testing.T, seed uint64, edit func(role int, c *RoleConfig)) *runWorld {
	t.Helper()
	r := &runWorld{}
	w, n := newCarrierWorldWith(t, seed, true, func(role int, c *RoleConfig) {
		c.Limits = logicalview.Limits{MaxSnapshotBytes: 64 << 10, MaxClaimBytes: 64 << 10, Versions: 64, Claims: 64, Handles: 8, Readers: 8, Dependencies: 64, Identities: 128}
		disk, err := vfs.NewSimulator(vfs.Config{})
		if err != nil {
			t.Fatal(err)
		}
		c.Journals = NewSharedJournals(disk, segment.OriginLimits{})
		c.room = roomFor(c)
		if role == roleA {
			r.a = &watchedCarrier{SessionCarrier: c.Carrier.(*SessionCarrier)}
			c.Carrier = r.a
		}
		c.runs = &runsConfig{now: time.Now}
		edit(role, c)
	})
	r.simWorld, r.net = w, n
	r.a.self = w.nodes[roleA].launch
	for i, node := range w.nodes {
		node.r.Authorizer().AdmitOneOrder() // the key's part (4d-6)
		n.carriers[i].order = node.r.order.end.Load
	}
	r.session = fsapi.SessionID{Principal: fsapi.Principal{Realm: sim.UUID(seed, "realm"), Subject: "u"}, Anchor: w.authority.Volumes[0].Volume, Nonce: sim.UUID(seed, "nonce")}
	return r
}

// roomFor is the disk room that the client path would give the roles.
func roomFor(c *RoleConfig) *diskRoom {
	return newDiskRoom(func(context.Context) (vfs.Space, error) { return vfs.Space{Free: 1 << 40}, nil }, c.Limits)
}

func (r *runWorld) closure() *closure {
	r.t.Helper()
	a := r.nodes[roleA].r
	cl, err := a.roles.closureFor(a.hash)
	if err != nil {
		r.t.Fatal(err)
	}
	return cl
}

// answered drives A until c is done, as the look at the holder does.
func answered[T fsapi.Reply[T]](r *runWorld, c *fsapi.Completion[T]) T {
	r.t.Helper()
	for deadline := time.Now().Add(gcWait); ; {
		select {
		case <-c.Done():
			out, err := c.Wait(r.t.Context())
			if err != nil {
				r.t.Fatal(err)
			}
			return out
		default:
		}
		cl := r.closure()
		if time.Now().After(deadline) {
			r.t.Fatalf("no answer: service %v, stuck %v, blocked %v, carriers %v, %v", cl.runs.service.Err(), cl.machine.Stuck(), cl.machine.RunsBlocked(), r.net.carriers[roleA].LastError(), r.net.carriers[roleB].LastError())
		}
		if err := cl.checkHolder(time.Now, time.Hour); err != nil {
			r.t.Fatal(err)
		}
		r.net.settle()
	}
}

func (r *runWorld) register() fsapi.SessionOutcome {
	r.t.Helper()
	q, err := fsapi.NewSessionRequest(r.session, roleOwner)
	if err != nil {
		r.t.Fatal(err)
	}
	return answered(r, r.closure().runs.service.RegisterSession(q))
}

func (r *runWorld) rename(number uint64, from, to string) *fsapi.Completion[fsapi.TransactionOutcome] {
	r.t.Helper()
	at := func(name string) fsapi.Endpoint {
		return fsapi.Endpoint{Volume: r.authority.Volumes[0].Volume, View: r.view, Components: []string{name}}
	}
	o, err := fsapi.NewOriginalRequest(fsapi.TransactionSpec{Version: 1, ID: fsapi.TransactionID{Session: r.session, Number: number}, Operation: fsapi.Rename, Source: at(from), Destination: at(to), Replacement: fsapi.NoReplace})
	if err != nil {
		r.t.Fatal(err)
	}
	q, err := fsapi.NewExecuteRequest(o, roleOwner)
	if err != nil {
		r.t.Fatal(err)
	}
	return r.closure().runs.service.Execute(q)
}

// create is a write of C through the Machine.
func (r *runWorld) create(name string) {
	r.t.Helper()
	q, p := r.net.b.claim(roleC, name)
	r.net.mu.Lock()
	r.net.plans[q.Operation] = p
	r.net.mu.Unlock()
	q.Document.Internal.Intent = createIntent(p)
	if err := r.net.send(roleC, roleA, q); err != nil {
		r.t.Fatal(err)
	}
	r.net.settle()
}

// names are the entries of the root in A's view.
func (r *runWorld) names() string {
	r.t.Helper()
	cl := r.closure()
	o, err := cl.view.Begin(r.t.Context())
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = o.Close() }()
	var out []string
	for _, name := range []string{"one", "two", "three"} {
		c := fsapi.Command{Operation: fsapi.Lookup, Mount: r.authority.Volumes[0].Volume, Parent: fsapi.ObjectID{Home: r.authority.Volumes[0].Volume, Allocation: sim.UUID(1, "root")}, Name: name}
		if _, err := cl.planner.Observe(r.t.Context(), o, roleOwner, c); err == nil {
			out = append(out, name)
		} else if !errors.Is(err, fsapi.NotFound) {
			r.t.Fatal(err)
		}
	}
	return strings.Join(out, " ")
}

func (r *runWorld) carriersWell() {
	r.t.Helper()
	for i, c := range r.net.carriers {
		if err := c.LastError(); err != nil {
			r.t.Fatalf("carrier %d: %v", i, err)
		}
	}
}

// The roles of three nodes with runs switched on: B's word goes to A behind READY, a session
// of A opens and renames of A run through B over the carrier, in one order with C's writes.
// A second install of the same authority keeps A's service and B's roles, and all goes on.
func TestTheRolesJoinTheOneOrder(t *testing.T) {
	r := newRunWorld(t, 51)
	r.net.open(roleA, roleB)
	r.net.open(roleA, roleC)
	if err := r.closure().machine.RunsBlocked(); err != nil {
		t.Fatalf("behind READY: %v", err)
	}
	if room := r.nodes[roleA].r.roles.cfg.room; room == nil || r.closure().runs.gate.disk != room {
		t.Fatal("the gate holds room that the other writers of A do not see")
	}
	r.create("one")
	if out := r.register(); out.State != fsapi.SessionReady {
		t.Fatalf("%+v", out)
	}
	if out := answered(r, r.rename(1, "one", "two")); out.State != fsapi.Committed || r.names() != "two" {
		t.Fatalf("%+v, %s", out, r.names())
	}
	before := r.a.ahead.Load()
	r.create("three")
	if got := r.names(); got != "two three" || r.a.ahead.Load() == before {
		t.Fatalf("after C's write: %s, and B was offered certificates %d times", got, r.a.ahead.Load()-before)
	}
	r.carriersWell()
	b := r.nodes[roleB].r
	service := r.closure().runs.service
	end, partner := b.order.end.Load(), b.roles.partners.kept[b.hash]
	r.install()
	if b.order.end.Load() == end || b.roles.partners.kept[b.hash] != partner || r.closure().runs.service != service {
		t.Fatal("the second install made a part again")
	}
	r.net.open(roleA, roleB)
	r.net.open(roleA, roleC)
	if out := answered(r, r.rename(2, "two", "one")); out.State != fsapi.Committed || r.names() != "one three" {
		t.Fatalf("%+v, %s", out, r.names())
	}
	r.carriersWell()
}

// ready is a run world with a session, and with the file "one" of C.
func (r *runWorld) ready() {
	r.t.Helper()
	r.net.open(roleA, roleB)
	r.net.open(roleA, roleC)
	r.create("one")
	if out := r.register(); out.State != fsapi.SessionReady {
		r.t.Fatalf("%+v", out)
	}
}

// toB makes the carrier do what with each phase frame from A to B, until it is changed.
func (r *runWorld) toB(what func() error) {
	b := r.nodes[roleB].launch.Node
	r.net.refuse.set(func(f transport.Frame) error {
		if f.Destination == b && f.Kind == transport.Data {
			return what()
		}
		return nil
	})
}

// B is lost in the middle of a run, also after a second install, whose carrier has to hear
// it (K1). A's service answers INDETERMINATE at once: no other message comes, and nobody
// looks at the holder (Recheck).
func TestARunHearsThatBIsLost(t *testing.T) {
	for _, again := range []bool{false, true} {
		t.Run(fmt.Sprintf("second install %v", again), func(t *testing.T) {
			r := newRunWorld(t, 52)
			r.ready()
			if again {
				r.install()
				r.net.open(roleA, roleB)
				r.net.open(roleA, roleC)
			}
			r.net.lose.set(func(f transport.Frame) bool {
				return f.Destination == r.nodes[roleB].launch.Node && f.Kind == transport.Data
			})
			c := r.rename(1, "one", "two")
			r.closure().drive(t.Context())
			r.net.settle()
			if r.closure().machine.Stuck() != nil || !r.closure().machine.Spent() {
				t.Fatalf("stuck %v, spent %v", r.closure().machine.Stuck(), r.closure().machine.Spent())
			}
			b := r.nodes[roleB].r
			p := b.roles.partners.kept[b.hash]
			if err := p.Locked(t.Context(), func() error { p.Phases().Lose(); return nil }); err != nil {
				t.Fatal(err)
			}
			r.net.settle()
			select {
			case <-c.Done():
			default:
				t.Fatalf("no answer; stuck %v", r.closure().machine.Stuck())
			}
			if out, err := c.Wait(t.Context()); err != nil || out.State != fsapi.Indeterminate {
				t.Fatalf("%+v, %v", out, err)
			}
		})
	}
}

// A phase message that is not sent ends the session with B, for A sends it again only on
// the next one. The run then goes to its end there.
func TestALostPhaseMessageGoesOnTheNextSession(t *testing.T) {
	r := newRunWorld(t, 53)
	r.ready()
	id := r.net.b.sessions[[2]int{roleA, roleB}]
	r.toB(func() error { return errors.New("the link is gone") })
	c := r.rename(1, "one", "two")
	r.closure().drive(t.Context())
	r.net.settle()
	if r.nodes[roleA].r.SessionReady(id) {
		t.Fatal("the session that lost a phase message lives")
	}
	r.net.refuse.set(nil)
	r.net.open(roleA, roleB)
	if out := answered(r, c); out.State != fsapi.Committed || r.names() != "two" {
		t.Fatalf("%+v, %s", out, r.names())
	}
}

// What B lacks holds the trim of A's journal, and no longer than the Machine's role lives (T1).
func TestTheRoleTakesItsPinsWithIt(t *testing.T) {
	r := newRunWorld(t, 54)
	r.ready()
	r.create("three")
	a, stream := r.nodes[roleA].r, r.closure().serial.Stream()
	waits := r.rename(1, "one", "two") // nobody drives it
	if pins := a.order.certificates.pins(stream); len(pins) != 1 {
		t.Fatalf("beside a write that B did not see: %+v", pins)
	}
	next := r.authority
	next.RegistryRevision++
	if err := a.Install(next); err == nil {
		t.Fatal("a second view beside published claims")
	}
	if pins := a.order.certificates.pins(stream); len(pins) != 0 || a.order.end.Load() != nil {
		t.Fatalf("after the role: %+v", pins)
	}
	select {
	case <-waits.Done():
	default:
		t.Fatal("who asked the released role waits for ever")
	}
	if out, err := waits.Wait(t.Context()); err != nil || out.State != fsapi.Indeterminate {
		t.Fatalf("%+v, %v", out, err)
	}
}

// An ordinary grant of A's own has B as its M. What B lacks goes directly before the
// fragment that brings it. B's ordinary role is not reached by any daemon yet: B refuses the
// fragment and ends the session. If that is quicker than A, the DURABLE behind the fragment
// has no session. A's origin says so, and its slot stays as it is on the disk: the next
// session gets all of it again. The slot is not followed any further.
func TestCertificatesGoBeforeAnOwnGrantToB(t *testing.T) {
	want := []string{"record.OrderCertificates", fmt.Sprint(record.NormalFragmentKind), "record.Durable"}
	for _, quick := range []bool{false, true} {
		t.Run(fmt.Sprintf("B ends the session first %v", quick), func(t *testing.T) {
			r := newRunWorldWith(t, 55, func(_ int, c *RoleConfig) {
				c.planner = func(p *fsservice.LogicalPlanner) sequencer.Planner { return p } // an origin that resumes
			})
			a := r.nodes[roleA].r
			a.selfChecked(a.hash)
			for _, role := range []int{roleB, roleC} {
				if err := a.peerChecked(r.net.open(roleA, role)); err != nil {
					t.Fatal(err)
				}
			}
			r.create("three") // B lacks it
			cl := r.closure()
			q, p := r.net.b.claim(roleA, "own")
			q.Document.Internal.Intent = createIntent(p)
			if err := cl.sequence(t.Context(), func(ctx context.Context) error {
				if err := cl.machine.Submit(sequencer.Request{Wire: q, Launch: r.nodes[roleA].launch, Command: p.Command, Cred: p.Cred, Allocation: p.Allocation}); err != nil {
					return err
				}
				_, err := cl.pump(ctx, q.Operation)
				return err
			}); err != nil || len(r.a.grants) != 1 {
				t.Fatalf("%d grants, %v", len(r.a.grants), err)
			}
			if err := r.net.b.bind(roleA, r.a.grants[0]); err != nil {
				t.Fatal(err)
			}
			o, err := a.Origin()
			if err != nil {
				t.Fatal(err)
			}
			id := r.net.b.sessions[[2]int{roleA, roleB}]
			durable := func(f transport.Frame) bool {
				c, err := record.DecodeControl(f.Body)
				_, ok := c.Payload.(record.Durable)
				return err == nil && ok && f.Destination == r.nodes[roleB].launch.Node
			}
			knows := func() bool { // B's carrier takes what comes on the session
				_, err := r.net.carriers[roleB].link(r.nodes[roleA].launch)
				return err == nil
			}
			toB := r.net.links[id][0]
			if quick {
				r.net.refuse.set(func(f transport.Frame) error {
					for deadline := time.Now().Add(gcWait); durable(f) && knows(); time.Sleep(time.Millisecond) {
						if time.Now().After(deadline) {
							return errors.New("B took the fragment")
						}
					}
					return nil
				})
			} else { // B reads it when A is through
				toB.mu.Lock()
				toB.live = false
				toB.mu.Unlock()
			}
			before := r.sentToB(0)
			err = o.HandleGrant(t.Context(), r.a.grants[0])
			if quick != errors.Is(err, ErrNotReady) || !quick && err != nil {
				t.Fatal(err)
			}
			if got := r.sentToB(len(before)); !slices.Equal(got, want) {
				t.Fatalf("to B went %v", got)
			}
			if s, _ := o.Status(q.Operation); s.State != origin.Staged {
				t.Fatalf("the slot is %v", s.State)
			}
			r.net.refuse.set(nil)
			if !quick {
				_ = toB.start() // B may end the session before the last of it
			}
			r.net.settle()
			a.CloseSession(id) // as the end of the connection does
			before = r.sentToB(0)
			r.net.lose.set(func(f transport.Frame) bool { // so that B does not end this one too
				return durable(f) || f.Kind == transport.Data && f.Destination == r.nodes[roleB].launch.Node
			})
			r.net.open(roleA, roleB)
			got := r.sentToB(len(before))
			if i := slices.Index(got, want[1]); i < 1 || i+2 != len(got) || !slices.Equal(got[i-1:], want) {
				t.Fatalf("on the next session went %v", got)
			}
		})
	}
}

// sentToB names what went to B after the first from messages.
func (r *runWorld) sentToB(from int) (sent []string) {
	r.net.mu.Lock()
	defer r.net.mu.Unlock()
	for _, f := range r.net.sent {
		if f.Destination != r.nodes[roleB].launch.Node {
			continue
		}
		if c, err := record.DecodeControl(f.Body); err == nil {
			sent = append(sent, fmt.Sprintf("%T", c.Payload))
		} else if ref, err := record.NormalReference(f.Body); err == nil {
			sent = append(sent, fmt.Sprint(ref.Kind))
		}
	}
	return sent[from:]
}

// A phase frame that comes to the Machine beside the service is refused, also while the
// service has the stream, and nothing of it is written (L1). The Machine is poisoned then,
// as for any append outside its call.
func TestAPhaseFrameBesideTheServiceIsRefused(t *testing.T) {
	r := newRunWorld(t, 56)
	r.ready()
	cl := r.closure()
	before := cl.serial.Next()
	raw, ok := cl.frames.Frame(cl.machine.Last().Certificate)
	if !ok {
		raw, ok = cl.runs.Frame(cl.machine.Last().Certificate)
	}
	again, err := record.DecodeNormal(raw)
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	lock := &streamLock{s: cl.serial}
	if err := cl.serial.Sequence(t.Context(), func(context.Context) error {
		return cl.serial.Ledger().Install(lock.context(), record.NormalRef{}, nil)
	}); err == nil || !strings.Contains(err.Error(), "outside its Sequence call") {
		t.Fatalf("a call of the service without its lock, beside another call: %v", err)
	}
	lock.Lock()
	err = cl.machine.PlaceFrame(cl.serial.Stream().Volume, func(at uint64) ([]byte, record.NormalRef, error) {
		again.Sequence = at
		frame, err := record.EncodeNormal(again)
		if err != nil {
			return nil, record.NormalRef{}, err
		}
		ref, err := record.NormalReference(frame)
		return frame, ref, err
	})
	lock.Unlock()
	if !errors.Is(err, sequencer.ErrPoisoned) || !strings.Contains(err.Error(), "outside its Sequence call") || cl.serial.Next() != before {
		t.Fatalf("%v; the stream is at %d, was at %d", err, cl.serial.Next(), before)
	}
}

// Without RoleConfig.runs nothing of it is there. With it, what cannot work is refused at
// once, and a journal that keeps no reserve at the install.
func TestRunsAreOffInTheRoles(t *testing.T) {
	w, n, _ := carried(t, 56, true)
	for i, node := range w.nodes {
		if node.r.order.end.Load() != nil || node.r.roles.partners.kept != nil || n.carriers[i].orderEnd() != nil {
			t.Fatalf("node %d has a part of the one order", i)
		}
	}
	cl, err := w.nodes[roleA].r.roles.closureFor(w.nodes[roleA].r.hash)
	if err != nil {
		t.Fatal(err)
	}
	if cl.runs != nil || !errors.Is(cl.machine.PartnerSays(origintxn.OrderKnown{}), fsapi.Permission) {
		t.Fatal("A has runs")
	}
	d := &testDomain{}
	for name, c := range map[string]*runsConfig{"no clock": {}, "a domain without its word": {now: time.Now, domains: []runDomain{{Barrier: d, Held: d.heldFor}}},
		"a domain without a barrier": {now: time.Now, domains: []runDomain{{RunDomain: RunDomain{Clean: d.clean}, Held: d.heldFor}}},
		"a domain without a proof":   {now: time.Now, domains: []runDomain{{RunDomain: RunDomain{Clean: d.clean}, Barrier: d}}}} {
		if err := c.check(n.carriers[0]); !errors.Is(err, fsapi.Invalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	on := &runsConfig{now: time.Now}
	if err := on.check(noCarrier{}); !errors.Is(err, fsapi.Invalid) {
		t.Errorf("a carrier without the order: %v", err)
	}
	bare, _ := newCarrierWorldWith(t, 57, true, func(_ int, c *RoleConfig) { c.runs, c.room = on, roomFor(c) })
	a := bare.nodes[roleA].r
	if err := a.Install(bare.authority); !errors.Is(err, segment.ErrLimit) || a.Ready() == nil {
		t.Errorf("a journal that does not roll: %v", err)
	}
	gated, _ := newCarrierWorldWith(t, 58, true, func(_ int, c *RoleConfig) {
		disk, err := vfs.NewSimulator(vfs.Config{})
		if err != nil {
			t.Fatal(err)
		}
		c.runs, c.room, c.Journals = on, roomFor(c), NewSharedJournals(disk, segment.OriginLimits{})
	})
	a = gated.nodes[roleA].r
	a.attachSnapshotGate(nil, nil)
	if err := a.Install(gated.authority); !errors.Is(err, fsapi.Unsupported) || !strings.Contains(err.Error(), "snapshot barrier") || a.order.end.Load() != nil {
		t.Errorf("runs beside the snapshot barrier: %v", err)
	}
}
