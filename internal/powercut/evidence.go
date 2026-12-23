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
	Missed map[string]Miss `json:"missed,omitempty"`
	// Open names the starts that were under way, without an answer, when a
	// round ended that never asked for its cut: nobody knows how they went.
	Open []string `json:"open,omitempty"`
	// CutAsked: the cut was asked for after every job was ready. Without it
	// the round tests nothing.
	CutAsked bool `json:"cut_asked"`
	// Ended is EndedByCut if the machine was gone in time after the request,
	// else what came first. EndedMS is when the writer's stream ended, if it
	// did: the judge compares it with the moment of the cut.
	Ended   string `json:"ended"`
	EndedMS int64  `json:"ended_ms,omitempty"`
	// Errors are the writer's own error lines.
	Errors []string `json:"errors,omitempty"`
}

// Miss is a job that did not reach its point. Error is empty if a start went
// through without it; Why is then its reason. Torn: the start was refused for
// half a frame.
type Miss struct {
	Error string `json:"error,omitempty"`
	Why   string `json:"why,omitempty"`
	Torn  bool   `json:"torn,omitempty"`
}

// nothingToRedo is what the writer says of a start that reused its store and had
// no frame to redo, so that it never came to the point of a redone frame.
const nothingToRedo = "reused: no frame after the checkpoint"

// rewritten is the one harmless reason to rebuild: the redo of a frame had to
// merge into a block that the run before had already written again, after its
// last checkpoint. It is matched whole, so a new wording is no harmless reason
// until someone has looked at it. What it cannot tell: damage to just such a
// block reads the same.
var rewritten = regexp.MustCompile("^" + regexp.QuoteMeta(storage.ErrReuseRefused.Error()) + `: redo source sequence \d+: ` +
	regexp.QuoteMeta(storage.ErrIntegrity.Error()) + `: block \d+$`)

// harmless reports whether why explains, without a fault, that the job's start
// did not stand at its point or did not reuse its store.
func harmless(j Job, why string) bool {
	return rewritten.MatchString(why) || why == nothingToRedo && j.Point == string(failpoint.RecoverRedoWrite)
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
	Error   string `json:"error,omitempty"`
	// Logged and At: acknowledged operations, and the operation after which
	// the script has the state that was found (-1: none).
	Logged int `json:"logged"`
	At     int `json:"at"`
	// Reused and Fallback tell how the start took the kept store.
	Reused     bool   `json:"reused"`
	Fallback   string `json:"fallback,omitempty"`
	Unverified uint64 `json:"unverified,omitempty"`
	Tail       *Tail  `json:"tail,omitempty"`
	// Zeros: the start was refused for zeros at the journal's end, and in a
	// copy without them everything acknowledged is there. ext4 leaves such
	// ends; ZFS is not expected to, so the outcome stays refused.
	Zeros   *Tail    `json:"zeros,omitempty"`
	Streams []Stream `json:"streams,omitempty"`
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
}

// uncut reports a round that ended before it asked for its cut. Nothing of it
// was cut or verified, but its start job may have opened a volume that was.
func (e RoundEvidence) uncut() bool {
	return e.Acks != nil && !e.Acks.CutAsked && e.Cut == nil && e.Results == nil
}
