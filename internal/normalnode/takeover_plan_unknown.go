package normalnode

// What a takeover plan cannot know (task ad5, T3). It is said in every plan, so that nobody takes
// what is not said for fine.

import (
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// The names of what is not known.
const (
	UnknownSlotsOfA        = "SLOTS_ONLY_A_KNOWS"
	UnknownTransactionsOfA = "TRANSACTIONS_ONLY_A_KNOWS"
	UnknownDiskOfA         = "DISK_OF_A"
	UnknownLifeOfA         = "WHETHER_A_RUNS"
	UnknownLifeOfB         = "WHETHER_B_RUNS"
	UnknownBroker          = "BROKER"
	UnknownOther           = "OTHER_NODE"
	UnknownPartner         = "WHETHER_THE_OTHER_NODE_RUNS"
	UnknownFrontEnds       = "FRONT_ENDS_ELSEWHERE"
	UnknownController      = "RIGHTS_OF_THE_CONTROLLER"
	UnknownFrames          = "FRAMES_NOT_READ_HERE"
	UnknownClaims          = "CLAIMS_OF_THE_CHECKPOINT"
	UnknownSpace           = "FREE_SPACE"
	UnknownRollback        = "WHETHER_A_ROLLBACK_IS_POSSIBLE"
	UnknownRest            = "ETCD_AND_JOURNALS"
)

// rollbackEnds is how many authorities one rollback ends (rollback.MakePlan), by the limit of one transaction in etcd.
const rollbackEnds = coord.MaxClosureMembers - 1

func (f planFacts) notKnown() []admin.PlanLine {
	l := planLines{}
	const later = "nothing can be done now; the takeover finds it when the volume is closed already, and then waits for good"
	lost := "A"
	if f.ownerStays() {
		lost = "B"
		l.add(UnknownLifeOfB, "see to B by its host; only a proof of its stop counts", "%s", f.lifeOf(lost))
	} else {
		l.add(UnknownSlotsOfA, later, "slots that only A's disk has: slots.at_least is what this node knows, never the number of all")
		l.add(UnknownTransactionsOfA, later, "a transaction that only A's journal has")
		l.add(UnknownDiskOfA, "look at the disk of A; without its report a takeover waits as WAITING(report:A), for good", "whether A's disk is there and can be read")
		l.add(UnknownLifeOfA, "see to A by its host; only a proof of its stop counts", "%s", f.lifeOf(lost))
	}
	l.add(UnknownBroker, "see to the broker by its host: a takeover asks it only once both nodes are stopped. takeover-start looks at the join records and the floors before it stops anything, and refuses by CANNOT_FENCE",
		"the fence broker, the guard of %s's guest, and whether a proof would verify: a plan asks no broker. Nor does it know whether each guest can be fenced (CANNOT_FENCE): the records of the other nodes say that too, as of a guest that was started again while nobody recorded the stop before", lost)
	l.add(UnknownOther, "make the plan at that node too, and compare authority, keys and slots", "what the other node that lives has: its keys (all_origin_retirement and all_origin_nameless_end too; without all_origin_etcd_gate at both nodes takeover-start is refused, NO_ETCD_GATE), its stopped steps, its journals")
	l.add(UnknownFrontEnds, "look at every node", "whether another node serves a FUSE or NFS front end or holds a snapshot of the volume")
	rights := "takeover-start asks etcd for them first"
	if !f.o.Whole {
		rights = "nothing: this daemon runs without all_origin_takeover_fence_dir, so takeover-start is refused here (TAKEOVER_NOT_BUILT)"
	}
	l.add(UnknownController, rights, "whether the etcd certificate for a reservation is there and has its rights: this plan uses the rights of the daemon, which can only read")
	if !f.known {
		l.add(UnknownRest, "bring this node to an authority first", "etcd and the journals were not looked at, as this node knows no authority")
		return l
	}
	if other, ok := f.other(); ok && !f.installed && !f.ready(other) {
		l.add(UnknownPartner, "see to that node by its own status; nothing has to be started here or there for a session", "whether node %s runs, and as which launch: this node runs under no authority, so it has no normal session with anybody. The command asks that node itself", other)
	}
	if f.disk.onlyLate() {
		l.add(UnknownFrames, needsMoreTime, "the slots and transactions in at least %d frames here, as %v", f.disk.left(), errPlanTime)
	}
	for _, s := range f.disk.spaces {
		if s.unmeasured() {
			l.add(UnknownSpace, "see to it by hand before a takeover: behind C1 a full disk keeps the volume closed until there is room", "how much is free in %s, as its file system does not say it: %v. A takeover may need %d MiB. It is no block, or none could ever begin here", takeover.PlaceName(s.place), s.err, inMiB(f.disk.needs(s)))
		}
	}
	if err := f.disk.otherErr; err != nil {
		l.add(UnknownSpace, "make the plan again when the reason is over. takeover-start asks it before it stops anything, and refuses by NO_ROOM_FOR_SUCCESSOR", "how much the other node has that this one lacks, and whether there is room for it here: %v", err)
	}
	if n := f.disk.authorities; n > rollbackEnds*3/4 {
		l.add(UnknownRollback, "if you may need an older set of snapshots, go back to it before this takeover. It is no block", "whether the volume can still go back to a set of snapshots behind this takeover: this node has %d authorities, each takeover adds one, and a rollback (rollback-plan) ends at most %d, of all nodes together", n, rollbackEnds)
	}
	if f.disk.checkpoint != nil {
		l.add(UnknownClaims, "nothing now", "whether every claim that the checkpoint names can be read, and what its baseline holds: the plan verifies its bytes and reads its header only")
	}
	return l
}

// lifeOf is about the lost node, by the letter of its role.
func (f planFacts) lifeOf(role string) string {
	if f.known {
		if l, ok := f.peers[f.lost()]; ok {
			return fmt.Sprintf("%s's node has a session with this one now, as launch %s, so it seems to live. A takeover stops it", role, l.Incarnation)
		}
	}
	return "whether " + role + " still runs: that it has no session with this node proves nothing"
}

// discovery is the input of D1 from this node's disk.
func (d planDisk) discovery(a record.NormalAuthority) transition.Discovery {
	var in transition.Discovery
	for _, v := range a.Volumes {
		in.Seed = append(in.Seed, v.Volume)
	}
	in.Dependencies = append([]transition.Dependency{{Kind: transition.DependManifest, Volumes: in.Seed, Known: true}}, d.dependencies...)
	if !d.all() {
		in.Dependencies = append(in.Dependencies, transition.Dependency{Kind: transition.DependTransaction})
	}
	return in
}

// needsMoreTime is for a plan that had too little of it, for the frames or for the checkpoint.
const needsMoreTime = "make the plan again: it goes on where this one stopped, as long as this daemon runs; what a look read counts for an hour. If the number does not go down from plan to plan, see to the disk of this node"

// goesOn is the reason of a look that had too little time. It is short, as another node hears 128 bytes of it.
func (d planDisk) goesOn() string {
	return fmt.Sprintf("%v; the next look goes on there, with at least %d frames left", errPlanTime, d.left())
}

// left is how many frames are left to read. There can be more in a stream whose directory was not listed.
func (d planDisk) left() (n uint64) {
	for _, s := range d.streams {
		if s.err != nil {
			n += s.unread
		}
	}
	return n
}

// discover is what D1 says for these facts. The plan and D1 both take it from here, so that neither
// passes what the other one refuses. The pair is no matter of the disk: without one D1 waits, and a plan has a block of its own.
func (f planFacts) discover() transition.Outcome {
	out := transition.Discover(f.disk.discovery(f.authority))
	switch _, err := f.pair(); {
	case out.Hold != transition.Running:
	case f.disk.selected == 0 && f.disk.base() == 0 && !f.disk.began:
		return transition.Outcome{Hold: transition.NeedsOperator, Reason: noSelectedSlot}
	case err != nil:
		return transition.Outcome{Hold: transition.Waiting, Reason: "partner-unavailable"}
	default:
		out.Evidence = []transition.Evidence{{Class: transition.ClassAuthority, Digest: f.hash}}
	}
	return out
}

const noSelectedSlot = "no-selected-slot"

// doubt is why not every frame is known.
func (d planDisk) doubt() error {
	if d.unknown != nil {
		return d.unknown
	}
	for _, s := range d.streams {
		if s.err != nil {
			return fmt.Errorf("%w (origin %s, journal %s)", s.err, s.stream.Origin, s.stream.Journal)
		}
	}
	return errors.New("this node has no stream of the volume")
}
