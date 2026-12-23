package failpoint

// Name identifies an explicit protocol boundary from Integration-tests.md.
type Name string

const (
	// OperationAdmission is the operation admission boundary.
	OperationAdmission Name = "operation.admission"
	// JournalAppend is the journal append boundary.
	JournalAppend Name = "journal.append"
	// LocalSyncCompletion is the local journal sync completion boundary.
	LocalSyncCompletion Name = "local.sync_completion"
	// PartnerReceipt is the synchronous partner receipt boundary.
	PartnerReceipt Name = "partner.receipt"
	// PartnerACKTransmit is the synchronous partner ACK transmission boundary.
	PartnerACKTransmit Name = "partner.ack_transmit"
	// CommitVisibilityDecision is the commit/visibility decision boundary.
	CommitVisibilityDecision Name = "commit.visibility_decision"
	// Apply is the operation application boundary.
	Apply Name = "apply"
	// ClientReply is the client reply boundary.
	ClientReply Name = "client.reply"
	// EpochPersistence is the epoch persistence boundary.
	EpochPersistence Name = "epoch.persistence"
	// CheckpointPublication is the checkpoint publication boundary.
	CheckpointPublication Name = "checkpoint.publication"
	// JournalTrim is the journal trimming boundary.
	JournalTrim Name = "journal.trim"
)

// StandardNames returns a fresh list of registered names in protocol order.
// Hooks must document their precise before/after placement when instrumented.
func StandardNames() []Name {
	return []Name{
		OperationAdmission, JournalAppend, LocalSyncCompletion, PartnerReceipt,
		PartnerACKTransmit, CommitVisibilityDecision, Apply, ClientReply,
		EpochPersistence, CheckpointPublication, JournalTrim,
	}
}

// NFSDevReusePointer precedes nfsdev's durable write of workspaces/REUSE, the
// pointer to the workspace the next start reuses (task dc5). An error
// returned here fails the open. It is not a point of the store, so it is not
// in StorageNames.
const NFSDevReusePointer Name = "nfsdev.reuse-pointer"

// The steps of the torn tail repair (task 9c5, docs/design/Torn-tail-repair.md):
// an operator command, so they are not in StorageNames either. An error returned
// at one ends the command there.
const (
	// RepairSynced follows the sync of the journal, before it is read again.
	RepairSynced Name = "repair.synced"
	// RepairEvidenceWritten is hit once after the evidence directories are made
	// and then for each of the two files under its temporary and its final name.
	RepairEvidenceWritten Name = "repair.evidence-written"
	// RepairEvidenceSynced: the evidence is durable, the journal unchanged.
	RepairEvidenceSynced Name = "repair.evidence-synced"
	// RepairTruncated: a truncate has succeeded, nothing is synced yet.
	RepairTruncated Name = "repair.truncated"
	// RepairDone: the cut is durable and the journal was read once more.
	RepairDone Name = "repair.done"
)

func known(name Name) bool {
	switch name {
	case NFSDevReusePointer, RepairSynced, RepairEvidenceWritten, RepairEvidenceSynced, RepairTruncated, RepairDone:
		return true
	case OperationAdmission, JournalAppend, LocalSyncCompletion, PartnerReceipt,
		PartnerACKTransmit, CommitVisibilityDecision, Apply, ClientReply,
		EpochPersistence, CheckpointPublication, JournalTrim:
		return true
	}
	for _, n := range storageNames {
		if n == name {
			return true
		}
	}
	return false
}

// Storage crash points (docs/design/Storage-core-S4-plan.md 4.1, 4.2 and
// 4.4, task a65). The apply names mirror apply.Boundary ("apply." plus the
// boundary); the storage names are the store's own points. The store hits
// them through storage.Config.Failpoints, which production leaves nil; only
// a NewForTesting registry can enable one. Storage points honour Block,
// Sleep and Crash; they ignore a returned error, except IndexKeep.
const (
	ApplyBeforeApply    Name = "apply.before_apply"
	ApplyAfterApply     Name = "apply.after_apply"
	ApplyEffectsDurable Name = "apply.effects_durable"
	ApplyImageDurable   Name = "apply.image_durable"
	ApplyBeforePublish  Name = "apply.before_publish"
	ApplyAfterRename    Name = "apply.after_rename"
	ApplyAppliedDurable Name = "apply.applied_durable"
	// StorageOverlayBuilt follows a local apply's checked overlay, before
	// the first physical change.
	StorageOverlayBuilt Name = "storage.apply-overlay-built"
	// StoragePayloadWritten follows a write's pwrite, before its checksums.
	StoragePayloadWritten Name = "storage.payload-written"
	// StorageSumUpdated follows the checksum update of a write.
	StorageSumUpdated Name = "storage.sum-updated"
	// StorageApplyMerged follows the merge of the overlay into the layer.
	StorageApplyMerged Name = "storage.apply-merged"
	// StorageCut follows cut K (committer, under the store mutex).
	StorageCut Name = "storage.cut"
	// StorageCommitPages lies inside C4's index transaction, before its meta
	// record is put. bbolt writes nothing until the transaction ends, so on
	// the disk this is the same state as at StorageCommitFlushed.
	StorageCommitPages Name = "storage.commit-pages"
	// StorageCommitMeta follows the bbolt commit of C4.
	StorageCommitMeta Name = "storage.commit-meta"
	// StorageCommitReread follows C5's reread of the record.
	StorageCommitReread Name = "storage.commit-reread"
	// StorageLayerDropped follows C6, under the store mutex.
	StorageLayerDropped Name = "storage.layer-dropped"
	// StorageHardLimitWait precedes the worker's wait at the hard limit.
	StorageHardLimitWait Name = "storage.hard-limit-wait"
	// StorageIndexReset precedes the removal of index.db at every start.
	StorageIndexReset Name = "storage.index-reset"
	// StorageIndexKeep is the stale-index mutant: an error returned here
	// keeps index.db instead of removing it. Never enabled outside the
	// harness's mutant test.
	StorageIndexKeep Name = "storage.index-keep"
	// ReservationBeforeRemove precedes the unlink of a reservation file: an
	// unfinished one at start (task f65), one nothing needs any more after
	// its create or at start (task vb5). An error here refuses a start for
	// an unfinished file and keeps any other one until the next start.
	ReservationBeforeRemove Name = "storage.reservation-before-remove"
	// ReservationAfterRemove follows that unlink, before the directory
	// sync; an error here has the same effect.
	ReservationAfterRemove Name = "storage.reservation-after-remove"
	// ReservationDirSynced follows the directory sync that makes a new
	// reservation file and every removal before it durable (task vb5): in
	// reserve, before the create's first frame, and at start.
	ReservationDirSynced Name = "storage.reservation-dir-synced"
	// Files the store creates outside the journal (task g65; inventory in
	// docs/design/Storage-crash-harness.md). All follow the step they name.
	// StorageFormatMarker follows a root's format.json (hit 1 data, 2 journal).
	StorageFormatMarker Name = "storage.format-marker"
	// StorageFormatDirs follows a root's directories, before the root sync.
	StorageFormatDirs Name = "storage.format-dirs"
	// StorageIndexCreated follows the creation of a fresh index.db.
	StorageIndexCreated Name = "storage.index-created"
	// StorageObjectDir follows an object's directories and their syncs.
	StorageObjectDir Name = "storage.object-dir"
	// StorageObjectIdentity follows an object's identity.json and dir sync.
	StorageObjectIdentity Name = "storage.object-identity"
	// StorageObjectPayload follows the creation (or reset) of a payload,
	// before its sync.
	StorageObjectPayload Name = "storage.object-payload"
	// StoragePayloadUnlinked follows the unlink of a reclaimed payload,
	// before the directory sync.
	StoragePayloadUnlinked Name = "storage.payload-unlinked"

	// Storage step S5 (docs/design/Storage-core-S5-plan.md 6.3, task k55
	// part 1), reached only with storage.Config.Reuse on.

	// StorageCommitFlushed follows C1: the interval's payload files are
	// fsynced, the index not yet written.
	StorageCommitFlushed Name = "storage.commit-flushed"
	// StorageCommitTailCovered follows C2's check of the journal mark.
	StorageCommitTailCovered Name = "storage.commit-tail-covered"
	// RecoverIndexOpened follows R1: the kept index is open, its record
	// read and checked against the store's identity.
	RecoverIndexOpened Name = "recover.index-opened"
	// RecoverIndexPass follows the index part of the pass (D11) at open.
	RecoverIndexPass Name = "recover.index-pass"
	// RecoverAnchored follows R2: the journal read and verified from the
	// anchor (genesis while the floor is none).
	RecoverAnchored Name = "recover.anchored"
	// RecoverThroughChecked follows R3: the record's mark found in the
	// journal with the same reference and chain digest.
	RecoverThroughChecked Name = "recover.through-checked"
	// RecoverAuthorized follows R4.
	RecoverAuthorized Name = "recover.authorized"
	// RecoverSuffixMeasured follows R5.
	RecoverSuffixMeasured Name = "recover.suffix-measured"
	// RecoverRedoWrite follows the redo of one selected effect (R7).
	RecoverRedoWrite Name = "recover.redo-write"
	// RecoverRedoCommitted follows R8, the one commit at the journal end.
	RecoverRedoCommitted Name = "recover.redo-committed"
	// RecoverServing precedes R9: the reused store is handed to the
	// service.
	RecoverServing Name = "recover.serving"
	// RecoverTrustIndex is the trusted-checkpoint mutant: an error returned
	// here skips R3 and the index pass (a stale or corrupt record is then
	// trusted). Never enabled outside the harness's mutant tests.
	RecoverTrustIndex Name = "recover.trust-index"

	// Storage step S6 (docs/design/Storage-core-S5-plan.md 6.3, task k55
	// part 2).

	// StorageCommitFloorChosen follows C3: the record's floor and next
	// floor are chosen (reached with Reuse on, also with Trim off).
	StorageCommitFloorChosen Name = "storage.commit-floor-chosen"

	// Storage step S6 (task k55 part 2): T2, the trim after a verified
	// commit, per segment it unlinks behind the committed floor (reached
	// with Reuse and Trim on).

	// StorageTrimBeforeUnlink precedes the unlink of a closed segment.
	StorageTrimBeforeUnlink Name = "storage.trim-before-unlink"
	// StorageTrimUnlinked follows the unlink, before the directory sync.
	StorageTrimUnlinked Name = "storage.trim-unlinked"
	// StorageTrimDirSynced follows the directory sync of that unlink.
	StorageTrimDirSynced Name = "storage.trim-dir-synced"

	// Storage step S6b (task m65, docs/design/Storage-core-S6b-plan.md
	// sections 2 and 3): the guard of a floored volume.

	// StorageGuardPut follows the guard put of a start whose kept record
	// names a floor: s6b-open and s6b-epoch are durable, before the writer
	// appends any frame and before any redo write (U6, U6b).
	StorageGuardPut Name = "storage.guard-put"
	// StorageCloseCommitted follows the clean-stop commit (U4): with an
	// empty suffix it deleted the guard, else it kept it.
	StorageCloseCommitted Name = "storage.close-committed"
	// StorageGuardSkip is the S6a switch of the upgrade cases: an error
	// returned here makes the store act as an S6a binary, which neither
	// reads nor writes the guard. Never enabled outside the harness.
	StorageGuardSkip Name = "storage.guard-skip"
	// RecoverJournalSynced follows J0 (S6b): every segment that may hold a
	// frame after the kept record's mark, and the journal directory, are
	// synced, before the start reads any frame. Every start runs it, and the
	// rebuild after a refused reuse once more (gc5). An error returned here
	// fails the start (in-process power-cut tests).
	RecoverJournalSynced Name = "recover.journal-synced"
	// The durable L0 of a floored redo (S6b commit 5, plan section 2
	// steps 3-5). An error returned at any of them fails the start.
	// RecoverL0Scanned follows the stat of every object of the plan (Lpass).
	RecoverL0Scanned Name = "recover.l0-scanned"
	// RecoverL0Pages is inside the first pass's L0 transaction, before its
	// commit.
	RecoverL0Pages Name = "recover.l0-pages"
	// RecoverL0Committed follows that transaction's (synced) commit.
	RecoverL0Committed Name = "recover.l0-committed"
	// RecoverL0Reread follows the byte-for-byte reread of the bucket.
	RecoverL0Reread Name = "recover.l0-reread"
	// RecoverL0Reused follows a later pass's raise of the pass counter.
	RecoverL0Reused Name = "recover.l0-reused"
	// RecoverPayloadRecreated follows tightened rule 1a's recreation of
	// an empty payload in a floored redo (S6b commit 6, F2).
	RecoverPayloadRecreated Name = "recover.payload-recreated"
	// StorageTruncateCut sits between a payload Truncate's f.Truncate and
	// its sums' writeGroups, down and up (S6b commit 7, E3, T1, T2), and in
	// the reset before a floored redo's Write past the end (T2, task db5).
	StorageTruncateCut Name = "storage.truncate-cut"
	// RecoverTornMerged follows a floored redo's acceptance of a block
	// that failed its sums, before the pwrite (S6b commit 7, A1).
	RecoverTornMerged Name = "recover.torn-merged"
	// RecoverUnverifiedReported follows the log of a floored redo's total,
	// before the redo commit (S6b commit 7, K1b).
	RecoverUnverifiedReported Name = "recover.unverified-reported"
)

var storageNames = []Name{
	ApplyBeforeApply, ApplyAfterApply, ApplyEffectsDurable, ApplyImageDurable,
	ApplyBeforePublish, ApplyAfterRename, ApplyAppliedDurable,
	StorageOverlayBuilt, StoragePayloadWritten, StorageSumUpdated, StorageApplyMerged,
	StorageCut, StorageCommitPages, StorageCommitMeta, StorageCommitReread,
	StorageLayerDropped, StorageHardLimitWait, StorageIndexReset, StorageIndexKeep,
	ReservationBeforeRemove, ReservationAfterRemove, ReservationDirSynced,
	StorageFormatMarker, StorageFormatDirs, StorageIndexCreated,
	StorageObjectDir, StorageObjectIdentity, StorageObjectPayload, StoragePayloadUnlinked,
	StorageCommitFlushed, StorageCommitTailCovered,
	RecoverIndexOpened, RecoverIndexPass, RecoverAnchored, RecoverThroughChecked, RecoverAuthorized,
	RecoverSuffixMeasured, RecoverRedoWrite, RecoverRedoCommitted, RecoverServing, RecoverTrustIndex,
	StorageCommitFloorChosen,
	StorageTrimBeforeUnlink, StorageTrimUnlinked, StorageTrimDirSynced,
	StorageGuardPut, StorageCloseCommitted, StorageGuardSkip,
	RecoverJournalSynced,
	RecoverL0Scanned, RecoverL0Pages, RecoverL0Committed, RecoverL0Reread, RecoverL0Reused,
	RecoverPayloadRecreated, StorageTruncateCut, RecoverTornMerged, RecoverUnverifiedReported,
}

// StorageNames returns a fresh list of the storage crash points, apply
// boundaries first, then in the order a command and a commit reach them.
func StorageNames() []Name { return append([]Name(nil), storageNames...) }
