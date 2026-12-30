package recovery

// Fact is tri-state evidence. A missing frame or an unreachable peer is
// Unknown, never No: absence needs positive proof (a verified complete prefix
// or A's continuous ledger).
type Fact uint8

const (
	Unknown Fact = iota
	No
	Yes
)

// Class is one of the six incoming boundary classes (Takeover.md, "Loss,
// restart and composition boundaries"); the names are the dz3 seeds.
type Class uint8

const (
	ClassNone      Class = iota // not classified: the slot is held
	ClassStaged                 // grant/candidate/PREPARED_ACCEPT, no durable choice
	ClassDecline                // durable DECLINE, NO_EFFECT/result incomplete
	ClassPending                // durable COMMIT, acceptance/selection/result unknown
	ClassResult                 // selected and result protected, publication incomplete
	ClassPublished              // published, reply lost or unobserved
	ClassReplied                // external reply completed
)

var classNames = map[Class]string{ClassNone: "none", ClassStaged: "staged", ClassDecline: "decline", ClassPending: "pending",
	ClassResult: "result", ClassPublished: "published", ClassReplied: "replied"}

func (c Class) String() string { return classNames[c] }

// Treatment is the origin-only restart treatment of a classified slot.
type Treatment uint8

const (
	TreatHold     Treatment = iota // WAITING or QUARANTINED; nothing proceeds
	TreatDecline                   // successor appends DECLINE under the seal; A selects NO_EFFECT
	TreatNoEffect                  // A completes NO_EFFECT; successor appends the result
	TreatReaccept                  // successor resends the exact commit fragment; M accepts again
	TreatPublish                   // A finishes publication with fresh barriers
	TreatKeep                      // nothing changes; old frames stay pinned
	TreatStage                     // successor stages A's exact grant, then as TreatDecline
)

// SlotEvidence is what a restart knows about one in-flight slot of the old
// lifetime. Sequencer is A's continuity; Partner is B's and matters only for
// an owner-origin slot (O = A). Staged, Commit and Decline come from the
// verified old stream; the rest from A's continuous ledger and O. FirstReturn is
// Ledger.FirstReturn.
type SlotEvidence struct {
	OwnerOrigin        bool
	FirstReturn        bool
	Sequencer, Partner Fact
	Staged             Fact
	Commit, Decline    Fact
	Selected           Fact
	ResultProtected    Fact
	Published          Fact
	Replied            Fact
}

// Verdict is the classification of one slot.
type Verdict struct {
	Class     Class
	Treatment Treatment
	Hold      Hold
	Reason    string
}

func held(h Hold, reason string) Verdict {
	return Verdict{Treatment: TreatHold, Hold: h, Reason: reason}
}

// Classify maps a slot onto its boundary class. An unknown A, or an unknown B
// for an owner-origin slot, is WAITING; so is any unknown choice or later
// phase. Nothing unknown ever makes the claim eligible again under a fresh
// operation: a held slot keeps its identity and its eventual result.
func Classify(e SlotEvidence) Verdict {
	switch {
	case e.Sequencer != Yes:
		return held(Waiting, ReasonSequencer)
	case e.OwnerOrigin && e.Partner != Yes:
		return held(Waiting, ReasonPartner)
	case e.Commit == Yes && e.Decline == Yes:
		return held(Quarantined, "both-choices")
	case e.Replied == Yes:
		return Verdict{Class: ClassReplied, Treatment: TreatKeep}
	case e.Published == Yes:
		return Verdict{Class: ClassPublished, Treatment: TreatKeep}
	case e.Commit == Yes || e.Decline == Yes:
		return classifyChosen(e)
	case e.Commit == Unknown || e.Decline == Unknown:
		return held(Waiting, ReasonUnknownBoundary)
	}
	switch e.Staged {
	case Yes:
		return Verdict{Class: ClassStaged, Treatment: TreatDecline}
	case No:
		if e.FirstReturn && !e.OwnerOrigin && e.Selected == No && e.ResultProtected == No && e.Published == No {
			return Verdict{Class: ClassStaged, Treatment: TreatStage}
		}
		return held(Waiting, ReasonGrantNotDurable)
	}
	return held(Waiting, ReasonUnknownBoundary)
}

// classifyChosen classifies a slot with one known durable choice and no
// known publication.
func classifyChosen(e SlotEvidence) Verdict {
	if e.Published == Unknown || e.Selected == Unknown || e.Selected == Yes && e.ResultProtected == Unknown {
		return held(Waiting, ReasonUnknownBoundary)
	}
	if e.Selected == Yes && e.ResultProtected == Yes {
		return Verdict{Class: ClassResult, Treatment: TreatPublish}
	}
	if e.Decline == Yes {
		return Verdict{Class: ClassDecline, Treatment: TreatNoEffect}
	}
	return Verdict{Class: ClassPending, Treatment: TreatReaccept}
}
