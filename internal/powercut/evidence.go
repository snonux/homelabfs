package powercut

import (
	"regexp"
	"slices"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/storage"
)

// Outcomes of one job after a cut.
const (
	// OutcomeOK: the state is the one after k operations of the script, with
	// every logged acknowledgement in it.
	OutcomeOK = "ok"
	// OutcomeTorn: the start refused half a frame at the journal's end. In a
	// copy without that tail everything acknowledged is there.
	OutcomeTorn = "torn"
	// OutcomeLost: the state is an earlier one; acknowledged writes are gone.
	OutcomeLost = "lost"
	// OutcomeWrong: the state is none the script ever had.
	OutcomeWrong = "wrong"
	// OutcomeRefused: the volume does not open, for any other reason.
	OutcomeRefused = "refused"
)

// Acks is what the recorder logged in one round (acks.json).
type Acks struct {
	Count map[string]int `json:"count"`
	// Held names the jobs that stood at their point when the cut was asked
	// for; HeldMS is for how long, at that moment.
	Held map[string]int64 `json:"held_ms"`
	// Missed names the jobs that ended before their point, and why.
	Missed map[string]Miss `json:"missed"`
	// Waiting names the jobs that had neither stood at their point nor said
	// why not when the cut was asked for.
	Waiting []string `json:"waiting"`
	// Writes are the journal writes of the undo job that failed, the last one
	// last: where the job stood when the cut was asked for.
	Writes map[string][]WriteFailure `json:"writes"`
	// Synced is, per job, the command in which the last cut of the index fell
	// whose payload files were synced (synced.go).
	Synced map[string]int `json:"synced"`
	// SyncedThrough is, per job, the frame of the journal that this cut names: what it
	// synced ends there.
	SyncedThrough map[string]uint64 `json:"synced_through"`
	// Daemon is, per daemon job, what its last D line said, "starts" or "ready": whether the
	// cut fell into a start. A round with such a job must have it (gaps); the runs from
	// before it have none, so it is left out where there is nothing to say.
	Daemon map[string]string `json:"daemon,omitempty"`
	// Seen is what a start case saw its daemon do, with the recorder's time.
	Seen []Seen `json:"seen,omitempty"`
	// Open names the starts that were under way, without an answer, when a
	// round ended that never asked for its cut: nobody knows how they went.
	Open []string `json:"open"`
	// CutAsked: the cut was asked for after every job was ready. Without it
	// the round tests nothing.
	CutAsked bool `json:"cut_asked"`
	// Ended is EndedByCut if the machine was gone in time after the request,
	// else what came first. EndedMS is when the writer's stream ended, if it
	// did: the judge compares it with the moment of the cut.
	Ended   string `json:"ended"`
	EndedMS int64  `json:"ended_ms"`
	// Errors are the writer's own error lines.
	Errors []string `json:"errors"`
}

// Seen is one thing that the daemon of a start case did, or the writer to it.
type Seen struct {
	AtMS int64  `json:"at_ms"`
	What string `json:"what"`
	Of   string `json:"of"` // the workspace, or what else there is to say
}

// Miss is a job that did not reach its point. Error is empty if a start went
// through without it; Why is then its reason. Torn: the start was refused for
// half a frame.
type Miss struct {
	Error string `json:"error"`
	Why   string `json:"why"`
	Torn  bool   `json:"torn"`
	// Block is what stood in the block that Why names.
	Block *BlockReport `json:"block"`
}

// nothingToRedo is what the writer says of a start that reused its store and had
// no frame to redo, so that it never came to the point of a redone frame, or to the commit
// of L0, which a trimmed start makes only for such frames.
const nothingToRedo = "reused: no frame after the checkpoint"

// noDataToRedo is what it says of the start of a trimmed volume whose redo, if there was
// one, wrote no file data.
const noDataToRedo = "reused: the redo wrote no file data"

// rewritten is the one reason to rebuild that can be harmless: the redo of a frame
// had to merge into a block that the run before had already written again, after
// its last checkpoint. It is matched whole, so a new wording is no harmless reason
// until someone has looked at it. Damage to just such a block reads the same, so the
// block itself decides (BlockReport).
var rewritten = regexp.MustCompile("^" + regexp.QuoteMeta(storage.ErrReuseRefused.Error()) + `: redo source sequence (\d+): ` +
	regexp.QuoteMeta(storage.ErrIntegrity.Error()) + `: block (\d+)$`)

// harmless reports whether why explains, without a fault, that the job's start
// did not stand at its point or did not reuse its store.
func harmless(j Job, why string, b *BlockReport, synced int) bool {
	return rewritten.MatchString(why) && b.harmless(synced) ||
		why == nothingToRedo && (j.Point == string(failpoint.RecoverRedoWrite) ||
			j.Case == CaseTrimmedStart && j.Point == string(failpoint.RecoverL0Committed)) ||
		why == noDataToRedo && j.Case == CaseTrimmedStart && j.Point == string(failpoint.StoragePayloadWritten)
}

// EndedByCut is the only end of a writer that a round may have.
const EndedByCut = "silence"

// Cut is the driver's record of one hard stop (cut.json).
type Cut struct {
	PID        int    `json:"pid"`
	Start      string `json:"start"`
	AskedMS    int64  `json:"asked_ms"`
	GoneMS     int64  `json:"gone_ms"`
	BootBefore string `json:"boot_before"`
	BootAfter  string `json:"boot_after"`
}

// Tail is half a frame that a start refused.
type Tail struct {
	File string `json:"file"`
	At   int64  `json:"at"`
	Size int64  `json:"size"`
}

// Stream is one frame file after a cut.
type Stream struct {
	Key    string `json:"key"`
	Logged int    `json:"logged"`
	// Whole is the number of complete frames from the start.
	Whole int `json:"whole"`
	// Rest is how many bytes follow them; Prefix says that these bytes are
	// the beginning of the next frame.
	Rest   int64 `json:"rest"`
	Prefix bool  `json:"prefix"`
	// Missing: there is no file. The name was synced before the first frame.
	Missing bool `json:"missing"`
}

// Torn reports half a frame: a proper beginning of the next frame.
func (s Stream) Torn() bool { return s.Rest > 0 && s.Prefix }

// Holed reports bytes after the last whole frame that no writer wrote there.
// On ZFS it is not expected.
func (s Stream) Holed() bool { return s.Rest > 0 && !s.Prefix }

// Result is what Verify found for one job (verify.json).
type Result struct {
	Job     string `json:"job"`
	Outcome string `json:"outcome"`
	Error   string `json:"error"`
	// Logged and At: acknowledged operations, and the operation after which
	// the script has the state that was found (-1: none).
	Logged int `json:"logged"`
	At     int `json:"at"`
	// Reused and Fallback tell how the start took the kept store.
	Reused   bool   `json:"reused"`
	Fallback string `json:"fallback"`
	// Block is what stood in the block that Fallback names.
	Block      *BlockReport `json:"block"`
	Unverified uint64       `json:"unverified"`
	Tail       *Tail        `json:"tail"`
	// Zeros: the start was refused for zeros at the journal's end, and in a
	// copy without them everything acknowledged is there. ext4 leaves such
	// ends; ZFS is not expected to, so the outcome stays refused.
	Zeros *Tail `json:"zeros"`
	// Journal is the end of the journal of a job that ran full, after the first
	// start; Unmeasured is why it is missing.
	Journal    *End     `json:"journal"`
	Unmeasured string   `json:"unmeasured"`
	Streams    []Stream `json:"streams"`
	// Start is what a start case found (start_verify.go).
	Start *StartResult `json:"start,omitempty"`
}

// Clean reports a frames job with nothing left to look at.
func (r Result) Clean() bool {
	return r.Outcome == OutcomeOK && !slices.ContainsFunc(r.Streams, func(s Stream) bool { return s.Rest > 0 })
}

// RoundEvidence is everything about one cut. Results is nil if Verify did not
// finish. The last round of a run also has a result for its Left volume, which
// no later round opens (VerifyLeft).
type RoundEvidence struct {
	Round   Round
	Acks    *Acks
	Cut     *Cut
	Results []Result
	// old: a run of oldRuns.
	old bool
}

// uncut reports a round that ended before it asked for its cut. Nothing of it
// was cut or verified, but its start job may have opened a volume that was.
func (e RoundEvidence) uncut() bool {
	return e.Acks != nil && !e.Acks.CutAsked && e.Cut == nil && e.Results == nil
}
