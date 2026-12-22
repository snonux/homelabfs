package fsservice

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/txconformance"
)

// Everyone may write in these directories, so only the rule under test refuses.
func TestTransactionPermissionRulesAlone(t *testing.T) {
	fx := func(mode uint16) txconformance.Fixture {
		fx := txconformance.DefaultFixture()
		for _, v := range fx.Volumes {
			for i := range v.Nodes {
				if n := &v.Nodes[i]; n.Kind == fsapi.Directory {
					n.Mode, n.UID, n.GID = mode, 4000, 4000
				}
			}
		}
		return fx
	}
	other := one("d/foreign") // owned by Other, mode 0600
	for name, c := range map[string]struct {
		mode     uint16
		op       fsapi.NamespaceOperation
		from, to txconformance.VolumePath
		cred     fsapi.Cred
		edit     func(*fsapi.TransactionSpec)
		denied   bool
	}{
		"sticky source":             {0o1777, fsapi.Rename, one("d/f"), two("t/n"), txconformance.Other, nil, true},
		"own file, sticky source":   {0o1777, fsapi.Rename, other, two("t/n"), txconformance.Other, nil, false},
		"plain source":              {0o777, fsapi.Rename, one("d/f"), two("t/n"), txconformance.Other, nil, false},
		"sticky replaced":           {0o1777, fsapi.Rename, other, two("t/existing"), txconformance.Other, replace, true},
		"plain replaced":            {0o777, fsapi.Rename, other, two("t/existing"), txconformance.Other, replace, false},
		"link of a readable file":   {0o777, fsapi.Link, one("d/f"), two("t/n"), txconformance.Other, nil, true},
		"link of an unreadable one": {0o777, fsapi.Link, other, two("t/n"), txconformance.User, nil, true},
		"link of the own file":      {0o777, fsapi.Link, other, two("t/n"), txconformance.Other, nil, false},
	} {
		f := openTxOn(t, fx(c.mode), nil, nil)
		out := wait(t, f.Execute(f.request(1, c.op, c.from, c.to, c.cred, c.edit)))
		if c.denied && (out.State != fsapi.Rejected || out.Code != fsapi.AccessDenied) || !c.denied && out.State != fsapi.Committed {
			t.Errorf("%s: %+v", name, out)
		}
	}
}

// A genuine answer counts only from B's launch and to A's.
func TestTransactionDeliverChecksTheLaunches(t *testing.T) {
	f, w := openLoose(t)
	w.register()
	c := f.Execute(f.move())
	stranger := record.Launch{Node: uid(9), Incarnation: uid(9)}
	w.drain(func(m origintxn.Message) bool {
		if m.To != f.config.Authority.Sequencer {
			return false
		}
		appends := f.log.appends
		from, to := m, m
		from.From, to.To = stranger, stranger
		if a, b := f.Deliver(from), f.Deliver(to); !errors.Is(a, origintxn.ErrRole) || !errors.Is(b, origintxn.ErrRole) || f.log.appends != appends {
			t.Errorf("kind %v: %v, %v", m.Kind, a, b)
		}
		return false
	})
	if out := wait(t, c); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	for _, kind := range []origintxn.Kind{origintxn.MsgGrant, origintxn.MsgChoice, origintxn.MsgSelection, origintxn.MsgResult, origintxn.MsgDomain, origintxn.MsgReply, 99} {
		if err := f.Deliver(origintxn.Message{Kind: kind, From: f.config.Authority.OwnerPartner, To: f.config.Authority.Sequencer}); !errors.Is(err, origintxn.ErrRole) {
			t.Errorf("kind %v: %v", kind, err)
		}
	}
}

// A request of a session that never opened leaves no trace and no answer about
// its fate: this history cannot know it.
func TestTransactionNeedsAnOpenSession(t *testing.T) {
	f := openTx(t, nil, nil)
	other := f.session.Session()
	other.Nonce = uid(777)
	request := f.request(1, fsapi.Rename, one("d/f"), two("t/n"), txconformance.User, func(s *fsapi.TransactionSpec) { s.ID.Session = other })
	session, err := fsapi.NewSessionRequest(other, txconformance.User)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := fsapi.NewIdentityRequest(session, 1)
	if err != nil {
		t.Fatal(err)
	}
	moved := f.moved()
	for name, out := range map[string]fsapi.TransactionOutcome{
		"execute": wait(t, f.Execute(request)), "status": wait(t, f.GetStatus(identity)), "cancel": wait(t, f.TransactionService.Cancel(identity)),
	} {
		if out.State != fsapi.Indeterminate || out.Uncertainty != fsapi.MissingHistory {
			t.Errorf("%s: %+v", name, out)
		}
	}
	f.idle()
	if f.moved() != moved || f.Err() != nil {
		t.Fatalf("%d messages, %v", f.moved()-moved, f.Err())
	}
}

func TestTransactionSessionRefusals(t *testing.T) {
	f := openTx(t, nil, func(c *TransactionConfig) { c.Sessions = 1 })
	register := func(edit func(*fsapi.SessionID)) fsapi.SessionOutcome {
		t.Helper()
		id := f.session.Session()
		edit(&id)
		r, err := fsapi.NewSessionRequest(id, txconformance.User)
		if err != nil {
			t.Fatal(err)
		}
		return wait(t, f.RegisterSession(r))
	}
	if out := register(func(id *fsapi.SessionID) { id.Nonce = uid(777) }); out.State != fsapi.SessionRejected || out.Code != fsapi.ResourceLimit {
		t.Errorf("a session over the limit: %+v", out)
	}
	if out := register(func(id *fsapi.SessionID) { id.Anchor = uid(999) }); out.State != fsapi.SessionRejected || out.Code != fsapi.PlacementConflict {
		t.Errorf("an anchor outside the closure: %+v", out)
	}
	if out := register(func(*fsapi.SessionID) {}); out.State != fsapi.SessionReady || f.Err() != nil {
		t.Errorf("the open one: %+v, %v", out, f.Err())
	}
}

// One failed append closes the service, also if the next one would succeed:
// the journal would have a hole.
func TestTransactionFailsClosedOnEveryAppendFailure(t *testing.T) {
	f := openTx(t, nil, nil)
	start := f.log.appends
	wait(t, f.Execute(f.move()))
	f.idle()
	end := f.log.appends
	if end-start < 20 {
		t.Fatalf("only %d appends", end-start)
	}
	for n := start + 1; n <= end; n++ {
		f := openTx(t, nil, nil)
		f.log.mu.Lock()
		f.log.failAppend = n
		f.log.mu.Unlock()
		if out := wait(t, f.Execute(f.move())); out.State != fsapi.Indeterminate || out.Uncertainty != fsapi.MissingAuthority || f.Err() == nil {
			t.Fatalf("append %d: %+v, %v", n, out, f.Err())
		}
		f.idle()
		f.Execute(f.move())
		f.idle()
		if f.log.appendsAfterFail != 0 {
			t.Fatalf("append %d: %d appends behind the hole", n, f.log.appendsAfterFail)
		}
	}
}

// An error inside the engine closes the service: nobody waits for ever.
func TestTransactionEngineErrorClosesTheService(t *testing.T) {
	broken := false
	f := openTx(t, nil, func(c *TransactionConfig) {
		journals := c.Journals
		c.Journals = func(node, volume record.UUID) record.OriginStream {
			if broken {
				return record.OriginStream{}
			}
			return journals(node, volume)
		}
	})
	f.TransactionService.mu.Lock()
	broken = true
	f.TransactionService.mu.Unlock()
	if out := wait(t, f.Execute(f.move())); out.State != fsapi.Indeterminate || out.Uncertainty != fsapi.MissingAuthority || f.Err() == nil {
		t.Fatalf("%+v, %v", out, f.Err())
	}
}

// staleChain answers with an older cut of the real chain.
type staleChain struct {
	transactionChain
	cut record.SelectedRef
}

func (c staleChain) Cut() *record.SelectedRef { return &c.cut }

// The planner trusts no caller about the order of its steps. The engine never
// breaks it, so these call the planner itself.
func TestTransactionPlannerRefusesWrongSteps(t *testing.T) {
	type step struct {
		*txFixture
		p     *transactionPlanner
		id    record.TxnID
		redo  map[fsapi.UUID]record.Redo
		homes []fsapi.UUID
	}
	install := func(s step) {
		for _, volume := range s.homes {
			s.p.Install(s.id, volume, s.redo[volume])
		}
	}
	for name, c := range map[string]struct {
		run  func(step)
		want string
	}{
		"publish another request": {func(s step) { install(s); s.p.Publish(record.TxnID{}, 1) }, "without a prepared"},
		"install another request": {func(s step) { s.p.Install(record.TxnID{}, txconformance.VolumeOne, s.redo[txconformance.VolumeOne]) }, "install differs"},
		"install other redo":      {func(s step) { s.p.Install(s.id, txconformance.VolumeOne, s.redo[txconformance.VolumeTwo]) }, "install differs"},
		"install twice":           {func(s step) { install(s); install(s) }, "install differs"},
		"publish before install":  {func(s step) { s.p.Publish(s.id, 1) }, "without the install"},
		"publish at a result":     {func(s step) { install(s); s.p.Publish(s.id, 1) }, "chain frame holds"},
		"publish at another COMPLETE": {func(s step) {
			install(s)
			s.p.chain = staleChain{s.p.chain, *s.view.Frontiers().Selected}
			s.p.Publish(s.id, s.seq.Generation())
		}, "not this transaction's COMPLETE"},
		"release a commit nobody saw": {func(s step) { install(s); s.p.Release(s.id, true) }, "release transaction"},
		"steps of another request":    {func(s step) { s.p.Discard(record.TxnID{}); s.p.Release(record.TxnID{}, false) }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := openTx(t, nil, nil)
			if out := wait(t, f.Execute(f.request(1, fsapi.Rename, one("d/s"), two("t/s"), txconformance.User, nil))); out.State != fsapi.Committed {
				t.Fatalf("%+v", out)
			}
			f.idle()
			wire, err := record.DecodeOriginal(f.request(2, fsapi.Rename, one("d/f"), two("t/existing"), txconformance.User, replace).Original().CanonicalBytes())
			if err != nil {
				t.Fatal(err)
			}
			credentials, _ := transactionCredentials(txconformance.User)
			f.TransactionService.mu.Lock()
			defer f.TransactionService.mu.Unlock()
			s := step{txFixture: f, p: f.planner, id: record.TxnID{Request: wire.ID, Digest: record.Hash{1}}}
			plan, code := s.p.Plan(s.id, wire, credentials)
			if code != fsapi.NoFailure {
				t.Fatalf("code %d", code)
			}
			s.p.active.reservation.Gate()
			s.redo, s.homes = plan.Redo, plan.Participants
			c.run(s)
			if err := s.p.err; c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
				t.Errorf("%v, want %q", err, c.want)
			}
			// Whatever went wrong: unpublished, shut, and still reserved.
			if err := s.view.WriteRecovery(t.Context(), &bytes.Buffer{}); !errors.Is(err, fsapi.Busy) || f.verifier.published != 1 {
				t.Errorf("published %d, reservation: %v", f.verifier.published, err)
			}
			if _, err := s.view.Begin(t.Context()); !errors.Is(err, fsapi.Busy) {
				t.Errorf("the gate opened: %v", err)
			}
		})
	}
}
