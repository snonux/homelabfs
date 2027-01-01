package normalnode

// What blocks a takeover, from the facts of a plan (task ad5, T3; the list of the design
// Takeover-in-the-daemon.md, "Scope of the first version"). Pure: no read, no clock. Each refusal
// has a name of its own, and a plan gives all of them, not the first. What cannot be told apart
// blocks: a person sees too much rather than too little.

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// The names of what blocks; those that the controller of an attempt gives too are its own (docs/spec/Takeover/15-the-status-of-a-takeover.md).
const (
	BlockNotNamed     = "NOT_NAMED"
	BlockVolume       = takeover.BlockVolume
	BlockAuthority    = takeover.BlockAuthority
	BlockLostNode     = takeover.BlockLostNode
	BlockOnA          = takeover.BlockOnA
	BlockNotInS       = takeover.BlockNotInS
	BlockCopies       = takeover.BlockCopies
	BlockVolumes      = takeover.BlockVolumes
	BlockNotInstalled = takeover.BlockNotInstalled
	BlockStopped      = takeover.BlockStopped
	BlockEmergency    = takeover.BlockEmergency
	BlockLoss         = takeover.BlockLoss
	BlockOwnLaunch    = takeover.BlockOwnLaunch
	BlockOtherLaunch  = takeover.BlockOtherLaunch
	BlockPartner      = takeover.BlockPartner
	BlockDiskHangs    = takeover.BlockDiskHangs
	BlockDiscovery    = takeover.BlockDiscovery
	BlockNoSlot       = takeover.BlockNoSlot
	BlockNoFrame      = takeover.BlockNoFrame
	BlockLostFrames   = takeover.BlockLostFrames
	BlockEndAside     = takeover.BlockEndAside
	BlockTransaction  = takeover.BlockTransaction
	BlockFrontEnd     = takeover.BlockFrontEnd
	BlockSlots        = takeover.BlockSlots
	BlockReport       = takeover.BlockReport
	BlockNamelessEnd  = takeover.BlockNamelessEnd
	BlockRetirement   = takeover.BlockRetirement

	BlockEtcdAnswer   = takeover.BlockEtcdAnswer
	BlockEtcdDenied   = takeover.BlockEtcdDenied
	BlockEtcdRead     = takeover.BlockEtcdRead
	BlockEtcdChanged  = takeover.BlockEtcdChanged
	BlockNoPolicy     = takeover.BlockNoPolicy
	BlockPolicyVolume = takeover.BlockPolicyVolume
	BlockGeneration   = takeover.BlockGeneration
	BlockSet          = takeover.BlockSet
	BlockRegistry     = takeover.BlockRegistry
	BlockNoGrant      = takeover.BlockNoGrant
	BlockNoActivation = takeover.BlockNoActivation
	BlockNotFirst     = takeover.BlockNotFirst
	BlockNoBase       = takeover.BlockNoBase
	BlockGrant        = takeover.BlockGrant
	BlockActivation   = takeover.BlockActivation
	BlockTwoWrites    = takeover.BlockTwoWrites
	BlockEpoch        = takeover.BlockEpoch
	BlockAttempt      = takeover.BlockAttempt
	BlockSucceeded    = takeover.BlockSucceeded
)

// planLines collects lines. Never nil, so that the JSON has an empty list.
type planLines []admin.PlanLine

func (l *planLines) add(name, needs, reason string, args ...any) {
	*l = append(*l, admin.PlanLine{Name: name, Reason: planText(fmt.Sprintf(reason, args...)), Needs: needs})
}

// planText cuts later than the status does: a reason can hold two hashes, and a plan has room for it.
// What cannot be printed is written as its number: etcd or a peer may have sent it, JSON quotes only
// what is below 0x20, and a terminal takes U+009B for the begin of a command.
func planText(s string) string {
	const most = 400
	var out strings.Builder
	for _, r := range s {
		if out.Len() >= most {
			out.WriteString("...")
			break
		}
		if unicode.IsPrint(r) {
			out.WriteRune(r)
		} else {
			fmt.Fprintf(&out, "\\u%04x", r)
		}
	}
	return out.String()
}

func (f planFacts) blocks() []admin.PlanLine {
	l := planLines{}
	f.nodeBlocks(&l)
	if f.known {
		f.askBlocks(&l)
		f.placeBlocks(&l)
		f.launchBlocks(&l)
		f.diskBlocks(&l)
		f.etcdBlocks(&l)
	}
	return l
}

// nodeBlocks are about the state of this node.
func (f planFacts) nodeBlocks(l *planLines) {
	if f.held != nil {
		l.add(BlockNotInstalled, f.held.Needs, "this node runs under no authority: %s %s", f.held.Reason, f.held.Error)
	} else if !f.installed {
		l.add(BlockNotInstalled, "make the plan again; it passes", "this node runs under no authority at this moment")
	}
	if s := f.stopped; s != nil && s.Reason != HeldEarlierLaunch {
		l.add(BlockStopped, s.Needs, "this node may not act under the authority any more: %s %s", s.Reason, s.Error)
	}
	if f.barred != nil {
		l.add(BlockEmergency, "end the emergency first", "this node answers no step of a takeover: %v", f.barred)
	}
	if f.retired() {
		l.add(BlockLoss, "follow the loss record; a takeover does not go on from an authority that it retired", "a loss record retired the authority")
	}
	if !f.retires {
		l.add(BlockRetirement, "none today for this authority: the key changes only with a restart. "+takeover.RestartCost, "this node runs without all_origin_retirement, and the view of a successor needs the permanent ledger that comes with it")
	}
	if f.noServer != nil {
		l.add(takeover.BlockCannotServe, takeover.NeedsServer, "%v", f.noServer)
	}
	if f.noBase {
		l.add(BlockNoBase, "bring the base of this authority from a node that has served it since the last takeover, and put it beside the authority file; this node takes it from there by itself", "manifest version %d and epoch %d say that a takeover made this authority, and this node does not have what it began with", f.authority.ManifestVersion, f.authority.Volumes[0].Epoch)
	}
	if f.o.FrontEnd {
		l.add(BlockFrontEnd, "unmount the volume. A front end that is part of the daemon goes only with a restart, and then there is no way today. "+takeover.RestartCost, "this node serves a mounted front end, and nothing closes one in a takeover yet")
	}
}

func (f planFacts) retired() bool {
	if f.stopped != nil && f.stopped.Reason == HeldRetired {
		return true
	}
	return f.held != nil && (f.held.Reason == HeldRetired || slices.ContainsFunc(f.held.Also, func(h admin.HeldAlso) bool { return h.Reason == HeldRetired }))
}

// askBlocks are about what the operator named. A takeover that has no name for what it ends, or
// a wrong one, is not begun.
func (f planFacts) askBlocks(l *planLines) {
	const look = "compare with found, and name exactly what is to end"
	missing := []string{}
	named := func(got, want, flag, block, what string) {
		switch got {
		case "":
			missing = append(missing, flag)
		case want:
		default:
			l.add(block, look, "%s is named, but %s is %s", got, what, want)
		}
	}
	volumes := f.volumes()
	want := volumes[0]
	if slices.Contains(volumes, f.ask.Volume) {
		want = f.ask.Volume
	}
	named(f.ask.Volume, want, "--volume", BlockVolume, "the volume of the authority")
	if !f.ownerStays() {
		named(f.ask.LostNode, f.authority.Sequencer.Node.String(), "--lost-node", BlockLostNode, "the sequencer A of the authority")
	}
	named(f.ask.Authority, hex.EncodeToString(f.hash[:]), "--authority", BlockAuthority, "the authority here")
	if len(missing) > 0 {
		l.add(BlockNotNamed, look, "the operator did not name %v", missing)
	}
}

func (f planFacts) volumes() []string {
	var out []string
	for _, v := range f.authority.Volumes {
		out = append(out, v.Volume.String())
	}
	return out
}

// ownerStays: the plan is made at A, and B or the third node is named as the lost one. Then it is one in which A stays
// (takeover.Command.OwnerStays).
func (f planFacts) ownerStays() bool {
	return f.known && f.self.Node == f.authority.Sequencer.Node && (f.ask.LostNode == f.authority.OwnerPartner.Node.String() || f.losesThird())
}

// losesThird: the node without a role is named as the lost one. Only an attempt in which A stays gives that one up.
func (f planFacts) losesThird() bool {
	third, ok := takeover.Third(f.authority)
	return ok && f.ask.LostNode == third.String()
}

// lost is the node that the plan is about.
func (f planFacts) lost() record.UUID {
	if third, ok := takeover.Third(f.authority); ok && f.ownerStays() && f.losesThird() {
		return third
	}
	if f.ownerStays() {
		return f.authority.OwnerPartner.Node
	}
	return f.authority.Sequencer.Node
}

// placeBlocks are about the shape of the closure, and where the command is given.
func (f planFacts) placeBlocks(l *planLines) {
	a := f.authority
	if f.self.Node == a.Sequencer.Node && !f.ownerStays() {
		needs := "give it on one of the other two nodes. If another node is the lost one and this one is well, name that here"
		if len(a.Admitted) > 3 {
			needs = "give it on another node with a copy. If B is the lost one and this one is well, name B here: with four nodes admitted only that one can be given up beside A"
		}
		l.add(BlockOnA, needs, "this node is A, the one that a takeover replaces")
	}
	if !slices.Contains(a.Admitted, f.self.Node) {
		l.add(BlockNotInS, "give it on a node of the authority", "this node is not one of the admitted nodes")
	}
	if len(a.Volumes) != 1 {
		l.add(BlockVolumes, "none: the first version takes over one volume only", "the closure has %d volumes", len(a.Volumes))
	}
	for _, v := range a.Volumes {
		if !slices.Contains(v.Replicas, f.self.Node) && slices.Contains(a.Admitted, f.self.Node) {
			l.add(BlockNotInS, "give it on a node that keeps a copy of the volume", "this node keeps none")
		}
	}
	if err := takeover.KnowsCopies(a); len(a.Volumes) == 1 && err != nil {
		l.add(BlockCopies, takeover.NeedsCopies, "%v", err)
	}
}

// other is the node that has to help this one: the third one with a copy, beside the lost one. It is false where there
// is not exactly one.
func (f planFacts) other() (record.UUID, bool) {
	a := f.authority
	if len(a.Volumes) != 1 {
		return record.UUID{}, false
	}
	rest := slices.DeleteFunc(slices.Clone(a.Volumes[0].Replicas), func(n record.UUID) bool { return n == f.lost() || n == f.self.Node })
	if len(rest) != 1 || f.self.Node == f.lost() {
		return record.UUID{}, false
	}
	return rest[0], true
}

// launchBlocks: a takeover needs both nodes that are not A, and B in the launch that has the RAM, or a cold start.
func (f planFacts) launchBlocks(l *planLines) {
	switch err := earlierLaunch(f.authority, f.self); {
	case err == nil:
	case f.ownerStays():
		l.add(BlockOwnLaunch, takeover.NeedsTakeover, "%v", err)
	case f.self.Node != f.authority.Sequencer.Node:
		l.add(BlockOwnLaunch, takeover.NeedsCold, "%v", err)
	}
	other, ok := f.other()
	if !ok {
		return
	}
	launch, seen := f.peers[other]
	switch {
	case !f.installed && !f.ready(other): // a held node has no session with anybody: that says nothing of the other one (notKnown)
	case !seen || !f.ready(other):
		l.add(BlockPartner, "start the daemon of that node and see to the network between the two", "node %s has no session with this one that is ready, and there is no pair without it", other)
	case earlierLaunch(f.authority, launch) != nil && !f.ownerStays(): // beside an A that stays, the memory of B is not needed
		l.add(BlockOtherLaunch, takeover.NeedsCold, "node %s runs as launch %s, but the authority names launch %s as B", other, launch.Incarnation, f.authority.OwnerPartner.Incarnation)
	}
}

func (f planFacts) ready(node record.UUID) bool {
	return slices.ContainsFunc(f.sessions, func(s admin.PlanSession) bool { return s.Ready && s.Node == node.String() })
}

// pair is A' and B' of the next authority: B, as it has the RAM of the old one, or A if it stays, and the other node that lives
// (docs/spec/Takeover/03-fr3-promotion-and-admission.md, "Choosing the prospective pair").
func (f planFacts) pair() ([2]record.Launch, error) {
	other, ok := f.other()
	launch, seen := f.peers[other]
	switch {
	case !ok || !seen || !f.ready(other):
		return [2]record.Launch{}, errors.New("not both nodes beside the lost one are here")
	case f.ownerStays() && f.self != f.authority.Sequencer:
		return [2]record.Launch{}, errors.New("the launch of A is not the one that the authority names")
	case f.ownerStays() || f.self == f.authority.OwnerPartner:
		return [2]record.Launch{f.self, launch}, nil
	case launch == f.authority.OwnerPartner:
		return [2]record.Launch{launch, f.self}, nil
	}
	return [2]record.Launch{}, errors.New("the launch of B is not the one that the authority names")
}

// diskBlocks are about the history, as far as it is on this node.
func (f planFacts) diskBlocks(l *planLines) {
	d := f.disk
	if d.hangs != nil {
		needs := "see to the disk of this node. The plan can be made again once the disk returns"
		if d.busy {
			needs = "make the plan again: this node makes one look at a time, also for a takeover. Only if this stays so for minutes, see to the disk of this node"
		}
		l.add(BlockDiskHangs, needs, "nothing on the disk of this node is known: %v", d.hangs)
		f.namelessBlock(l)
		return
	}
	if d.lost {
		l.add(BlockLostFrames, "a person: keep this disk, and "+receiver.LostRoot+" on it. Nothing clears the trace yet, and without it nobody would know of the loss", "this disk lost frames once or was set back: it has "+receiver.LostRoot+". Its report has to carry that mark, and then a takeover waits for a person behind C1, with both nodes closed")
	}
	if d.aside != "" {
		l.add(BlockEndAside, "a person: keep this disk. Nothing clears the mark yet", "an end of journal %s of this node was set aside, and somebody may have been told of what was in it. The report of this node has to carry that mark, and then a takeover waits for a person behind C1, with both nodes closed", d.aside)
	}
	f.transactionBlock(l)
	switch out := f.discover(); {
	case out.Reason == "discovery" && d.onlyLate():
		l.add(BlockDiscovery, needsMoreTime, "%s", d.goesOn())
	case out.Reason == "discovery":
		l.add(BlockDiscovery, "see to what cannot be read; what was not read is never taken for nothing", "not all frames here are known: %v", d.doubt())
	case out.Reason == noSelectedSlot:
		l.add(BlockNoSlot, "nothing was ever selected as far as this node knows: with no write in the volume, begin with a new authority in empty directories", "no journal here, and no checkpoint, has a selected slot")
	}
	if _, asked := f.other(); asked && d.all() && !d.ownFrame(f.self.Node) {
		l.add(BlockNoFrame, "a person: find out why, and keep the disk. C2 of this node would name no last frame, and then no attempt goes on", "no journal of this node has a frame, or a release took them all")
	}
	if tied := transition.Discover(d.discovery(f.authority)).Members; len(f.authority.Volumes) == 1 && len(tied) > 1 {
		l.add(BlockVolumes, "none: the first version takes over one volume only", "frames here tie %d volumes together", len(tied))
	}
	if most, _ := d.limits(); d.after() > most {
		l.add(BlockSlots, "a newer checkpoint, or with transactions a later start on which all nodes agree", "%d slots follow slot %d, the last one of a checkpoint or an agreed start here that can be used; one takeover takes %d, and %d of them are left for what is written up to C1", d.after(), d.base(), planSlots, planSlots-most)
	}
	if err := d.reports(); err != nil {
		l.add(BlockReport, "none: one takeover takes no more of a node, and no trim runs beside all_origin_retirement. A copy into a new volume keeps the files", "this node could not report behind C1, and then the volume stays closed: %v", err)
	}
	if d.room != nil {
		l.add(takeover.BlockRoom, "a person: see to the directory of the authority file", "%v", d.room)
	}
	d.spaceBlocks(l)
	f.namelessBlock(l)
}

// namelessBlock: the setting under which the old authority wrote has to be known from its own
// evidence, never from this node's key. A checkpoint that is here and cannot be read may say
// something else than the authority, so it blocks also if the authority speaks.
func (f planFacts) namelessBlock(l *planLines) {
	switch c, err := f.disk.checkpoint, f.disk.checkpointErr; {
	case c == nil && f.disk.hangs == nil && (errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)):
		l.add(BlockDiscovery, needsMoreTime, "the time was over before the checkpoint was verified; the next look goes on there, with at least %d MiB left", (f.disk.unverified+1<<20-1)>>20)
	case c == nil && err != nil:
		l.add(BlockNamelessEnd, "a checkpoint of the old authority that can be read", "the setting of the old authority is not known here: %v", err)
	default:
		var says *bool
		if c != nil {
			says = &c.nameless
		}
		f.settingBlock(l, says)
	}
}

// settingBlock is the rule of nextview.Setting, with what a person can do.
func (f planFacts) settingBlock(l *planLines, checkpoint *bool) {
	on, err := nextview.Setting(f.authority, checkpoint)
	switch {
	case errors.Is(err, nextview.ErrSettingUnknown):
		l.add(BlockNamelessEnd, "a checkpoint of the old authority on this node: its authority was made before one could say the setting", "the setting of the old authority is not known here: neither its authority nor a checkpoint says it")
	case err != nil:
		l.add(BlockNamelessEnd, "a person: one of the two is not of this history", "%v", err)
	case on != f.nameless:
		l.add(BlockNamelessEnd, "none today for this authority: the key changes only with a restart. "+takeover.RestartCost, "the old authority ran with %t, this node runs with %t", on, f.nameless)
	}
}
