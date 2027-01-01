package admin

import (
	"context"
	"encoding/json"
)

// lagOperation is the opt-in replication lag observation (R21). Without a
// Config.ReplicationLag hook, the default, it is an unrecognized operation
// exactly as before: denied and audited like every other unknown name.
const lagOperation = "replication-lag"

// ReplicationLag is the async delivery observation of one node (R21;
// Replication-protocol.md D6): one entry per (replica lifetime, held stream),
// never a scalar maximum. Converged means every entry is CURRENT and nothing
// is owed; it is the only zero lag. CURRENT and Converged are durable
// checkpoint facts, not liveness: a replica that went away after reaching
// CURRENT stays CURRENT until something new is owed. Disconnected lists only
// sessions that failed or could not be opened in the last uncut pass.
// CutPasses counts passes cut by the pass deadline; LastPassCut marks the
// entries as from an earlier pass. Stopped names the local failure that ended
// the delivery loop, if any. It is local observation, not distributed
// readiness evidence, and grants nothing. One reply holds roughly 35-40
// entries before the 16 KiB admin frame refuses it.
type ReplicationLag struct {
	Enabled      bool     `json:"enabled"`
	Passes       uint64   `json:"passes"`
	CutPasses    uint64   `json:"cut_passes"`
	LastPassCut  bool     `json:"last_pass_cut"`
	Converged    bool     `json:"converged"`
	Stopped      string   `json:"stopped,omitempty"`
	Disconnected []string `json:"disconnected"`
	// DisconnectedOmitted counts those that did not fit.
	DisconnectedOmitted int        `json:"disconnected_omitted,omitempty"`
	Throttled           int        `json:"throttled"`
	Released            int        `json:"released"`
	Entries             []LagEntry `json:"entries"`
	// Omitted counts entries that did not fit. An observer that cuts the
	// entries keeps those that are not CURRENT.
	Omitted int `json:"omitted,omitempty"`
	// AdmissionFull counts the requests that A denied since the authority was installed
	// because its admission budget had no room.
	AdmissionFull uint64      `json:"admission_full,omitempty"`
	Retention     *Retention  `json:"retention,omitempty"`
	Ledger        *Ledger     `json:"ledger,omitempty"`
	Retirement    *Retirement `json:"retirement,omitempty"`
	// Copies are the copies of other nodes' streams on which this node does not rest, on
	// every node and whatever its keys are; CopiesOmitted counts those that did not fit.
	Copies        []RefusedCopy `json:"refused_copies,omitempty"`
	CopiesOmitted int           `json:"refused_copies_omitted,omitempty"`
	// EarlierUnknown is why this node does not know every earlier journal of its own: Entries lack those then.
	EarlierUnknown string     `json:"earlier_unknown,omitempty"`
	Etcd           *EtcdWatch `json:"etcd,omitempty"`
	EtcdGate       *EtcdGate  `json:"etcd_gate,omitempty"`
	// NotInstalled is there with all_origin_takeover while no authority is installed.
	NotInstalled *NotInstalled `json:"not_installed,omitempty"`
	// Marked are the journals on this node's disk that have the note of a loss or a mark, the
	// marks first and then the newest; MarkedOmitted counts those that did not fit, and
	// MarkedUnread is why the notes could not be read.
	Marked        []MarkedJournal `json:"marked_journals,omitempty"`
	MarkedOmitted int             `json:"marked_journals_omitted,omitempty"`
	MarkedUnread  string          `json:"marked_journals_unread,omitempty"`
	// Takeover is there with all_origin_takeover, also at a node that serves.
	Takeover *Takeover `json:"takeover,omitempty"`
	// Transactions is there on a node that joins transactions and writes in one order
	// (all_origin_transactions).
	Transactions *Transactions `json:"transactions,omitempty"`
}

// Transactions is what holds the one order of transactions and writes at this node
// (docs/spec/Transactions/06-one-order-joining.md, item 8, W1). PartnerWait is there on the
// sequencer while a write of its own waits for the owner partner, and with it every write behind.
// PartnerPin is there on the owner partner while it keeps its copy of the sequencer's journal.
// Restart is why this node waits for what only a new start of it ends; then PartnerWait is not there.
// Off is there on the sequencer if no transaction begins any more before a new authority, and says whether the writes of others go on.
type Transactions struct {
	PartnerWait *PartnerWait `json:"partner_wait,omitempty"`
	PartnerPin  *PartnerPin  `json:"partner_pin,omitempty"`
	Restart     string       `json:"restart,omitempty"`
	Off         string       `json:"off,omitempty"`
}

// PartnerWait names the open slot, since when the sequencer sees it open, and the node of the
// partner. Why is what holds the sequencer's own origin up, if anything does. Needs says where to look.
type PartnerWait struct {
	State     string `json:"state"`
	Authority string `json:"authority"`
	Slot      uint64 `json:"slot"`
	Since     string `json:"since"`
	Partner   string `json:"partner"`
	Why       string `json:"why,omitempty"`
	Needs     string `json:"needs"`
}

// PartnerPin is what the partner keeps of its copy of StreamJournal: all from frame From on, zero
// for the whole copy, which is Bytes against the bound Limit. State is PIN, or PIN_FULL: then the
// partner takes no further frame of that journal, and in the end every write waits. Why says what
// is kept and what ends it, Needs is there with PIN_FULL.
type PartnerPin struct {
	State         string `json:"state"`
	StreamJournal string `json:"stream_journal"`
	From          uint64 `json:"from"`
	Bytes         int64  `json:"bytes"`
	Limit         int64  `json:"limit"`
	Why           string `json:"why"`
	Needs         string `json:"needs,omitempty"`
}

// MarkedJournal is one journal, own or a copy, whose end journal-repair-tail leaves as it is
// (docs/spec/Checkpoints-W3-daemon-retention.md, "What is whole is sent" and "An own journal
// that is short"). Mark is "loss" for the note that a daemon or the command wrote because
// this disk lost frames or may have, and "short" for an operator's mark of an own journal,
// which ended at EndsAt then. When is the mark's own time, or for a note the time its file was
// last written. Why is the text of the note, cut. It is read from the disk at each request.
type MarkedJournal struct {
	StreamOrigin  string `json:"stream_origin"`
	StreamJournal string `json:"stream_journal"`
	Mark          string `json:"mark"`
	When          string `json:"when"`
	Why           string `json:"why"`
	EndsAt        uint64 `json:"ends_at,omitempty"`
}

// NotInstalled is why a node with all_origin_takeover runs without an authority
// (docs/spec/Replication-protocol-W1-config.md, "Not installed"). It serves nothing, and
// nothing here opens anything. Reason has been the same from Since on, Error is its text. Floor
// is the startup floor (P3), which the node goes on completing. WaitingSince and
// WaitingSeconds, of the monotonic clock of this launch, are there while no grant read was
// answered, with the LastError of one. BlockedAttempts counts takeover attempts of which a
// stored answer cannot be read. Also is what holds the node beside Reason, AlsoOmitted what did
// not fit, and Needs what a person does (docs/spec/Takeover/15-the-status-of-a-takeover.md).
type NotInstalled struct {
	Reason          string     `json:"reason"`
	Since           string     `json:"since"`
	Error           string     `json:"error,omitempty"`
	Needs           string     `json:"needs,omitempty"`
	Also            []HeldAlso `json:"also,omitempty"`
	AlsoOmitted     int        `json:"also_omitted,omitempty"`
	Floor           string     `json:"floor"`
	WaitingSince    string     `json:"waiting_since,omitempty"`
	WaitingSeconds  uint64     `json:"waiting_seconds,omitempty"`
	LastError       string     `json:"last_error,omitempty"`
	BlockedAttempts int        `json:"blocked_attempts,omitempty"`
}

// HeldAlso is one more thing that holds a node without an authority, or what stopped one that has one.
type HeldAlso struct {
	Reason string `json:"reason"`
	Error  string `json:"error"`
	Needs  string `json:"needs"`
}

// Takeover is what a node knows of the takeover attempts that stopped its gates
// (docs/spec/Takeover/15-the-status-of-a-takeover.md). It is for a person: it opens nothing, ends
// no attempt and starts none. Restart is there while this process can never be A again. Stopped is
// there while an authority is installed that this node may not act under any more: not_installed,
// which would say why, is not there then.
type Takeover struct {
	Stopped         *HeldAlso         `json:"stopped,omitempty"`
	Attempts        []TakeoverAttempt `json:"attempts"`
	AttemptsOmitted int               `json:"attempts_omitted,omitempty"`
	Restart         string            `json:"restart,omitempty"`
	// Controller is there with the keys of a controller: what this node itself does as one.
	Controller *TakeoverController `json:"controller,omitempty"`
	// Loaded is what this launch read at its start and holds on to, whatever stands in the files by now.
	Loaded *TakeoverLoaded `json:"loaded,omitempty"`
}

// TakeoverLoaded is the volume of this daemon, the SHA-256 of the static cluster file, and the launch of the guest if the daemon has the keys of a fence. The
// command fence-statement asks for it.
type TakeoverLoaded struct {
	Volume           string `json:"volume_id"`
	ClusterSHA256    string `json:"cluster_sha256"`
	VM               string `json:"vm,omitempty"`
	GuestIncarnation string `json:"guest_incarnation,omitempty"`
	GuestLaunch      string `json:"guest_launch,omitempty"`
}

// TakeoverController is the controller of this node and the last attempt over its volume that began here
// (docs/spec/Takeover/18-building-the-controller.md, "9e"). It waits for no disk and for no etcd. State is NO_ATTEMPT,
// LOG_UNREADABLE (then Directory is the one to look at, if it is one), or that of the attempt; Since is when it became that, or
// when this launch first saw it. Runs says that this process goes on with it by itself, and Over that nobody ever does. Stopped are
// the nodes whose old authority the attempt has stopped or may have; Reserved says that etcd has its reservation or may have it,
// which ends the etcd gate of every node. LastError is of the last call that failed, also if a later
// one went well. Command is one that is at work, since CommandSince.
type TakeoverController struct {
	State        string   `json:"state"`
	Attempt      string   `json:"attempt,omitempty"`
	Step         string   `json:"step,omitempty"`
	Since        string   `json:"since,omitempty"`
	Runs         bool     `json:"runs"`
	Over         bool     `json:"over"`
	Detail       string   `json:"detail,omitempty"`
	Stopped      []string `json:"stopped,omitempty"`
	Reserved     bool     `json:"reserved,omitempty"`
	LastError    string   `json:"last_error,omitempty"`
	LastErrorAt  string   `json:"last_error_at,omitempty"`
	Directory    string   `json:"directory,omitempty"`
	Command      string   `json:"command,omitempty"`
	CommandSince string   `json:"command_since,omitempty"`
	Needs        string   `json:"needs,omitempty"`

	Approval *TakeoverApproval `json:"approval,omitempty"`
}

// TakeoverApproval is a file that a person has to write before the attempt goes on, for exactly this launch of this guest. File is
// below all_origin_takeover_fence_dir. Stop is false as long as the fence broker is only asked what it recorded.
type TakeoverApproval struct {
	File        string `json:"file"`
	Number      int    `json:"number"`
	VM          string `json:"vm"`
	Node        string `json:"node"`
	Incarnation string `json:"incarnation"`
	Launch      string `json:"launch"`
	Stop        bool   `json:"stop"`
	Refused     string `json:"refused,omitempty"` // why the last file that is there does not count
}

// TakeoverAttempt is one attempt. Answered to Predecessors and Unreadable are from the disk, and
// Unanswered are predecessors whose gates this launch stopped for it without a stored answer.
// LastAsked is the last request of its controller in this launch, and SilentSeconds count from
// it or from the start. Controller and Reservation are what etcd said at EtcdRead, UNKNOWN
// before, and EtcdError is why it says nothing now. Refused has been the same since RefusedSince.
type TakeoverAttempt struct {
	Attempt       string   `json:"attempt"`
	Marks         []string `json:"marks,omitempty"`
	Answered      []string `json:"answered,omitempty"`
	AnsweredBy    []string `json:"answered_by,omitempty"`
	Predecessors  []string `json:"predecessors,omitempty"`
	Unanswered    []string `json:"unanswered,omitempty"`
	Unreadable    string   `json:"unreadable,omitempty"`
	LastAsked     string   `json:"last_asked,omitempty"`
	SilentSeconds uint64   `json:"silent_seconds"`
	Controller    string   `json:"controller"`
	Reservation   string   `json:"reservation"`
	EtcdRead      string   `json:"etcd_read,omitempty"`
	EtcdError     string   `json:"etcd_error,omitempty"`
	Refused       string   `json:"refused,omitempty"`
	RefusedSince  string   `json:"refused_since,omitempty"`
	Detail        string   `json:"detail,omitempty"`
	Needs         string   `json:"needs,omitempty"`
}

// EtcdWatch is what a node with all_origin_etcd_watch last saw of etcd. It admits, stops and
// proves nothing (docs/spec/Replication-protocol-W1-config.md, "Etcd watch"). State is
// UNKNOWN before the first round, ANSWERS, NO_ANSWER, NO_QUORUM (a member answers, but not
// with a quorum) or UNREADABLE (this node may not read the keys, or not understand them).
// Since is when a round first found it, Checked the end of the last round. Authority is
// UNKNOWN, NOT_INSTALLED (this node runs under none), NONE (etcd names none), SAME, OTHER or
// ALLOCATION (etcd names no other, but has an allocation that is not the one this node runs
// under), as of AuthorityRead, the last read with a quorum. Named is the hash of the OTHER
// authority or the configuration of the ALLOCATION, Epoch that of etcd's allocation.
type EtcdWatch struct {
	State          string `json:"state"`
	Since          string `json:"since"`
	Checked        string `json:"checked,omitempty"`
	Authority      string `json:"authority"`
	AuthoritySince string `json:"authority_since"`
	AuthorityRead  string `json:"authority_read,omitempty"`
	Named          string `json:"named,omitempty"`
	Epoch          uint64 `json:"epoch,omitempty"`
}

// EtcdGate is the gate of a node with all_origin_etcd_gate (docs/spec/Takeover/08-rc01-close-and-notes.md). State is
// UNCONFIRMED (never open under this authority), OPEN, CLOSED or SUPERSEDED (closed for good, an attempt began). Cause is
// what closed it last, Waits why it is not open now, Checked the last answer of etcd, Closings a count of this launch. Etcd and
// Revision are the ID of the etcd that answered then, and how far it was: etcd-accept names them.
type EtcdGate struct {
	State    string `json:"state"`
	Since    string `json:"since"`
	Checked  string `json:"checked,omitempty"`
	Etcd     string `json:"etcd,omitempty"`
	Revision int64  `json:"revision,omitempty"`
	Cause    string `json:"cause,omitempty"`
	Waits    string `json:"waits,omitempty"`
	Closings uint64 `json:"closings"`
}

// RefusedCopy is one copy that this node does not read, trim or count on, and on A a reason
// why no checkpoint is published: then the volume stops taking writes once A's view is full.
// Under the node's own stream it stands for all its copies. A copy that lost frames has all up
// to Through, and this node once confirmed those up to Confirmed. CutFrame: the beginning of
// frame Through+1 is there and waits for the whole one. Needs says what ends it, and what
// does not.
type RefusedCopy struct {
	StreamOrigin  string `json:"stream_origin"`
	StreamJournal string `json:"stream_journal"`
	Reason        string `json:"reason"`
	Through       uint64 `json:"through"`
	Confirmed     uint64 `json:"confirmed,omitempty"`
	CutFrame      bool   `json:"cut_frame,omitempty"`
	Needs         string `json:"needs,omitempty"`
}

// Retirement is what A's view gave up of the finished slots, with all_origin_retirement.
// Through is the last such slot, zero for none: the proofs of it and of every slot before
// are only in A's checkpoint, and its frames in A's journals and in its origin's.
// CopiesRead is a time since when the passes of the checkpoint producer read every frame of
// A's copies up to that slot on A's disk: on long ones each pass reads a part. It says nothing about the origin's disk, which A cannot
// see, nor about how A's disk is by now. Refused names each origin whose copy on A's disk
// is failed, in conflict, full or could not be read: as far as A knows, its slots are on
// one disk only. Omitted counts those that did not fit. LastPass is why the last pass of
// the producer failed: until one succeeds a full view answers NoSpace. Kept is why the last
// turn of the view gave nothing up, until one does; several such passes in a row count as
// failed. State is OK, WARNING(claims-kept) with Kept, WARNING(one-disk) while Refused has an entry, or
// STOPPED(contradiction) once A's view and its checkpoint differ: then A publishes and
// retires nothing any more.
type Retirement struct {
	State      string   `json:"state"`
	Through    uint64   `json:"through"`
	CopiesRead string   `json:"copies_read,omitempty"`
	Refused    []string `json:"refused"`
	Omitted    int      `json:"omitted,omitempty"`
	LastPass   string   `json:"last_pass,omitempty"`
	Kept       string   `json:"kept,omitempty"`
}

// Ledger is how full A's ledger of operation IDs and objects is, with
// all_origin_retirement. Nothing leaves it but with both keys named below: State is OK, WARNING(ledger) from 90 % on,
// and STOPPED(ledger-full) once every write is refused: for good, or, with all_origin_transactions beside
// all_origin_nameless_end, until each node has its answers (the fault WAITING(answers) names one that lacks them), or the next takeover or restart of the cluster. Without the key it is
// there only as MISSING(all_origin_retirement): the store needs it, and A publishes no
// checkpoint. MISSING(all_origin_nameless_end) and REFUSED(all_origin_nameless_end) say the
// same of a store that was made with that key, or without it, and this node has the other
// setting. A restarted A says that too, although no authority is installed. Percent is
// that of the fuller part. WithoutEffect are entries of slots that were granted and declined.
type Ledger struct {
	State         string `json:"state"`
	IDs           int    `json:"ids"`
	Objects       int    `json:"objects"`
	Limit         int    `json:"limit"`
	Percent       int    `json:"percent"`
	WithoutEffect int    `json:"without_effect"`
}

// Retention is what a node with all_origin_retention lets go of its journals
// and copies. Refused names what stops every trim; while it is not empty
// nothing is unlinked. CheckpointsBlocked counts the copies whose checkpoint
// waits until this node's own stream rolls: their creators keep every frame.
// Streams are the streams a pass looked at, Omitted those that did not fit.
type Retention struct {
	Refused            []string          `json:"refused"`
	RefusedOmitted     int               `json:"refused_omitted,omitempty"`
	CheckpointsBlocked int               `json:"checkpoints_blocked"`
	Streams            []RetentionStream `json:"streams"`
	Omitted            int               `json:"omitted,omitempty"`
	Archive            *ArchiveRoom      `json:"archive,omitempty"`
}

// ArchiveRoom says whether the file system of the journals has room for an archive of trimmed
// frames, as it was at Asked. State is OK while at least Limit is free and this node's last
// checkpoint was not refused for want of room, else FULL, or UNKNOWN with Error. Refused is why
// that checkpoint was refused: it can need more than there is above Limit. TOO_SMALL: the whole
// file system has no more than Limit, so even an empty one gets no checkpoint. On ZFS that is also
// so while others fill the pool. All but OK stop new checkpoints and with them new trims. No daemon writes an archive yet, but with
// all_origin_checkpoints A writes checkpoints.
type ArchiveRoom struct {
	State string `json:"state"`
	Free  uint64 `json:"free"`
	Total uint64 `json:"total"`
	Limit uint64 `json:"limit"`
	// Floor is what must be free for a new write with all_origin_client_io.
	Floor   uint64 `json:"floor,omitempty"`
	Asked   string `json:"asked"`
	Error   string `json:"error,omitempty"`
	Refused string `json:"refused,omitempty"`
}

// RetentionStream is the state of one stream. Through is the highest released
// frame; Blocked, Undischarged (replica nodes without the release frame) and
// Error are of the last pass.
type RetentionStream struct {
	StreamOrigin  string   `json:"stream_origin"`
	StreamJournal string   `json:"stream_journal"`
	Passes        uint64   `json:"passes"`
	Trims         int      `json:"trims"`
	Through       uint64   `json:"through"`
	Blocked       []string `json:"blocked"`
	Undischarged  []string `json:"undischarged"`
	Error         string   `json:"error,omitempty"`
}

// LagEntry is one D6 lag vector entry. Identities are canonical UUID text;
// Through is the replica's verified durable checkpoint, Received its RAM
// copy length (a hint only) and State one of UNKNOWN, BEHIND, CURRENT, HOLE,
// CONFLICT, LOST or UNAVAILABLE.
type LagEntry struct {
	ReplicaNode        string   `json:"replica_node"`
	ReplicaIncarnation string   `json:"replica_incarnation"`
	StreamOrigin       string   `json:"stream_origin"`
	StreamJournal      string   `json:"stream_journal"`
	OwedTail           uint64   `json:"owed_tail"`
	Through            uint64   `json:"through"`
	Received           uint64   `json:"received"`
	FirstHole          uint64   `json:"first_hole"`
	FramesBehind       uint64   `json:"frames_behind"`
	BytesBehind        int64    `json:"bytes_behind"`
	State              string   `json:"state"`
	Causes             []string `json:"causes"`
}

// lagResponse answers an authorized lag read. A request with control fields,
// a failing hook and an observation that would not fit one admin frame
// report an error, never a partial vector. The control-field check lives
// here, not in decodeRequest, so that without a hook the name stays an
// unrecognized operation (denied and audited) exactly as before R21.
func (s *Server) lagResponse(ctx context.Context, r Request) Response {
	response := Response{Version: protocolVersion}
	if r.Fault != "" || r.Enabled || r.ExpectedNode != "" || r.ExpectedVolume != "" || r.ExpectedGeneration != "" {
		response.Error = "replication lag has no control fields"
		return response
	}
	lag, err := s.config.ReplicationLag(ctx)
	if err != nil {
		response.Error = "replication lag unavailable"
		return response
	}
	if !lag.Fits() {
		return Response{Version: protocolVersion, Error: "replication lag exceeds admin bound"}
	}
	response.ReplicationLag = &lag
	return response
}

// Fits reports whether a reply with l fits one admin frame. One that does not is refused, so an
// observer with much to say leaves something out and counts it.
func (l *ReplicationLag) Fits() bool {
	raw, err := json.Marshal(Response{Version: protocolVersion, ReplicationLag: l})
	return err == nil && len(raw)+1 <= maxFrame
}
