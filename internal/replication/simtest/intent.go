package simtest

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/transport"
)

// Intent is one client operation on a name directly under the root, in the
// oracle's vocabulary: write, append, truncate, chmod, create, rename or
// unlink. It is the original input, never resolved redo.
type Intent struct {
	Kind    string
	Name    string
	NewName string
	Data    []byte
	Offset  int64
	Size    int64
	Mode    uint16
}

// Submit invokes one client call at origin n: the external history records
// the invocation, and REQUEST carries the claim to A.
func (w *World) Submit(n Node, attempt string, in Intent) *Call {
	w.T.Helper()
	return w.submit(n, attempt, w.uuid("op/"+attempt), in)
}

func (w *World) submit(n Node, attempt string, id record.UUID, in Intent) *Call {
	call := w.History.invoke(attempt, id, n, in)
	c := w.claimFor(n, attempt, id, in)
	w.O[n].claims[id] = c
	w.Bus.enqueue(&Message{From: n, To: NodeA, Label: "request", Unchecked: true, Frame: transport.Frame{Class: transport.Live}, deliver: func() error { return w.A.submit(c) }})
	return call
}

// claimFor resolves the planning command on A's committed view (the
// frontend's path resolution; A re-resolves names and permissions when it
// plans) and builds the internal request document without an intent.
func (w *World) claimFor(n Node, attempt string, id record.UUID, in Intent) *claim {
	c := &claim{id: id, origin: n, intent: in, cred: Owner.Clone()}
	root := w.Root()
	switch in.Kind {
	case "write", "append":
		flags := fsapi.OpenFlags{Access: fsapi.WriteOnly, Append: in.Kind == "append"}
		c.command = fsapi.Command{Operation: fsapi.Write, Handle: w.A.open(w.A.lookup(in.Name), flags), Offset: in.Offset, Data: bytes.Clone(in.Data)}
	case "truncate":
		c.command = fsapi.Command{Operation: fsapi.Truncate, Object: w.A.lookup(in.Name), Size: in.Size}
	case "chmod":
		mode := in.Mode
		c.command = fsapi.Command{Operation: fsapi.Setattr, Object: w.A.lookup(in.Name), Attributes: fsapi.Attributes{Mode: &mode}}
	case "create":
		c.allocation = w.Allocation(attempt)
		c.command = fsapi.Command{Operation: fsapi.Create, Parent: root, Name: in.Name, Mode: in.Mode, Flags: fsapi.OpenFlags{Access: fsapi.WriteOnly, Create: true, Exclusive: true}}
	case "rename":
		c.command = fsapi.Command{Operation: fsapi.RenameOp, Parent: root, Name: in.Name, Destination: root, NewName: in.NewName, DestinationMount: w.volume}
	case "unlink":
		c.command = fsapi.Command{Operation: fsapi.Unlink, Parent: root, Name: in.Name}
	default:
		w.fatal("simtest: unsupported intent %q", in.Kind)
	}
	c.command.Mount = w.volume
	if c.command.Handle != 0 {
		c.command.Generation = w.A.Store.Generation()
	}
	c.wire = record.Request{Operation: id, Origin: w.Stream(n), Credentials: record.Credentials{UID: Owner.UID, GID: Owner.GID, Groups: Owner.Groups},
		Document: record.RequestDocument{Class: 2, Internal: &record.InternalRequest{Version: 1, NamespaceVolume: w.volume, View: w.uuid("policy"),
			ID: record.RequestID{Session: fsapi.SessionID{Principal: fsapi.Principal{Realm: w.uuid("realm"), Subject: "u"}, Anchor: w.volume, Nonce: w.uuid("nonce/" + attempt)}, Number: 1}}}}
	return c
}

// matches is the G-09 glue check: the granted intent must carry the
// client's own kind and visible arguments. Only an append's offset is A's
// choice; resolved objects come from A's committed cut.
func (c *claim) matches(g record.NormalGrant) error {
	in, args := c.intent, g.Mutation.Intent.Arguments
	ok := false
	switch a := args.(type) {
	case record.Write:
		ok = (in.Kind == "write" && int64(a.Offset) == in.Offset || in.Kind == "append") && bytes.Equal(a.Data, in.Data)
	case record.Truncate:
		ok = in.Kind == "truncate" && int64(a.Size) == in.Size
	case record.Setattr:
		ok = in.Kind == "chmod" && a.Mode != nil && *a.Mode == in.Mode && a.Mask == 1
	case record.Create:
		ok = in.Kind == "create" && a.Name == in.Name && a.Object == c.allocation && a.RequestedMode == in.Mode
	case record.Rename:
		ok = in.Kind == "rename" && a.SourceName == in.Name && a.DestinationName == in.NewName
	case record.Unlink:
		ok = in.Kind == "unlink" && a.Name == in.Name
	}
	if !ok {
		return fmt.Errorf("simtest: granted intent %T does not carry the client's %s", args, in.Kind)
	}
	return nil
}

// request is O's immutable claim bound to the granted intent: exactly the
// grant's request part with A's selected metadata removed.
func (c *claim) request(g record.NormalGrant) record.Request {
	r := c.wire
	internal := *r.Document.Internal
	internal.Intent = g.Document.Internal.Intent
	internal.Intent.SelectedMetadata = nil
	r.Document = record.RequestDocument{Class: 2, Internal: &internal}
	return r
}

// target is the object a committed reply names: the allocation of a create,
// otherwise the object A resolved for the source name.
func target(g record.NormalGrant) (fsapi.ObjectID, int64) {
	switch a := g.Mutation.Intent.Arguments.(type) {
	case record.Write:
		return a.Object, int64(a.Offset)
	case record.Truncate:
		return a.Object, 0
	case record.Setattr:
		return a.Object, 0
	case record.Create:
		return a.Object, 0
	case record.Rename:
		return a.Source, 0
	case record.Unlink:
		return a.Removed, 0
	}
	return fsapi.ObjectID{}, 0
}

// R02/R03 glue (SN03). These model client and reconnect behaviour that has
// no runtime yet; each says what it stands in for.

// LoseReply loses the client reply of c, as a dropped reply on the client
// connection: the external history records no return for the call, even if
// its origin replies (or already replied). A same-ID Retry then gets its own
// terminal reply.
func (w *World) LoseReply(c *Call) {
	c.lost = true
	tc := &w.History.Trace.Calls[c.index]
	tc.Reply, tc.Returned = nil, 0
}

// PublicationLog is A's record of the exact PUBLISHED controls it sent.
// Glue: PUBLISHED may be "replayed after a reconnect" (Replication
// protocol), but the sequencer keeps no announcement once a slot is
// released (Machine.Resend has no slot left), so the log stands in for the
// replay source a reconnecting session would use.
type PublicationLog struct {
	sent     []*Message
	replayed map[*Message]bool
}

// LogPublications installs the log as the first fault: it records every
// original PUBLISHED and always lets the later faults decide its fate.
func (w *World) LogPublications() *PublicationLog {
	l := &PublicationLog{replayed: map[*Message]bool{}}
	tap := func(m *Message) Action {
		if m.Label == "published" && !m.Copy && !l.replayed[m] {
			c := *m
			l.sent = append(l.sent, &c)
		}
		return Deliver
	}
	w.Bus.faults = append([]Fault{tap}, w.Bus.faults...)
	return l
}

// ReplayPublished re-sends every logged PUBLISHED addressed to n, byte for
// byte, as after n reconnects its session with A. The receiver's authorizer
// and the origin's own checks decide; a replay to a restarted lifetime is
// refused like any stale frame. It returns the number replayed.
func (w *World) ReplayPublished(l *PublicationLog, n Node) int {
	count := 0
	for _, m := range l.sent {
		if m.To != n {
			continue
		}
		c := *m
		l.replayed[&c] = true
		w.Bus.enqueue(&c)
		count++
	}
	return count
}

// OriginRestart is the outcome of one 7r3 restart of an origin node run by
// the R19 machine (recovery.Machine).
type OriginRestart struct {
	Old      record.Launch
	Status   recovery.Status
	Machine  *recovery.Machine
	Verdicts map[record.NormalRef]recovery.Verdict
}

// RecoverOrigin runs the real R19 restart machine for the current
// (restarted) lifetime of origin n, whose previous lifetime is old, against
// A's continuous ledger. Its ports are glue: revocation is confirmed by
// every live machine's current launch, facts 2 and 3 hold (no local cache
// or client domain survives the crash), discovery returns the installed
// authority from a continuous A, the disk is n's real origin stream, A
// reconciles with recovery.Reconcile over the ledger restartLedger builds,
// appends and syncs the seal in its own stream and installs the successor in
// its authorizer (recovery.Install). Torn tails are not modelled (the sim
// disk crashes under Lose only), so Release fails.
func (w *World) RecoverOrigin(n Node, old record.Launch) OriginRestart {
	w.T.Helper()
	p := &originRestart{w: w, n: n, out: OriginRestart{Old: old, Verdicts: map[record.NormalRef]recovery.Verdict{}}}
	p.pointer = &recovery.Pointer{Authority: w.hash, Sequencer: w.Authority.Sequencer.Node, Partner: w.Authority.OwnerPartner.Node}
	successor := w.Launch(n)
	m, err := recovery.New(recovery.Config{Cluster: w.Authority.Cluster, Closure: w.Authority.Closure, Previous: old, Successor: successor,
		Attempt: w.uuid(fmt.Sprintf("restart/%s/%s", w.machines[n].name, successor.Incarnation)), Streams: []record.OriginStream{w.Stream(n)},
		Admitted: w.Authority.Admitted, Hints: recovery.Hints{Pointer: p.pointer}, Observed: func() record.Time { return record.Time{Seconds: 1_700_000_000} },
		Excluder: p, Discovery: p, Disk: p, Sequencer: p, Frontend: p, Store: p})
	if err != nil {
		w.fatal("restart machine %s: %v", n, err)
	}
	p.out.Machine = m
	if p.out.Status, err = m.Run(w.Ctx); err != nil {
		w.fatal("restart %s: %v", n, err)
	}
	return p.out
}

// originRestart implements every port of the R19 machine for one restart.
type originRestart struct {
	w       *World
	n       Node
	pointer *recovery.Pointer
	seals   []record.LifetimeSeal
	out     OriginRestart
}

func (p *originRestart) Revoke(_ context.Context, nodes []record.UUID) ([]record.Launch, error) {
	var out []record.Launch
	for _, id := range nodes {
		for _, m := range p.w.machines {
			if m.id == id && !m.down {
				out = append(out, m.launch())
			}
		}
	}
	return out, nil
}

func (p *originRestart) Local(context.Context) (recovery.LocalFacts, bool, error) {
	boot := p.w.uuid("boot/" + p.w.Launch(p.n).Incarnation.String())
	return recovery.LocalFacts{Boot: boot, LocalCache: segment.CacheBootChanged, Clients: segment.ClientsNone}, true, nil
}

func (p *originRestart) Discover(context.Context) (recovery.Discovered, error) {
	return recovery.Discovered{Authority: p.w.Authority, Pointer: p.pointer, Reachable: true, Continuous: true}, nil
}

func (p *originRestart) Scan(ctx context.Context, s record.OriginStream) (recovery.Scan, error) {
	disk, err := p.w.machines[p.n].runtime.Disk("origin")
	if err != nil {
		return recovery.Scan{}, err
	}
	return recovery.ScanStream(ctx, disk, s, segment.OriginLimits{})
}

func (p *originRestart) Release(context.Context, record.OriginStream, record.TornTail) error {
	return errors.New("simtest: torn tails are not modelled (Lose only)")
}

func (p *originRestart) Append(ctx context.Context, _ record.OriginStream, frame []byte) (record.NormalRef, error) {
	return p.w.O[p.n].Source.OriginSource.Append(ctx, frame)
}

// Reconcile is A's side: check, seal durably in A's stream, install.
func (p *originRestart) Reconcile(_ context.Context, sub recovery.Submission) (recovery.Sealed, error) {
	w, s := p.w, p.w.A
	rec := recovery.Reconcile(s.restartLedger(sub.Old), sub)
	if rec.Hold != recovery.Running {
		return recovery.Sealed{Hold: rec.Hold, Reason: rec.Reason}, nil
	}
	raw, ref, err := recovery.SealFrame(rec.Seal, s.stream, s.Ledger.Next(), w.Authority.Sequencer, record.Time{Seconds: 1_700_000_000})
	if err != nil {
		return recovery.Sealed{}, err
	}
	if err := s.Ledger.Install(w.Ctx, ref, raw); err != nil {
		return recovery.Sealed{}, err
	}
	if err := s.Frames.Retain(ref, raw); err != nil {
		return recovery.Sealed{}, err
	}
	durable := s.Ledger.Durable() == s.Ledger.Installed()
	p.seals = append(p.seals, rec.Seal)
	if err := recovery.Install(w.machines[NodeA].auth, p.seals, sub.Attestation, durable); err != nil {
		return recovery.Sealed{}, err
	}
	for g, v := range rec.Verdicts {
		p.out.Verdicts[g] = v
	}
	return recovery.Sealed{Seal: raw, Durable: durable, Resend: rec.Resend}, nil
}

func (p *originRestart) Register(context.Context, record.Launch) error { return nil }

func (p *originRestart) Intent(context.Context, record.UUID, recovery.Phase) error { return nil }

// restartLedger is A's continuous-ledger view of one old launch of an
// origin node, read from A's installed frames: the grants A issued to it
// (and to earlier launches of the node), the choice A accepted, A's own
// selection, result protection and publication, and every acceptance A
// created for the node's grants with its durable-prefix assertion. Tested
// paths: a staged grant (R02 a2) and a published one
// (TestR02RestartAfterPublishedSlot); Earlier launches and the acceptance
// assertions (torn-tail evidence) are glue for later cells, not yet tested.
func (s *Sequencer) restartLedger(old record.Launch) recovery.Ledger {
	f := s.ledgerFacts(old.Node)
	l := recovery.Ledger{Authority: s.w.Authority, Old: old, Continuous: true}
	l.RetainedFrames = make(map[record.NormalRef][]byte)
	mine := map[record.NormalRef]bool{}
	for _, ref := range f.order {
		g := f.grants[ref]
		l.IssuedThrough = max(l.IssuedThrough, g.Slot.Serial)
		if g.OriginLaunch != old {
			l.Earlier = append(l.Earlier, ref)
			continue
		}
		mine[ref] = true
		l.Grants = append(l.Grants, s.ledgerGrant(f, ref, g))
	}
	for _, a := range f.accs {
		if _, ok := f.grants[a.m.Grant]; ok {
			l.Assertions = append(l.Assertions, segment.AcceptanceAssertion(a.m))
		}
		if mine[a.m.Grant] {
			l.Retained = append(l.Retained, a.ref)
			l.RetainedFrames[a.ref] = a.raw
		}
	}
	return l
}

// ledgerFacts is A's installed frames about one node: its grants in ledger
// order, A's acceptances and A's selections.
type ledgerFacts struct {
	accs     []ledgerAcceptance
	selected map[record.NormalRef]bool
	grants   map[record.NormalRef]record.NormalGrant
	order    []record.NormalRef
}

// ledgerAcceptance is one acceptance A created, with its reference.
type ledgerAcceptance struct {
	ref record.NormalRef
	m   record.MemoryAcceptance
	raw []byte
}

func (s *Sequencer) ledgerFacts(node record.UUID) ledgerFacts {
	f := ledgerFacts{selected: map[record.NormalRef]bool{}, grants: map[record.NormalRef]record.NormalGrant{}}
	for i, raw := range s.Ledger.Frames() {
		r, err := record.DecodeNormal(raw)
		if err != nil {
			s.w.fatal("ledger frame: %v", err)
		}
		ref := s.Ledger.refs[i]
		switch p := r.Payload.(type) {
		case record.MemoryAcceptance:
			f.accs = append(f.accs, ledgerAcceptance{ref, p, raw})
		case record.SlotSelection:
			f.selected[p.Grant] = true
		case record.NormalGrant:
			if p.OriginLaunch.Node == node {
				f.grants[ref] = p
				f.order = append(f.order, ref)
			}
		}
	}
	return f
}

// ledgerGrant is A's knowledge of one grant: the COMMIT acceptance names
// the choice A received, the RESULT acceptance protects the result.
func (s *Sequencer) ledgerGrant(f ledgerFacts, ref record.NormalRef, g record.NormalGrant) recovery.LedgerGrant {
	lg := recovery.LedgerGrant{Ref: ref, Origin: g.Origin, Selected: fact(f.selected[ref]), ResultProtected: recovery.No,
		Published: fact(s.publishedTimes(s.grants[ref]) > 0)}
	for _, a := range f.accs {
		switch {
		case a.m.Grant != ref:
		case a.m.Phase == 2:
			choice := a.m.Target
			lg.Choice = &choice
		case a.m.Phase == 3:
			lg.ResultProtected = recovery.Yes
		}
	}
	return lg
}

func fact(b bool) recovery.Fact {
	if b {
		return recovery.Yes
	}
	return recovery.No
}

// grantsFor counts the grants A issued for one request identity.
func (s *Sequencer) grantsFor(op record.UUID) int {
	n := 0
	for _, id := range s.grants {
		if id == op {
			n++
		}
	}
	return n
}

// publishedTimes counts A's announcements of the slots of one operation.
func (s *Sequencer) publishedTimes(op record.UUID) int {
	n := 0
	for _, p := range s.Published {
		if p.Operation == op {
			n++
		}
	}
	return n
}
