package fsservice

import (
	"context"
	"crypto/sha256"
	"errors"
	"slices"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/verify"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/txconformance"
)

// realVerifier is the evidence verifier behind a view. The view needs it before
// the service has its sequencer, so the chain is bound late. A restart installs
// another authority, which needs a verifier of its own.
type realVerifier struct {
	*verify.Verifier
	seq       *origintxn.Sequencer
	h         *txHarness // when set, the chain is its present service's
	authority record.Hash

	mu        sync.Mutex
	published int
	// before sees each publication ahead of the real check.
	before func(logicalview.Check)
	deny   error
	runs   bool // verify.Transactions.Runs
	asked  []logicalview.Domain
}

func (v *realVerifier) Frame(ref record.NormalRef) ([]byte, bool) { return v.seq.Frame(ref) }

func (v *realVerifier) ResultAcceptance(grant record.NormalRef) (record.NormalRef, bool) {
	return v.seq.ResultAcceptance(grant)
}

// domain knows what txBarrier returns as evidence.
func (v *realVerifier) domain(_ context.Context, _ record.TxnID, d logicalview.Domain, evidence record.Hash) error {
	v.asked = append(v.asked, d)
	if v.deny != nil {
		return v.deny
	}
	if evidence != sha256.Sum256([]byte("cache held")) {
		return fsapi.Stale
	}
	return nil
}

func (v *realVerifier) Check(ctx context.Context, c logicalview.Check) error {
	if c.Phase != logicalview.TransactionPublished {
		return ctx.Err() // the view's baseline and read checks
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	hash, err := record.NormalAuthorityHash(c.Authority)
	if err != nil {
		return err
	}
	if v.h != nil && v.authority != hash {
		v.h.mu.Lock()
		v.seq = v.h.seq
		v.h.mu.Unlock()
		v.Verifier, err = verify.New(verify.Config{Authority: c.Authority, Frames: verify.FrameMap{}, Transactions: &verify.Transactions{Frames: v, Domain: v.domain, Runs: v.runs}})
		if err != nil {
			return err
		}
		v.authority = hash
	}
	if v.before != nil {
		v.before(c)
	}
	err = v.Verifier.Check(ctx, c)
	if err == nil {
		v.published++
	}
	return err
}

func newRealVerifier(t testing.TB, a record.NormalAuthority, domains bool) *realVerifier {
	t.Helper()
	v := &realVerifier{}
	txns := &verify.Transactions{Frames: v}
	if domains {
		txns.Domain = v.domain
	}
	var err error
	if v.Verifier, err = verify.New(verify.Config{Authority: a, Frames: verify.FrameMap{}, Transactions: txns}); err != nil {
		t.Fatal(err)
	}
	return v
}

// realTxHarness is the service whose view trusts only the real verifier.
func realTxHarness(t testing.TB, fx txconformance.Fixture) (*txHarness, *realVerifier, error) {
	var v *realVerifier
	h, err := newTxHarness(t, fx, func(c *logicalview.Config) {
		v = newRealVerifier(t, c.Authority, true)
		c.Verifier = v
	}, nil)
	if err == nil {
		v.mu.Lock()
		v.h = h
		v.mu.Unlock()
	}
	return h, v, err
}

func openRealTx(t testing.TB) (*txFixture, *realVerifier) {
	t.Helper()
	h, v, err := realTxHarness(t, txconformance.DefaultFixture())
	if err != nil {
		t.Fatal(err)
	}
	session, err := fsapi.NewSessionRequest(fsapi.SessionID{Principal: fsapi.Principal{Realm: txconformance.Realm, Subject: "tester"}, Anchor: txconformance.AnchorVolume, Nonce: txconformance.SessionNonce}, txconformance.User)
	if err != nil {
		t.Fatal(err)
	}
	if out := wait(t, h.RegisterSession(session)); out.State != fsapi.SessionReady {
		t.Fatalf("session %+v", out)
	}
	h.idle()
	return &txFixture{txHarness: h, session: session}, v
}

// The service passes the same conformance cases when the view trusts only the
// real verifier as with the test's own one.
func TestTransactionConformanceWithTheRealVerifier(t *testing.T) {
	results := func(factory txconformance.Factory) map[string]string {
		out := map[string]string{}
		for _, r := range txconformance.Run(factory, txconformance.Cases()) {
			out[r.Case] = string(r.Status) + " " + r.Detail
		}
		return out
	}
	want := results(func(fx txconformance.Fixture) (txconformance.Target, error) { return newTxHarness(t, fx, nil, nil) })
	var verifiers []*realVerifier
	var harnesses []*txHarness
	got := results(func(fx txconformance.Fixture) (txconformance.Target, error) {
		h, v, err := realTxHarness(t, fx)
		if err == nil {
			verifiers, harnesses = append(verifiers, v), append(harnesses, h)
		}
		return h, err
	})
	for name, result := range want {
		if got[name] != result {
			t.Errorf("%s: %q, want %q", name, got[name], result)
		}
	}
	published := 0
	for i, v := range verifiers {
		harnesses[i].idle()
		v.mu.Lock()
		published += v.published
		v.mu.Unlock()
	}
	if published < 10 {
		t.Fatalf("only %d publications were checked", published)
	}
}

// Several transactions in a row: each is checked from the last visible cut.
func TestRealVerifierFollowsTheVisibleCut(t *testing.T) {
	f, v := openRealTx(t)
	for n, r := range []fsapi.ExecuteRequest{
		f.move(),
		f.request(2, fsapi.Link, two("t/existing"), one("d/again"), txconformance.User, nil),
		f.request(3, fsapi.Rename, one("d/again"), two("t/existing"), txconformance.User, replace), // both name one object: no effect
		f.request(4, fsapi.Rename, one("d/sub"), two("t/sub"), txconformance.User, nil),
	} {
		if out := wait(t, f.Execute(r)); out.State != fsapi.Committed {
			t.Fatalf("request %d: %+v", n+1, out)
		}
	}
	f.idle()
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.published != 4 || len(v.asked) != 8 {
		t.Fatalf("%d publications, asked for %d domains", v.published, len(v.asked))
	}
}

// The verifier's trusted cut moves with each accepted publication. The same one
// may repeat; an older one, or another start than the trusted cut, is stale.
func TestRealVerifierTrustsOnlyTheLastCut(t *testing.T) {
	f, v := openRealTx(t)
	var seen []logicalview.Check
	v.before = func(c logicalview.Check) { seen = append(seen, c) }
	for _, r := range []fsapi.ExecuteRequest{f.move(), f.request(2, fsapi.Rename, two("t/existing"), one("d/f"), txconformance.User, nil)} {
		if out := wait(t, f.Execute(r)); out.State != fsapi.Committed {
			t.Fatalf("%+v", out)
		}
	}
	f.idle()
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(seen) != 2 {
		t.Fatalf("%d publications", len(seen))
	}
	check := func(name string, w *verify.Verifier, c logicalview.Check, want error) {
		t.Helper()
		if err := w.Check(context.Background(), c); !errors.Is(err, want) || want == nil && err != nil {
			t.Errorf("%s: %v, want %v", name, err, want)
		}
	}
	first, second := seen[0], seen[1]
	check("the last one again", v.Verifier, second, nil)
	check("an older one", v.Verifier, first, fsapi.Stale)
	fromStart := second
	fromStart.Stage.Previous = nil
	check("the last one from the start", v.Verifier, fromStart, fsapi.Stale)

	fresh := func() *realVerifier {
		w := newRealVerifier(t, first.Authority, true)
		w.seq = f.seq
		return w
	}
	w := fresh()
	check("the second one without the first", w.Verifier, second, fsapi.Stale)
	check("the first one", w.Verifier, first, nil)
	check("the first one again", w.Verifier, first, nil)
	check("another one from the old cut", w.Verifier, fromStart, fsapi.Stale)
	check("the second one", w.Verifier, second, nil)
	w = fresh()
	if err := w.Trust(first.Evidence.Selected); err != nil {
		t.Fatal(err)
	}
	check("the second one from a trusted cut", w.Verifier, second, nil)

	lost, err := verify.New(verify.Config{Authority: first.Authority, Frames: verify.FrameMap{}, Transactions: &verify.Transactions{Frames: noChain{}, Domain: w.domain}})
	if err != nil {
		t.Fatal(err)
	}
	check("a chain without frames", lost, first, fsapi.Unavailable)
}

type noChain struct{}

func (noChain) Frame(record.NormalRef) ([]byte, bool) { return nil, false }
func (noChain) ResultAcceptance(record.NormalRef) (record.NormalRef, bool) {
	return record.NormalRef{}, false
}

// Every changed input of one publication is refused, and the honest one still
// passes afterwards.
func TestRealVerifierRefusesChangedPublications(t *testing.T) {
	f, v := openRealTx(t)
	other := uid(999)
	edits := []struct {
		name string
		want fsapi.Errno
		edit func(*logicalview.Check)
	}{
		{"authority", fsapi.Stale, func(c *logicalview.Check) { c.Authority.ManifestVersion++ }},
		{"claim", fsapi.Stale, func(c *logicalview.Check) {
			c.Stage.Claim = other
			for i := range c.Stage.Operations {
				c.Stage.Operations[i].ID = other
			}
		}},
		{"a repeated operation", fsapi.Stale, func(c *logicalview.Check) {
			c.Stage.Operations = append(c.Stage.Operations, c.Stage.Operations[0])
		}},
		{"an operation outside the participants", fsapi.Stale, operation(func(o *storage.Operation) { o.Position.Volume = other })},
		{"slot", fsapi.Invalid, func(c *logicalview.Check) { c.Stage.Slot.Serial-- }},
		{"no effect", fsapi.Invalid, func(c *logicalview.Check) { c.Evidence.NoEffect = true }},
		{"proof", fsapi.Invalid, func(c *logicalview.Check) { c.Evidence.Proof = c.Evidence.Result }},
		{"certificate bytes", fsapi.Invalid, func(c *logicalview.Check) { c.Evidence.Result = c.Evidence.Proof }},
		{"previous cut", fsapi.Stale, func(c *logicalview.Check) {
			previous := c.Evidence.Selected
			previous.Slot.Serial = 1
			c.Stage.Previous = &previous
		}},
		{"missing acknowledgement", fsapi.Unavailable, func(c *logicalview.Check) { c.Evidence.Acks = c.Evidence.Acks[1:] }},
		{"another session of a domain", fsapi.Unavailable, func(c *logicalview.Check) { c.Evidence.Acks[0].Session = other }},
		{"a domain the barrier did not hold", fsapi.Unavailable, func(c *logicalview.Check) {
			c.Domains = append(c.Domains, logicalview.Domain{ID: other, Session: uid(998)})
			c.Evidence.Acks = slices.Clone(c.Domains)
		}},
		{"a held domain outside the inventory", fsapi.Unavailable, func(c *logicalview.Check) {
			c.Domains = c.Domains[1:]
			c.Evidence.Acks = slices.Clone(c.Domains)
		}},
		{"a home without its operation", fsapi.Stale, func(c *logicalview.Check) { c.Stage.Operations = c.Stage.Operations[1:] }},
		{"one home twice", fsapi.Stale, func(c *logicalview.Check) { c.Stage.Operations[1] = c.Stage.Operations[0] }},
		{"operation identity", fsapi.Stale, operation(func(o *storage.Operation) { o.ID = other })},
		{"operation kind", fsapi.Stale, operation(func(o *storage.Operation) { o.Kind = storage.Link })},
		{"operation object", fsapi.Stale, operation(func(o *storage.Operation) { o.Object.Allocation = other })},
		{"operation epoch", fsapi.Stale, operation(func(o *storage.Operation) { o.Position.Epoch++ })},
		{"operation data", fsapi.Stale, operation(func(o *storage.Operation) { o.Data = []byte("x") })},
		{"operation size", fsapi.Stale, operation(func(o *storage.Operation) { o.Size = 1 })},
		{"operation offset", fsapi.Stale, operation(func(o *storage.Operation) { o.Offset = 1 })},
		{"operation revision", fsapi.Stale, operation(func(o *storage.Operation) { o.ExpectedRevision = 1 })},
		{"operation ledger revision", fsapi.Stale, operation(func(o *storage.Operation) { o.ExpectedLedgerRevision = 1 })},
		{"operation pin", fsapi.Stale, operation(func(o *storage.Operation) { o.Pins = []storage.PinChange{{}} })},
		{"a missing entry", fsapi.Stale, operation(func(o *storage.Operation) { o.Entries = o.Entries[1:] })},
		{"an entry's name", fsapi.Stale, operation(func(o *storage.Operation) { o.Entries[0].After.Name = "z" })},
		{"an entry's old revision", fsapi.Stale, operation(func(o *storage.Operation) { o.Entries[0].Before.Revision++ })},
		{"an entry's target", fsapi.Stale, operation(func(o *storage.Operation) {
			o.Entries[0].After.Target = &fsapi.ObjectID{Home: other, Allocation: other}
		})},
		{"a missing object", fsapi.Stale, operation(func(o *storage.Operation) { o.Objects = o.Objects[1:] })},
		{"an object's old revision", fsapi.Stale, operation(func(o *storage.Operation) { o.Objects[0].Before++ })},
		{"an object's owner", fsapi.Stale, operation(func(o *storage.Operation) { o.Objects[0].After.Attr.UID++ })},
		{"an object's text", fsapi.Stale, operation(func(o *storage.Operation) { o.Objects[0].After.Text = []byte("x") })},
		{"a ledger's revision", fsapi.Stale, ledger(func(o *storage.Object) { o.LedgerRevision++ })},
		{"a dropped reference", fsapi.Stale, ledger(func(o *storage.Object) { o.References = nil })},
		{"a changed reference", fsapi.Stale, ledger(func(o *storage.Object) { o.References[0].Name = "z" })},
	}
	ran := 0
	v.before = func(c logicalview.Check) {
		for _, e := range edits {
			changed := c
			changed.Domains, changed.Evidence.Acks = slices.Clone(c.Domains), slices.Clone(c.Evidence.Acks)
			changed.Stage.Operations = nil
			for _, o := range c.Stage.Operations {
				changed.Stage.Operations = append(changed.Stage.Operations, storage.CopyOperation(o))
			}
			e.edit(&changed)
			if err := v.Verifier.Check(context.Background(), changed); !errors.Is(err, e.want) {
				t.Errorf("%s: %v, want %v", e.name, err, e.want)
			}
			ran++
		}
		v.deny = fsapi.Permission
		if err := v.Verifier.Check(context.Background(), c); !errors.Is(err, fsapi.Permission) {
			t.Errorf("a domain without proof: %v", err)
		}
		v.deny = nil
		without := newRealVerifier(t, c.Authority, false)
		without.seq = v.seq
		if err := without.Verifier.Check(context.Background(), c); !errors.Is(err, fsapi.Unsupported) {
			t.Errorf("cache domains without a domain check: %v", err)
		}
		plain, err := verify.New(verify.Config{Authority: c.Authority, Frames: v})
		if err != nil {
			t.Error(err)
		} else if err := plain.Check(context.Background(), c); !errors.Is(err, fsapi.Unsupported) {
			t.Errorf("a verifier without the option: %v", err)
		}
	}
	if out := wait(t, f.Execute(f.move())); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	if ran != len(edits) {
		t.Fatalf("ran %d edits", ran)
	}
}

// operation edits the first operation that has objects and entries.
func operation(edit func(*storage.Operation)) func(*logicalview.Check) {
	return func(c *logicalview.Check) {
		for i := range c.Stage.Operations {
			if o := &c.Stage.Operations[i]; len(o.Objects) > 0 && len(o.Entries) > 0 {
				edit(o)
				return
			}
		}
		panic("no operation with objects and entries")
	}
}

// ledger edits the moved file, whose references the redo replaces.
func ledger(edit func(*storage.Object)) func(*logicalview.Check) {
	return func(c *logicalview.Check) {
		for i := range c.Stage.Operations {
			o := &c.Stage.Operations[i]
			for j := range o.Objects {
				if after := &o.Objects[j].After; after.Attr.Object == o.Object {
					edit(after)
					return
				}
			}
		}
		panic("no moved object")
	}
}

// A refused publication leaves the old effect and closes the service.
func TestRealVerifierRefusalPublishesNothing(t *testing.T) {
	f, v := openRealTx(t)
	v.mu.Lock()
	v.deny = fsapi.Permission
	v.mu.Unlock()
	out := wait(t, f.Execute(f.move()))
	if out.State == fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	f.idle()
	if f.Err() == nil {
		t.Fatal("the service goes on after a refused publication")
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.published != 0 {
		t.Fatalf("%d publications", v.published)
	}
}

// With Runs the claim must also descend from the visible cut: the result of the
// transaction before, a refused one and a status lie between, and nothing else changes.
func TestRealVerifierWithRuns(t *testing.T) {
	f, v := openRealTx(t)
	v.runs = true // before the first publication, which builds the verifier
	for n, r := range []fsapi.ExecuteRequest{
		f.move(),
		f.request(2, fsapi.Rename, one("d/none"), two("t/none"), txconformance.User, nil), // there is no such file
		f.request(3, fsapi.Link, two("t/existing"), one("d/again"), txconformance.User, nil),
	} {
		if out := wait(t, f.Execute(r)); (out.State == fsapi.Committed) != (n != 1) {
			t.Fatalf("request %d: %+v", n+1, out)
		}
	}
	f.idle()
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.published != 2 {
		t.Fatalf("%d publications", v.published)
	}
}

// losing is a chain in which the exchange of one kind is lost.
type losing struct {
	record.TxnFrames
	kind uint16
}

func (l losing) ResultAcceptance(grant record.NormalRef) (record.NormalRef, bool) {
	if grant.Kind == l.kind {
		return record.NormalRef{}, false
	}
	return l.TxnFrames.ResultAcceptance(grant)
}

// With Runs a transaction whose claim is not behind the visible cut is refused: one
// that jumps over a commit which the view does not have, and one behind a slot whose
// evidence is lost. Without Runs neither is noticed here.
func TestRealVerifierRefusesATransactionNotBehindTheCut(t *testing.T) {
	f, v := openRealTx(t)
	var seen []logicalview.Check
	v.before = func(c logicalview.Check) { seen = append(seen, c) }
	for _, r := range []fsapi.ExecuteRequest{f.move(), f.request(2, fsapi.Rename, two("t/existing"), one("d/f"), txconformance.User, nil)} {
		if out := wait(t, f.Execute(r)); out.State != fsapi.Committed {
			t.Fatalf("%+v", out)
		}
	}
	f.idle()
	v.mu.Lock()
	defer v.mu.Unlock()
	first, second := seen[0], seen[1]
	jump := second
	jump.Stage.Previous = nil
	check := func(name string, runs bool, trust *record.SelectedRef, lost uint16, c logicalview.Check, want error) {
		t.Helper()
		w := newRealVerifier(t, first.Authority, true)
		w.seq = f.seq
		real, err := verify.New(verify.Config{Authority: first.Authority, Frames: verify.FrameMap{}, Transactions: &verify.Transactions{Frames: losing{w, lost}, Domain: w.domain, Runs: runs}})
		if err != nil {
			t.Fatal(err)
		}
		if trust != nil {
			if err := real.Trust(*trust); err != nil {
				t.Fatal(err)
			}
		}
		if err := real.Check(t.Context(), c); !errors.Is(err, want) || want == nil && err != nil {
			t.Errorf("%s: %v, want %v", name, err, want)
		}
	}
	cut := first.Evidence.Selected
	check("behind the cut", true, &cut, 0, second, nil)
	check("over a commit", true, nil, 0, jump, fsapi.Invalid)
	check("over a commit without runs", false, nil, 0, jump, nil)
	check("behind lost evidence", true, &cut, record.TxnResultKind, second, fsapi.Unavailable)
	check("behind lost evidence without runs", false, &cut, record.TxnResultKind, second, nil)
}
