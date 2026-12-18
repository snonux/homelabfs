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

func known(name Name) bool {
	switch name {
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
	// StorageCommitPages follows C4's page writes, before the meta record.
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
	// ReservationBeforeRemove precedes the unlink of an unfinished
	// reservation file at start (task f65); an error here refuses the start.
	ReservationBeforeRemove Name = "storage.reservation-before-remove"
	// ReservationAfterRemove follows that unlink, before the directory
	// sync; an error here refuses the start.
	ReservationAfterRemove Name = "storage.reservation-after-remove"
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
)

var storageNames = []Name{
	ApplyBeforeApply, ApplyAfterApply, ApplyEffectsDurable, ApplyImageDurable,
	ApplyBeforePublish, ApplyAfterRename, ApplyAppliedDurable,
	StorageOverlayBuilt, StoragePayloadWritten, StorageSumUpdated, StorageApplyMerged,
	StorageCut, StorageCommitPages, StorageCommitMeta, StorageCommitReread,
	StorageLayerDropped, StorageHardLimitWait, StorageIndexReset, StorageIndexKeep,
	ReservationBeforeRemove, ReservationAfterRemove,
	StorageFormatMarker, StorageFormatDirs, StorageIndexCreated,
	StorageObjectDir, StorageObjectIdentity, StorageObjectPayload, StoragePayloadUnlinked,
}

// StorageNames returns a fresh list of the storage crash points, apply
// boundaries first, then in the order a command and a commit reach them.
func StorageNames() []Name { return append([]Name(nil), storageNames...) }
