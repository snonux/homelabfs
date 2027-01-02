package transition

import "slices"

// Phase is one of the seven all-origin transition phases. The numbers are the
// high nibble of every step code (code = phase × 16 + n).
type Phase uint8

const (
	Discovered Phase = iota + 1
	Closing
	Surveying
	Selecting
	Materializing
	Installing
	Serving
)

var phaseNames = [...]string{"", "DISCOVERED", "CLOSING", "SURVEYING", "SELECTING", "MATERIALIZING", "INSTALLING", "SERVING"}

func (p Phase) String() string {
	if int(p) < len(phaseNames) && p != 0 {
		return phaseNames[p]
	}
	return "UNKNOWN"
}

// Trigger is the entry hold recorded in the attempt header.
type Trigger uint8

const (
	TriggerSequencer Trigger = iota + 1 // WAITING(sequencer-transition)
	TriggerPartner                      // WAITING(partner-transition); runs the RC02b step set
	TriggerCold                         // cold all-node start without a continuous A
	TriggerPlacement                    // placement move or re-install (nr3); runs PlacementSteps
	TriggerAdmit                        // admission of a node into S (nr3); runs AdmitSteps
)

// TriggerReplace is a lost owner partner beside a sequencer that lives, which leads the attempt and stays the sequencer. It runs Steps, as a
// takeover does (docs/spec/Takeover/23-a-new-partner.md), and not the shorter list of TriggerPartner, which is not built. 6 is the rollback of
// coord, which no controller of a takeover runs.
const TriggerReplace Trigger = 7

// TriggerThird is a lost node that has no role, beside a sequencer and a partner that both live and stay what they are. The sequencer leads the
// attempt, which runs Steps too (docs/spec/Takeover/25-a-third-node-given-up.md).
const TriggerThird Trigger = 8

// Stays reports whether the sequencer of the authority that ends goes on in the next one, and leads the attempt itself.
func (t Trigger) Stays() bool { return t == TriggerReplace || t == TriggerThird }

// Valid reports whether an attempt log can have t.
func (t Trigger) Valid() bool {
	return t >= TriggerSequencer && t <= TriggerAdmit || t.Stays()
}

// OfTakeover reports whether t runs Steps at the two nodes of a pair, which answer D3 to C2 only for such an attempt.
func (t Trigger) OfTakeover() bool {
	return t == TriggerSequencer || t == TriggerCold || t.Stays()
}

// ofManifest is t in a manifest, which knows no trigger of its own for a sequencer that stays. Who is its partner then, the manifest says.
func (t Trigger) ofManifest() uint8 {
	if t.Stays() {
		return uint8(TriggerPartner)
	}
	return uint8(t)
}

// Hold is the record and status hold value.
type Hold uint8

const (
	Running Hold = iota
	Waiting
	NeedsOperator
	Quarantined
)

var holdNames = [...]string{"", "WAITING", "NEEDS_OPERATOR", "QUARANTINED"}

func (h Hold) String() string {
	if int(h) < len(holdNames) {
		return holdNames[h]
	}
	return "UNKNOWN"
}

// Record types.
const (
	TypeAttempt uint8 = iota + 1
	TypeIntent
	TypeComplete
	TypeHold
	TypeResume
	TypeSuperseded
	TypeFinished
)

// Evidence classes of the controller record. ClassBytes is no evidence: it names in an INTENT the
// stored bytes that the step sends, and stands nowhere else.
const (
	ClassFrame       uint8 = iota + 1 // normal frame ref
	ClassAuthority                    // NormalAuthority object
	ClassExclusion                    // HFSNEXA attestation
	ClassFence                        // native-vm-stop-v1 attestation, or a recorded stop
	ClassEtcd                         // etcd value
	ClassAcknowledge                  // participant acknowledgement
	ClassBytes                        // the SHA-256 of bytes that were stored first
)

// Step is one row of the R10 step list.
type Step struct {
	ID   string // D1 … V1
	Code uint16
	Name string
	// Participant marks a per-participant step: it runs once per instance.
	Participant bool
	// Classes is the evidence groups COMPLETE needs: at least one item of
	// some class in every group, and no item outside all groups. Several
	// classes in one group are alternatives ("or"); several groups are all
	// required ("and"). Nil means a decision step whose evidence may be empty
	// (decided 2026-12-12 under the owner's delegation; the owner may
	// override).
	Classes [][]uint8
}

// Phase returns the step's phase.
func (s Step) Phase() Phase { return Phase(s.Code >> 4) }

// Steps is the step set of SEQUENCER, COLD and REPLACE attempts: every row of the R10
// step list except the PARTNER-only rows I6–I10, in table order.
var Steps = []Step{
	{"D1", 17, "discover.closure", false, [][]uint8{{ClassAuthority}}},
	{"D2", 18, "discover.reserve", false, [][]uint8{{ClassEtcd}}},
	{"D3", 19, "discover.gate", true, [][]uint8{{ClassAcknowledge}}},
	{"D4", 20, "discover.preserve-ram", true, [][]uint8{{ClassFrame, ClassAcknowledge}}},
	{"D5", 21, "discover.recheck", false, [][]uint8{{ClassAuthority}}},
	{"C1", 33, "close.promise", true, [][]uint8{{ClassAcknowledge}}},
	{"C2", 34, "close.rights", true, [][]uint8{{ClassAcknowledge}, {ClassFrame}}},
	{"C3", 35, "close.domains", true, [][]uint8{{ClassAcknowledge, ClassFence}}},
	{"C4", 36, "close.verify", false, nil},
	{"S1", 49, "survey.request", true, [][]uint8{{ClassFrame}}},
	{"S2", 50, "survey.preserve", true, [][]uint8{{ClassFrame}}},
	{"S3", 51, "survey.exclusion", false, [][]uint8{{ClassExclusion, ClassFence}}},
	{"S4", 52, "survey.equivalents", false, nil},
	{"S5", 53, "survey.close", false, nil},
	{"L1", 65, "select.frontier", false, nil},
	{"L2", 66, "select.resolve", false, nil},
	{"M1", 81, "materialize.pair", false, [][]uint8{{ClassAcknowledge}}},
	{"M2", 82, "materialize.write-a", true, [][]uint8{{ClassFrame}, {ClassAcknowledge}}},
	{"M3", 83, "materialize.write-b", true, [][]uint8{{ClassFrame}, {ClassAcknowledge}}},
	{"M4", 84, "materialize.verify", true, [][]uint8{{ClassAcknowledge}}},
	{"I1", 97, "install.authority", false, [][]uint8{{ClassAuthority}}},
	{"I2", 98, "install.manifest", true, [][]uint8{{ClassFrame}}},
	{"I3", 99, "install.participants", true, [][]uint8{{ClassAcknowledge}}},
	{"I4", 100, "install.activate", false, [][]uint8{{ClassEtcd}}},
	{"I5", 101, "install.barriers", true, [][]uint8{{ClassExclusion, ClassFence}, {ClassAcknowledge}}},
	{"V1", 113, "serve.open", true, [][]uint8{{ClassAcknowledge}}},
}

// partnerOnly is the PARTNER-only rows I6–I10 (codes 102–106). In table
// order they sit before I1 but keep their codes, so I1–I5 keep theirs.
var partnerOnly = []Step{
	{"I6", 102, "install.quiesce", true, [][]uint8{{ClassAcknowledge}}},
	// I7 completes from A's publication of the head slot or W's sealed
	// report (frame or acknowledgement), or, with no instance, from the I6
	// acknowledgement (decided 2026-12-13 under the owner's delegation; the
	// owner may override).
	{"I7", 103, "install.origin-close", true, [][]uint8{{ClassFrame, ClassAcknowledge}}},
	{"I8", 104, "install.promise", true, [][]uint8{{ClassAcknowledge}}},
	{"I9", 105, "install.seal", true, [][]uint8{{ClassFrame}}},
	{"I10", 106, "install.recovery", true, [][]uint8{{ClassFrame}}},
}

// codeI7 is the only per-participant step that may run without an instance
// (RC02b: no unpublished W head slot at I6).
const codeI7 uint16 = 103

// codeC3 is the only step that may write a further INTENT (Takeover, part 8, "Bytes first").
const codeC3 uint16 = 35

// partnerSkipped is the rows a PARTNER attempt never runs: their work is
// done by I6–I10 or not needed because A is continuous (RC02b).
var partnerSkipped = []string{"C1", "C3", "S1", "S2", "S4", "S5", "L1", "I5"}

// PartnerSteps is the RC02b step set of a PARTNER attempt in table order:
// 23 steps. C2 and S3 complete from A's acknowledgement alone (A revokes the
// old B launch; no frame, exclusion or fence is involved).
var PartnerSteps = partnerSteps()

func partnerSteps() []Step {
	var out []Step
	for _, s := range Steps {
		if slices.Contains(partnerSkipped, s.ID) {
			continue
		}
		if s.ID == "I1" {
			out = append(out, partnerOnly...)
		}
		if s.ID == "C2" || s.ID == "S3" {
			s.Classes = [][]uint8{{ClassAcknowledge}}
		}
		out = append(out, s)
	}
	return out
}

// placementOnly is the PLACEMENT-only rows P1 and P2 (codes 107 and 108,
// Takeover.md "EM20 assignment"). P1 completes from D's durable receipt, P2
// from the verified kind-29 readiness ref.
var placementOnly = []Step{
	{"P1", 107, "placement.catchup", true, [][]uint8{{ClassFrame, ClassAcknowledge}}},
	{"P2", 108, "placement.readiness", true, [][]uint8{{ClassFrame}}},
}

// PlacementSteps is the step set of a PLACEMENT attempt in table order: D1,
// D2, D5, P1, I6, I7, P2, I8, I1–I5, V1. A re-install is a PLACEMENT attempt
// whose P1 and P2 have no instance, so it runs the AdmitSteps rows.
var PlacementSteps = placementSteps(true)

// AdmitSteps is the step set of an ADMIT attempt: PlacementSteps without P1
// and P2.
var AdmitSteps = placementSteps(false)

// placementSteps builds the joint-admission step sets. A and B stay, so I5
// only re-verifies and completes from A's acknowledgement.
func placementSteps(move bool) []Step {
	var out []Step
	for _, id := range []string{"D1", "D2", "D5", "P1", "I6", "I7", "P2", "I8", "I1", "I2", "I3", "I4", "I5", "V1"} {
		if !move && (id == "P1" || id == "P2") {
			continue
		}
		for _, set := range [][]Step{Steps, partnerOnly, placementOnly} {
			for _, s := range set {
				if s.ID != id {
					continue
				}
				if id == "I5" {
					s.Classes = [][]uint8{{ClassAcknowledge}}
				}
				out = append(out, s)
			}
		}
	}
	return out
}

// StepsFor returns the step set a trigger runs, in table order.
func StepsFor(t Trigger) []Step {
	switch t {
	case TriggerPartner:
		return PartnerSteps
	case TriggerPlacement:
		return PlacementSteps
	case TriggerAdmit:
		return AdmitSteps
	}
	return Steps
}

// StepByCode returns the row with the given code (the SEQUENCER/COLD form
// of C2, S3 and I5). Whether a trigger runs it is StepsFor's answer.
func StepByCode(code uint16) (Step, bool) {
	for _, set := range [][]Step{Steps, partnerOnly, placementOnly} {
		for _, s := range set {
			if s.Code == code {
				return s, true
			}
		}
	}
	return Step{}, false
}

func stepIn(steps []Step, code uint16) (Step, int) {
	for i, s := range steps {
		if s.Code == code {
			return s, i
		}
	}
	return Step{}, -1
}

// Failpoint names of a controller step (RC13 enumerates them).
const (
	PointBeforeIntent  = "before-intent"
	PointAfterIntent   = "after-intent"
	PointAfterEffect   = "after-effect"
	PointAfterComplete = "after-complete"
)

// ControllerPoints is the four controller failpoints of every SEQUENCER and
// COLD step, in step order: 26 steps give 104 names.
func ControllerPoints() []string { return ControllerPointsFor(TriggerSequencer) }

// ControllerPointsFor is the four controller failpoints of every step a
// trigger runs: 104 for SEQUENCER and COLD, 92 for PARTNER, 56 for PLACEMENT
// and 48 for ADMIT.
func ControllerPointsFor(t Trigger) []string {
	steps := StepsFor(t)
	out := make([]string, 0, 4*len(steps))
	for _, s := range steps {
		for _, p := range []string{PointBeforeIntent, PointAfterIntent, PointAfterEffect, PointAfterComplete} {
			out = append(out, s.ID+"."+p)
		}
	}
	return out
}
