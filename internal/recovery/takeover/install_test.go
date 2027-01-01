package takeover

// I1 to I4 over two nodes on paper and an etcd in memory (task ad5, T12). internal/normalnode has what a real node does.

import (
	"context"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
)

// installs is what a node does with an ask of I2 or I3.
func (p *paper) installs(d *desk, q record.ReportAsk) ([]byte, error) {
	c, err := record.DecodeReportInstall(q.Bytes)
	if err != nil {
		return nil, err
	}
	now, err := p.surveyed(q.Attempt, p.atS5)
	if err != nil {
		return nil, err
	}
	own := p.recovery(d, record.ReportChoice{Successor: record.NormalAuthority{Volumes: []record.NormalVolume{{Epoch: c.Manifest.Promise.Epoch}}}})
	if now != c.Survey || own == nil || !slices.Contains(c.Manifest.Recoveries, *own) {
		return record.EncodeReportInstalled(record.ReportInstalled{Ends: "manifest-invalid:" + p.self.Node.String()})
	}
	says := record.ReportInstalled{At: p.manifestOf(d, q.Attempt)}
	if s := streamOf(p.self); says.At == nil && c.Writes && q.What == record.ReportManifest {
		for _, ref := range c.Manifest.Recoveries { // or a lost disk of the other node leaves a manifest that names what nobody has
			if !p.has(d, ref) {
				d.t.Errorf("node %s writes a manifest that names the recovery of node %s, which it does not have", p.self.Node, ref.Stream.Origin)
			}
		}
		p.frames[s] = append(slices.Clone(p.frames[s]), d.encode(p.self, uint64(len(p.frames[s]))+1, c.Manifest))
		p.writes++
		says.At = p.manifestOf(d, q.Attempt)
	}
	if says.At == nil {
		return record.EncodeReportInstalled(record.ReportInstalled{Ends: "no-manifest:" + p.self.Node.String()})
	}
	if q.What == record.ReportStored {
		if _, ok := p.stores[c.Manifest.Successor]; !ok && !c.Writes {
			return record.EncodeReportInstalled(record.ReportInstalled{Ends: "no-successor:" + p.self.Node.String()})
		} else if !ok {
			if p.stores == nil {
				p.stores = map[record.Hash]record.NormalAuthority{}
			}
			p.stores[c.Manifest.Successor] = d.chose[len(d.chose)-1].Successor
			p.writes++
		}
		says.Stored = c.Manifest.Successor
	}
	if d.install != nil {
		d.install(p, q.What, &says)
	}
	return record.EncodeReportInstalled(says)
}

// manifestOf finds what this launch wrote for the attempt.
func (p *paper) manifestOf(d *desk, attempt record.UUID) *record.NormalRef {
	for _, raw := range p.frames[streamOf(p.self)] {
		f, err := record.DecodeNormal(raw)
		if err != nil {
			d.t.Fatal(err)
		}
		if m, ok := f.Payload.(record.TransitionManifest); ok && m.Transition == attempt {
			return new(d.ref(raw))
		}
	}
	return nil
}

// activated is the attempt whose authority etcd has as the active one, and that authority.
func (w *world) activated() (record.UUID, record.Hash) {
	w.t.Helper()
	o, err := w.connect(coord.Daemon).Observe(w.t.Context(), id(volume))
	if err != nil || o.Activation == nil || o.Grant == nil || o.Grant.Revision != o.Activation.Revision {
		w.t.Fatalf("%+v, %v", o, err)
	}
	raw, err := hex.DecodeString(o.Activation.Activation.Authority)
	if err != nil {
		w.t.Fatal(err)
	}
	return o.Activation.Activation.Attempt, record.Hash(raw)
}

// over: etcd has the authority of a, so no command against the old one is taken, and nobody is asked for one.
func (d *desk) over(where string, s *seat, a *Attempt) {
	d.t.Helper()
	sent := d.sent
	cmd := d.command()
	cmd.Supersedes = []record.UUID{a.ID()}
	_, err := s.Start(d.t.Context(), cmd)
	if got := names(err); !slices.Contains(got, BlockSucceeded) || d.sent != sent {
		d.t.Fatalf("%s: %v (%v), %d asks", where, got, err, d.sent-sent)
	}
	if by, _ := d.activated(); by != a.ID() {
		d.t.Fatalf("%s: etcd has attempt %v now", where, by)
	}
}

// Everything that I1 to I4 leave: one manifest with the same payload at both nodes, the authority beside the old one at both, and
// in etcd exactly that authority with the grant of B. The next takeover finds nothing against it.
func TestTheInstallUpToTheActivation(t *testing.T) {
	d := surveyed3(t)
	s := d.atC()
	calls := 0
	s.client.before = func(call string) {
		if call == "activate" {
			calls++
		}
	}
	a := s.start(d.command())
	if got := s.run(a); got != atI4 || calls != 1 {
		t.Fatal(got, a.detail, calls)
	}
	next := d.chose[0].Successor
	hash, err := record.NormalAuthorityHash(next)
	if err != nil {
		t.Fatal(err)
	}
	by, active := d.activated()
	if by != a.ID() || active != hash {
		t.Fatalf("etcd has authority %x of attempt %v", active, by)
	}
	o, err := s.client.Observe(t.Context(), id(volume))
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range []byte{nodeB, nodeC} {
		p := d.papers[id(node)]
		f, err := record.DecodeNormal(p.frames[streamOf(p.self)][p.manifestOf(d, a.ID()).Sequence-1])
		if err != nil {
			t.Fatal(err)
		}
		m := f.Payload.(record.TransitionManifest)
		digest, err := record.ManifestHash(m)
		if err != nil || hex.EncodeToString(digest[:]) != o.Activation.Activation.Manifest || m.Successor != hash || len(m.Reports) != 2 || len(m.Recoveries) != 2 || len(m.Fences) != 1 {
			t.Errorf("node %d has manifest %+v, %v", node, m, err)
		}
		if got := p.stores[hash]; len(p.stores) != 1 || got.Sequencer != launch(nodeB, lifeB) {
			t.Errorf("node %d stores %+v", node, p.stores)
		}
	}
	if g := o.Grant.Grant; g.Owner != id(nodeB) || g.Incarnation != id(lifeB) || g.History.Epoch != 2 || !slices.Equal(o.Activation.Activation.Lineage, []string{hex.EncodeToString(d.hash[:])}) {
		t.Errorf("etcd has %+v, %+v", g, o.Activation)
	}
	e := ReadEtcd(t.Context(), s.client, id(volume))
	if l := e.Blocks(next, hash, 1); len(l) != 0 || e.Live() != nil { // the next takeover can begin
		t.Errorf("against the successor stand %v and attempt %v", l, e.Live())
	}
	d.over("the same launch", s, a)
	d.nodes[id(nodeB)].err = errors.New("it does not answer")
	d.over("B is gone", s, a)
}

// Whatever the answer to the transaction is, it is made once, and what etcd has decides.
func TestTheAnswerOfTheActivation(t *testing.T) {
	type try = func(context.Context, coord.ActivateRequest) (coord.ActivatedClosure, error)
	for name, x := range map[string]struct {
		do    func(w *desk, n int, real try) (try, error)
		want  string
		calls int
	}{
		"lost, and it was made": {func(_ *desk, n int, real try) (try, error) { return real, coord.ErrUnavailable }, atI4, 1},
		"lost before it was made": {func(_ *desk, n int, real try) (try, error) {
			if n == 1 {
				return nil, coord.ErrUnavailable
			}
			return real, nil
		}, atI4, 2},
		"twice": {func(d *desk, n int, real try) (try, error) {
			return func(ctx context.Context, q coord.ActivateRequest) (coord.ActivatedClosure, error) {
				if _, err := real(ctx, q); err != nil {
					d.t.Error(err)
				}
				out, err := real(ctx, q)
				if !errors.Is(err, coord.ErrConflict) {
					d.t.Errorf("the second one: %v", err)
				}
				return out, err
			}, nil
		}, atI4, 1},
		"done, and etcd does not have it": {func(*desk, int, try) (try, error) { return nil, nil }, "NEEDS_OPERATOR(etcd-restored)", 1},
		"denied":                          {func(*desk, int, try) (try, error) { return nil, coord.ErrDenied }, "NEEDS_OPERATOR(ETCD_DENIED)", 1},
	} {
		t.Run(name, func(t *testing.T) {
			d := surveyed3(t)
			s := d.atC()
			calls := 0
			s.client.activate = func(ctx context.Context, q coord.ActivateRequest) (out coord.ActivatedClosure, err error) {
				calls++
				do, says := x.do(d, calls, s.client.MemoryClient.Activate)
				if do != nil {
					out, err = do(ctx, q)
				}
				return out, errors.Join(says, err)
			}
			a := s.start(d.command())
			if got := s.run(a); got != x.want || calls != x.calls {
				t.Fatal(got, a.detail, calls)
			}
			if by, _ := d.activated(); (by == a.ID()) != (x.want == atI4) {
				t.Errorf("etcd has attempt %v", by)
			}
		})
	}
}

// etcd does not answer at each of the calls from I1 on: the attempt waits and then comes to I4, with one activation.
func TestEtcdIsAwayAtEachCallOfTheInstall(t *testing.T) {
	for at := 1; ; at++ {
		d := surveyed3(t)
		s := d.atC()
		a := s.start(d.command())
		calls, away := 0, false
		s.client.before = func(string) {
			if a.last(codeM4, nil) == nil {
				return
			}
			calls++
			d.etcd.SetQuorum(calls != at)
			away = away || calls == at
		}
		got := s.run(a)
		if !away {
			if at < 15 {
				t.Fatalf("only %d calls", at)
			}
			return
		}
		if by, _ := d.activated(); got != atI4 || by != a.ID() {
			t.Fatalf("call %d: %s (%s)", at, got, a.detail)
		}
	}
}

// What changes between I3 and I4 ends the attempt, and etcd keeps the old authority or that of the other attempt.
func TestWhatStandsAgainstTheActivation(t *testing.T) {
	c := id(nodeC).String()
	for name, x := range map[string]struct {
		do     func(d *desk, s *seat, a *Attempt)
		want   string
		behind string // where I5 meets it, if it came behind the last look
	}{
		"an emergency": {func(_ *desk, s *seat, _ *Attempt) { s.emergency = errors.New("a fork") }, "NEEDS_OPERATOR(EMERGENCY)", "NEEDS_OPERATOR(EMERGENCY)"},
		"B started again": {func(d *desk, _ *seat, _ *Attempt) { d.again(nodeB, 91) }, "NEEDS_OPERATOR(other-launch:" + id(nodeB).String() + ")",
			"NEEDS_OPERATOR(" + launchOver + id(nodeB).String() + ")"},
		"a frame of A at C": {func(d *desk, _ *seat, _ *Attempt) {
			p := d.papers[id(nodeC)]
			s := streamOf(launch(nodeA, lifeA))
			p.frames[s] = d.journal(launch(nodeA, lifeA), 6)
		}, "NEEDS_OPERATOR(survey-changed:" + c + ")", atI4},
		"no recovery at C":             {func(d *desk, _ *seat, _ *Attempt) { d.papers[id(nodeC)].forgets(d) }, "WAITING(choice:" + c + ")", atI4},
		"no successor at C":            {func(d *desk, _ *seat, _ *Attempt) { clear(d.papers[id(nodeC)].stores) }, "NEEDS_OPERATOR(no-successor:" + c + ")", "NEEDS_OPERATOR(no-successor:" + c + ")"},
		"another launch of A is known": {func(d *desk, _ *seat, _ *Attempt) { d.b.knows = append(d.b.knows, launch(nodeA, 77)) }, "WAITING(discovery)", "WAITING(discovery)"},
		"a new policy":                 {func(d *desk, _ *seat, _ *Attempt) { d.raise() }, "NEEDS_OPERATOR(OTHER_REGISTRY_REVISION)", ""},
		"a later attempt": {func(d *desk, s *seat, a *Attempt) {
			q := a.reserveRequest()
			q.Attempt, q.Supersedes = id(77), []record.UUID{a.ID()}
			if _, err := s.client.MemoryClient.Reserve(d.t.Context(), q); err != nil {
				d.t.Fatal(err)
			}
		}, "SUPERSEDED(reserved-by " + id(77).String() + ")", ""},
	} {
		for _, when := range []string{"observe", "activate"} { // before the last look, and right before the transaction
			t.Run(name+" at "+when, func(t *testing.T) {
				d := surveyed3(t)
				s := d.atC()
				a := s.start(d.command())
				done := false
				s.client.before = func(call string) {
					if !done && call == when && a.began(codeI4) {
						done = true
						x.do(d, s, a)
					}
				}
				got := s.stops(a)
				by, _ := d.activated()
				if !done || when == "observe" && (got != x.want || by == a.ID()) {
					t.Fatal(done, got, a.detail, by)
				}
				// etcd knows only of what it has itself. The rest came behind the last look: then the commit was before it,
				// and nobody serves before I5 has met it.
				inEtcd := name == "a new policy" || name == "a later attempt"
				if when == "activate" && ((by == a.ID()) == inEtcd || inEtcd && got != x.want || !inEtcd && got != x.behind) {
					t.Fatal(got, a.detail, by)
				}
			})
		}
	}
}

// raise writes the policy with the next revision of the registry.
func (w *world) raise() {
	w.t.Helper()
	was, err := w.operator.GetPolicy(w.t.Context())
	if err != nil {
		w.t.Fatal(err)
	}
	if _, err := w.operator.PutPolicy(w.t.Context(), was.Revision, raised(was.Policy)); err != nil {
		w.t.Fatal(err)
	}
}

func raised(p coord.Policy) coord.Policy {
	p.Registry.Revision++
	return p
}

// etcd comes back from a copy, taken before the activation or before the attempt. An attempt whose log has I4 done stays over, and a
// restored etcd never lets the next command begin.
func TestAnOldCopyOfEtcdBehindTheActivation(t *testing.T) {
	d := surveyed3(t)
	s := d.atC()
	a := s.start(d.command())
	var old coord.MemoryRevision
	saved := false
	s.client.before = func(call string) {
		if call == "activate" && !saved {
			old, saved = d.etcd.SaveRevision(), true
		}
	}
	real := s.client.MemoryClient
	s.client.activate = func(ctx context.Context, q coord.ActivateRequest) (coord.ActivatedClosure, error) {
		out, err := real.Activate(ctx, q)
		return out, errors.Join(err, d.etcd.RestoreRevision(old))
	}
	if got := s.run(a); got != "NEEDS_OPERATOR(etcd-restored)" {
		t.Fatal(got, a.detail)
	}
	if by, _ := d.activated(); by == a.ID() {
		t.Fatal("the copy has it")
	}
}

// The controller lives, and its log fails right behind the commit. Meanwhile B is started again: nothing before I4 is asked for any
// more. The commit stands, and I5 says that the launch in it is over; no other launch of B gets the activation.
func TestTheCommitIsFoundAgain(t *testing.T) {
	d := surveyed3(t)
	disk := newDisk(t, 3, vfs.Tear, vfs.Random)
	s := d.sit(launch(nodeC, lifeC), disk)
	a := s.start(d.command())
	s.client.activate = func(ctx context.Context, q coord.ActivateRequest) (coord.ActivatedClosure, error) {
		out, err := s.client.MemoryClient.Activate(ctx, q)
		disk.Left, disk.Part = 0, 1
		return out, err
	}
	if _, err := a.Run(t.Context()); err == nil || !disk.Hit {
		t.Fatal(err)
	}
	disk.Left = -1
	d.again(nodeB, 91)
	if got := s.run(a); got != "NEEDS_OPERATOR("+launchOver+id(nodeB).String()+")" || d.nodes[id(nodeB)].facts.Activated != nil || a.last(codeI4, nil) == nil {
		t.Fatal(got, a.detail)
	}
	if by, _ := d.activated(); by != a.ID() {
		t.Fatal("etcd has", by)
	}
}

// The process ends right before or behind the commit. The next one knows from its log that this attempt is not as any other, and a
// command reads etcd: either there is a successor, or the new attempt comes to its own.
func TestTheControllerEndsAtTheCommit(t *testing.T) {
	for _, made := range []bool{false, true} {
		d := surveyed3(t)
		disk := newDisk(t, 3, vfs.Tear, vfs.Random)
		s := d.sit(launch(nodeC, lifeC), disk)
		a := s.start(d.command())
		ctx, leave := context.WithCancel(t.Context())
		s.client.activate = func(_ context.Context, q coord.ActivateRequest) (out coord.ActivatedClosure, err error) {
			if made {
				out, err = s.client.MemoryClient.Activate(t.Context(), q)
			}
			leave()
			return out, err
		}
		if _, err := a.Run(ctx); err == nil {
			t.Fatal("it went on")
		}
		_ = s.asks.Close()
		disk.Crash()
		d.again(nodeC, 90)
		next := d.sit(launch(nodeC, 90), disk)
		at, ok, err := next.Last(t.Context(), id(volume))
		if err != nil || !ok || at.Name() != "NEEDS_OPERATOR("+reasonMaybeActivated+")" || at.Step != "I4" || !strings.Contains(at.Needs(), BlockSucceeded) {
			t.Fatal(at, err)
		}
		if made {
			d.over("the next launch", next, a)
			continue
		}
		cmd := d.command()
		cmd.Supersedes = []record.UUID{a.ID()}
		b := next.start(cmd)
		if got := next.run(b); got != atI4 {
			t.Fatal(got, b.detail)
		}
		if n := len(d.papers[id(nodeB)].stores); n != 2 {
			t.Errorf("B stores %d authorities, that of each attempt", n)
		}
		_ = next.asks.Close()
		last := d.sit(launch(nodeC, 92), disk)
		if at, _, err := last.Last(t.Context(), id(volume)); err != nil || at.Name() != atI4 || !at.Over || at.Step != "V1" {
			t.Fatal(at, err)
		}
	}
}

// A transaction whose answer never came lands while a later attempt goes on: only one of the two is ever made.
func TestALateActivationAndALaterAttempt(t *testing.T) {
	for _, first := range []bool{true, false} { // before D2 of the later one, or behind it
		d := surveyed3(t)
		s := d.atC()
		var late coord.ActivateRequest
		ctx, leave := context.WithCancel(t.Context())
		s.client.activate = func(_ context.Context, q coord.ActivateRequest) (out coord.ActivatedClosure, err error) {
			late = q
			leave()
			return out, coord.ErrUnavailable
		}
		a := s.start(d.command())
		if _, err := a.Run(ctx); err == nil {
			t.Fatal("it went on")
		}
		s.client.activate = nil
		cmd := d.command()
		cmd.Supersedes = []record.UUID{a.ID()}
		b := s.start(cmd)
		lands, when := false, map[bool]string{true: "reserve", false: "activate"}[first]
		s.client.before = func(call string) {
			if call == when && !lands {
				lands = true
				if _, err := s.client.MemoryClient.Activate(t.Context(), late); (err == nil) != first {
					t.Errorf("the late one: %v", err)
				}
			}
		}
		got := s.run(b)
		by, _ := d.activated()
		if want := map[bool]*Attempt{true: a, false: b}[first]; !lands || by != want.ID() || (got == atI4) == first {
			t.Fatalf("%s: %s, and etcd has %v", when, got, by)
		}
	}
}

// A controller at B is refused while that at C is at work. Then C is started again while a transaction of its old launch is on
// its way: the attempt of the new launch comes to I4, and the old one changes nothing any more.
func TestTwoControllersAtTheActivation(t *testing.T) {
	d := surveyed3(t)
	b, old := d.atB(), d.atC()
	first := old.start(d.command())
	var second *Attempt
	old.client.before = func(call string) {
		if call != "activate" || second != nil {
			return
		}
		cmd := d.command()
		cmd.Supersedes, cmd.NodesGone = []record.UUID{first.ID()}, []record.UUID{id(nodeC)}
		if _, err := b.Start(t.Context(), cmd); !slices.Contains(names(err), BlockControllerUp) {
			t.Errorf("at B: %v", err)
		}
		d.again(nodeC, 90)
		next := d.sit(launch(nodeC, 90), newDisk(t, 4, vfs.Lose, vfs.Lose))
		second = next.start(cmd)
		if got := next.run(second); got != atI4 {
			t.Errorf("the second one: %s (%s)", got, second.detail)
		}
	}
	got := old.stops(first)
	if by, _ := d.activated(); second == nil || by != second.ID() || got == atI4 {
		t.Fatalf("%s, and etcd has %v", got, by)
	}
}

// What a node says to I2 and I3 that ends the attempt, by its name. etcd stays as it was.
func TestTheEndsOfTheInstall(t *testing.T) {
	b, c := id(nodeB).String(), id(nodeC).String()
	says := func(node byte, what uint8, edit func(*record.ReportInstalled)) func(*desk) {
		return func(d *desk) {
			d.install = func(at *paper, w uint8, x *record.ReportInstalled) {
				if at.self.Node == id(node) && w == what {
					edit(x)
				}
			}
		}
	}
	answers := func(what, state uint8) func(*desk) {
		return func(d *desk) {
			d.after = func(q ReportCall, a *record.ReportPart) error {
				if q.Ask.What == what && q.Ask.To.Node == id(nodeB) {
					*a = record.ReportPart{Ask: a.Ask, By: a.By, State: state}
				}
				return nil
			}
		}
	}
	for name, x := range map[string]struct {
		set  func(*desk)
		want string
	}{
		"another manifest at B":  {says(nodeB, record.ReportManifest, func(x *record.ReportInstalled) { *x = record.ReportInstalled{Ends: "manifest-differs:" + b} }), "NEEDS_OPERATOR(manifest-differs:" + b + ")"},
		"another authority at C": {says(nodeC, record.ReportStored, func(x *record.ReportInstalled) { x.Stored[0]++ }), "NEEDS_OPERATOR(install-invalid:" + c + ")"},
		"no room at C":           {says(nodeC, record.ReportStored, func(x *record.ReportInstalled) { *x = record.ReportInstalled{Ends: "successor-room:" + c} }), "NEEDS_OPERATOR(successor-room:" + c + ")"},
		"a contradiction at C": {says(nodeC, record.ReportStored, func(x *record.ReportInstalled) {
			*x = record.ReportInstalled{Ends: "successor-file:" + c, Damaged: true}
		}), "QUARANTINED(successor-file:" + c + ")"},
		"another frame at I3":    {says(nodeB, record.ReportStored, func(x *record.ReportInstalled) { x.At.Sequence++ }), "NEEDS_OPERATOR(manifest-differs:" + b + ")"},
		"another launch's frame": {says(nodeB, record.ReportManifest, func(x *record.ReportInstalled) { x.At.Creator = launch(nodeB, 91) }), "NEEDS_OPERATOR(install-invalid:" + b + ")"},
		"B cannot write it":      {answers(record.ReportManifest, record.ReportNotSaid), "WAITING(install:" + b + ")"},
		"B refuses":              {answers(record.ReportStored, record.ReportRefused), "NEEDS_OPERATOR(refused-by:" + b + ")"},
	} {
		t.Run(name, func(t *testing.T) {
			d := surveyed3(t)
			x.set(d)
			s := d.atC()
			a := s.start(d.command())
			if got := s.stops(a); got != x.want {
				t.Fatal(got, a.detail)
			}
			if by, _ := d.activated(); by == a.ID() {
				t.Fatal("it is active")
			}
		})
	}
}

// The successor of this attempt takes the last room of a node. That stands against the next attempt and not against I4.
func TestTheLastRoomIsOfThisAttempt(t *testing.T) {
	d := surveyed3(t)
	d.install = func(at *paper, what uint8, _ *record.ReportInstalled) {
		if what == record.ReportStored {
			d.nodes[at.self.Node].facts.Room = false
		}
	}
	s := d.atC()
	a := s.start(d.command())
	if got := s.run(a); got != atI4 {
		t.Fatal(got, a.detail)
	}
}

// The authority is made again from the log. If that gives another one than both nodes agreed on at L2, no manifest is written.
func TestI1HoldsTheAuthorityAgainstL2(t *testing.T) {
	d := surveyed3(t)
	s := d.atC()
	a := s.start(d.command())
	if got := s.run(a); got != atI4 {
		t.Fatal(got)
	}
	r := transition.Request{Attempt: a.ID(), Header: transition.AttemptHeader{Trigger: transition.TriggerSequencer, Predecessors: []record.Hash{d.hash}}}
	_, active := d.activated()
	if hash, err := a.rebuilt(t.Context(), r); err != nil || hash != active {
		t.Fatal(hash, err)
	}
	a.reserved.Attempt.Reserved[0].History.Configuration = id(66)
	if _, err := a.rebuilt(t.Context(), r); EndName(err) != "NEEDS_OPERATOR(successor-authority)" {
		t.Fatal(err)
	}
}

// etcd has the attempt with something else than it wrote: that is no commit of it, and nobody goes on.
func TestTheActivationIsAnotherOne(t *testing.T) {
	for name, bend := range map[string]func(*coord.Observation){
		"another manifest":              func(o *coord.Observation) { o.Activation.Activation.Manifest = strings.Repeat("0", 64) },
		"another authority":             func(o *coord.Observation) { o.Activation.Activation.Authority = strings.Repeat("0", 64) },
		"another lineage":               func(o *coord.Observation) { o.Activation.Activation.Lineage = []string{strings.Repeat("0", 64)} },
		"the grant of another launch":   func(o *coord.Observation) { o.Grant.Grant.Incarnation = id(91) },
		"the grant of another epoch":    func(o *coord.Observation) { o.Grant.Grant.History.Epoch++ },
		"the grant is of another write": func(o *coord.Observation) { o.Grant.Revision++ },
		"no grant":                      func(o *coord.Observation) { o.Grant = nil },
	} {
		t.Run(name, func(t *testing.T) {
			d := surveyed3(t)
			s := d.atC()
			a := s.start(d.command())
			s.client.bend = func(o *coord.Observation, _ *coord.ReservationRecord) {
				if o.Activation != nil && o.Activation.Activation.Attempt == a.ID() {
					bend(o)
				}
			}
			if got := s.stops(a); got != "NEEDS_OPERATOR(activated-otherwise)" {
				t.Fatal(got, a.detail)
			}
		})
	}
}
