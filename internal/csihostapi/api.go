package csihostapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// Version is the only protocol version.
const Version = 1

// Operation names one call. There are no others.
type Operation string

// The operations of docs/spec/CSI-host-api.md.
const (
	OpStatus           Operation = "Status"
	OpStage            Operation = "Stage"
	OpUnstage          Operation = "Unstage"
	OpPublish          Operation = "Publish"
	OpUnpublish        Operation = "Unpublish"
	OpClaimStatus      Operation = "ClaimStatus"
	OpRequestExclusion Operation = "RequestExclusion"
	OpExclusionStatus  Operation = "ExclusionStatus"
)

var operations = []Operation{OpStatus, OpStage, OpUnstage, OpPublish, OpUnpublish, OpClaimStatus, OpRequestExclusion, OpExclusionStatus}

// number is the operation's security event Kind: its place in the list, from
// 1; 0 for anything else.
func (o Operation) number() uint16 { return uint16(slices.Index(operations, o) + 1) }

// Request is one request frame. Request holds the operation's own type below.
type Request struct {
	Version   uint64
	Operation Operation
	Request   json.RawMessage
}

// Response is one response frame: the operation's result, or an Error.
type Response struct {
	Version uint64
	Result  json.RawMessage
	Error   *Error
}

// ViewRequest is the request of Status and ClaimStatus.
type ViewRequest struct {
	Volume csirecord.ID
	View   string
}

// Check accepts every form: the allowlist has already named the view.
func (ViewRequest) Check() error { return nil }

// UnstageRequest is the request of Unstage. Stage takes a
// csirecord.StageRequest and Publish a csirecord.PublishRequest. Authority is
// always the one that Status last reported to the caller, so that a call sent
// before a daemon restart is not carried out after it. Boot is always the
// caller's own boot ID, never one read from Status: a stage or publication of
// another boot is refused as other-boot, unless it has ended already.
type UnstageRequest struct {
	csirecord.StageRef
	Authority csirecord.Authority
}

// Check returns csirecord.ErrInvalid unless the request is well formed.
func (r UnstageRequest) Check() error { return errors.Join(r.StageRef.Check(), r.Authority.Check()) }

// UnpublishRequest is the request of Unpublish: the publication's identity P
// and its generation g.
type UnpublishRequest struct {
	csirecord.PublishRequest
	Publication uint64
}

// ExclusionRequest is the request of RequestExclusion and ExclusionStatus: the
// other worker's stage that holds the volume's claim.
type ExclusionRequest struct {
	Volume csirecord.ID
	View   string
	Worker string
	Stage  uint64
}

// Check returns csirecord.ErrInvalid unless the request is well formed.
func (r ExclusionRequest) Check() error {
	if !label.MatchString(r.Worker) || r.Stage == 0 {
		return fmt.Errorf("%w: exclusion target", csirecord.ErrInvalid)
	}
	return nil
}

// Reason says why a view is not ServingReady.
type Reason string

// Reasons.
const (
	ReasonRecovering  Reason = "recovering"               // the daemon is not serving yet
	ReasonUnverified  Reason = "stage-unverified"         // the stage or its claim is not verified yet
	ReasonBlocked     Reason = "volume-blocked"           // the volume is blocked for good
	ReasonEnforcement Reason = "view-enforcement-missing" // the export does not enforce the view as asked (D8)
	ReasonNotReady    Reason = "not-ready"                // anything else
)

// ReasonModeRefused refuses an access mode: one that is never served, or a writer's for a
// read-only view.
const ReasonModeRefused = "access-mode-refused"

// Answer is what an export answers to volume calls.
type Answer string

// Answers.
const (
	AnswerNone     Answer = ""         // none, or not known
	AnswerServing  Answer = "serving"  // served
	AnswerRefusing Answer = "refusing" // NFS3ERR_IO
	AnswerWaiting  Answer = "waiting"  // NFS3ERR_JUKEBOX
)

// Stop says how the server last stopped.
type Stop string

// Stops.
const (
	StopClean   Stop = "clean"
	StopKilled  Stop = "killed"
	StopUnknown Stop = "unknown"
)

// check keeps a Backend's own text from the caller and refuses a report that
// contradicts itself.
func (r StatusResult) check() error {
	switch r.Reason {
	case "":
		if !r.Ready {
			return errors.New("backend gives no reason for not ready")
		}
		if err := r.Authority.Check(); err != nil {
			return fmt.Errorf("backend reports ready without an authority: %v", err) // not the caller's ErrInvalid
		}
	case ReasonRecovering, ReasonUnverified, ReasonBlocked, ReasonEnforcement, ReasonNotReady:
		if r.Ready {
			return fmt.Errorf("backend reports ready with reason %q", r.Reason)
		}
	default:
		return fmt.Errorf("backend gives unknown reason %q", r.Reason)
	}
	switch r.Answer {
	case AnswerNone, AnswerServing, AnswerRefusing, AnswerWaiting:
	default:
		return fmt.Errorf("backend gives unknown answer %q", r.Answer)
	}
	switch r.Stop {
	case StopClean, StopKilled, StopUnknown:
		return nil
	}
	return fmt.Errorf("backend gives unknown stop %q", r.Stop)
}

// StatusResult is the host's report on one view.
type StatusResult struct {
	// Ready is ServingReady for the view under Authority. Reason says why not,
	// and is empty if Ready.
	Ready  bool
	Reason Reason
	// ReadOnly says that the export refuses every mutation of the volume. It is written
	// only if set: a node service from before it then takes the report for malformed and
	// mounts nothing, and reads that of every other view as before.
	ReadOnly bool `json:",omitempty"`
	// Answer is what the export answers to volume calls. Stop is how the
	// server last stopped, StopUnknown if it never ran before. Both have the
	// values of internal/nodemount.
	Answer Answer
	Stop   Stop
	// Authority goes into the caller's next request.
	Authority csirecord.Authority
	// Stage is the view's current stage record with its publications, or null.
	// The node service uses it where its own record is missing.
	Stage *csirecord.Stage
}

// StageResult is a complete stage and what the node service needs to mount it
// and to verify the mount.
type StageResult struct {
	Stage      uint64
	Export     netip.AddrPort
	RootFileID uint64
}

// PublishResult is the publication generation g.
type PublishResult struct{ Publication uint64 }

// ClaimResult summarizes the oldest holder without its view, guest boot
// or record store. An empty Worker means free. A holder with Stage zero still
// blocks, because of Unproven stages.
type ClaimResult struct {
	Worker   string
	Stage    uint64
	Unproven int
	Readers  int `json:",omitempty"`
}

// ExclusionResult is the state of a requested exclusion. State is always
// ExclusionNone: no request is ever accepted (D5a).
type ExclusionResult struct{ State string }

// ExclusionNone means that no exclusion was requested, so none is complete.
const ExclusionNone = "none"

// Empty is the result of Unstage and Unpublish.
type Empty struct{}

// Code classifies an Error for the caller. The values that
// internal/nodemount also has mean the same there.
type Code string

// Codes.
const (
	CodeDenied  Code = "denied"  // this caller may never do this
	CodeInvalid Code = "invalid" // the request can never work
	CodeRefused Code = "refused" // conflicts with the records or a decision
	// CodeUnavailable: try again later, with the same request under the authority
	// that Status then reports. As with CodeDeadline the outcome can be unknown: a
	// claim write whose reply was lost is one of these.
	CodeUnavailable Code = "unavailable"
	CodeDeadline    Code = "deadline" // the outcome is unknown; repeat the request likewise
	CodeInternal    Code = "internal"
)

// Error is a refusal on the wire. Reason is a stable label. No error text is
// ever sent: it could name what the caller may not see.
type Error struct {
	Code   Code
	Reason string
}

func (e *Error) Error() string { return "csihostapi: " + string(e.Code) + ": " + e.Reason }

// Backend does the publication work of one worker, whose name must be
// Config.Worker. Its calls get only requests that passed every check of the
// package comment, and run concurrently.
//
// The Backend owns what the server cannot know:
//
//   - ServingReady before Stage and Publish.
//   - The export authority. The one in a request is the guest's word. For a
//     stage, the Backend passes the view's installed authority to
//     csirecord.Store.Stage, which refuses any difference before it takes the
//     claim. For Unstage, Publish and Unpublish csirecord compares with the
//     authority the stage was last readopted under, so the Backend readopts a
//     stage before Status reports a new authority. A transition while
//     csirecord.Store.Stage runs finds no stage to readopt, or ErrBusy, and
//     the stage is then recorded under the replaced authority: every call with
//     the authority that Status reports is stale-authority, and the claim blocks other workers. So either no
//     Stage runs across a transition, or the Backend compares the installed
//     authority again after Stage, whatever Stage returned, and readopts. Until
//     that has worked, Status is not Ready (ReasonUnverified) and tries again.
//   - The claim, and revoking an export before its claim is released:
//     csirecord decides both.
//   - Requests that arrive late. An Unstage or Unpublish can be carried out long
//     after its caller gave it up, and csirecord returns the same s or g to a
//     repeated Stage or Publish. If the guest then mounts or binds it, the late
//     request ends it under the mount and frees the claim. The claim's safety
//     therefore rests on two rules, each enough for this case alone. The node
//     service mounts and binds only a generation of which it holds a live record,
//     and never one it has already asked to end (docs/spec/CSI-host-api.md). And
//     the Backend, before it answers a Stage or Publish with a generation that was
//     recorded already, moves the authority: revoke, a higher epoch, readopt,
//     grant. It also moves it at every end of a stage, whether or not the
//     authority was ever granted. A caller therefore reads Status before each
//     request. After Unpublish the authority may stay: a late Publish adds a
//     record without a mount, which only the node service's rule retires.
//   - A guest reboot. From a new boot, Stage answers other-stage and Unstage,
//     Publish and Unpublish answer other-boot while the old boot's stage is
//     there: csirecord compares the boot IDs. That stage ends through
//     csirecord.Store.EndBoot, which the Backend calls after the host itself
//     saw the old VM process end, and stays recorded as unproven. Only an
//     Unstage that the old boot had begun is finished as such, by the Backend,
//     and only after EndBoot answered ErrEnding: calling Unstage with the
//     recorded boot first would record a reboot as an umount. A Stage of the
//     old boot can still be running when the host sees the VM end, and is then
//     recorded afterwards. So after Stage returns the Backend checks that the
//     VM of that boot still runs, or applies the end it saw to any later record
//     of that boot.
//     The boot ID is the guest's word. This keeps an honest node service from
//     taking a reboot for an umount; a guest that sends the old boot ID can
//     still end the stage, as it can lie about any umount.
//
// If the server rejects a StageResult, for example one without a root file ID,
// the caller gets internal although the stage exists and holds the claim.
// Status shows it, and a repeated request succeeds once the Backend returns a
// complete result.
//
// ctx ends at the request's deadline, never because the caller went away or
// the server stops. After it ends the Backend must return soon, but must first
// finish a durable step it has begun. Once Stage has returned, nothing of it may
// create a stage later: the node service stores that conclusion. The exception is
// csirecord.ErrFailed (records-failed), after which a restart can show the stage.
//
// An error is an *Error with a stable reason, or wraps one of the errors of
// internal/csirecord or internal/coord. Anything else is reported to the
// caller as internal, without its text.
//
// There is no method for exclusion: nothing behind this API can submit a
// fence (D6).
type Backend interface {
	Status(ctx context.Context, volume csirecord.ID, view string) (StatusResult, error)
	Stage(ctx context.Context, r csirecord.StageRequest) (StageResult, error)
	Unstage(ctx context.Context, r csirecord.StageRef, a csirecord.Authority) error
	Publish(ctx context.Context, r csirecord.PublishRequest) (uint64, error)
	Unpublish(ctx context.Context, r csirecord.PublishRequest, publication uint64) error
	Claim(ctx context.Context, volume csirecord.ID) (csirecord.Claim, error)
}

// label is a lowercase DNS label: worker names, view IDs and reasons.
var label = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// backendErrors maps the known errors; the first match counts. A failed record
// store comes first, because its error can wrap others.
var backendErrors = []struct {
	err    error
	code   Code
	reason string
}{
	{csirecord.ErrFailed, CodeInternal, reasonRecordsFailed},
	{csirecord.ErrCorrupt, CodeInternal, "records-corrupt"},
	{csirecord.ErrNoRecords, CodeInternal, "records-missing"},
	{coord.ErrDenied, CodeInternal, "claim-store-denied"},
	{csirecord.ErrInvalid, CodeInvalid, "invalid-request"},
	{csirecord.ErrModeRefused, CodeInvalid, ReasonModeRefused},
	{csirecord.ErrClaimMismatch, CodeRefused, "claim-mismatch"},
	{csirecord.ErrNoClaim, CodeRefused, "claim-not-provisioned"},
	{csirecord.ErrMismatch, CodeRefused, "generation-mismatch"},
	{csirecord.ErrUnknownGeneration, CodeRefused, "unknown-generation"},
	{csirecord.ErrNotStaged, CodeRefused, "not-staged"},
	{csirecord.ErrPublished, CodeRefused, "live-publications"},
	{csirecord.ErrTargetBusy, CodeRefused, "target-busy"},
	{csirecord.ErrExhausted, CodeRefused, "record-limit"},
	{csirecord.ErrClaimHeld, CodeUnavailable, "claim-held"},
	{csirecord.ErrStaged, CodeUnavailable, "other-stage"},
	{csirecord.ErrEnding, CodeUnavailable, "stage-ending"},
	{csirecord.ErrOtherBoot, CodeUnavailable, "other-boot"},
	{csirecord.ErrBusy, CodeUnavailable, "busy"},
	{csirecord.ErrStaleAuthority, CodeUnavailable, "stale-authority"},
	{coord.ErrUnavailable, CodeUnavailable, "claim-store-unavailable"},
	{coord.ErrConflict, CodeUnavailable, "claim-conflict"},
	{context.DeadlineExceeded, CodeDeadline, "deadline"},
}

// wireError turns a Backend's error into what the caller may see. known is
// false for an error the server's log should explain.
func wireError(err error) (e *Error, known bool) {
	for _, m := range backendErrors {
		if errors.Is(err, m.err) {
			return &Error{m.code, m.reason}, m.code != CodeInternal
		}
	}
	if errors.As(err, &e) && label.MatchString(e.Reason) {
		switch e.Code {
		case CodeInvalid, CodeRefused, CodeUnavailable, CodeDeadline:
			return e, true
		}
	}
	return &Error{CodeInternal, "internal"}, false
}

// AsError gives a Backend's error as the caller of the API would see it, for a
// stand-in of the host that is called in the same process.
func AsError(err error) *Error {
	e, _ := wireError(err)
	return e
}
