package csirecord

import (
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"git.buetow.org/homelabfs/internal/fsapi"
)

var (
	// ErrInvalid means a malformed request; nothing was done.
	ErrInvalid = errors.New("csirecord: invalid request")
	// ErrModeRefused means an access mode that CSI.md D1 refuses, or one that is not of
	// the stage's or the view's kind (read-only or not).
	ErrModeRefused = errors.New("csirecord: access mode refused")
	// ErrCorrupt means stored bytes are not one exact canonical record.
	ErrCorrupt = errors.New("csirecord: invalid stored record")
	// ErrNoRecords means the host has no record file. It is never created on open.
	ErrNoRecords = errors.New("csirecord: no record file")
	// ErrFailed means an earlier write has an unknown durable outcome. Every
	// call that can return an error is refused until the store is opened again.
	// Current and Stages still answer, from the last state known to be durable.
	ErrFailed = errors.New("csirecord: record store failed; reopen it")
	// ErrBusy means another call on this volume is running; retry later.
	ErrBusy = errors.New("csirecord: volume operation in progress")
	// ErrStaleAuthority means the caller's export authority is not the one the
	// stage was last adopted under. After a restart, call Readopt first.
	ErrStaleAuthority = errors.New("csirecord: export authority is not the adopted one")
	// ErrStaged means the volume is staged with another view, kind or guest boot.
	ErrStaged = errors.New("csirecord: volume has another stage")
	// ErrEnding means the stage is being ended and must be finished first.
	ErrEnding = errors.New("csirecord: stage is ending")
	// ErrOtherBoot means a stage of another guest boot than the caller's. It
	// ends only through EndBoot, by the host's own observation.
	ErrOtherBoot = errors.New("csirecord: stage belongs to another guest boot")
	// ErrNotStaged means the named stage is not current and complete.
	ErrNotStaged = errors.New("csirecord: stage is not current")
	// ErrUnknownGeneration means a generation this host never allocated.
	ErrUnknownGeneration = errors.New("csirecord: generation was never allocated")
	// ErrMismatch means a current generation was named with another identity.
	ErrMismatch = errors.New("csirecord: generation belongs to another identity")
	// ErrPublished means live publications still use the stage.
	ErrPublished = errors.New("csirecord: stage has live publications")
	// ErrTargetBusy means the target path belongs to another publication.
	ErrTargetBusy = errors.New("csirecord: target path has another publication")
	// ErrExhausted means a counter or a record bound is reached.
	ErrExhausted = errors.New("csirecord: record limit reached")
	// ErrClaimHeld means another worker holds the volume or blocks it.
	ErrClaimHeld = errors.New("csirecord: claim held by another worker")
	// ErrClaimMismatch means the claim and this host's records contradict each
	// other, for example after a rollback of either. It needs an operator.
	ErrClaimMismatch = errors.New("csirecord: claim contradicts the host records")
	// ErrClaimFree comes with ErrClaimMismatch if the claim that should name this
	// host's stage is free and its Highest is below that stage: a lost key was
	// provisioned again, or the claim store is an older copy. With a Highest at or
	// above that stage the right may have passed on, and is treated as if it had:
	// ErrClaimMismatch alone. It is not certain, because the end of an abandoned
	// stage raises Highest too, although its claim perhaps never named it.
	ErrClaimFree = errors.New("csirecord: claim is free")
	// ErrClaimOlder comes with ErrClaimMismatch if the claim is of this same record
	// store and its Highest is below this host's stage: the claim store is an older
	// copy. Nobody else is known to have staged.
	ErrClaimOlder = errors.New("csirecord: claim is older than the stage")
	// ErrNoClaim means the claim key was never provisioned. It is not a free claim.
	ErrNoClaim = errors.New("csirecord: claim is not provisioned")
	// ErrRefused comes with ErrClaimMismatch if the stage has the mark Refused.
	ErrRefused = errors.New("csirecord: stage is marked as never served again")
	// ErrNotRefused means that a stage without that mark was to be ended as refused.
	ErrNotRefused = errors.New("csirecord: stage is not marked as refused")
	// ErrClaimNamed means that the claim names the refused stage again, so that ending
	// the stage would free a claim another host may rely on.
	ErrClaimNamed = errors.New("csirecord: claim names the refused stage")
	// ErrClaimPredates means that the refused stage was to be ended while the claim is one
	// from before it: an older copy, which does not show who has the volume now. After the
	// end this host could stage again beside another one.
	ErrClaimPredates = errors.New("csirecord: claim is older than the refused stage and does not show who has the volume now")
)

const (
	recordFormat = 1
	claimFormat  = 1
	maxView      = 63
	maxPod       = 128
	maxTarget    = 4096
)

// ID is a UUID whose JSON form is the lowercase hyphenated spelling.
type ID fsapi.UUID

// Valid reports whether the ID is nonzero.
func (id ID) Valid() bool { return fsapi.UUID(id).Valid() }

// String returns the lowercase hyphenated spelling.
func (id ID) String() string { return fsapi.UUID(id).String() }

// MarshalText returns the canonical spelling; the zero ID has one too.
func (id ID) MarshalText() ([]byte, error) { return []byte(id.String()), nil }

// UnmarshalText accepts only the canonical spelling.
func (id *ID) UnmarshalText(text []byte) error {
	raw, err := hex.DecodeString(strings.ReplaceAll(string(text), "-", ""))
	if err != nil || len(raw) != len(id) {
		return fmt.Errorf("%w: UUID %q", ErrCorrupt, text)
	}
	var out ID
	copy(out[:], raw)
	if out.String() != string(text) {
		return fmt.Errorf("%w: UUID %q", ErrCorrupt, text)
	}
	*id = out
	return nil
}

// Mode is a CSI access mode name.
type Mode string

const (
	// SingleNodeWriter and SingleNodeMultiWriter are the RWO modes.
	SingleNodeWriter      Mode = "SINGLE_NODE_WRITER"
	SingleNodeMultiWriter Mode = "SINGLE_NODE_MULTI_WRITER"
	// MultiNodeReaderOnly is the mode of a read-only view. Its stage holds the volume's
	// claim as a writer's does, so despite the name one worker has it at a time: the claim
	// cannot say yet that several readers share it (docs/spec/CSI-views.md).
	MultiNodeReaderOnly Mode = "MULTI_NODE_READER_ONLY"
	// MultiNodeMultiWriter is refused (D1).
	MultiNodeMultiWriter Mode = "MULTI_NODE_MULTI_WRITER"
)

// ReadOnly reports whether m is the mode of a read-only view.
func (m Mode) ReadOnly() bool { return m == MultiNodeReaderOnly }

func (m Mode) check() error {
	switch m {
	case SingleNodeWriter, SingleNodeMultiWriter, MultiNodeReaderOnly:
		return nil
	case MultiNodeMultiWriter:
		return fmt.Errorf("%w: %s", ErrModeRefused, m)
	}
	return fmt.Errorf("%w: access mode %q", ErrInvalid, m)
}

// Authority is the export authority of a view: the daemon incarnation, the
// front-end epoch within it, and the lowercase hex SHA-256 that names the
// installed closure authority vector. Incarnations are not ordered.
type Authority struct {
	Incarnation ID
	Epoch       uint64
	Closure     string
}

// Check returns ErrInvalid unless every field is set and canonical.
func (a Authority) Check() error {
	raw, err := hex.DecodeString(a.Closure)
	if err != nil || len(raw) != 32 || strings.ToLower(a.Closure) != a.Closure || strings.Trim(a.Closure, "0") == "" || !a.Incarnation.Valid() || a.Epoch == 0 {
		return fmt.Errorf("%w: export authority", ErrInvalid)
	}
	return nil
}

// State is the durable step of a stage.
type State string

const (
	// Claiming: the generation is allocated, the claim's outcome is not known.
	// No call has returned this generation, so no mount can exist for it.
	Claiming State = "claiming"
	// Staged: the claim names this stage; it may be served and published.
	Staged State = "staged"
	// Closing: the end is decided, the front end is perhaps not revoked yet.
	Closing State = "closing"
	// Releasing: revoked and retired; the claim is perhaps not released yet.
	Releasing State = "releasing"
)

// End says why a stage ends, which decides what happens to the claim.
type End string

const (
	// Unmounted: a normal umount was proved, so the claim is released.
	Unmounted End = "unmounted"
	// Rebooted: the guest's old VM process ended, without an approved proof.
	// The worker may stage again, every other worker stays blocked.
	Rebooted End = "rebooted"
	// Abandoned: the stage never completed, so nothing was ever mounted.
	Abandoned End = "abandoned"
)

// Stage is the one current stage of a volume on this worker (D7).
type Stage struct {
	Volume     ID
	View       string
	Boot       ID
	Generation uint64
	State      State
	End        End
	// Refused is the mark of refuse.go. It is written only if set, so a file without a
	// marked stage has the bytes it always had, and a program that does not know the mark
	// refuses a file with one as not canonical.
	Refused bool `json:",omitempty"`
	// ReadOnly says that every publication of the stage is read-only. It is written only if
	// set, as Refused is, so a program from before it refuses a file with such a stage
	// instead of taking the stage for a writer's.
	ReadOnly bool `json:",omitempty"`
	// SharedReaders binds this stage to the provisioned reader format.
	SharedReaders bool `json:",omitempty"`
	Authority     Authority
	Publications  []Publication
}

// Publication is one pod target under a stage.
type Publication struct {
	Generation uint64
	Pod        string
	Target     string
	Mode       Mode
}

// StageRequest identifies a stage; the worker is the store's own.
type StageRequest struct {
	Volume    ID
	View      string
	Boot      ID
	Mode      Mode
	Authority Authority
}

// StageRef names an allocated stage generation and the guest boot it belongs
// to: for Unstage, Publish and Unpublish the boot of the caller, for EndBoot the
// boot whose end the host saw. A current stage of another boot is ErrOtherBoot.
// From a guest the boot is only its word: this keeps an honest node service
// from taking a reboot for an umount, and stops no lying one.
type StageRef struct {
	Volume ID
	View   string
	Boot   ID
	Stage  uint64
}

// PublishRequest is the publication identity P of CSI.md, under one stage.
type PublishRequest struct {
	StageRef
	Pod       string
	Target    string
	Mode      Mode
	Authority Authority
}

// validName accepts a lowercase DNS label, used for view IDs and worker names.
func validName(s string) bool {
	if len(s) == 0 || len(s) > maxView || s[0] == '-' || s[len(s)-1] == '-' {
		return false
	}
	for _, c := range []byte(s) {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

func validPod(s string) bool {
	if len(s) == 0 || len(s) > maxPod {
		return false
	}
	for _, c := range []byte(s) {
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

// validTarget accepts a clean absolute path. Invalid UTF-8 is refused because
// JSON would fold different paths into one.
func validTarget(s string) bool {
	return len(s) > 1 && len(s) <= maxTarget && s[0] == '/' && path.Clean(s) == s && utf8.ValidString(s) && !strings.ContainsFunc(s, unicode.IsControl)
}

// Check returns ErrInvalid or ErrModeRefused unless Stage would accept the
// request's form. It reads no record and no claim.
func (r StageRequest) Check() error {
	if err := r.Mode.check(); err != nil {
		return err
	}
	if !r.Volume.Valid() || !r.Boot.Valid() || !validName(r.View) {
		return fmt.Errorf("%w: stage identity", ErrInvalid)
	}
	return r.Authority.Check()
}

// Check returns ErrInvalid unless the reference is well formed.
func (r StageRef) Check() error {
	if !r.Volume.Valid() || !validName(r.View) || !r.Boot.Valid() || r.Stage == 0 {
		return fmt.Errorf("%w: stage reference", ErrInvalid)
	}
	return nil
}

// Check returns ErrInvalid or ErrModeRefused unless Publish would accept the
// request's form.
func (r PublishRequest) Check() error {
	if err := r.StageRef.Check(); err != nil {
		return err
	}
	if err := r.Mode.check(); err != nil {
		return err
	}
	if !validPod(r.Pod) || !validTarget(r.Target) {
		return fmt.Errorf("%w: publication identity", ErrInvalid)
	}
	return r.Authority.Check()
}

func (r PublishRequest) matches(p Publication) bool {
	return p.Pod == r.Pod && p.Target == r.Target && p.Mode == r.Mode
}
