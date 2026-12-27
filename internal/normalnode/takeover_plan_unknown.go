package normalnode

// What a takeover plan cannot know (task ad5, T3). It is said in every plan, so that nobody takes
// what is not said for fine.

import (
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// The names of what is not known.
const (
	UnknownSlotsOfA        = "SLOTS_ONLY_A_KNOWS"
	UnknownTransactionsOfA = "TRANSACTIONS_ONLY_A_KNOWS"
	UnknownDiskOfA         = "DISK_OF_A"
	UnknownLifeOfA         = "WHETHER_A_RUNS"
	UnknownBroker          = "BROKER"
	UnknownOther           = "OTHER_NODE"
	UnknownFrontEnds       = "FRONT_ENDS_ELSEWHERE"
	UnknownController      = "RIGHTS_OF_THE_CONTROLLER"
	UnknownFrames          = "FRAMES_NOT_READ_HERE"
	UnknownClaims          = "CLAIMS_OF_THE_CHECKPOINT"
	UnknownRest            = "ETCD_AND_JOURNALS"
)

func (f planFacts) notKnown() []admin.PlanLine {
	l := planLines{}
	const later = "nothing can be done now; the takeover finds it when the volume is closed already, and then waits for good"
	l.add(UnknownSlotsOfA, later, "slots that only A's disk has: slots.at_least is what this node knows, never the number of all")
	l.add(UnknownTransactionsOfA, later, "a transaction that only A's journal has")
	l.add(UnknownDiskOfA, "look at the disk of A; without its report a takeover waits as WAITING(report:A), for good", "whether A's disk is there and can be read")
	l.add(UnknownLifeOfA, "see to A by its host; only a proof of its stop counts", "%s", f.lifeOfA())
	l.add(UnknownBroker, "none yet: no command runs the broker, so no takeover can be finished today", "the fence broker, the guard of A's guest, and whether a proof would verify: no daemon can ask them yet")
	l.add(UnknownOther, "make the plan at that node too, and compare authority, keys and slots", "what the other node that lives has: its keys (all_origin_nameless_end too), its stopped steps, its journals")
	l.add(UnknownFrontEnds, "look at every node", "whether another node serves a FUSE or NFS front end or holds a snapshot of the volume")
	l.add(UnknownController, "none yet: takeover-start is not built", "whether the etcd certificate for a reservation is there and has its rights; this daemon can only read")
	if !f.known {
		l.add(UnknownRest, "bring this node to an authority first", "etcd and the journals were not looked at, as this node knows no authority")
		return l
	}
	if f.disk.onlyLate() {
		l.add(UnknownFrames, "make the plan again when the disk is less busy", "slots and transactions here, as %v", errPlanTime)
	}
	if f.disk.checkpoint != nil {
		l.add(UnknownClaims, "nothing now", "whether every claim that the checkpoint names can be read: the plan reads its baseline only")
	}
	return l
}

func (f planFacts) lifeOfA() string {
	if l, ok := f.peers[f.authority.Sequencer.Node]; f.known && ok {
		return fmt.Sprintf("A's node has a session with this one now, as launch %s, so it seems to live. A takeover stops it", l.Incarnation)
	}
	return "whether A still runs: that it has no session with this node proves nothing"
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
