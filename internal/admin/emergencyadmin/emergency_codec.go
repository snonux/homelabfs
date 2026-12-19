// Package emergencyadmin holds the `hfsctl emergency` admin codecs (EM24).
// It is separate from internal/admin because it maps to the EM04 objects in
// internal/journal/emergency, whose tests import internal/recovery/loss,
// which imports internal/admin.
package emergencyadmin

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/emergency"
)

// `hfsctl emergency` command surface (EM24; docs/spec/Emergency.md,
// "Concrete operator interface", and docs/spec/Administration.md,
// "Emergency administration codecs"): operation names and levels, the
// request, the plan document wrapping the exact EM04 kind-2 Plan object,
// the approval document mapping one to one to the kind-5 Approval object,
// a replay guard and the audit record. Representation only: the admin1.0
// server dispatches none of these operations (each maps to Recovery and is
// denied with one audit event, or is rejected as an unknown request field).

// Emergency admin operations.
const (
	OpEmergencyStatus          = "emergency-status"
	OpEmergencyPreviewActivate = "emergency-preview-activate"
	OpEmergencyPreviewAdmit    = "emergency-preview-admit"
	OpEmergencyPreviewExit     = "emergency-preview-exit"
	OpEmergencyApprove         = "emergency-approve"
	OpEmergencyApply           = "emergency-apply"
	OpEmergencyResume          = "emergency-resume"
)

// Schemas and bounds of the emergency documents. A 4 MiB object is 5.6 MiB
// of base64; a request may carry a plan and an approval document.
const (
	EmergencyPlanSchema     = "homelabfs.emergency-plan/1"
	EmergencyApprovalSchema = "homelabfs.emergency-approval/1"
	MaxEmergencyDocument    = 6 << 20
	maxEmergencyRequest     = 2*MaxEmergencyDocument + 16<<10
	maxEmergencyClosures    = 4096
)

var emergencyLevels = map[string]admin.Level{OpEmergencyStatus: admin.Read, OpEmergencyPreviewActivate: admin.Read,
	OpEmergencyPreviewAdmit: admin.Read, OpEmergencyPreviewExit: admin.Read,
	OpEmergencyApprove: admin.Recovery, OpEmergencyApply: admin.Recovery, OpEmergencyResume: admin.Recovery}

// EmergencyOperationLevel returns the level of an emergency operation.
func EmergencyOperationLevel(op string) (admin.Level, bool) {
	l, ok := emergencyLevels[op]
	return l, ok
}

// EmergencyAudited reports whether op writes audit events: the Recovery
// operations. Status and preview are never audited, like status.
func EmergencyAudited(op string) bool {
	l, ok := emergencyLevels[op]
	return ok && l == admin.Recovery
}

// Plan actions with an hfsctl contract. Revoke (4), resume (6) and
// supersede (7) plans have none yet and are refused by these codecs.
var emergencyActions = map[emergency.Action]string{emergency.ActionActivate: "activate",
	emergency.ActionActivateWithLoss: "activate-with-loss", emergency.ActionAdmit: "admit", emergency.ActionExit: "exit"}

func emergencyAction(name string) (emergency.Action, error) {
	for a, n := range emergencyActions {
		if n == name {
			return a, nil
		}
	}
	return 0, fmt.Errorf("admin: emergency action %q", name)
}

// EmergencyConfirmText is the exact --confirm text an approve request needs.
func EmergencyConfirmText(action, planSHA256 string) string {
	if len(planSHA256) < 16 {
		return ""
	}
	return "emergency " + action + " " + planSHA256[:16]
}

// EmergencyObjectRef is an ObjectRef: kind, exact length and SHA-256.
type EmergencyObjectRef struct {
	Kind   uint16 `json:"kind"`
	Length uint32 `json:"length"`
	SHA256 string `json:"sha256"`
}

func objectRefDoc(r emergency.ObjectRef) EmergencyObjectRef {
	return EmergencyObjectRef{Kind: uint16(r.Kind), Length: r.Length, SHA256: hex.EncodeToString(r.SHA256[:])}
}

func (r EmergencyObjectRef) object() (emergency.ObjectRef, error) {
	sum, err := parseHash(r.SHA256)
	if err != nil {
		return emergency.ObjectRef{}, err
	}
	ref := emergency.ObjectRef{Kind: emergency.Kind(r.Kind), Length: r.Length, SHA256: sum}
	return ref, ref.Validate()
}

// EmergencyPlanDocument is homelabfs.emergency-plan/1: the exact kind-2
// object bytes of the Emergency-format minor, their digest and a summary
// that must equal the summary derived from the object. The plan digest is
// the object's ObjectRef SHA-256, which the Approval binds.
type EmergencyPlanDocument struct {
	Schema          string             `json:"schema"`
	Action          string             `json:"action"`
	Minor           uint16             `json:"minor"`
	Cluster         string             `json:"cluster"`
	Run             string             `json:"run"`
	Transition      string             `json:"transition"`
	Generation      string             `json:"generation"`
	Designated      string             `json:"designated"`
	ExpectedControl EmergencyObjectRef `json:"expected_control"`
	Members         []string           `json:"members"`
	Peer            string             `json:"peer,omitempty"`
	Closures        []string           `json:"closures"`
	Object          []byte             `json:"object"`
	PlanSHA256      string             `json:"plan_sha256"`
}

// EmergencyPlanDocumentFor decodes the kind-2 object of the minor and
// returns its plan document.
func EmergencyPlanDocumentFor(object []byte, minor uint16) (EmergencyPlanDocument, error) {
	p, err := emergency.DecodePlanObject(object, minor)
	if err != nil {
		return EmergencyPlanDocument{}, err
	}
	action, ok := emergencyActions[p.Action]
	if !ok {
		return EmergencyPlanDocument{}, fmt.Errorf("admin: plan action %d has no hfsctl contract", p.Action)
	}
	sum := sha256.Sum256(object)
	d := EmergencyPlanDocument{Schema: EmergencyPlanSchema, Action: action, Minor: minor,
		Cluster: formatUUID(p.Cluster), Run: formatUUID(p.Run), Transition: formatUUID(p.Transition),
		Generation: formatUUID(p.Generation), Designated: formatUUID(p.Designated),
		ExpectedControl: objectRefDoc(p.ExpectedControl), Members: formatUUIDs(p.Members),
		Closures: []string{}, Object: bytes.Clone(object), PlanSHA256: hex.EncodeToString(sum[:])}
	if p.Peer != nil {
		d.Peer = formatUUID(p.Peer.Node)
	}
	for _, k := range p.Scope.Closures {
		d.Closures = append(d.Closures, formatUUID(k.Closure))
	}
	slices.Sort(d.Closures)
	return d, nil
}

// EmergencyPlanOf returns the EM04 Plan of a plan document.
func EmergencyPlanOf(d EmergencyPlanDocument) (emergency.Plan, error) {
	if err := checkPlanDocument(d); err != nil {
		return emergency.Plan{}, err
	}
	return emergency.DecodePlanObject(d.Object, d.Minor)
}

// EmergencyPlanRef returns the ObjectRef an Approval must name.
func EmergencyPlanRef(d EmergencyPlanDocument) (emergency.ObjectRef, error) {
	if err := checkPlanDocument(d); err != nil {
		return emergency.ObjectRef{}, err
	}
	// The object was decoded at its minor above; RefOf accepts only 2.0.
	return emergency.ObjectRef{Kind: emergency.KindPlan, Length: uint32(len(d.Object)), SHA256: sha256.Sum256(d.Object)}, nil
}

func checkPlanDocument(d EmergencyPlanDocument) error {
	if d.Schema != EmergencyPlanSchema {
		return fmt.Errorf("admin: emergency plan schema %q", d.Schema)
	}
	want, err := EmergencyPlanDocumentFor(d.Object, d.Minor)
	if err != nil {
		return err
	}
	if !planDocumentsEqual(d, want) {
		return errors.New("admin: emergency plan summary disagrees with the plan object")
	}
	return nil
}

func planDocumentsEqual(a, b EmergencyPlanDocument) bool {
	return a.Action == b.Action && a.Minor == b.Minor && a.Cluster == b.Cluster && a.Run == b.Run &&
		a.Transition == b.Transition && a.Generation == b.Generation && a.Designated == b.Designated &&
		a.ExpectedControl == b.ExpectedControl && slices.Equal(a.Members, b.Members) && a.Peer == b.Peer &&
		slices.Equal(a.Closures, b.Closures) && a.PlanSHA256 == b.PlanSHA256
}

// EncodeEmergencyPlan checks the document against its object and returns
// canonical bytes.
func EncodeEmergencyPlan(d EmergencyPlanDocument) ([]byte, error) {
	if err := checkPlanDocument(d); err != nil {
		return nil, err
	}
	return emergencyCanonical(d)
}

// DecodeEmergencyPlan accepts only exact canonical plan document bytes.
func DecodeEmergencyPlan(data []byte) (EmergencyPlanDocument, error) {
	var d EmergencyPlanDocument
	if err := decodeCanonical(data, &d, func() ([]byte, error) { return EncodeEmergencyPlan(d) }); err != nil {
		return EmergencyPlanDocument{}, err
	}
	return d, nil
}

// EmergencyApprover is the approval principal: the policy realm and the
// subject "uid:<uid>" of the kernel-observed approver.
type EmergencyApprover struct {
	Realm   string `json:"realm"`
	Subject string `json:"subject"`
}

// EmergencyApprovalDocument is homelabfs.emergency-approval/1, the kind-5
// Approval field for field: UUIDs in canonical text, digests and the
// signature in lowercase hex, times in RFC 3339 UTC, audit_ordinal in
// decimal text.
type EmergencyApprovalDocument struct {
	Schema       string             `json:"schema"`
	Registry     string             `json:"registry"`
	Cluster      string             `json:"cluster"`
	Transition   string             `json:"transition"`
	Plan         EmergencyObjectRef `json:"plan"`
	Action       string             `json:"action"`
	Approver     EmergencyApprover  `json:"approver"`
	AdminHost    string             `json:"admin_host"`
	AdminBoot    string             `json:"admin_boot"`
	UID          uint32             `json:"uid"`
	Connection   string             `json:"connection"`
	PolicySHA256 string             `json:"policy_sha256"`
	Nonce        string             `json:"nonce"`
	NotBefore    string             `json:"not_before"`
	NotAfter     string             `json:"not_after"`
	AuditOrdinal string             `json:"audit_ordinal"`
	KeyID        string             `json:"key_id"`
	Signature    string             `json:"signature"`
}

// EmergencyApprovalToObject maps the document to the EM04 Approval and
// validates both.
func EmergencyApprovalToObject(d EmergencyApprovalDocument) (emergency.Approval, error) {
	if d.Schema != EmergencyApprovalSchema {
		return emergency.Approval{}, fmt.Errorf("admin: emergency approval schema %q", d.Schema)
	}
	if d.Approver.Subject != admin.ApproverSubject(d.UID) {
		return emergency.Approval{}, errors.New("admin: approver subject does not bind the kernel uid")
	}
	var a emergency.Approval
	var err error
	ids := map[*emergency.UUID]string{&a.Registry: d.Registry, &a.Cluster: d.Cluster, &a.Transition: d.Transition,
		&a.Approver.Realm: d.Approver.Realm, &a.AdminHost: d.AdminHost, &a.AdminBoot: d.AdminBoot,
		&a.Connection: d.Connection, &a.Nonce: d.Nonce, &a.KeyID: d.KeyID}
	for dst, s := range ids {
		var e error
		*dst, e = parseUUID(s)
		err = errors.Join(err, e)
	}
	a.Plan, err = joinRef(err, d.Plan)
	a.Action, err = joinAction(err, d.Action)
	a.PolicySHA256, err = joinHash(err, d.PolicySHA256)
	a.NotBefore, err = joinTime(err, d.NotBefore)
	a.NotAfter, err = joinTime(err, d.NotAfter)
	a.AuditOrdinal, err = joinU64(err, d.AuditOrdinal)
	a.Signature, err = joinSignature(err, d.Signature)
	if err != nil {
		return emergency.Approval{}, err
	}
	a.Approver.Subject = []byte(d.Approver.Subject)
	a.UID = d.UID
	return a, a.Validate()
}

func joinRef(err error, r EmergencyObjectRef) (emergency.ObjectRef, error) {
	ref, e := r.object()
	if e == nil {
		e = ref.Expect(emergency.KindPlan)
	}
	return ref, errors.Join(err, e)
}

func joinAction(err error, s string) (emergency.Action, error) {
	a, e := emergencyAction(s)
	return a, errors.Join(err, e)
}

func joinHash(err error, s string) ([32]byte, error) {
	h, e := parseHash(s)
	return h, errors.Join(err, e)
}

func joinTime(err error, s string) (emergency.Time, error) {
	if e := admin.CheckTime(s); e != nil {
		return emergency.Time{}, errors.Join(err, e)
	}
	t, e := time.Parse(time.RFC3339Nano, s)
	return emergency.Time{Seconds: t.Unix(), Nanoseconds: uint32(t.Nanosecond())}, errors.Join(err, e)
}

func joinU64(err error, s string) (uint64, error) {
	if e := admin.CheckU64(s); e != nil {
		return 0, errors.Join(err, e)
	}
	n, e := strconv.ParseUint(s, 10, 64)
	return n, errors.Join(err, e)
}

func joinSignature(err error, s string) ([64]byte, error) {
	var sig [64]byte
	b, e := parseLowerHex(s, len(sig))
	copy(sig[:], b)
	return sig, errors.Join(err, e)
}

// EmergencyApprovalFromObject maps an EM04 Approval to its document. The
// approver subject must be "uid:<uid>" of the bound kernel UID.
func EmergencyApprovalFromObject(a emergency.Approval) (EmergencyApprovalDocument, error) {
	if err := a.Validate(); err != nil {
		return EmergencyApprovalDocument{}, err
	}
	action, ok := emergencyActions[a.Action]
	if !ok {
		return EmergencyApprovalDocument{}, fmt.Errorf("admin: approval action %d has no hfsctl contract", a.Action)
	}
	d := EmergencyApprovalDocument{Schema: EmergencyApprovalSchema, Registry: formatUUID(a.Registry),
		Cluster: formatUUID(a.Cluster), Transition: formatUUID(a.Transition), Plan: objectRefDoc(a.Plan),
		Action: action, Approver: EmergencyApprover{Realm: formatUUID(a.Approver.Realm), Subject: string(a.Approver.Subject)},
		AdminHost: formatUUID(a.AdminHost), AdminBoot: formatUUID(a.AdminBoot), UID: a.UID,
		Connection: formatUUID(a.Connection), PolicySHA256: hex.EncodeToString(a.PolicySHA256[:]),
		Nonce: formatUUID(a.Nonce), NotBefore: formatTime(a.NotBefore), NotAfter: formatTime(a.NotAfter),
		AuditOrdinal: strconv.FormatUint(a.AuditOrdinal, 10), KeyID: formatUUID(a.KeyID),
		Signature: hex.EncodeToString(a.Signature[:])}
	if _, err := EmergencyApprovalToObject(d); err != nil {
		return EmergencyApprovalDocument{}, err
	}
	return d, nil
}

// EncodeEmergencyApproval validates and returns canonical approval bytes.
func EncodeEmergencyApproval(d EmergencyApprovalDocument) ([]byte, error) {
	if _, err := EmergencyApprovalToObject(d); err != nil {
		return nil, err
	}
	return emergencyCanonical(d)
}

// DecodeEmergencyApproval accepts only exact canonical approval bytes.
func DecodeEmergencyApproval(data []byte) (EmergencyApprovalDocument, error) {
	var d EmergencyApprovalDocument
	if err := decodeCanonical(data, &d, func() ([]byte, error) { return EncodeEmergencyApproval(d) }); err != nil {
		return EmergencyApprovalDocument{}, err
	}
	return d, nil
}

// EmergencyApprovalDigest is SHA-256 over exact canonical approval bytes.
func EmergencyApprovalDigest(canonical []byte) [32]byte { return sha256.Sum256(canonical) }

// EmergencyRequest is one emergency admin request. Plan and Approval carry
// exact canonical document bytes (base64 in JSON). Absent fields are
// omitted; a present field must be nonzero (loss only as true).
type EmergencyRequest struct {
	Version    int      `json:"version"`
	Operation  string   `json:"operation"`
	Transition string   `json:"transition,omitempty"`
	Node       string   `json:"node,omitempty"`
	Closures   []string `json:"closures,omitempty"`
	Loss       bool     `json:"loss,omitempty"`
	Plan       []byte   `json:"plan,omitempty"`
	Approval   []byte   `json:"approval,omitempty"`
	Confirm    string   `json:"confirm,omitempty"`
}

// requestFields lists the required and optional fields per operation.
var requestFields = map[string]struct{ required, optional []string }{
	OpEmergencyStatus:          {nil, []string{"transition"}},
	OpEmergencyPreviewActivate: {[]string{"node", "closures"}, []string{"loss"}},
	OpEmergencyPreviewAdmit:    {[]string{"node", "closures"}, nil},
	OpEmergencyPreviewExit:     {[]string{"node"}, nil},
	OpEmergencyApprove:         {[]string{"plan", "confirm"}, nil},
	OpEmergencyApply:           {[]string{"plan", "approval"}, nil},
	OpEmergencyResume:          {[]string{"transition"}, []string{"approval"}},
}

func (r EmergencyRequest) present() map[string]bool {
	return map[string]bool{"version": true, "operation": true, "transition": r.Transition != "", "node": r.Node != "",
		"closures": len(r.Closures) > 0, "loss": r.Loss, "plan": len(r.Plan) > 0,
		"approval": len(r.Approval) > 0, "confirm": r.Confirm != ""}
}

func presentKeys(m map[string]bool) []string {
	var out []string
	for k, v := range m {
		if v {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// EncodeEmergencyRequest validates the request and returns its JSON line.
func EncodeEmergencyRequest(r EmergencyRequest) ([]byte, error) {
	if err := validateEmergencyRequest(r); err != nil {
		return nil, err
	}
	return json.Marshal(r)
}

// DecodeEmergencyRequest refuses duplicate, unknown, case-variant and null
// fields, trailing data, present zero values and fields the operation does
// not take.
func DecodeEmergencyRequest(data []byte) (EmergencyRequest, error) {
	var r EmergencyRequest
	keys, err := admin.StrictJSONKeys(data, maxEmergencyRequest, &r)
	if err != nil {
		return EmergencyRequest{}, err
	}
	if !slices.Equal(keys, presentKeys(r.present())) {
		return EmergencyRequest{}, errors.New("admin: emergency request field is misspelled or zero")
	}
	if err := validateEmergencyRequest(r); err != nil {
		return EmergencyRequest{}, err
	}
	return r, nil
}

func validateEmergencyRequest(r EmergencyRequest) error {
	fields, ok := requestFields[r.Operation]
	if !ok || r.Version != requestVersion {
		return fmt.Errorf("admin: emergency request version/operation")
	}
	present := r.present()
	for _, f := range fields.required {
		if !present[f] {
			return fmt.Errorf("admin: %s requires %s", r.Operation, f)
		}
	}
	allowed := append([]string{"version", "operation"}, append(fields.required, fields.optional...)...)
	for _, f := range presentKeys(present) {
		if !slices.Contains(allowed, f) {
			return fmt.Errorf("admin: %s does not take %s", r.Operation, f)
		}
	}
	return validateRequestValues(r, present)
}

func validateRequestValues(r EmergencyRequest, present map[string]bool) error {
	var err error
	if present["transition"] {
		err = errors.Join(err, admin.CheckUUID(r.Transition))
	}
	if present["node"] {
		err = errors.Join(err, admin.CheckUUID(r.Node))
	}
	err = errors.Join(err, checkUUIDSet("closure", r.Closures, maxEmergencyClosures))
	var plan EmergencyPlanDocument
	if present["plan"] {
		var e error
		plan, e = DecodeEmergencyPlan(r.Plan)
		err = errors.Join(err, e)
	}
	if present["approval"] {
		_, e := DecodeEmergencyApproval(r.Approval)
		err = errors.Join(err, e)
	}
	if err == nil && r.Operation == OpEmergencyApprove && r.Confirm != EmergencyConfirmText(plan.Action, plan.PlanSHA256) {
		err = errors.New("admin: emergency confirmation text does not match the plan")
	}
	return err
}

func checkUUIDSet(what string, set []string, max int) error {
	if len(set) > max {
		return fmt.Errorf("admin: %d %s entries", len(set), what)
	}
	var err error
	for i, s := range set {
		err = errors.Join(err, admin.CheckUUID(s))
		if i > 0 && set[i-1] >= s {
			err = errors.Join(err, fmt.Errorf("admin: %s list is not a sorted set", what))
		}
	}
	return err
}

// EmergencyApprovalGuard admits an approval for apply or resume at most as
// far as it binds: the exact plan digest and length, action, transition,
// cluster, policy digest and realm, an approver UID the policy lists for
// admin.Recovery, now inside [not_before, not_after), a fresh nonce and a strictly
// increasing audit ordinal. One transition binds one plan: apply consumes
// a fresh approval once; resume presents the recorded approval again or a
// fresh approval of the same plan. A refusal consumes nothing. Capacity is
// fixed; a full guard refuses new approvals instead of forgetting old ones.
// NewEmergencyApprovalGuard keeps this state in memory only;
// OpenEmergencyApprovalGuard (replay.go) loads it from a replay store and
// makes each record durable before the approval is admitted (EW1b C5).
type EmergencyApprovalGuard struct {
	mu           sync.Mutex
	policy       admin.Policy
	policyDigest string
	capacity     int
	nonces       map[string]consumedApproval
	transitions  map[string]string
	lastOrdinal  uint64
	// store is the durable replay state (nil: memory only). failed is set
	// by a store error: the durable state is then unknown and the guard
	// refuses everything for the rest of this lifetime.
	store  ApprovalReplayStore
	failed error
}

type consumedApproval struct{ transition, plan, approval string }

// NewEmergencyApprovalGuard builds a guard over a valid policy.
func NewEmergencyApprovalGuard(p admin.Policy, capacity int) (*EmergencyApprovalGuard, error) {
	b, err := admin.EncodePolicy(p)
	if err != nil {
		return nil, err
	}
	if capacity < 1 {
		return nil, errors.New("admin: approval guard capacity must be positive")
	}
	sum := sha256.Sum256(b)
	return &EmergencyApprovalGuard{policy: p, policyDigest: hex.EncodeToString(sum[:]), capacity: capacity,
		nonces: map[string]consumedApproval{}, transitions: map[string]string{}}, nil
}

// Admit checks one apply or resume against canonical plan and approval
// document bytes and records the approval when it is admitted.
func (g *EmergencyApprovalGuard) Admit(op string, planDoc, approvalDoc []byte, now time.Time) error {
	if op != OpEmergencyApply && op != OpEmergencyResume {
		return fmt.Errorf("admin: %s takes no approval", op)
	}
	plan, err := DecodeEmergencyPlan(planDoc)
	if err != nil {
		return err
	}
	a, err := DecodeEmergencyApproval(approvalDoc)
	if err != nil {
		return err
	}
	if err := g.checkBinding(plan, a, now); err != nil {
		return err
	}
	sum := EmergencyApprovalDigest(approvalDoc)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.failed != nil {
		return fmt.Errorf("admin: approval replay state unknown: %w", g.failed)
	}
	return g.consume(op, plan, a, hex.EncodeToString(sum[:]))
}

func (g *EmergencyApprovalGuard) checkBinding(plan EmergencyPlanDocument, a EmergencyApprovalDocument, now time.Time) error {
	want := EmergencyObjectRef{Kind: uint16(emergency.KindPlan), Length: uint32(len(plan.Object)), SHA256: plan.PlanSHA256}
	if a.Plan != want || a.Action != plan.Action || a.Transition != plan.Transition || a.Cluster != plan.Cluster {
		return errors.New("admin: approval does not bind this plan")
	}
	if a.PolicySHA256 != g.policyDigest || a.Approver.Realm != g.policy.Realm {
		return errors.New("admin: approval names another policy or realm")
	}
	if !g.policy.Allows(admin.Peer{UID: a.UID}, admin.Recovery) {
		return fmt.Errorf("admin: approver uid %d lacks the recovery privilege", a.UID)
	}
	notBefore, err := time.Parse(time.RFC3339Nano, a.NotBefore)
	if err != nil {
		return err
	}
	notAfter, err := time.Parse(time.RFC3339Nano, a.NotAfter)
	if err != nil {
		return err
	}
	if now.Before(notBefore) || !now.Before(notAfter) {
		return errors.New("admin: approval is outside its execution window")
	}
	return nil
}

func (g *EmergencyApprovalGuard) consume(op string, plan EmergencyPlanDocument, a EmergencyApprovalDocument, digest string) error {
	rec := consumedApproval{transition: plan.Transition, plan: plan.PlanSHA256, approval: digest}
	bound, started := g.transitions[plan.Transition]
	if started && bound != plan.PlanSHA256 {
		return errors.New("admin: transition is bound to another plan")
	}
	if prior, seen := g.nonces[a.Nonce]; seen {
		if op == OpEmergencyResume && prior == rec {
			return nil
		}
		return errors.New("admin: replayed approval")
	}
	if op == OpEmergencyApply && started {
		return errors.New("admin: transition already applied; resume it")
	}
	if op == OpEmergencyResume && !started {
		return errors.New("admin: resume of a transition never applied")
	}
	ordinal, err := strconv.ParseUint(a.AuditOrdinal, 10, 64)
	if err != nil || ordinal <= g.lastOrdinal {
		return errors.New("admin: approval audit ordinal does not increase")
	}
	if len(g.nonces) >= g.capacity {
		return errors.New("admin: approval guard is full")
	}
	if g.store != nil {
		// Durable first: an approval is never admitted on a record that a
		// restart could forget.
		c := ConsumedApproval{Nonce: a.Nonce, Transition: rec.transition, PlanSHA256: rec.plan, ApprovalSHA256: rec.approval, Ordinal: ordinal}
		if err := g.store.Consume(c); err != nil {
			g.failed = err
			return fmt.Errorf("admin: approval replay state unknown: %w", err)
		}
	}
	g.nonces[a.Nonce] = rec
	g.transitions[plan.Transition] = plan.PlanSHA256
	g.lastOrdinal = ordinal
	return nil
}

// EmergencyAuditApprover is the approver an audit event binds.
type EmergencyAuditApprover struct {
	Realm   string `json:"realm"`
	Subject string `json:"subject"`
	UID     uint32 `json:"uid"`
}

// EmergencyEvent is the audit record of an audited emergency operation. A
// non-denied event binds transition, action and plan digest; it also binds
// the approval digest, approver and window, except the intent of an approve
// (no approval exists yet). Null means not known or not reached.
type EmergencyEvent struct {
	Time           time.Time               `json:"time"`
	Peer           admin.Peer              `json:"peer"`
	NodeID         string                  `json:"node_id"`
	Operation      string                  `json:"operation"`
	Outcome        string                  `json:"outcome"`
	Transition     *string                 `json:"transition"`
	Action         *string                 `json:"action"`
	PlanSHA256     *string                 `json:"plan_sha256"`
	ApprovalSHA256 *string                 `json:"approval_sha256"`
	Approver       *EmergencyAuditApprover `json:"approver"`
	NotBefore      *string                 `json:"not_before"`
	NotAfter       *string                 `json:"not_after"`
}

// EncodeEmergencyEvent validates one audit record and returns its JSON line.
func EncodeEmergencyEvent(e EmergencyEvent) ([]byte, error) {
	err := admin.CheckEnum("emergency outcome", e.Outcome, []string{admin.LossDenied, admin.LossRequested, admin.LossApplied, admin.LossRejected})
	if !EmergencyAudited(e.Operation) {
		err = errors.Join(err, fmt.Errorf("admin: emergency operation %q is not audited", e.Operation))
	}
	if e.NodeID == "" || len(e.NodeID) > 64 {
		err = errors.Join(err, errors.New("admin: emergency event node id"))
	}
	err = errors.Join(err, checkEventPlan(e), checkEventApproval(e))
	if err != nil {
		return nil, err
	}
	return json.Marshal(e)
}

func init() { admin.RegisterEmergencyAuditLine(ValidateEmergencyEventLine) }

// ValidateEmergencyEventLine accepts exactly the bytes EncodeEmergencyEvent
// writes for a valid event: strict fields, every key present, no trailing
// data. The audit log uses it for EmergencyEvent lines (EW1b C1).
func ValidateEmergencyEventLine(line []byte) error {
	var e EmergencyEvent
	d := json.NewDecoder(bytes.NewReader(line))
	d.DisallowUnknownFields()
	if err := d.Decode(&e); err != nil {
		return err
	}
	b, err := EncodeEmergencyEvent(e)
	if err != nil {
		return err
	}
	if !bytes.Equal(b, line) {
		return errors.New("admin: noncanonical emergency audit line")
	}
	return nil
}

func checkEventPlan(e EmergencyEvent) error {
	if e.Outcome != admin.LossDenied && (e.Transition == nil || e.Action == nil || e.PlanSHA256 == nil) {
		return errors.New("admin: emergency event lacks transition, action or plan digest")
	}
	var err error
	if e.Transition != nil {
		err = errors.Join(err, admin.CheckUUID(*e.Transition))
	}
	if e.Action != nil {
		_, ae := emergencyAction(*e.Action)
		err = errors.Join(err, ae)
	}
	if e.PlanSHA256 != nil {
		err = errors.Join(err, admin.CheckHash(*e.PlanSHA256))
	}
	return err
}

func checkEventApproval(e EmergencyEvent) error {
	set := []bool{e.ApprovalSHA256 != nil, e.Approver != nil, e.NotBefore != nil, e.NotAfter != nil}
	all, none := !slices.Contains(set, false), !slices.Contains(set, true)
	intent := e.Operation == OpEmergencyApprove && e.Outcome == admin.LossRequested
	switch {
	case none && (e.Outcome == admin.LossDenied || intent):
		return nil
	case !all:
		return errors.New("admin: emergency event binds part of an approval")
	}
	err := errors.Join(admin.CheckHash(*e.ApprovalSHA256), admin.CheckUUID(e.Approver.Realm), admin.CheckTime(*e.NotBefore), admin.CheckTime(*e.NotAfter))
	if e.Approver.Subject != admin.ApproverSubject(e.Approver.UID) {
		err = errors.Join(err, errors.New("admin: audited approver subject does not bind its uid"))
	}
	if e.Operation == OpEmergencyApprove && e.Approver.UID != e.Peer.UID {
		err = errors.Join(err, errors.New("admin: approve audited for another uid"))
	}
	if err == nil && !timeBefore(*e.NotBefore, *e.NotAfter) {
		err = errors.New("admin: audited approval window is empty")
	}
	return err
}

func timeBefore(a, b string) bool {
	ta, ea := time.Parse(time.RFC3339Nano, a)
	tb, eb := time.Parse(time.RFC3339Nano, b)
	return ea == nil && eb == nil && ta.Before(tb)
}

// Canonical and scalar helpers.

func decodeCanonical(data []byte, v any, encode func() ([]byte, error)) error {
	if err := strictJSON(data, MaxEmergencyDocument, v); err != nil {
		return err
	}
	b, err := encode()
	if err != nil {
		return err
	}
	if !bytes.Equal(b, data) {
		return errors.New("admin: noncanonical emergency document")
	}
	return nil
}

func emergencyCanonical(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	b, err := admin.CanonicalJSON(raw)
	if err != nil {
		return nil, err
	}
	if len(b) > MaxEmergencyDocument {
		return nil, errors.New("admin: emergency document exceeds its bound")
	}
	return b, nil
}

func formatUUID(u emergency.UUID) string {
	h := hex.EncodeToString(u[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func formatUUIDs(us []emergency.UUID) []string {
	out := make([]string, 0, len(us))
	for _, u := range us {
		out = append(out, formatUUID(u))
	}
	return out
}

func parseUUID(s string) (emergency.UUID, error) {
	var u emergency.UUID
	if err := admin.CheckUUID(s); err != nil {
		return u, err
	}
	b, err := hex.DecodeString(s[:8] + s[9:13] + s[14:18] + s[19:23] + s[24:])
	copy(u[:], b)
	return u, err
}

func parseHash(s string) ([32]byte, error) {
	var h [32]byte
	if err := admin.CheckHash(s); err != nil {
		return h, err
	}
	b, err := hex.DecodeString(s)
	copy(h[:], b)
	return h, err
}

func parseLowerHex(s string, n int) ([]byte, error) {
	if s != strings.ToLower(s) {
		return nil, fmt.Errorf("admin: hex %q is not lowercase", s)
	}
	b, err := hex.DecodeString(s)
	if err == nil && len(b) != n {
		err = fmt.Errorf("admin: hex value has %d bytes, want %d", len(b), n)
	}
	return b, err
}

func formatTime(t emergency.Time) string {
	return time.Unix(t.Seconds, int64(t.Nanoseconds)).UTC().Format(time.RFC3339Nano)
}

// requestVersion is the admin protocol version the emergency requests use.
const requestVersion = 1

func strictJSON(data []byte, max int, v any) error {
	_, err := admin.StrictJSONKeys(data, max, v)
	return err
}
