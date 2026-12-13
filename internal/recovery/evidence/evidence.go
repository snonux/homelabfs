// Package evidence builds the manual recovery evidence report of a closure
// that cannot recover automatically (task RC16; docs/spec/Takeover.md,
// "Manual recovery evidence report", schema homelabfs.recovery-evidence/1).
//
// Build is pure: it turns typed survey facts into the admin wire type
// (admin.RecoveryEvidence) and never reads a disk, clock or network. The
// report is an observation, not authority: building, encoding or reading it
// changes nothing. It derives three things itself, so no caller can get them
// wrong:
//
//   - wait_reason is the highest-priority reason present (Primary);
//   - unknown_outcomes is true whenever the frontier, a report, an issued
//     cut or any listed slot is unknown;
//   - choices are WAIT (naming the missing reports and exclusions),
//     RECOVER_SOURCE per missing or unknown report, RESTORE_BASELINE per
//     recovery set the restore validator accepted, only while every launch
//     has a positive exclusion route (SN10), and ACCEPT_LOSS only when every
//     accept-loss precondition except approval holds in the report itself.
//
// Decided 2026-12-12 under the owner's delegation; the owner may override:
// the wait-reason priority (contradiction, registry-rollback,
// emergency-active, exclusion-unproven, missing-report, missing-source,
// missing-dependency, uncertain-result), the derived WAIT strings
// ("report:<node>/<incarnation>", "exclusion:<node>/<incarnation>") and the
// sort keys, recorded in Takeover.md "RC16 implementation decisions".
package evidence

import (
	"encoding/hex"
	"errors"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// WaitReason is one of the eight RC04 wait reasons.
type WaitReason string

const (
	Contradiction     WaitReason = "contradiction"
	RegistryRollback  WaitReason = "registry-rollback"
	EmergencyActive   WaitReason = "emergency-active"
	ExclusionUnproven WaitReason = "exclusion-unproven"
	MissingReport     WaitReason = "missing-report"
	MissingSource     WaitReason = "missing-source"
	MissingDependency WaitReason = "missing-dependency"
	UncertainResult   WaitReason = "uncertain-result"
)

// priority lists the wait reasons from most to least significant: what no
// amount of waiting for reports fixes comes first.
var priority = []WaitReason{Contradiction, RegistryRollback, EmergencyActive, ExclusionUnproven,
	MissingReport, MissingSource, MissingDependency, UncertainResult}

// Primary returns the most significant reason present.
func Primary(reasons []WaitReason) (WaitReason, bool) {
	for _, p := range priority {
		if slices.Contains(reasons, p) {
			return p, true
		}
	}
	return "", false
}

// ReportState is what the survey holds for one member launch.
type ReportState string

const (
	Complete    ReportState = "COMPLETE"
	SealedEmpty ReportState = "SEALED_EMPTY"
	Equivalent  ReportState = "EQUIVALENT"
	Missing     ReportState = "MISSING"
	Unknown     ReportState = "UNKNOWN"
)

// Route is a cold-reboot exclusion route (Takeover.md, "Exclusion after a
// cold reboot").
type Route string

const (
	HostBootSuccession Route = "host-boot-succession"
	GuardRecordedStop  Route = "guard-recorded-stop"
	NativeVMStop       Route = "native-vm-stop-v1"
	LifetimeExclusion  Route = "lifetime-exclusion"
	RouteNone          Route = "none"
)

// ResultState is a slot's result state.
type ResultState string

const (
	Pending       ResultState = "PENDING"
	Indeterminate ResultState = "INDETERMINATE"
	Terminal      ResultState = "TERMINAL"
)

// Origin is one member launch of a predecessor S. LostRAM nil is unknown.
type Origin struct {
	Launch     record.Launch
	InReplicas bool
	Report     ReportState
	Ref        *record.NormalRef
	LostRAM    *bool
}

// Exclusion is one predecessor launch's route; RouteNone is unexcluded.
type Exclusion struct {
	Launch              record.Launch
	Route               Route
	Attestation         *record.Hash
	CacheDomainsCovered *bool
}

// Source is one holder's durable prefix.
type Source struct {
	Coverage record.SourceCoverage
	Verified bool
}

// Slot is one missing or uncertain slot. Class ClassNone is "unknown";
// Commit nil is an unknown choice.
type Slot struct {
	Serial  uint64
	Grant   *record.NormalRef
	Class   recovery.Class
	Commit  *bool
	Result  ResultState
	Request *record.UUID
}

// Issued is one sequencer launch's issued frontier; nil is unknown.
type Issued struct {
	Sequencer     record.Launch
	IssuedThrough *uint64
	Continuous    *bool
}

// Selected is one volume's known cuts; nil is unknown.
type Selected struct {
	Volume                         record.UUID
	Serial                         *uint64
	Certificate                    *record.NormalRef
	Visible, Installed, Checkpoint *uint64
}

// Dependency is one missing transaction, home, anchor, payload-base or
// result ref.
type Dependency struct {
	Kind string
	Ref  record.NormalRef
}

// Pin is one retained pin.
type Pin struct {
	Category string
	Stream   record.OriginStream
	ID       string
	From     *uint64
}

// Usable is a verified checkpoint or complete source.
type Usable struct {
	Kind   string
	Holder record.Launch
	Ref    record.NormalRef
}

// AcceptLoss is an accept-loss offer computed by its owner (RC17).
type AcceptLoss struct {
	Cuts          []Cut
	Suffixes      []Suffix
	ExcludedSlots uint64
}

// Cut is one volume's loss cut.
type Cut struct {
	Volume record.UUID
	Serial uint64
}

// Suffix is one excluded origin stream suffix.
type Suffix struct {
	Stream record.OriginStream
	After  uint64
}

// Baseline is one RESTORE_BASELINE candidate (SN10): a recovery set the
// restore validator accepted (Validated) into gated resources, its set
// digest (Artifact), its closure checkpoint digest and the exact count of
// grant slots above its floors in the surveyed streams. It is offered only
// when Validated and every launch of the closure has a positive exclusion
// route, so no serving launch remains.
type Baseline struct {
	Artifact      string
	Checkpoint    record.Hash
	ExcludedSlots uint64
	Validated     bool
}

// Input is everything the report states. Blocked selects BLOCKED over
// RECOVERING; Reasons must name at least one wait reason.
type Input struct {
	Cluster, Closure record.UUID
	Observer         record.Launch
	ObservedAt       time.Time
	Blocked          bool
	Reasons          []WaitReason
	Authorities      []record.NormalAuthority
	Promise          *record.TransitionPromise
	Issued           []Issued
	Selected         []Selected
	Origins          []Origin
	Sources          []Source
	Exclusions       []Exclusion
	Slots            []Slot
	UnknownFrontier  bool
	Contradictions   [][2]record.NormalRef
	Dependencies     []Dependency
	Pins             []Pin
	Usable           []Usable
	Missing          []string   // further WAIT items beyond the derived ones
	Baselines        []Baseline // RESTORE_BASELINE candidates (SN10)
	AcceptLoss       *AcceptLoss
}

// Build returns the report. It fails only for an input with no wait reason
// or an authority that does not hash.
func Build(in Input) (admin.RecoveryEvidence, error) {
	reason, ok := Primary(in.Reasons)
	if !ok {
		return admin.RecoveryEvidence{}, errors.New("evidence: no wait reason")
	}
	state := admin.EvidenceRecovering
	if in.Blocked {
		state = admin.EvidenceBlocked
	}
	auths, err := authorities(in.Authorities)
	if err != nil {
		return admin.RecoveryEvidence{}, err
	}
	v := admin.RecoveryEvidence{Schema: admin.EvidenceSchema, Cluster: in.Cluster.String(), Closure: in.Closure.String(),
		Observer: launchOf(in.Observer), ObservedAt: in.ObservedAt.UTC().Format(time.RFC3339Nano), State: state,
		WaitReason: string(reason), Authorities: auths, Promise: promiseOf(in.Promise), UnknownOutcomes: unknownOutcomes(in)}
	convertCuts(&v, in)
	convertOrigins(&v, in)
	convertRefLists(&v, in)
	v.Choices = choices(in, v.UnknownOutcomes)
	return v, nil
}

// Encode builds, encodes and digests the report.
func Encode(in Input) ([]byte, [32]byte, error) {
	v, err := Build(in)
	if err != nil {
		return nil, [32]byte{}, err
	}
	b, err := admin.EncodeRecoveryEvidence(v)
	if err != nil {
		return nil, [32]byte{}, err
	}
	return b, admin.RecoveryEvidenceDigest(b), nil
}

func unknownOutcomes(in Input) bool {
	if in.UnknownFrontier || len(in.Slots) > 0 {
		return true
	}
	for _, o := range in.Origins {
		if o.Report == Missing || o.Report == Unknown {
			return true
		}
	}
	return slices.ContainsFunc(in.Issued, func(i Issued) bool { return i.IssuedThrough == nil })
}

// choices derives the ordered offer list.
func choices(in Input, unknown bool) []admin.EvidenceChoice {
	var out []admin.EvidenceChoice
	missing := slices.Clone(in.Missing)
	var recover []record.Launch
	for _, o := range in.Origins {
		if o.Report == Missing || o.Report == Unknown {
			missing = append(missing, "report:"+launchText(o.Launch))
			recover = append(recover, o.Launch)
		}
	}
	for _, x := range in.Exclusions {
		if x.Route == RouteNone {
			missing = append(missing, "exclusion:"+launchText(x.Launch))
		}
	}
	if len(missing) > 0 {
		out = append(out, admin.EvidenceChoice{Action: "WAIT", Missing: missing})
	}
	for _, l := range recover {
		el := launchOf(l)
		out = append(out, admin.EvidenceChoice{Action: "RECOVER_SOURCE", Launch: &el})
	}
	for _, b := range in.Baselines {
		if b.Validated && allExcluded(in) {
			artifact, checkpoint, slots := b.Artifact, hexOf(b.Checkpoint), u64(b.ExcludedSlots)
			out = append(out, admin.EvidenceChoice{Action: "RESTORE_BASELINE", Artifact: &artifact, Checkpoint: &checkpoint, ExcludedSlots: &slots})
		}
	}
	if offerLoss(in) {
		out = append(out, admin.EvidenceChoice{Action: "ACCEPT_LOSS", AcceptLoss: lossOf(in.AcceptLoss, unknown)})
	}
	return out
}

// offerLoss applies the guard: BLOCKED, no contradiction, and every member
// launch positively excluded (accept-loss can never approve away an
// unexcluded launch).
func offerLoss(in Input) bool {
	if in.AcceptLoss == nil || !in.Blocked || slices.Contains(in.Reasons, Contradiction) || slices.Contains(in.Reasons, ExclusionUnproven) {
		return false
	}
	routes := map[record.Launch]Route{}
	for _, x := range in.Exclusions {
		routes[x.Launch] = x.Route
	}
	for _, o := range in.Origins {
		if r, ok := routes[o.Launch]; !ok || r == RouteNone {
			return false
		}
	}
	return true
}

// allExcluded is the RESTORE_BASELINE guard (SN10): at least one exclusion,
// every listed exclusion has a positive route and every member launch is
// listed, so no serving launch remains.
func allExcluded(in Input) bool {
	if len(in.Exclusions) == 0 {
		return false
	}
	routes := map[record.Launch]Route{}
	for _, x := range in.Exclusions {
		if x.Route == RouteNone {
			return false
		}
		routes[x.Launch] = x.Route
	}
	for _, o := range in.Origins {
		if _, ok := routes[o.Launch]; !ok {
			return false
		}
	}
	return true
}

func lossOf(l *AcceptLoss, unknown bool) *admin.EvidenceAcceptLoss {
	out := &admin.EvidenceAcceptLoss{ExcludedSlots: u64(l.ExcludedSlots), UnknownOutcomes: unknown}
	for _, c := range l.Cuts {
		out.Cuts = append(out.Cuts, admin.EvidenceCut{Volume: c.Volume.String(), Serial: u64(c.Serial)})
	}
	for _, s := range l.Suffixes {
		out.Suffixes = append(out.Suffixes, admin.EvidenceSuffix{Stream: streamOf(s.Stream), After: u64(s.After)})
	}
	return out
}

func hexOf(h record.Hash) string { return hex.EncodeToString(h[:]) }

func launchText(l record.Launch) string { return l.Node.String() + "/" + l.Incarnation.String() }
