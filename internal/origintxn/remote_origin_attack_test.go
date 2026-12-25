package origintxn

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// overWire sends p from O to A as bytes and returns what A reads, with the
// origin that the header names.
func (r *rig) overWire(o record.Launch, p any) (record.Launch, any) {
	r.t.Helper()
	hash, err := record.NormalAuthorityHash(r.a)
	if err != nil {
		r.t.Fatal(err)
	}
	h := record.ControlHeader{Authority: hash, Closure: r.a.Closure, Sender: o, Receiver: r.la, Session: id(0x99)}
	b, err := record.EncodeControl(record.NormalControl{Header: h, Payload: p})
	if err != nil {
		r.t.Fatal(err)
	}
	c, err := record.DecodeControl(b)
	if err != nil {
		r.t.Fatal(err)
	}
	return c.Header.Sender, c.Payload
}

// Kinds 40 and 43 carry all that the engine asks for with another node as the
// origin of everything: session, affinity, a version 2 request, floor and
// tombstone. Every grant names O and one of the operations that O sent.
func TestAttackAsksAreEnoughForARemoteOrigin(t *testing.T) {
	r := newRig(t, BugNone)
	creds := record.Credentials{UID: 1000, GID: 1000}
	var sent []record.UUID
	own := func(n int) (out []record.UUID) {
		for range n {
			op := r.op()
			r.org[r.lw].Own(op)
			out = append(out, op)
		}
		sent = append(sent, out...)
		return out
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	o, p := r.overWire(r.lw, record.TransactionSession{Ask: id(0x91), Op: record.TransactionRegister, Operations: own(1 + len(r.v)), Session: r.session, Credentials: creds})
	register := p.(record.TransactionSession)
	must(r.seq.Together(func() error {
		return errors.Join(r.seq.OpenSession(o, register.Operations[0], register.Session, register.Credentials), r.seq.PublishAffinity(o, register.Operations[1:]))
	}))
	r.run()

	req, rid := r.request(1, "b")
	parent := record.ObjectID{Home: r.v[1], Allocation: id(0x73)}
	req.Original.Version, req.Original.DestinationParentObject = 2, &parent
	o, p = r.overWire(r.lw, record.TransactionExecute{Ask: id(0x92), Operation: own(1)[0], Original: req.Original, Credentials: creds})
	execute := p.(record.TransactionExecute)
	r.seq.Execute(Request{Origin: o, Operation: execute.Operation, Original: execute.Original, Credentials: execute.Credentials})
	r.run()
	if got := r.reply(rid); got == nil || got.State != Committed || got.Origin != r.lw {
		t.Fatalf("%+v", got)
	}

	o, p = r.overWire(r.lw, record.TransactionSession{Ask: id(0x93), Op: record.TransactionRetire, Operations: own(2), Session: r.session, Through: 1, Close: true, Credentials: creds})
	retire := p.(record.TransactionSession)
	must(r.seq.Together(func() error {
		return errors.Join(r.seq.RetireSession(o, retire.Operations[0], retire.Session, retire.Through), r.seq.CloseSession(o, retire.Operations[1], retire.Session))
	}))
	r.run()
	r.clean()
	if s := r.seq.Session(r.session); !s.Closed || s.Floor != 1 {
		t.Fatalf("%+v", s)
	}
	must(r.seq.Verify())
	used := map[record.UUID]bool{}
	for _, ref := range r.seq.Issued() {
		g, err := decodeGrant(r.seq.frames[ref])
		must(err)
		if g.header.OriginLaunch != r.lw || !slices.Contains(sent, g.rec.Operation) {
			t.Fatalf("kind %d has origin %x and operation %x", ref.Kind, g.header.OriginLaunch.Node[:2], g.rec.Operation[:2])
		}
		used[g.rec.Operation] = true
	}
	if len(used) != len(sent) {
		t.Fatalf("%d of %d operations were used", len(used), len(sent))
	}
}

var remote = []scenario{{name: "commit", last: 3}, {name: "cancel", last: 2, cancel: true}, {name: "reject", last: 2, code: fsapi.MissingObject}}

// O dies in every state while A lives. A cannot finish O's transaction, and
// nothing passes it: a repeat through any node and a request of A itself wait,
// until a new authority of the same A takes the transaction over. No answer
// that was given changes, and a durable decision stands, also if O's disk is
// gone with it.
//
// Each case is cut into parts, for one alone takes minutes under -race. A part has every
// parts-th state, so together they have each state once, and each part has some with a
// request open.
func TestAttackTheOriginDiesAndASurvives(t *testing.T) {
	for _, c := range remote {
		for _, disk := range []bool{true, false} {
			name := c.name
			if !disk {
				name += "/disk-lost"
			}
			for part := range attackParts {
				t.Run(fmt.Sprintf("%s/%d", name, part), func(t *testing.T) {
					t.Parallel()
					originDies(t, c, disk, part)
				})
			}
		}
	}
}

const attackParts = 6

func originDies(t *testing.T, c scenario, disk bool, part int) {
	probe := c.begin(t)
	waited := 0
	for i, at := range probe.states(probe.known) {
		if i%attackParts != part {
			continue
		}
		w := c.begin(t)
		w.advance(at)
		if w.then != nil {
			continue // no request yet
		}
		old := w.lw
		w.gone[old.Node] = !disk
		w.crash(old)
		w.settle()
		open := 0
		for n := uint64(1); n <= c.last; n++ {
			if p, _ := w.seq.Progress(record.RequestID{Session: w.session, Number: n}); p.Reply.Outcome == nil {
				open++
			}
		}
		if open > 0 {
			waited++
			for n := uint64(1); n <= c.last; n++ {
				w.submit(w.lc, n)
			}
			mine := w.submit(w.la, c.last+1)
			w.settle()
			if p, _ := w.seq.Progress(mine); p.Reply.Outcome != nil {
				t.Fatalf("message %d: a request passed the open transaction of a dead origin", at)
			}
		}
		var after []func()
		if disk {
			for n := uint64(1); n <= c.last; n++ {
				after = append(after, w.expect(t, n, c.code))
			}
		}
		if err := w.recover(w.la, w.lb); err != nil {
			t.Fatalf("message %d: %v", at, err)
		}
		w.settle()
		for _, f := range after {
			f()
		}
		w.finish(t)
	}
	if waited == 0 {
		t.Fatal("O never died with a request open")
	}
}

// An origin that declines its own operation ends A for the whole closure: the
// engine latches an error. With O on another node a mistake there is enough, so
// the service that accepts remote origins has to decide what it does instead.
func TestAttackADecliningOriginStopsTheClosure(t *testing.T) {
	r := newRig(t, BugNone)
	r.setup(r.la)
	req, rid := r.request(1, "b")
	req.Origin = r.lw // which does not own req.Operation
	r.seq.Execute(req)
	r.run()
	if r.seq.Err() == nil {
		t.Fatal("A goes on after an origin that only declines: the finding is cured, change this test")
	}
	other := r.execute(r.la, 2, "c")
	r.run()
	if late := r.reply(other); r.reply(rid) != nil || late == nil || late.State != Unknown || late.Outcome != nil || len(r.planner.published) != 0 {
		t.Fatal("something was answered or published")
	}
}
