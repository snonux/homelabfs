package verify

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
)

// Transactions enables the TransactionPublished phase. Frames is A's retained
// transaction chain (an origintxn.Sequencer). Domain proves one cache domain's
// barrier evidence for the transaction id; without it only an empty cache-domain
// inventory publishes (gap G-08). For NFS the domain is the front end in the
// daemon, never a guest's page cache (the cache domain rule of
// docs/NFS-guest-path.md). Both are called inside the view's publication and
// must not call the view.
type Transactions struct {
	Frames record.TxnFrames
	// Runs, off by default, says that ordinary writes and phase slots share one order
	// (docs/spec/Transactions/05-one-order.md, part 4b): a stage and a claim may then
	// follow phase slots above the visible cut, once Descends has proved them.
	Runs   bool
	Domain func(ctx context.Context, id record.TxnID, d logicalview.Domain, evidence record.Hash) error
}

// transaction checks the publication of one all-origin transaction: the cut
// selects its protected COMMITTED COMPLETE, its own slots follow the visible
// cut, the view shows exactly the protected redo, and the protected barrier
// held every cache domain of the view. The reader domain's evidence is only
// required to be there: the view itself publishes behind its drained gate.
func (v *Verifier) transaction(ctx context.Context, c logicalview.Check) error {
	if hash, err := record.NormalAuthorityHash(c.Authority); err != nil || hash != v.hash {
		return reject(fsapi.Stale, "check authority differs from installed authority")
	}
	cut, previous := c.Evidence.Selected, c.Stage.Previous
	if cut.Slot != c.Stage.Slot || c.Evidence.NoEffect {
		return reject(fsapi.Invalid, "transaction cut differs from its stage")
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.follows(previous, cut) {
		return reject(fsapi.Stale, "transaction does not follow the trusted visible cut")
	}
	txn, err := record.VerifyTxnCommitted(v.hash, v.authority.Sequencer, cut, previous, v.chain())
	if err != nil {
		return evidenceError(err)
	}
	if v.txns.Runs { // from the claim down to the visible cut nothing may be missing
		if err := v.descends(previous, &txn.Before); err != nil {
			return err
		}
	}
	if !namesBytes(cut.Certificate, c.Evidence.Result) || !namesBytes(txn.Complete, c.Evidence.Proof) {
		return reject(fsapi.Invalid, "transaction evidence bytes differ from the chain")
	}
	if logicalview.TransactionClaim(txn.ID) != c.Stage.Claim {
		return reject(fsapi.Stale, "transaction claim differs from its request")
	}
	if err := v.transactionEffect(c.Stage, txn); err != nil {
		return err
	}
	if err := v.transactionDomains(ctx, c, txn); err != nil {
		return err
	}
	v.advance(previous, cut)
	return nil
}

// follows is admit for a run of slots; v.mu is held. After a verified cut only
// that cut may precede, or the same publication is repeated.
func (v *Verifier) follows(previous *record.SelectedRef, cut record.SelectedRef) bool {
	if v.selected == nil {
		return samePredecessor(v.trusted, previous)
	}
	return samePredecessor(v.selected, previous) || samePredecessor(v.trusted, previous) && *v.selected == cut
}

func namesBytes(ref record.NormalRef, data []byte) bool {
	got, err := record.NormalReference(data)
	return err == nil && got == ref
}

// evidenceError keeps missing evidence, which may still arrive, apart from
// evidence that is wrong.
func evidenceError(err error) error {
	code := fsapi.Invalid
	var format *record.Error
	switch {
	case errors.Is(err, record.ErrTxnEvidence):
		code = fsapi.Unavailable
	case errors.As(err, &format) && format.Kind == record.Unsupported:
		code = fsapi.Unsupported
	}
	return fmt.Errorf("replication verify: %w: %w", err, code)
}

// transactionDomains compares the inventory with what the barrier held.
func (v *Verifier) transactionDomains(ctx context.Context, c logicalview.Check, txn record.CommittedTxn) error {
	held, readers := map[fsapi.UUID]record.Hash{}, 0
	for _, d := range txn.Domains {
		switch {
		case d.Evidence == (record.Hash{}):
			return reject(fsapi.Unavailable, "transaction barrier without evidence of a domain")
		case d.Kind == record.TxnDomainReader:
			readers++
		case d.Kind == record.TxnDomainCache:
			held[d.Domain] = d.Evidence
		default:
			return reject(fsapi.Unsupported, "transaction barrier domain kind")
		}
	}
	if readers != 1 || len(held) != len(c.Domains) || !slices.Equal(c.Evidence.Acks, c.Domains) {
		return reject(fsapi.Unavailable, "transaction barrier differs from the domain inventory")
	}
	for _, d := range c.Domains {
		evidence, ok := held[d.ID]
		if !ok {
			return reject(fsapi.Unavailable, "transaction barrier did not hold a cache domain")
		}
		if v.txns.Domain == nil {
			return reject(fsapi.Unsupported, "no check for the evidence of a cache domain (G-08)")
		}
		if err := v.txns.Domain(ctx, txn.ID, d, evidence); err != nil {
			return fmt.Errorf("replication verify: cache domain evidence: %w", err)
		}
		delete(held, d.ID)
	}
	return nil
}

// transactionEffect requires one operation for each home the redo changes, and
// a rename's also at its object's home, exactly as backing apply will do it. An
// operation for any other home is refused: it would stand for a missing one.
// What the redo leaves alone in an object (its other references, for example)
// is not in the evidence; the view takes that from its visible image.
func (v *Verifier) transactionEffect(stage logicalview.Stage, txn record.CommittedTxn) error {
	kind := storage.Rename
	if _, link := txn.Intent.Arguments.(record.Link); link {
		kind = storage.Link
	}
	missing := map[fsapi.UUID]bool{} // the homes whose operation is still to come, by name
	for home, redo := range txn.Redo {
		if len(redo.Objects)+len(redo.Entries) > 0 || kind == storage.Rename && txn.Source.Home == home {
			missing[home] = true
		}
	}
	for _, op := range stage.Operations {
		home := op.Position.Volume
		redo := txn.Redo[home]
		if !missing[home] || op.ID != stage.Claim || op.Kind != kind || op.Object != txn.Source || !v.installedHistory(op.Position) {
			return reject(fsapi.Stale, "transaction operation differs from the protected intent")
		}
		if len(op.Data)+len(op.Pins) != 0 || op.Offset != 0 || op.Size != 0 || op.ExpectedRevision != 0 || op.ExpectedLedgerRevision != 0 {
			return reject(fsapi.Stale, "transaction operation has an effect outside its redo")
		}
		if !sameRedo(op, redo) {
			return reject(fsapi.Stale, "transaction operation differs from the protected redo")
		}
		delete(missing, home)
	}
	if len(missing) > 0 {
		return reject(fsapi.Stale, "transaction misses the operation of a home")
	}
	return nil
}

func (v *Verifier) installedHistory(p fsapi.Position) bool {
	return slices.ContainsFunc(v.authority.Volumes, func(m record.NormalVolume) bool {
		return m.Volume == p.Volume && m.Generation == p.Generation && m.Configuration == p.Configuration && m.Epoch == p.Epoch
	})
}

// sameRedo compares one home's operation with its protected redo.
func sameRedo(op storage.Operation, redo record.Redo) bool {
	if len(op.Objects) != len(redo.Objects) || len(op.Entries) != len(redo.Entries) {
		return false
	}
	objects := map[fsapi.ObjectID]storage.Object{}
	for i, edit := range redo.Objects {
		c, m := op.Objects[i], edit.After
		want := fsapi.Attr{Object: edit.Object, Kind: fsapi.Kind(m.Type), UID: m.UID, GID: m.GID, Mode: m.Mode, Size: int64(m.Size), Nlink: m.Nlink, Revision: m.Revision, Atime: m.Atime, Mtime: m.Mtime, Ctime: m.Ctime}
		if edit.ExpectedRevision == 0 || c.Before != edit.ExpectedRevision || c.After.Attr != want || !slices.Equal(c.After.Text, m.SymlinkText) {
			return false
		}
		objects[edit.Object] = c.After
	}
	for i, edit := range redo.Entries {
		c := op.Entries[i]
		if !sameEntry(c.Before, edit, edit.Before) || !sameEntry(c.After, edit, edit.After) {
			return false
		}
	}
	for _, edit := range redo.Ledgers {
		o, ok := objects[edit.Object]
		if !ok || !sameLedger(o, edit) {
			return false
		}
	}
	for _, edit := range redo.Parents {
		o, ok := objects[edit.Directory]
		if !ok || o.Parent == nil || *o.Parent != (storage.Parent{Revision: edit.After.Revision, Object: edit.After.Parent, EntryRevision: edit.After.ParentEntryRevision}) {
			return false
		}
	}
	return true
}

func sameEntry(e storage.Entry, edit record.EntryEdit, s record.EntryState) bool {
	return e.Parent == edit.Parent && e.Name == edit.Name && e.Revision == s.Revision && (e.Target == nil) == (s.Target == nil) && (e.Target == nil || *e.Target == *s.Target)
}

func sameLedger(o storage.Object, edit record.LedgerEdit) bool {
	has := func(r record.Reference) bool {
		return slices.Contains(o.References, storage.Reference{Parent: r.Parent, Name: r.Name, Revision: r.EntryRevision})
	}
	return o.LedgerRevision == edit.ResultingRevision && uint64(len(o.References)) == edit.ResultingNlink &&
		!slices.ContainsFunc(edit.Add, func(r record.Reference) bool { return !has(r) }) && !slices.ContainsFunc(edit.Remove, has)
}
