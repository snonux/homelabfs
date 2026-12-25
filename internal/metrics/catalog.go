package metrics

// section is a family group of Observability.md, in document order. Families
// of sectionHealth are never dropped; under the series budget or the reply
// bound the others are dropped whole, last catalog entry first, so placement
// goes before the volume's use, that before retention, retention before frontiers, frontiers
// before the history use, that before readiness (Observability.md, "Series budget").
type section uint8

const (
	sectionHealth section = iota + 1
	sectionReadiness
	sectionHistory
	sectionFrontier
	sectionRetention
	sectionUsage
	sectionPlacement
)

type spec struct {
	name    string
	typ     Type
	section section
	bridge  bool // written only by the textfile bridge, never by a daemon reply
	help    string
}

// Family names, used by the collectors.
const (
	famBuildInfo        = "homelabfs_build_info"
	famUp               = "homelabfs_up"
	famSnapshotAge      = "homelabfs_snapshot_age_seconds"
	famOperationAge     = "homelabfs_operation_age_seconds"
	famFrontendServing  = "homelabfs_frontend_serving"
	famGuestRefused     = "homelabfs_csi_guest_refused"
	famDropped          = "homelabfs_metrics_dropped_series_total"
	famScrapeSuccess    = "homelabfs_scrape_success"
	famBridgeLastRun    = "homelabfs_bridge_last_run_timestamp_seconds"
	famReadiness        = "homelabfs_readiness"
	famAdminState       = "homelabfs_admin_state"
	famRestartPhase     = "homelabfs_restart_phase"
	famRestartHold      = "homelabfs_restart_hold"
	famPhaseSeconds     = "homelabfs_restart_phase_seconds"
	famOperatorNeeded   = "homelabfs_operator_needed"
	famFrontierSeq      = "homelabfs_frontier_sequence"
	famFrontierSerial   = "homelabfs_frontier_serial"
	famFrontierKnown    = "homelabfs_frontier_known"
	famGapSlots         = "homelabfs_frontier_gap_slots"
	famGapSequence      = "homelabfs_frontier_gap_sequence"
	famAuthorityChanges = "homelabfs_authority_changes_total"
	famCoverageSeq      = "homelabfs_source_coverage_sequence"
	famCoverageStreams  = "homelabfs_source_coverage_streams"
	famAcceptances      = "homelabfs_source_acceptances"
	famOldestSeq        = "homelabfs_retention_oldest_sequence"
	famOldestAge        = "homelabfs_retention_oldest_age_seconds"
	famRetained         = "homelabfs_retention_retained_bytes"
	famReclaimable      = "homelabfs_retention_reclaimable_bytes"
	famBlocked          = "homelabfs_retention_blocked_streams"
	famReasons          = "homelabfs_retention_reasons"
	famPins             = "homelabfs_retention_pins"
	famBacklog          = "homelabfs_replica_backlog_bytes"
	famLagFrames        = "homelabfs_replica_lag_frames"
	famLagBytes         = "homelabfs_replica_lag_bytes"
	famLagStreams       = "homelabfs_replica_lag_streams"
	famLagCauses        = "homelabfs_replica_lag_causes"
	famSurveyKnown      = "homelabfs_replica_survey_known"
	famAdmissionLevel   = "homelabfs_admission_level"
	famQueueBytes       = "homelabfs_sender_queue_bytes"
	famQueueLimit       = "homelabfs_sender_queue_limit_bytes"
	famDataset          = "homelabfs_journal_dataset_bytes"
	famJournalsLeft     = "homelabfs_journals_left"
	famRequests         = "homelabfs_original_requests_total"
	famWindowRequests   = "homelabfs_placement_window_requests"
	famWindowComplete   = "homelabfs_placement_window_complete"
	famIncomplete       = "homelabfs_placement_incomplete_total"
	famDedupEntries     = "homelabfs_placement_dedup_entries"
	famDedupLimit       = "homelabfs_placement_dedup_limit"
	famRejected         = "homelabfs_placement_summaries_rejected_total"
	famConfirmations    = "homelabfs_placement_confirmations"
	famPreferred        = "homelabfs_placement_preferred_owner"

	famHistoryUse               = "homelabfs_history_use"
	famHistoryGrowthLimit       = "homelabfs_history_growth_limit"
	famHistoryLimit             = "homelabfs_history_limit"
	famHistoryFirstLimit        = "homelabfs_history_first_limit"
	famUnreclaimableOrphans     = "homelabfs_unreclaimable_orphans"
	famUsedBytes                = "homelabfs_used_bytes"
	famDiskBytes                = "homelabfs_disk_bytes"
	famHistoryDiskBytes         = "homelabfs_history_disk_bytes"
	famDiskAge                  = "homelabfs_disk_age_seconds"
	famUnreclaimableOrphanBytes = "homelabfs_unreclaimable_orphan_bytes"
)

// catalog is every family HomelabFS exposes, in Observability.md order.
// homelabfs_admission_reasons is specified but absent until retention grows a
// typed reason code, so it is not listed.
var catalog = []spec{
	{famBuildInfo, Gauge, sectionHealth, false, "Build identity of the daemon serving the volume."},
	{famUp, Gauge, sectionHealth, false, "Liveness of the daemon serving the volume."},
	{famSnapshotAge, Gauge, sectionHealth, false, "Age of the published snapshot the exposition was built from."},
	{famOperationAge, Gauge, sectionHealth, false, "Time the volume's worker has been in its present operation, 0 when idle."},
	{famFrontendServing, Gauge, sectionHealth, false, "1 when the NFS front end listens and its authority admits volume calls."},
	{famGuestRefused, Gauge, sectionHealth, false, "1 when the last CSI Stage was refused because its guest was not proved to be the observed VM."},
	{famDropped, Counter, sectionHealth, false, "Series not emitted from this volume's reply because of a bound."},
	{famScrapeSuccess, Gauge, sectionHealth, true, "1 when the volume's metrics call succeeded and passed the bridge merge checks."},
	{famBridgeLastRun, Gauge, sectionHealth, true, "Unix time the bridge wrote this node's textfile."},
	{famReadiness, Gauge, sectionReadiness, false, "Readiness conditions of the volume's closure (recovery.Status.Readiness), and whether the node admits serving."},
	{famAdminState, Gauge, sectionReadiness, false, "One-hot admin state of the volume's closure."},
	{famRestartPhase, Gauge, sectionReadiness, false, "One-hot restart phase of the volume's closure."},
	{famRestartHold, Gauge, sectionReadiness, false, "One-hot restart hold of the volume's closure."},
	{famPhaseSeconds, Gauge, sectionReadiness, false, "Time since the current restart phase or hold was entered."},
	{famOperatorNeeded, Gauge, sectionReadiness, false, "1 when the closure is held NEEDS_OPERATOR or QUARANTINED."},
	{famHistoryUse, Gauge, sectionHistory, false, "Use of a history limit, with the releases and reclaims the volume still owes."},
	{famHistoryGrowthLimit, Gauge, sectionHistory, false, "Use at which the volume refuses commands that grow it."},
	{famHistoryLimit, Gauge, sectionHistory, false, "History limit a restart of the volume enforces."},
	{famHistoryFirstLimit, Gauge, sectionHistory, false, "One-hot history limit closest to where growing stops."},
	{famUnreclaimableOrphans, Gauge, sectionHistory, false, "Removed files that keep their space because the history has no room for their reclaim."},
	{famUnreclaimableOrphanBytes, Gauge, sectionHistory, false, "Logical bytes of the unreclaimable orphans."},
	{famFrontierSeq, Gauge, sectionFrontier, false, "Received or durable origin sequence of the origin's open stream on this node."},
	{famFrontierSerial, Gauge, sectionFrontier, false, "Minimum known slot serial of the frontier under the current authority and sequencer."},
	{famFrontierKnown, Gauge, sectionFrontier, false, "0 when the frontier is unknown or under another authority or sequencer."},
	{famGapSlots, Gauge, sectionFrontier, false, "Serial difference between two known frontiers of one authority and sequencer."},
	{famGapSequence, Gauge, sectionFrontier, false, "Received minus durable frames of the origin's open stream (RAM only)."},
	{famAuthorityChanges, Counter, sectionFrontier, false, "Changes of the node's verified authority and sequencer."},
	{famCoverageSeq, Gauge, sectionFrontier, false, "Minimum durable source coverage over the origin's covered streams."},
	{famCoverageStreams, Gauge, sectionFrontier, false, "Distinct (stream, holder) source coverage entries of the origin."},
	{famAcceptances, Gauge, sectionFrontier, false, "Retained memory acceptances named by this node's frontier records."},
	{famOldestSeq, Gauge, sectionRetention, false, "Minimum oldest retained sequence over the origin's streams."},
	{famOldestAge, Gauge, sectionRetention, false, "Maximum age of the oldest retained frame over the origin's streams."},
	{famRetained, Gauge, sectionRetention, false, "Retained journal bytes of the origin's streams."},
	{famReclaimable, Gauge, sectionRetention, false, "Reclaimable journal bytes of the origin's streams."},
	{famBlocked, Gauge, sectionRetention, false, "Streams of the origin whose reclamation is blocked."},
	{famReasons, Gauge, sectionRetention, false, "Retention reasons by category; unknown=true is blocking evidence."},
	{famPins, Gauge, sectionRetention, false, "Active retention pins by surveyed category."},
	{famBacklog, Gauge, sectionRetention, false, "Bytes awaiting the replica, summed over its incarnations."},
	{famLagFrames, Gauge, sectionRetention, false, "Frames the replica is behind on the origin's streams; absent with an UNKNOWN entry."},
	{famLagBytes, Gauge, sectionRetention, false, "Bytes the replica is behind on the origin's streams; absent with an UNKNOWN entry."},
	{famLagStreams, Gauge, sectionRetention, false, "Replica lag entries of the origin's streams per R12 state."},
	{famLagCauses, Gauge, sectionRetention, false, "Replica lag entries of the origin's streams carrying the cause."},
	{famSurveyKnown, Gauge, sectionRetention, false, "0 when the D9 holder survey is absent."},
	{famAdmissionLevel, Gauge, sectionRetention, false, "One-hot admission backpressure level."},
	{famQueueBytes, Gauge, sectionRetention, false, "Bytes in the replica's async sender queue."},
	{famQueueLimit, Gauge, sectionRetention, false, "Hard limit of the replica's async sender queue."},
	{famDataset, Gauge, sectionRetention, false, "Journal dataset capacity fields from the daemon's own statfs and configuration."},
	{famJournalsLeft, Gauge, sectionRetention, false, "Journals that still fit within the bound before trims or new work stop."},
	{famUsedBytes, Gauge, sectionUsage, false, "Logical bytes of the volume that count against its budget."},
	{famDiskBytes, Gauge, sectionUsage, false, "Disk space of the volume's directories at the last look, without the journal's history."},
	{famHistoryDiskBytes, Gauge, sectionUsage, false, "Disk space of the journal's history at the last look."},
	{famDiskAge, Gauge, sectionUsage, false, "Age of the last look at the disk space, when the snapshot was taken."},
	{famRequests, Counter, sectionPlacement, false, "Original requests counted at this daemon's frontend."},
	{famWindowRequests, Gauge, sectionPlacement, false, "Requests of the origin in the last closed complete five-minute window."},
	{famWindowComplete, Gauge, sectionPlacement, false, "1 when the origin's last closed window summary is complete."},
	{famIncomplete, Counter, sectionPlacement, false, "Placement windows marked incomplete, by reason."},
	{famDedupEntries, Gauge, sectionPlacement, false, "Live placement deduplication identities."},
	{famDedupLimit, Gauge, sectionPlacement, false, "Placement deduplication identity credit."},
	{famRejected, Counter, sectionPlacement, false, "Placement summaries rejected at the collector, by reason."},
	{famConfirmations, Gauge, sectionPlacement, false, "Successive confirming rounds for the current placement candidate."},
	{famPreferred, Gauge, sectionPlacement, false, "One-hot installed preferred owner."},
}

var catalogIndex = func() map[string]int {
	m := make(map[string]int, len(catalog))
	for i, s := range catalog {
		m[s.name] = i
	}
	return m
}()
