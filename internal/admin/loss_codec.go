package admin

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Accept-loss command surface (RC17; docs/spec/Takeover.md, "Accept-loss
// command"): the admin operation names, the request type, the canonical plan
// and approval documents and the audit record. Representation only: the
// admin1.0 server dispatches none of these operations unless Config.Loss
// is set (W2, loss_serve.go): without it it maps them to the Recovery level
// and admits none, so each gets one denied event.

// Accept-loss admin operations.
const (
	OpRecoveryEvidence = "recovery-evidence"
	OpLossPreview      = "loss-preview"
	OpLossApprove      = "loss-approve"
	OpAcceptLoss       = "accept-loss"
	OpLossStatus       = "loss-status"
	OpLossResume       = "loss-resume"
)

// ActionRestoreBaseline is the loss-approve action of an intentional
// rollback through a RESTORE_BASELINE offer (SN10); OpAcceptLoss is the
// other action and the default when a request names none.
const ActionRestoreBaseline = "restore-baseline"

// LossActions are the approval actions a loss-approve request may name.
var LossActions = []string{OpAcceptLoss, ActionRestoreBaseline}

// Schemas and bounds of the loss documents.
const (
	LossPlanSchema     = "homelabfs.loss-plan/1"
	LossApprovalSchema = "homelabfs.loss-approval/1"
	MaxLossDocument    = 4 << 20
)

// Audit outcomes of the loss operations. There is no uncertain event.
const (
	LossDenied    = "denied"
	LossRequested = "requested"
	LossApplied   = "applied"
	LossRejected  = "rejected"
)

// LossSteps are the step names an audit event or status may carry.
var LossSteps = []string{"L0", "L1", "L2", "L3", "L4", "L5", "L6", "L7"}

var lossLevels = map[string]Level{OpRecoveryEvidence: Read, OpLossPreview: Read, OpLossStatus: Read,
	OpLossApprove: Recovery, OpAcceptLoss: Recovery, OpLossResume: Recovery}

// LossOperationLevel returns the level of an accept-loss operation.
func LossOperationLevel(op string) (Level, bool) {
	l, ok := lossLevels[op]
	return l, ok
}

// LossAudited reports whether op writes audit events. Read-level operations
// are never audited, admitted or refused, like status.
func LossAudited(op string) bool {
	l, ok := lossLevels[op]
	return ok && l != Read
}

// LossDigest is SHA-256 over exact canonical document bytes (plan, approval).
func LossDigest(canonical []byte) [32]byte { return sha256.Sum256(canonical) }

// LossConfirmText is the exact --confirm text an accept-loss approval
// requires.
func LossConfirmText(closure, planSHA256 string) string {
	return LossActionConfirmText(OpAcceptLoss, closure, planSHA256)
}

// LossActionConfirmText is the exact --confirm text of an approval with
// action: "<action> <closure> <first 16 hex of plan_sha256>". An unknown
// action has none.
func LossActionConfirmText(action, closure, planSHA256 string) string {
	if len(planSHA256) < 16 || !slices.Contains(LossActions, action) {
		return ""
	}
	return action + " " + closure + " " + planSHA256[:16]
}

// CheckLossConfirm refuses any confirmation other than the exact
// accept-loss text: a generic --yes or --approved-run never substitutes.
func CheckLossConfirm(confirm, closure, planSHA256 string) error {
	return CheckLossActionConfirm(OpAcceptLoss, confirm, closure, planSHA256)
}

// CheckLossActionConfirm refuses any confirmation other than the exact text
// of action; the other action's text never substitutes.
func CheckLossActionConfirm(action, confirm, closure, planSHA256 string) error {
	want := LossActionConfirmText(action, closure, planSHA256)
	if want == "" || confirm != want {
		return errors.New("admin: loss confirmation text does not match the plan")
	}
	return nil
}

// LossPlan is homelabfs.loss-plan/1. The emergency observation must show no
// intent and no active generation for any member.
type LossPlan struct {
	Schema                   string           `json:"schema"`
	Evidence                 string           `json:"evidence_sha256"`
	Cluster                  string           `json:"cluster"`
	Closure                  string           `json:"closure"`
	Transition               string           `json:"transition"`
	ExpectedRegistryRevision string           `json:"expected_registry_revision"`
	ExpectedPolicyRevision   string           `json:"expected_policy_revision"`
	Emergency                LossEmergency    `json:"emergency"`
	Predecessors             []string         `json:"predecessors"`
	Cuts                     []LossCut        `json:"cuts"`
	Baselines                []string         `json:"baselines"`
	Suffixes                 []EvidenceSuffix `json:"suffixes"`
	Uncertain                []EvidenceRef    `json:"uncertain"`
	Preserve                 []LossPreserve   `json:"preserve"`
	Former                   []LossFormer     `json:"former"`
	Prospective              LossPair         `json:"prospective"`
	ObservedMaxSerial        string           `json:"observed_max_serial"`
	// Terms is the SHA-256 of the terms of a rollback, which has them in every case (restore-baseline). A plan of accept-loss has
	// none, and the bytes that it always had.
	Terms string `json:"terms_sha256,omitempty"`
}

// LossEmergency is the observed emergency-registry state.
type LossEmergency struct {
	Revision string   `json:"revision"`
	Intents  []string `json:"intents"`
	Active   []string `json:"active"`
}

// LossCut is one volume's loss cut: the selected slot and its certificate.
type LossCut struct {
	Volume      string         `json:"volume"`
	Authority   string         `json:"authority"`
	Sequencer   EvidenceLaunch `json:"sequencer"`
	Serial      string         `json:"serial"`
	Certificate EvidenceRef    `json:"certificate"`
}

// LossPreserve is one holder's old stream to preserve.
type LossPreserve struct {
	Holder  EvidenceLaunch `json:"holder"`
	Stream  EvidenceStream `json:"stream"`
	Through string         `json:"through"`
	Last    *EvidenceRef   `json:"last"`
}

// LossFormer is one former launch with its positive exclusion route.
type LossFormer struct {
	Launch      EvidenceLaunch `json:"launch"`
	Route       string         `json:"route"`
	Attestation string         `json:"attestation"`
}

// LossPair is the prospective A and B.
type LossPair struct {
	A EvidenceLaunch `json:"a"`
	B EvidenceLaunch `json:"b"`
}

// LossApproval is homelabfs.loss-approval/1.
type LossApproval struct {
	Schema                   string           `json:"schema"`
	Action                   string           `json:"action"`
	PlanSHA256               string           `json:"plan_sha256"`
	Closure                  string           `json:"closure"`
	Transition               string           `json:"transition"`
	ExpectedRegistryRevision string           `json:"expected_registry_revision"`
	EvidenceSHA256           string           `json:"evidence_sha256"`
	Acknowledged             LossAcknowledged `json:"acknowledged"`
	Approver                 LossApprover     `json:"approver"`
	Nonce                    string           `json:"nonce"`
}

// LossAcknowledged is what the approver acknowledged losing.
type LossAcknowledged struct {
	ExcludedSlots    string `json:"excluded_slots"`
	UnknownOutcomes  bool   `json:"unknown_outcomes"`
	ExcludedSuffixes string `json:"excluded_suffixes"`
}

// LossApprover is the kernel-observed approver peer; PID null is unknown.
type LossApprover struct {
	UID uint32 `json:"uid"`
	GID uint32 `json:"gid"`
	PID *int32 `json:"pid"`
}

// Approver is p as an approval names it.
func (p Peer) Approver() LossApprover { return LossApprover{UID: p.UID, GID: p.GID, PID: p.PID} }

// LossRequest is one accept-loss admin request. Plan and Approval carry the
// exact canonical document bytes (base64 in JSON).
type LossRequest struct {
	Version    int    `json:"version"`
	Operation  string `json:"operation"`
	Closure    string `json:"closure,omitempty"`
	Transition string `json:"transition,omitempty"`
	Plan       []byte `json:"plan,omitempty"`
	Approval   []byte `json:"approval,omitempty"`
	Confirm    string `json:"confirm,omitempty"`
	// Action is the loss-approve action (SN10); absent means accept-loss.
	Action string `json:"action,omitempty"`
	// ConfirmVolume and ConfirmEvidence are the volume ID and the full
	// evidence digest (64 hex) typed back by the operator. A served
	// command (W2, loss.Command with VolumeID set) requires both on
	// loss-approve, accept-loss and loss-resume.
	ConfirmVolume   string `json:"confirm_volume,omitempty"`
	ConfirmEvidence string `json:"confirm_evidence,omitempty"`
}

// LossAction is the request's approval action, accept-loss when absent.
func (r LossRequest) LossAction() string {
	if r.Action == "" {
		return OpAcceptLoss
	}
	return r.Action
}

// LossEvent is the audit record of an audited loss operation: the admin
// event fields plus plan_sha256, approval_sha256, transition and step (null
// when not known or not reached).
type LossEvent struct {
	Time           time.Time `json:"time"`
	Peer           Peer      `json:"peer"`
	NodeID         string    `json:"node_id"`
	Operation      string    `json:"operation"`
	Outcome        string    `json:"outcome"`
	Closure        string    `json:"closure"`
	PlanSHA256     *string   `json:"plan_sha256"`
	ApprovalSHA256 *string   `json:"approval_sha256"`
	Transition     *string   `json:"transition"`
	Step           *string   `json:"step"`
}

// EncodeLossPlan normalizes, validates and returns canonical plan bytes.
func EncodeLossPlan(p LossPlan) ([]byte, error) {
	normalizePlan(&p)
	if err := validatePlan(p); err != nil {
		return nil, err
	}
	return canonicalDocument(p)
}

// DecodeLossPlan accepts only exact canonical plan bytes.
func DecodeLossPlan(data []byte) (LossPlan, error) {
	var p LossPlan
	if err := strictDecode(data, &p); err != nil {
		return LossPlan{}, err
	}
	b, err := EncodeLossPlan(p)
	if err != nil {
		return LossPlan{}, err
	}
	if !bytes.Equal(b, data) {
		return LossPlan{}, errors.New("admin: noncanonical loss plan")
	}
	return p, nil
}

// EncodeLossApproval validates and returns canonical approval bytes.
func EncodeLossApproval(a LossApproval) ([]byte, error) {
	if err := validateApproval(a); err != nil {
		return nil, err
	}
	return canonicalDocument(a)
}

// DecodeLossApproval accepts only exact canonical approval bytes.
func DecodeLossApproval(data []byte) (LossApproval, error) {
	var a LossApproval
	if err := strictDecode(data, &a); err != nil {
		return LossApproval{}, err
	}
	b, err := EncodeLossApproval(a)
	if err != nil {
		return LossApproval{}, err
	}
	if !bytes.Equal(b, data) {
		return LossApproval{}, errors.New("admin: noncanonical loss approval")
	}
	return a, nil
}

// EncodeLossRequest checks the version and operation and returns the JSON line.
func EncodeLossRequest(r LossRequest) ([]byte, error) {
	if _, ok := LossOperationLevel(r.Operation); !ok || r.Version != protocolVersion {
		return nil, fmt.Errorf("admin: loss request version/operation")
	}
	if !slices.Contains(LossActions, r.LossAction()) {
		return nil, fmt.Errorf("admin: loss request action %q", r.Action)
	}
	return json.Marshal(r)
}

// DecodeLossRequest rejects unknown fields, trailing data and non-loss
// operations.
func DecodeLossRequest(data []byte) (LossRequest, error) {
	var r LossRequest
	if err := strictDecode(data, &r); err != nil {
		return LossRequest{}, err
	}
	if _, err := EncodeLossRequest(r); err != nil {
		return LossRequest{}, err
	}
	return r, nil
}

// EncodeLossEvent validates one audit record and returns its JSON line.
func EncodeLossEvent(e LossEvent) ([]byte, error) {
	err := checkEnum("loss outcome", e.Outcome, []string{LossDenied, LossRequested, LossApplied, LossRejected})
	if !LossAudited(e.Operation) {
		err = errors.Join(err, fmt.Errorf("admin: loss operation %q is not audited", e.Operation))
	}
	if e.Step != nil {
		err = errors.Join(err, checkEnum("loss step", *e.Step, LossSteps))
	}
	for _, h := range []*string{e.PlanSHA256, e.ApprovalSHA256} {
		if h != nil {
			err = errors.Join(err, checkHash(*h))
		}
	}
	if e.Transition != nil {
		err = errors.Join(err, checkUUID(*e.Transition))
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(e)
}

func strictDecode(data []byte, v any) error {
	if len(data) > MaxLossDocument {
		return errors.New("admin: loss document exceeds 4 MiB")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("admin: trailing loss document data")
	}
	return nil
}

func canonicalDocument(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	b, err := canonicalJSON(raw)
	if err != nil {
		return nil, err
	}
	if len(b) > MaxLossDocument {
		return nil, errors.New("admin: loss document exceeds 4 MiB")
	}
	return b, nil
}

func normalizePlan(p *LossPlan) {
	str := func(s string) string { return s }
	p.Emergency.Intents = sortedBy(p.Emergency.Intents, str)
	p.Emergency.Active = sortedBy(p.Emergency.Active, str)
	p.Predecessors = sortedBy(p.Predecessors, str)
	p.Cuts = sortedBy(p.Cuts, func(c LossCut) string { return c.Volume })
	p.Baselines = sortedBy(p.Baselines, str)
	p.Suffixes = sortedBy(p.Suffixes, func(s EvidenceSuffix) string { return streamKey(s.Stream) })
	p.Uncertain = sortedBy(p.Uncertain, refKey)
	p.Preserve = sortedBy(p.Preserve, func(x LossPreserve) string { return launchKey(x.Holder) + "|" + streamKey(x.Stream) })
	p.Former = sortedBy(p.Former, func(f LossFormer) string { return launchKey(f.Launch) })
}

func validatePlan(p LossPlan) error {
	if p.Schema != LossPlanSchema {
		return fmt.Errorf("admin: loss plan schema %q", p.Schema)
	}
	err := errors.Join(checkHash(p.Evidence), checkUUID(p.Cluster), checkUUID(p.Closure), checkUUID(p.Transition),
		checkPositive(p.ExpectedRegistryRevision), checkPositive(p.ExpectedPolicyRevision), checkU64(p.Emergency.Revision),
		checkU64(p.ObservedMaxSerial), checkLaunch(p.Prospective.A), checkLaunch(p.Prospective.B))
	if len(p.Emergency.Intents) > 0 || len(p.Emergency.Active) > 0 {
		err = errors.Join(err, errors.New("admin: loss plan observes an emergency intent or active generation"))
	}
	if len(p.Predecessors) == 0 || len(p.Cuts) == 0 || len(p.Preserve) == 0 || len(p.Former) == 0 {
		err = errors.Join(err, errors.New("admin: loss plan needs predecessors, cuts, preserved holders and former launches"))
	}
	if p.Prospective.A.Node == p.Prospective.B.Node {
		err = errors.Join(err, errors.New("admin: prospective A and B on one node"))
	}
	for _, h := range append(slices.Clone(p.Predecessors), p.Baselines...) {
		err = errors.Join(err, checkHash(h))
	}
	if p.Terms != "" {
		err = errors.Join(err, checkHash(p.Terms))
		if p.Terms == strings.Repeat("0", 64) || len(p.Baselines) != 1 {
			err = errors.Join(err, errors.New("admin: the plan of a rollback needs the hash of its terms and exactly one baseline"))
		}
	}
	return errors.Join(err, validatePlanCuts(p), validatePlanLists(p))
}

func validatePlanCuts(p LossPlan) error {
	err := unique("loss cut", p.Cuts, func(c LossCut) string { return c.Volume })
	for _, c := range p.Cuts {
		err = errors.Join(err, checkUUID(c.Volume), checkHash(c.Authority), checkLaunch(c.Sequencer), checkPositive(c.Serial), checkRef(c.Certificate))
		if !slices.Contains(p.Predecessors, c.Authority) {
			err = errors.Join(err, errors.New("admin: loss cut authority is not a predecessor"))
		}
	}
	return err
}

func validatePlanLists(p LossPlan) error {
	err := errors.Join(unique("loss suffix", p.Suffixes, func(s EvidenceSuffix) string { return streamKey(s.Stream) }),
		unique("former launch", p.Former, func(f LossFormer) string { return launchKey(f.Launch) }),
		unique("preserved copy", p.Preserve, func(x LossPreserve) string { return launchKey(x.Holder) + "|" + streamKey(x.Stream) }),
		unique("predecessor", p.Predecessors, func(s string) string { return s }))
	for _, s := range p.Suffixes {
		err = errors.Join(err, checkStream(s.Stream), checkU64(s.After))
	}
	for _, r := range p.Uncertain {
		err = errors.Join(err, checkRef(r))
	}
	for _, x := range p.Preserve {
		err = errors.Join(err, checkLaunch(x.Holder), checkStream(x.Stream), checkU64(x.Through), checkOptRef(x.Last))
		if (x.Last != nil) != (x.Through != "0") {
			err = errors.Join(err, errors.New("admin: preserved copy last iff a prefix"))
		}
	}
	for _, f := range p.Former {
		err = errors.Join(err, checkLaunch(f.Launch), checkHash(f.Attestation),
			checkEnum("exclusion route", f.Route, evidenceRoutes[:len(evidenceRoutes)-1]))
	}
	return err
}

func validateApproval(a LossApproval) error {
	if a.Schema != LossApprovalSchema || !slices.Contains(LossActions, a.Action) {
		return fmt.Errorf("admin: loss approval schema/action %q/%q", a.Schema, a.Action)
	}
	err := errors.Join(checkHash(a.PlanSHA256), checkUUID(a.Closure), checkUUID(a.Transition), checkPositive(a.ExpectedRegistryRevision),
		checkHash(a.EvidenceSHA256), checkU64(a.Acknowledged.ExcludedSlots), checkU64(a.Acknowledged.ExcludedSuffixes), checkHash(a.Nonce))
	if !a.Acknowledged.UnknownOutcomes {
		err = errors.Join(err, errors.New("admin: loss approval must acknowledge unknown outcomes"))
	}
	if a.Nonce == strings.Repeat("0", 64) {
		err = errors.Join(err, errors.New("admin: loss approval zero nonce"))
	}
	return err
}

func checkPositive(s string) error {
	if err := checkU64(s); err != nil {
		return err
	}
	if s == "0" {
		return fmt.Errorf("admin: loss value must be positive")
	}
	return nil
}
