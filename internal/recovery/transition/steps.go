package transition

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
	TriggerPartner                      // WAITING(partner-transition); not runnable until RC02b
	TriggerCold                         // cold all-node start without a continuous A
)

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

// Evidence classes of the controller record.
const (
	ClassFrame       uint8 = iota + 1 // normal frame ref
	ClassAuthority                    // NormalAuthority object
	ClassExclusion                    // HFSNEXA attestation
	ClassFence                        // native-vm-stop-v1 attestation
	ClassEtcd                         // etcd value
	ClassAcknowledge                  // participant acknowledgement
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

// Steps is the R10 step list in table order.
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

// StepByCode returns the step with the given code.
func StepByCode(code uint16) (Step, bool) {
	for _, s := range Steps {
		if s.Code == code {
			return s, true
		}
	}
	return Step{}, false
}

func stepIndex(code uint16) int {
	for i, s := range Steps {
		if s.Code == code {
			return i
		}
	}
	return -1
}

// Failpoint names of a controller step (RC13 enumerates them).
const (
	PointBeforeIntent  = "before-intent"
	PointAfterIntent   = "after-intent"
	PointAfterEffect   = "after-effect"
	PointAfterComplete = "after-complete"
)

// ControllerPoints is the four controller failpoints of every step, in step
// order: 26 steps give 104 names.
func ControllerPoints() []string {
	out := make([]string, 0, 4*len(Steps))
	for _, s := range Steps {
		for _, p := range []string{PointBeforeIntent, PointAfterIntent, PointAfterEffect, PointAfterComplete} {
			out = append(out, s.ID+"."+p)
		}
	}
	return out
}
