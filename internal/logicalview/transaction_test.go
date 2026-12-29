package logicalview_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
)

// txnOperations is one committed effect (a write) under claim id.
func txnOperations(t *testing.T, f *viewFixture, id byte) []storage.Operation {
	t.Helper()
	return f.stage(t, id, []byte("transaction")).Operations
}

// txnPublication is COMPLETE's cut at a later serial than the visible one.
func txnPublication(f *viewFixture, serial uint64) logicalview.TransactionPublication {
	hash, _ := record.NormalAuthorityHash(f.config.Authority)
	slot := record.OrderedSlot{Authority: hash, Sequencer: f.config.Authority.Sequencer, Serial: serial}
	certificate := record.NormalRef{Kind: record.NormalSelectionKind, Creator: slot.Sequencer, Sequence: serial, SHA256: record.Hash{1}}
	return logicalview.TransactionPublication{Cut: record.SelectedRef{Slot: slot, Certificate: certificate}, Complete: []byte("complete"), Selection: []byte("selection"), Acks: slices.Clone(f.config.Domains)}
}

func prepared(t *testing.T, f *viewFixture, id byte) *logicalview.TransactionReservation {
	t.Helper()
	ops := txnOperations(t, f, id)
	r, err := f.view.ReserveTransaction(t.Context(), uid(id))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Prepare(t.Context(), ops); err != nil {
		t.Fatal(err)
	}
	return r
}

func closed(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

func TestTransactionPublishesOnceBehindTheReaderGate(t *testing.T) {
	f := newViewFixture(t)
	r := prepared(t, f, 70)
	if got := readFile(t, f.view, f.file); got != "base" {
		t.Fatalf("a prepared transaction is visible: %q", got)
	}
	reader, err := f.view.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// Not gated yet, then gated with an open reader: neither may publish.
	requireError(t, r.Publish(t.Context(), txnPublication(f, 12)), fsapi.Busy)
	drained := r.Gate()
	if closed(drained) {
		t.Fatal("gate drained with an open reader")
	}
	_, err = f.view.Begin(t.Context())
	requireError(t, err, fsapi.Busy)
	requireError(t, r.Publish(t.Context(), txnPublication(f, 12)), fsapi.Busy)
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	if !closed(drained) || !closed(r.Gate()) {
		t.Fatal("last reader did not drain the gate")
	}
	if err := r.Publish(t.Context(), txnPublication(f, 12)); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, f.view, f.file); got != "transaction" {
		t.Fatalf("published transaction reads %q", got)
	}
	cut := txnPublication(f, 12).Cut
	if fr := f.view.Frontiers(); fr.Visible == nil || *fr.Visible != cut || fr.Selected == nil || *fr.Selected != cut {
		t.Fatalf("frontiers %+v", fr)
	}
	// Published, its result not protected: readable, but nothing else starts.
	requireError(t, r.Publish(t.Context(), txnPublication(f, 13)), fsapi.Stale)
	r.Discard()
	r.Gate()
	if got := readFile(t, f.view, f.file); got != "transaction" {
		t.Fatalf("a spent reservation changed the view: %q", got)
	}
	_, err = f.view.ReserveTransaction(t.Context(), uid(71))
	requireError(t, err, fsapi.Busy)
	requireError(t, f.view.WriteRecovery(t.Context(), &bytes.Buffer{}), fsapi.Busy)
	requireError(t, f.view.Close(), fsapi.Busy)
	if err := r.Release(); err != nil {
		t.Fatal(err)
	}
	_, err = f.view.ReserveTransaction(t.Context(), uid(70))
	requireError(t, err, fsapi.Stale)
	next := prepared(t, f, 71)
	// The spent reservation cannot touch its successor.
	r.Discard()
	r.Gate()
	requireError(t, r.Release(), fsapi.Stale)
	requireError(t, r.Publish(t.Context(), txnPublication(f, 13)), fsapi.Stale)
	requireError(t, next.Release(), fsapi.Busy)
	next.Gate()
	requireError(t, next.Publish(t.Context(), txnPublication(f, 12)), fsapi.Stale)
	if err := next.Publish(t.Context(), txnPublication(f, 13)); err != nil {
		t.Fatal(err)
	}
}

// The view has one pending thing. A transaction and an ordinary candidate each find the
// other BUSY, and go on in turn once it is over, also in a restored view.
func TestTheViewHasOnePendingThing(t *testing.T) {
	f := newViewFixture(t)
	g := f.stage(t, 60, []byte("ordinary"))
	busy := func(when string) {
		t.Helper()
		if _, err := f.view.Stage(t.Context(), g); !errors.Is(err, fsapi.Busy) {
			t.Fatalf("%s: %v", when, err)
		}
	}
	reserve := func(when string, want error) {
		t.Helper()
		if _, err := f.view.ReserveTransaction(t.Context(), uid(71)); !errors.Is(err, want) {
			t.Fatalf("%s: %v", when, err)
		}
	}
	r := prepared(t, f, 70)
	busy("prepared")
	r.Gate()
	busy("gated")
	r.Discard()
	busy("discarded")
	reserve("beside another", fsapi.Busy)
	requireError(t, f.view.WriteRecovery(t.Context(), &bytes.Buffer{}), fsapi.Busy)
	if got := readFile(t, f.view, f.file); got != "base" {
		t.Fatalf("a discarded transaction reads %q", got)
	}
	if err := r.Release(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.view.Stage(t.Context(), g); err != nil {
		t.Fatalf("after the transaction: %v", err)
	}
	reserve("beside a candidate", fsapi.Busy)
	config, _, _ := viewConfig(t)
	restored, err := logicalview.Restore(t.Context(), config, bytes.NewReader(recoveryBytes(t, f.view)), []byte("proof"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := restored.ReserveTransaction(t.Context(), uid(71)); !errors.Is(err, fsapi.Busy) {
		t.Fatalf("beside a restored candidate: %v", err)
	}

	f = newViewFixture(t)
	if err := f.view.Close(); err != nil {
		t.Fatal(err)
	}
	reserve("closed", fsapi.Unavailable)
	requireError(t, f.view.AdmitsTransactions(), fsapi.Unavailable)

	f = newViewFixture(t)
	e := f.selectStage(t, f.stage(t, 60, []byte("ordinary")))
	reserve("beside a selected one", fsapi.Busy)
	if err := f.view.Publish(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	next, err := f.view.ReserveTransaction(t.Context(), uid(71))
	if err != nil {
		t.Fatalf("after an ordinary write: %v", err)
	}
	if err := next.Prepare(t.Context(), txnOperations(t, f, 71)); err != nil {
		t.Fatal(err)
	}
}

// The state of a view whose transactions had an order of their own is refused by name.
func TestAnOrderOfItsOwnIsNotRestored(t *testing.T) {
	f := newViewFixture(t)
	raw := bytes.TrimSuffix(recoveryBytes(t, f.view), []byte("}\n"))
	config, _, _ := viewConfig(t)
	_, err := logicalview.Restore(t.Context(), config, bytes.NewReader(append(raw, `,"TransactionOrder":true}`+"\n"...)), []byte("proof"))
	if !errors.Is(err, fsapi.Unsupported) || !strings.Contains(err.Error(), "an order of their own") {
		t.Fatal(err)
	}
}

func TestTransactionPublicationRequiresExactEvidence(t *testing.T) {
	refuse := false
	config, root, file := viewConfig(t)
	var seen []logicalview.Check
	config.Verifier = verifierFunc(func(_ context.Context, c logicalview.Check) error {
		if c.Phase == logicalview.TransactionPublished {
			seen = append(seen, c)
			if refuse {
				return fsapi.Permission
			}
		}
		return nil
	})
	view, err := logicalview.New(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	f := &viewFixture{config: config, view: view, root: root, file: file}
	r := prepared(t, f, 70)
	r.Gate()
	for name, broken := range map[string]func(*logicalview.TransactionPublication){
		"missing domain":    func(p *logicalview.TransactionPublication) { p.Acks = p.Acks[:1] },
		"old session":       func(p *logicalview.TransactionPublication) { p.Acks[0].Session = uid(99) },
		"foreign authority": func(p *logicalview.TransactionPublication) { p.Cut.Slot.Authority[0] ^= 1 },
		"other sequencer": func(p *logicalview.TransactionPublication) {
			p.Cut.Slot.Sequencer = config.Authority.OwnerPartner
			p.Cut.Certificate.Creator = config.Authority.OwnerPartner
		},
		"not a selection": func(p *logicalview.TransactionPublication) { p.Cut.Certificate.Kind = record.NormalResultKind },
		"no complete":     func(p *logicalview.TransactionPublication) { p.Complete = nil },
		"no selection":    func(p *logicalview.TransactionPublication) { p.Selection = nil },
	} {
		p := txnPublication(f, 12)
		broken(&p)
		if err := r.Publish(t.Context(), p); err == nil {
			t.Fatalf("%s: published", name)
		}
	}
	if len(seen) != 0 {
		t.Fatal("the verifier saw a structurally invalid publication")
	}
	refuse = true
	requireError(t, r.Publish(t.Context(), txnPublication(f, 12)), fsapi.Permission)
	// A refused publication leaves the old cut gated: never half visible.
	_, err = view.Begin(t.Context())
	requireError(t, err, fsapi.Busy)
	refuse = false
	if err := r.Publish(t.Context(), txnPublication(f, 12)); err != nil {
		t.Fatal(err)
	}
	c := seen[len(seen)-1]
	if c.Stage.Claim != uid(70) || len(c.Stage.Operations) != 1 || c.Stage.Slot != c.Evidence.Selected.Slot || !bytes.Equal(c.Evidence.Proof, []byte("complete")) || !bytes.Equal(c.Evidence.Result, []byte("selection")) || len(c.Evidence.Acks) != 2 {
		t.Fatalf("verifier input %+v", c)
	}
}

func TestTransactionExcludesOtherWritersAndRecoveryExport(t *testing.T) {
	f := newViewFixture(t)
	r := prepared(t, f, 70)
	_, err := f.view.ReserveTransaction(t.Context(), uid(71))
	requireError(t, err, fsapi.Busy)
	// An export now would lose a possibly decided effect.
	requireError(t, f.view.WriteRecovery(t.Context(), &bytes.Buffer{}), fsapi.Busy)
	requireError(t, f.view.Close(), fsapi.Busy)
	r.Gate()
	r.Discard()
	if got := readFile(t, f.view, f.file); got != "base" {
		t.Fatalf("discarded transaction left %q", got)
	}
	requireError(t, r.Publish(t.Context(), txnPublication(f, 2)), fsapi.Stale)
	if err := r.Release(); err != nil {
		t.Fatal(err)
	}
	// An aborted identity stays consumed.
	_, err = f.view.ReserveTransaction(t.Context(), uid(70))
	requireError(t, err, fsapi.Stale)
	r = prepared(t, f, 73)
	r.Gate()
	if err := r.Publish(t.Context(), txnPublication(f, 2)); err != nil {
		t.Fatal(err)
	}
}

func TestTransactionCapacityIsRefusedBeforeAdmission(t *testing.T) {
	config, root, file := viewConfig(t)
	config.Limits.Versions = 2
	view, err := logicalview.New(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	f := &viewFixture{config: config, view: view, root: root, file: file}
	ops := txnOperations(t, f, 70)
	r, err := view.ReserveTransaction(t.Context(), uid(70))
	if err != nil {
		t.Fatal(err)
	}
	requireError(t, r.Publish(t.Context(), txnPublication(f, 5)), fsapi.Busy)
	foreign := slices.Clone(ops)
	foreign[0].ID = uid(71)
	requireError(t, r.Prepare(t.Context(), foreign), fsapi.Stale)
	created := []storage.Operation{storage.CopyOperation(ops[0])}
	created[0].Objects[0].Before = 0
	requireError(t, r.Prepare(t.Context(), created), fsapi.Unsupported)
	reclaim := []storage.Operation{storage.CopyOperation(ops[0])}
	reclaim[0].Kind = storage.Reclaim
	requireError(t, r.Prepare(t.Context(), reclaim), fsapi.Unsupported)
	large := []storage.Operation{storage.CopyOperation(ops[0])}
	large[0].Data = make([]byte, config.Limits.MaxClaimBytes)
	requireError(t, r.Prepare(t.Context(), large), fsapi.NoSpace)
	if err := r.Prepare(t.Context(), ops); err != nil {
		t.Fatal(err)
	}
	requireError(t, r.Prepare(t.Context(), ops), fsapi.Stale)
	r.Gate()
	if err := r.Publish(t.Context(), txnPublication(f, 5)); err != nil {
		t.Fatal(err)
	}
	if err := r.Release(); err != nil {
		t.Fatal(err)
	}
	_, err = view.ReserveTransaction(t.Context(), uid(72))
	requireError(t, err, fsapi.NoSpace)
}

// The object part of a permanent ledger ends transactions as it ends every other
// mutation; a known claim stays Stale. Without a permanent ledger only the IDs count.
func TestTransactionInAFullLedger(t *testing.T) {
	config, _, _ := viewConfig(t) // two objects
	for _, c := range []struct {
		identities, ledger int
		want               error
	}{{32, 2, fsapi.NoSpace}, {32, 3, nil}, {2, 0, nil}} {
		config.Limits.Identities, config.Limits.Ledger = c.identities, c.ledger
		view, err := logicalview.New(t.Context(), config)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = view.ReserveTransaction(t.Context(), uid(70)); !errors.Is(err, c.want) {
			t.Errorf("%+v: %v", c, err)
		}
	}
}

// Every aborted identity stays, so their number is bounded; and the evidence of
// a publication must fit before anything is decided.
func TestTransactionIdentityHomeAndEvidenceBounds(t *testing.T) {
	config, root, file := viewConfig(t)
	config.Limits.Identities = 4
	view, err := logicalview.New(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	f := &viewFixture{config: config, view: view, root: root, file: file}
	for id := byte(70); id < 74; id++ {
		r := prepared(t, f, id)
		r.Discard()
		if err := r.Release(); err != nil {
			t.Fatal(err)
		}
	}
	_, err = view.ReserveTransaction(t.Context(), uid(74))
	requireError(t, err, fsapi.NoSpace)

	f = newViewFixture(t)
	ops := txnOperations(t, f, 70)
	r, err := f.view.ReserveTransaction(t.Context(), uid(70))
	if err != nil {
		t.Fatal(err)
	}
	requireError(t, r.Prepare(t.Context(), append(slices.Clone(ops), ops[0])), fsapi.Stale)
	if err := r.Prepare(t.Context(), ops); err != nil {
		t.Fatal(err)
	}

	config, root, file = viewConfig(t)
	config.Limits.MaxClaimBytes = 4096 // enough for the operations alone
	if view, err = logicalview.New(t.Context(), config); err != nil {
		t.Fatal(err)
	}
	f = &viewFixture{config: config, view: view, root: root, file: file}
	ops = txnOperations(t, f, 70)
	if r, err = view.ReserveTransaction(t.Context(), uid(70)); err != nil {
		t.Fatal(err)
	}
	requireError(t, r.Prepare(t.Context(), ops), fsapi.NoSpace)
}

// After a published transaction the complete state still exports and
// restores, and the consumed identity stays consumed.
func TestTransactionCutSurvivesRecoveryExport(t *testing.T) {
	f := newViewFixture(t)
	r := prepared(t, f, 70)
	r.Gate()
	if err := r.Publish(t.Context(), txnPublication(f, 12)); err != nil {
		t.Fatal(err)
	}
	if err := r.Release(); err != nil {
		t.Fatal(err)
	}
	raw := recoveryBytes(t, f.view)
	config, _, _ := viewConfig(t)
	restored, err := logicalview.Restore(t.Context(), config, bytes.NewReader(raw), []byte("proof"))
	if err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, restored, f.file); got != "transaction" {
		t.Fatalf("restored %q", got)
	}
	if _, err = restored.ReserveTransaction(t.Context(), uid(70)); !errors.Is(err, fsapi.Stale) {
		t.Fatal(err)
	}
}

// Shown answers while a publication waits for its verifier, with the cut before it, and is
// the visible frontier otherwise.
func TestShownDoesNotWaitForAPublication(t *testing.T) {
	f := newViewFixture(t)
	var before *record.SelectedRef
	asked := 0
	f.config.Verifier = verifierFunc(func(_ context.Context, c logicalview.Check) error {
		if c.Phase != logicalview.TransactionPublished {
			return nil
		}
		asked++
		if got := f.view.Shown(); (before == nil) != (got == nil) || got != nil && *got != *before {
			return errors.New("not the cut before")
		}
		return nil
	})
	var err error
	if f.view, err = logicalview.New(t.Context(), f.config); err != nil {
		t.Fatal(err)
	}
	for serial := range uint64(2) {
		r := prepared(t, f, byte(70+serial))
		r.Gate()
		p := txnPublication(f, serial+1)
		if err := r.Publish(t.Context(), p); err != nil {
			t.Fatal(err)
		}
		if err := r.Release(); err != nil {
			t.Fatal(err)
		}
		if got := f.view.Shown(); got == nil || *got != p.Cut || *f.view.Frontiers().Visible != p.Cut {
			t.Fatalf("shown %+v, not %+v", got, p.Cut)
		}
		before = &p.Cut
	}
	if asked != 2 {
		t.Fatalf("asked %d times", asked)
	}
}
