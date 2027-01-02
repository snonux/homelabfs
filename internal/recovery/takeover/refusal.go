// Package takeover is the controller of a crash transition up to D5 (task ad5, T9, slice 9b;
// docs/spec/Takeover/18-building-the-controller.md, "The controller up to D5"). It looks, reserves
// the closure in etcd, stops the two nodes that are not A, and looks again. Then it ends, unless who
// makes it asks for the close (Config.Close, slice T19): only then it sends a promise. Nothing here asks
// for a fence. In a daemon a Runner has it (runner.go).
package takeover

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// The names of what stops a takeover. Those that a plan gives too are the same ones
// (docs/spec/Takeover/15-the-status-of-a-takeover.md).
const (
	BlockVolume      = "OTHER_VOLUME"
	BlockAuthority   = "OTHER_AUTHORITY"
	BlockLostNode    = "LOST_NODE_NOT_A"
	BlockOnA         = "COMMAND_ON_A"
	BlockLostNotB    = "LOST_NODE_NOT_B"
	BlockNotOnA      = "COMMAND_NOT_ON_A"
	BlockNeverJoined = "LOST_NODE_NEVER_JOINED"
	BlockNotInS      = "NODE_NOT_IN_S"
	BlockCopies      = "NOT_THREE_COPIES"
	BlockVolumes     = "MORE_THAN_ONE_VOLUME"
	BlockEmergency   = "EMERGENCY"
	BlockOwnLaunch   = "OWN_LAUNCH_OVER"
	BlockOtherLaunch = "OTHER_LAUNCH_OVER"
	BlockPartner     = "WAITING(partner-unavailable)"
	BlockDiscovery   = "WAITING(discovery)"
	BlockOtherLook   = "WAITING(" + reasonOtherLook + ")"
	BlockDiskHangs   = "DISK_HANGS"

	BlockEtcdAnswer   = "ETCD_NO_ANSWER"
	BlockEtcdDenied   = "ETCD_DENIED"
	BlockEtcdRead     = "ETCD_UNREADABLE"
	BlockEtcdChanged  = "POLICY_CHANGED_MEANWHILE"
	BlockNoPolicy     = "NO_POLICY"
	BlockPolicyVolume = "VOLUME_NOT_IN_POLICY"
	BlockGeneration   = "OTHER_RECOVERY_GENERATION"
	BlockSet          = "SET_CHANGED"
	BlockRegistry     = "OTHER_REGISTRY_REVISION"
	BlockNoGrant      = "NO_GRANT"
	BlockNoActivation = "NO_ACTIVATION"
	BlockNotFirst     = "AUTHORITY_NOT_FIRST"
	BlockGrant        = "OTHER_GRANT"
	BlockActivation   = "OTHER_ACTIVATION"
	BlockTwoWrites    = "GRANT_WITHOUT_ITS_ACTIVATION"
	BlockEpoch        = "EPOCH_NOT_ABOVE"
	BlockAttempt      = "ATTEMPT_LIVE"
	BlockSucceeded    = "SUCCESSOR_ACTIVE"

	// Beside SUCCESSOR_ACTIVE: why nobody here goes on with that successor.
	BlockSuccessorOver      = "SUCCESSOR_LAUNCH_OVER"
	BlockSuccessorElsewhere = "SUCCESSOR_OF_ANOTHER_NODE"

	// Of the controller alone.
	BlockRoom             = "NO_ROOM_FOR_SUCCESSOR"
	BlockNoGate           = "NO_ETCD_GATE"
	BlockOlderBuild       = "OLDER_BUILD"
	BlockNoSelected       = "NEEDS_OPERATOR(no-selected-slot)"
	BlockAdmit            = "NODE_NOT_ADMITTED"
	BlockCopyTo           = "COPY_NOT_MOVED"
	BlockKept             = "REGISTRY_BEHIND_KEPT"
	BlockNotLive          = "NAMED_ATTEMPT_NOT_LIVE"
	BlockOtherNode        = "ATTEMPT_OF_ANOTHER_NODE"
	BlockControllerUp     = "CONTROLLER_LIVES"
	BlockRestored         = "NEEDS_OPERATOR(etcd-restored)"
	BlockEmergencyUnknown = "WAITING(" + reasonUnknown + ")"
	BlockEmergencyChanged = "NEEDS_OPERATOR(emergency-changed)"
	BlockAttemptLog       = "NEEDS_OPERATOR(" + reasonDamaged + ")"
	BlockAskLog           = "NEEDS_OPERATOR(" + reasonAsksDamaged + ")"
	BlockOnB              = "COMMAND_ON_B"
	BlockCannotFence      = "CANNOT_FENCE"
	BlockSetBack          = "NEEDS_OPERATOR(disk-set-back)"
)

// reasonUnknown: nobody could look whether there is an emergency. That is no emergency, and no leave.
const reasonUnknown = "emergency-unknown"

// reasonOtherLook: a node looks for somebody else at this moment.
const reasonOtherLook = "other-look"

// reasonDamaged ends an attempt whose step log cannot be read. The log of the asks is another one.
const reasonDamaged = "attempt-log-damaged"

// Line is one thing that stands against a takeover. Needs is what a person can do.
type Line struct{ Name, Reason, Needs string }

// Refused is a command that nothing was written for.
type Refused struct{ Lines []Line }

func (r *Refused) Error() string {
	var out []string
	for _, l := range r.Lines {
		out = append(out, l.Name+": "+l.Reason)
	}
	return "takeover: refused, and nothing was written: " + strings.Join(out, "; ")
}

var (
	// ErrRuns: this node has a command at work. Nothing was looked at.
	ErrRuns = errors.New("takeover: another command runs at this node")
	// ErrNoAttempt: neither log of this node has the attempt over that volume, so there is nothing to end here.
	ErrNoAttempt = errors.New("takeover: this node has no such attempt over the volume")
	// ErrNotCurrent: a later command of this node took the place of the attempt.
	ErrNotCurrent = errors.New("takeover: the attempt is not the current one of this node")
	// ErrLookRuns is for Config.Facts: the node looks for somebody else, and makes one look at a time. It says nothing of
	// itself, and nothing is wrong with it or with the way to it.
	ErrLookRuns = errors.New("a look still runs, and none is started beside it")
	// ErrEmergencyUnknown is for Config.Emergency: the look could not be made. The attempt waits for it.
	ErrEmergencyUnknown = errors.New("takeover: this node cannot say whether there is an emergency")
	// ErrEmergencyChanged is for Config.Emergency: none is there now, and one may have come and gone since the start of the
	// daemon. No later look of this launch says more, so the attempt ends.
	ErrEmergencyChanged = errors.New("takeover: there may have been an emergency since the start of this daemon")
)

// RestartCost is said wherever somebody could think of a restart, or could need one.
const RestartCost = "Do not stop or restart a daemon for it: only the present launch of B (with --owner-stays that of A) has the RAM of the old authority, so without that launch no takeover of it can ever be made, and a launch of C that is over needs an exclusion of its own"

// NeedsGate is for a node without the etcd gate. The key takes effect at a start, and there is no second one in a cluster of
// daemons that can be taken over.
const NeedsGate = "nothing in this cluster: a daemon with all_origin_takeover that is started again, to get all_origin_etcd_gate, is no member of it any more. The next cluster needs the key on every node from its first start on. " + RestartCost

// NeedsNoPair is for an attempt log of a build that did not write the pair.
const NeedsNoPair = "a person: a launch that this attempt began with can be unknown. It passes only if the log of the asks of this node has the attempt, or, with no command at work, once the directory that is named, and no other, was moved out of the control root and kept. Then nobody here knows that launch any more, so look first for what the operators noted of that attempt. " + RestartCost

// NeedsChangedEmergency is what a person does about BlockEmergencyChanged at a node.
const NeedsChangedEmergency = "a person: find out what the emergency was. No later look of that daemon says more, and only a new start of it would judge anew. " + RestartCost

// reasonEnded is of an attempt that a person ended (Controller.End).
const reasonEnded = "ended-by-a-command"

// noRaise is the short form of participant.WayOut.
const noRaise = "raise nothing and stop no guest: there is no safe way yet to raise a registry (docs/spec/Takeover/12-participant-messages.md, What is missing for a raised registry). " + RestartCost

// passing is an error of a check that the step rule makes: what could not be read can come back. Whoever reads
// knows whom it waits for; a deadline alone does not say.
type passing struct {
	reason string
	error
}

func (e *passing) Unwrap() error { return e.error }

// emergency adds what the emergency look of this node said, if it is not a leave.
func (l *lines) emergency(err error) {
	switch {
	case err == nil:
	case errors.Is(err, ErrEmergencyUnknown), errors.Is(err, context.DeadlineExceeded):
		l.add(BlockEmergencyUnknown, "see to the emergency registry of this node", "%v", err)
	case errors.Is(err, ErrEmergencyChanged):
		l.add(BlockEmergencyChanged, NeedsChangedEmergency, "%v", err)
	default:
		l.add(BlockEmergency, "end the emergency first", "%v", err)
	}
}

// facts adds why node, as who names it, did not say what it has. name and needs are for every reason but another look.
func (l *lines) facts(err error, name, needs, who string) {
	if errors.Is(err, ErrLookRuns) {
		name, needs = BlockOtherLook, "give the command again: a node makes one look at a time, for another command, a plan or the other controller. Only if this stays so for minutes, see to the disk of that node"
	}
	l.add(name, needs, "%s does not say what it has: %v", who, err)
}

type lines []Line

func (l *lines) add(name, needs, reason string, args ...any) {
	*l = append(*l, Line{Name: name, Reason: fmt.Sprintf(reason, args...), Needs: needs})
}

// waits are the names of what can pass by itself, beside every WAITING(...).
var waits = map[string]bool{BlockEtcdAnswer: true, BlockEtcdChanged: true, BlockDiskHangs: true}

// hold is what a line means for an attempt that has begun.
func (l Line) hold() (transition.Hold, string) {
	for prefix, h := range map[string]transition.Hold{"WAITING(": transition.Waiting, "NEEDS_OPERATOR(": transition.NeedsOperator} {
		if inner, ok := strings.CutPrefix(l.Name, prefix); ok {
			return h, strings.TrimSuffix(inner, ")")
		}
	}
	if waits[l.Name] {
		return transition.Waiting, l.Name
	}
	return transition.NeedsOperator, l.Name
}

// hold is that of all lines: a wait only if every one of them can pass.
func (l lines) hold() (transition.Hold, string) {
	h, reason := l[0].hold()
	for _, x := range l[1:] {
		if y, why := x.hold(); h == transition.Waiting && y != transition.Waiting {
			h, reason = y, why
		}
	}
	return h, reason
}

// text is the reason of every line.
func (l lines) text() string {
	var out []string
	for _, x := range l {
		out = append(out, x.Reason)
	}
	return strings.Join(out, "; ")
}

// Stand is where an attempt is.
type Stand struct {
	Attempt    record.UUID     // zero if the log that says which one has the volume is damaged, or names one that is gone
	Step       string          // the one it is at, empty if no step ended it
	Hold       transition.Hold // Running with Superseded
	Reason     string
	Detail     string // what was read or said behind a wait, for a person only
	Dir        string // the damaged directory below the control root, if that is the reason
	Superseded bool
	Finished   bool // both nodes serve the successor
	Over       bool // it goes no further, whatever happens
	// Node was being asked as the attempt ended, zero if nobody was. Reason is what it said, or what
	// etcd said right before.
	Node record.UUID
	// Stopped are the nodes that this controller asked to stop under the authority, for this attempt or an earlier
	// one. Each may have stopped, also if it never answered, and then serves nothing until a successor
	// authority is installed. What the controller of another node stopped is not here.
	Stopped []record.UUID
	// Unsure: there was an attempt of which no log here says any more whom it asked. So Stopped may lack one.
	Unsure bool
	// Reserved: etcd has the reservation of an attempt over the authority, or may have it, as its answer is not known. That alone
	// ends the etcd gate of every node, before any node is asked to stop.
	Reserved bool
	// Owner is the attempt that has the volume in the log of this node, if that is another one. Only End says it.
	Owner record.UUID
	// Person: somebody has to look. An attempt that is over needs nobody only if it stopped no node and reserved nothing, or
	// if another attempt has the volume, as that one now has the nodes too.
	Person bool
}

// String is the name, and then what the name does not say.
func (s Stand) String() string {
	out := s.Name()
	if s.Node != (record.UUID{}) {
		out += "; ended as node " + s.Node.String() + " was asked"
	}
	for i, n := range s.Stopped {
		out += [...]string{"; asked to stop, and stopped until a successor is installed: ", ", "}[min(i, 1)] + n.String()
	}
	if s.Reserved {
		out += "; it is reserved in etcd or may be, which ends the etcd gate of every node"
	}
	if s.Unsure {
		out += "; there was an attempt of which nobody here knows whom it stopped"
	}
	if s.Over && !s.Person {
		out += "; nobody needs to look"
	}
	return out
}

// Name is the hold and its reason, as a status has them.
func (s Stand) Name() string {
	switch {
	case s.Finished:
		return "FINISHED"
	case s.Superseded:
		return "SUPERSEDED(" + s.Reason + ")"
	case s.Hold == transition.Running:
		return "RUNNING(" + s.Step + ")"
	}
	return s.Hold.String() + "(" + s.Reason + ")"
}

// Needs is what a person does.
func (s Stand) Needs() string {
	out := s.needs()
	if s.Reserved && s.Person {
		out = strings.TrimSuffix(out, ".") + ". " + NeedsReserved
	}
	if s.Over && s.Step == "I4" && !strings.Contains(out, BlockSucceeded) && s.Reason != serveNotBuilt {
		out = strings.TrimSuffix(out, ".") + ". " + NeedsReadEtcd
	}
	if s.Unsure {
		out = strings.TrimSuffix(out, ".") + ". " + NeedsUnsure
	}
	return out
}

// NeedsReserved is said of an attempt that is over and has, or may have, its reservation in etcd: also if no node was asked to
// stop, the volume does not go on.
const NeedsReserved = "The volume serves nothing until a later attempt finishes: a reservation in etcd ends the etcd gate of each node for good (etcd_gate.state)"

// NeedsReadEtcd is said of an attempt that ended while its last transaction could still be made, or was.
const NeedsReadEtcd = "It was at its last transaction, and etcd may have its successor active: takeover-start reads etcd first, and " + BlockSucceeded + " says so"

// NeedsUnsure is said wherever it is not known who was stopped, whatever else a person has to do.
const NeedsUnsure = "No log here says whom an attempt before asked to stop, as its logs are gone or cannot be read: the status of each node says whether it is stopped (takeover.stopped)"

func (s Stand) needs() string {
	const again = "a later takeover-start has to name the attempt (--supersede)"
	switch {
	case !s.Over && (strings.HasPrefix(s.Reason, openAfterC3) || strings.HasPrefix(s.Reason, NewCommand)):
		return "a person: this attempt waits for good, detail says for whom. See to that launch, then give takeover-start again and name this attempt (--supersede). " + RestartCost
	case !s.Over && strings.HasPrefix(s.Reason, WaitsForApproval):
		return "a person: write the approval that controller.approval names, below approval/ in the directory of all_origin_takeover_fence_dir at this node. It lets the fence broker stop exactly that launch of that guest, for this attempt, once. The attempt then goes on by itself. If it asks again for the same guest, the broker could not stop that, as its disk or its kernel hangs (UNKNOWN): switch the guest off at its host first, and then approve once more. To give it up: takeover-end. " + RestartCost
	case !s.Over:
		return "nothing while it runs: it tries again by itself. To give it up: takeover-end. " + RestartCost
	case s.Finished:
		return "nothing: both nodes of the new pair serve the successor authority. The lost node stays out until it is brought back (T14)"
	case s.Dir != "":
		return NeedsMoved(s.Dir)
	case s.Reason == closeNotBuilt:
		return "nothing more can be done: this version stops here, and the nodes that stopped stay so"
	case s.Reason == serveNotBuilt:
		return "nothing more can be done: etcd has the successor authority activated, the old one is history for good, and this version stops here. No node serves. " + RestartCost
	case s.Reason == reasonNotServed || strings.HasPrefix(s.Reason, launchOver):
		return "nothing more can be done yet: etcd has the successor active, and a launch that it names is over. Only a takeover of the successor replaces that one, and it is not built (T14). The files are on both nodes; remove nothing. " + RestartCost
	case s.Step == "I5" || s.Step == "V1":
		return "a person: etcd has the successor of this attempt active, and it is not served at both nodes yet. See to the reason, then give takeover-start again at this node, against the old authority: the same attempt goes on. " + RestartCost
	case s.Reason == reasonMaybeActivated:
		return "a person: this attempt was at its last transaction, and its log does not say what became of it. Give takeover-start again and name the attempt (--supersede): it reads etcd first, and " + BlockSucceeded + " says that the successor is active. " + RestartCost
	case s.Reason == reasonUnknownAttempt:
		return "a person: an attempt began at this node, and nothing here says any more how far it came. A later takeover-start has to name the attempt that etcd has, if it has one (--supersede). " + RestartCost
	case s.Reason == reasonRestarted:
		return "a person: this attempt goes no further. If this is the node of B (with --owner-stays that of A), there is no way on, at no node; if it is C, " + again + ". " + RestartCost
	case !s.Person:
		return "nobody needs to look; " + again
	}
	return "a person: see state and detail. The attempt goes no further, and " + again + ". " + RestartCost
}

// standOf is the end of an attempt that its log of the asks has.
func standOf(attempt record.UUID, e participant.AskEnd) Stand {
	s := Stand{Attempt: attempt, Reason: e.Problem, Over: true, Node: e.Node}
	if st, ok := transition.StepByCode(e.Step); ok {
		s.Step = st.ID
	}
	switch e.Action {
	case participant.AskSuperseded:
		s.Superseded = true
	case participant.AskQuarantined:
		s.Hold = transition.Quarantined
	default:
		s.Hold = transition.NeedsOperator
	}
	return s
}

// reasonRestarted is of an attempt of an earlier launch of this node.
const reasonRestarted = "controller-restarted"

// reasonUnknownAttempt is of an attempt without a log here, though something here says that there was one.
const reasonUnknownAttempt = "attempt-unknown"

// reasonGivenUp is of an attempt without an end in a log, which a later command took the volume from or was to.
const reasonGivenUp = "given-up"

// noAnswerOf comes before the node that was asked and did not answer yet.
const noAnswerOf = "no-answer:"

// The reasons with which another attempt has the volume, before its ID.
const (
	reservedBy   = "reserved-by "
	supersededBy = "superseded by "
)

// complete adds what the asks of this node say, over every attempt that counts.
func (s Stand) complete(asked []participant.AskedAttempt, counts func(participant.AskFound) bool) Stand {
	if s.Stopped, s.Reserved = nil, false; s.Finished { // what was stopped serves again
		s.Person = false
		return s
	}
	for _, a := range asked {
		if counts(a.Found) {
			s.Stopped = append(s.Stopped, a.Stops...)
			s.Reserved = s.Reserved || mayBeReserved(a)
		}
	}
	slices.SortFunc(s.Stopped, func(a, b record.UUID) int { return bytes.Compare(a[:], b[:]) })
	s.Stopped = slices.Compact(s.Stopped)
	other := s.Reason == participant.AskReservedElse || strings.HasPrefix(s.Reason, reservedBy) || strings.HasPrefix(s.Reason, supersededBy)
	none := len(s.Stopped) == 0 && !s.Unsure && !s.Reserved
	nobody := s.Superseded && (other || none) || s.Reason == reasonEnded && none
	s.Person = s.Over && !nobody
	return s
}

// mayBeReserved is false only for an attempt that lost before it had the volume, or whose D1 found nothing: its log takes no
// reservation, as D2 comes after the find is synced. The log has no word of a transaction whose answer did not come, so every
// other end counts.
func mayBeReserved(a participant.AskedAttempt) bool {
	return a.Finds() && (a.Reserved != nil || len(a.Stops) > 0 || a.End == nil || a.End.Action != participant.AskSuperseded)
}

// under is every attempt that was to end the authority.
func under(authority record.Hash) func(participant.AskFound) bool {
	return func(f participant.AskFound) bool { return slices.Contains(f.Predecessors, authority) }
}

// reasonText makes a reason that both logs take: printable ASCII, 128 bytes at most.
func reasonText(s string) string {
	s = strings.Map(func(r rune) rune {
		if r > unicode.MaxASCII || !unicode.IsPrint(r) {
			return '?'
		}
		return r
	}, s)
	return s[:min(len(s), 128)]
}
