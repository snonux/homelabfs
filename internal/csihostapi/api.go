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

// The operations of docs/spec/CSI.md "Host API security".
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
// before a daemon restart is not carried out after it.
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

// StatusResult is the host's report on one view.
type StatusResult struct {
	// Ready is ServingReady for the view under Authority. Reason, a stable
	// label, says why not.
	Ready  bool
	Reason string
	// Answer is what the export answers to volume calls: "serving",
	// "refusing" (NFS3ERR_IO) or "waiting" (NFS3ERR_JUKEBOX). Any other value
	// means no answer. Stop is how the server last stopped: "clean", "killed"
	// or "unknown". Both are the values of internal/nodemount.
	Answer string
	Stop   string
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

// ClaimResult is the volume's RWO claim, without the holder's view, guest boot
// or record store. An empty Worker means free. A holder with Stage zero still
// blocks, because of Unproven stages.
type ClaimResult struct {
	Worker   string
	Stage    uint64
	Unproven int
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
	CodeDenied      Code = "denied"      // this caller may never do this
	CodeInvalid     Code = "invalid"     // the request can never work
	CodeRefused     Code = "refused"     // conflicts with the records or a decision
	CodeUnavailable Code = "unavailable" // try again later
	CodeDeadline    Code = "deadline"    // the outcome is unknown; repeat the identical request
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
// The Backend owns what the server cannot know: ServingReady before Stage and
// Publish, the authority comparison, the claim, and revoking an export before
// its claim is released. internal/csirecord decides the last three.
//
// ctx ends at the request's deadline, never because the caller went away or
// the server stops. After it ends the Backend must return soon, but must first
// finish a durable step it has begun.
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
	{csirecord.ErrFailed, CodeInternal, "records-failed"},
	{csirecord.ErrCorrupt, CodeInternal, "records-corrupt"},
	{csirecord.ErrNoRecords, CodeInternal, "records-missing"},
	{coord.ErrDenied, CodeInternal, "claim-store-denied"},
	{csirecord.ErrInvalid, CodeInvalid, "invalid-request"},
	{csirecord.ErrModeRefused, CodeInvalid, "access-mode-refused"},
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
