package takeover

// What a node says for D1 and D5 (docs/spec/Takeover/18-building-the-controller.md, "9c. What a node
// says"): the limits of it, its form on a takeover session, and what a controller takes from another node.

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
)

// What a node can name against a takeover when it looks at itself, beside those that a controller finds too.
const (
	BlockNotInstalled = "NOT_INSTALLED"
	BlockJoinsClosed  = "JOINS_CLOSED"
	BlockStopped      = "STOPPED_HERE"
	BlockLoss         = "LOSS_HOLD"
	BlockNoSlot       = "NEEDS_OPERATOR(no-selected-slot)"
	BlockNoFrame      = "NEEDS_OPERATOR(no-last-frame)"
	BlockLostFrames   = "NEEDS_OPERATOR(replica-lost)"
	BlockEndAside     = "NEEDS_OPERATOR(end-set-aside)"
	BlockTransaction  = "TRANSACTION"
	BlockFrontEnd     = "MOUNTED_FRONT_END"
	BlockSlots        = "TOO_MANY_SLOTS"
	BlockReport       = "REPORT_TOO_LARGE"
	BlockNamelessEnd  = "REFUSED(all_origin_nameless_end)"
	BlockRetirement   = "MISSING(all_origin_retirement)"
	BlockNoBase       = "NO_BASE"

	// Of the facts alone.
	BlockAnswerUnread = "ANSWER_UNREADABLE"
	BlockCannotServe  = "CANNOT_SERVE"
	BlockKeptUnread   = "KEPT_ACTIVATION_UNREADABLE"
	BlockAnswers      = "TOO_MANY_ANSWERED"
	BlockLaunches     = "TOO_MANY_LAUNCHES"
	BlockMore         = "MORE_BLOCKS"
	BlockUnknown      = "UNKNOWN_BLOCK"
)

// ofANode are the names that a node may give. A name that is not here can be of a later build, or be made
// up: it blocks all the same, and is not shown as something that this build knows.
var ofANode = map[string]bool{
	BlockNotInstalled: true, BlockJoinsClosed: true, BlockStopped: true, BlockLoss: true, BlockNoSlot: true, BlockNoFrame: true, BlockLostFrames: true, BlockEndAside: true, BlockTransaction: true,
	BlockFrontEnd: true, BlockSlots: true, BlockReport: true, BlockNamelessEnd: true, BlockRetirement: true, BlockEmergency: true, BlockEmergencyUnknown: true, BlockEmergencyChanged: true,
	BlockDiskHangs: true, BlockDiscovery: true, BlockVolumes: true, BlockRoom: true, BlockNoBase: true,
	BlockAnswerUnread: true, BlockKeptUnread: true, BlockCannotServe: true, BlockAnswers: true, BlockLaunches: true, BlockAttemptLog: true, BlockAskLog: true, BlockMore: true,
}

// planThere is the Needs of a block that came without one: what helps is known at the node itself.
const planThere = "make a takeover-plan at that node: it says what helps there. " + RestartCost

// notInstalledThere: an answer has the reason and no advice, and one of these reasons is a wait of moments.
const notInstalledThere = "if the reason is JOIN_RECORD without JOINS_CLOSED, one other node of the authority that runs: then it passes by itself. Else " + planThere

// NeedsJoin is for a node whose present launch gets no right under the authority any more, as an attempt that gave the node up closed it.
// Nothing else keeps it out of the pair of the next attempt: that takes no right from it, and its record is on its own disk.
const NeedsJoin = "nothing while that attempt runs: the node comes back under the successor. If that attempt cannot end any more, as its sequencer A or the other node is gone too, the next takeover-start names it with --supersede, and can have this node in its pair: without A it is a takeover (with --cold if B was started again too), and without the other node it is one at A with --owner-stays"

// NeedsServer: what a node serves with is fixed at its start, and a launch that has rights is not started again for it.
const NeedsServer = "nothing in this cluster: what a node serves a successor with comes from its keys, which have to be there from its first start on. " + RestartCost

// bounded has only known names, plain text, and no more than a message takes. What is left out is a block.
func (f Facts) bounded() Facts {
	f.Answered = slices.Clone(f.Answered)
	slices.SortFunc(f.Answered, func(a, b record.UUID) int { return bytes.Compare(a[:], b[:]) })
	f.Answered = slices.Compact(f.Answered)
	blocks := lines{}
	if n := len(f.Answered); n > record.MaxFactsAnswered {
		f.Answered = f.Answered[:record.MaxFactsAnswered]
		blocks.add(BlockAnswers, "", "the node gave answers to %d attempts, and %d can be compared with etcd", n, record.MaxFactsAnswered)
	}
	f.Launches = Distinct(f.Launches)
	if n := len(f.Launches); n > record.MaxFactsLaunches {
		f.Launches = f.Launches[:record.MaxFactsLaunches]
		blocks.add(BlockLaunches, "", "the node knows %d launches under the authority, and %d can be told", n, record.MaxFactsLaunches)
	}
	if n := len(f.Work); n > record.MaxFactsJournals {
		f.Work = f.Work[:record.MaxFactsJournals]
		blocks.add(BlockReport, "", "the node has frames of %d journals, and %d can be compared with the other node", n, record.MaxFactsJournals)
	}
	for _, b := range f.Blocks {
		if !ofANode[b.Name] {
			b = Line{Name: BlockUnknown, Reason: b.Name + ": " + b.Reason}
		}
		blocks = append(blocks, b)
	}
	if n := len(blocks); n > record.MaxFactsBlocks {
		blocks = blocks[:record.MaxFactsBlocks-1]
		blocks.add(BlockMore, "", "%d more things stand against it at the node", n-len(blocks))
	}
	for i, b := range blocks {
		blocks[i].Reason = reasonText(b.Reason)
		if b.Needs == "" {
			blocks[i].Needs = needsThere(b.Name)
		}
	}
	f.Blocks = blocks
	return f
}

// needsThere is the Needs of a block that came without one.
func needsThere(name string) string {
	switch name {
	case BlockAttemptLog:
		return "a person: with no command at work at that node, move the directory that the reason names, and no other, out of its control root and keep it. " + RestartCost
	case BlockAskLog:
		return NeedsAsksMoved("that the reason names")
	case BlockCannotServe:
		return NeedsServer
	case BlockNotInstalled:
		return notInstalledThere
	case BlockJoinsClosed:
		return NeedsJoin
	}
	return planThere
}

// Distinct has each launch once, in the order that a message needs.
func Distinct(launches []record.Launch) []record.Launch {
	out := slices.Clone(launches)
	slices.SortFunc(out, func(a, b record.Launch) int {
		return cmp.Or(bytes.Compare(a.Node[:], b.Node[:]), bytes.Compare(a.Incarnation[:], b.Incarnation[:]))
	})
	return slices.Compact(out)
}

// Message is f as the answer to ask. What does not fit is no answer with a part of it.
func (f Facts) Message(ask record.UUID) record.TakeoverFacts {
	f = f.bounded()
	m := record.TakeoverFacts{Ask: ask, State: record.FactsTold, By: f.By, Room: f.Room, Gate: f.Gate, Etcd: f.Etcd, Registry: f.Registry, Epoch: f.Epoch, Term: f.Term, Answered: f.Answered, Launches: f.Launches, Work: f.Work, Asks: f.Asks, Activated: f.Activated, Space: f.Space, Starts: f.Starts, Ends: f.Ends}
	if f.Spare != (record.UUID{}) {
		m.Spare = &f.Spare
	}
	if f.Authority.Cluster != (record.UUID{}) {
		raw, err := record.EncodeNormalAuthority(f.Authority)
		if err == nil && len(raw) > record.MaxFactsAuthority {
			err = fmt.Errorf("the authority has %d bytes, and a message takes %d", len(raw), record.MaxFactsAuthority)
		}
		if err != nil {
			return NotSaid(ask, f.By, err)
		}
		m.Authority = raw
	}
	if f.Registry == 0 {
		return NotSaid(ask, f.By, errors.New("the node does not know the revision of its registry"))
	}
	m.Members = append(m.Members, f.Members[:min(len(f.Members), 64)]...) // more than one is a block, however many
	slices.SortFunc(m.Members, func(a, b record.UUID) int { return bytes.Compare(a[:], b[:]) })
	for _, b := range f.Blocks {
		m.Blocks = append(m.Blocks, record.FactsBlock{Name: b.Name, Reason: b.Reason})
	}
	return m
}

// NotSaid is the answer of a node that could not look, or cannot say what it saw.
func NotSaid(ask record.UUID, by record.Launch, why error) record.TakeoverFacts {
	return record.TakeoverFacts{Ask: ask, State: record.FactsNotSaid, By: by, Detail: reasonText(why.Error())}
}

// factsOf is what a controller takes from an answer that belongs to its question.
func factsOf(m record.TakeoverFacts) (Facts, error) {
	switch m.State {
	case record.FactsTold:
	case record.FactsBusy:
		return Facts{}, fmt.Errorf("%w: that node looks for somebody else", ErrLookRuns)
	case record.FactsRefused:
		return Facts{}, errors.New("that node does not take this one for a node of its authority")
	default:
		return Facts{}, fmt.Errorf("that node could not say it: %s", reasonText(m.Detail))
	}
	f := Facts{By: m.By, Members: m.Members, Room: m.Room, Gate: m.Gate, Etcd: m.Etcd, Registry: m.Registry, Epoch: m.Epoch, Term: m.Term, Answered: m.Answered, Launches: m.Launches, Work: m.Work, Asks: m.Asks, Activated: m.Activated, Space: m.Space, Starts: m.Starts, Ends: m.Ends}
	if m.Spare != nil {
		f.Spare = *m.Spare
	}
	if len(m.Authority) > 0 {
		var err error
		if f.Authority, err = record.DecodeNormalAuthority(m.Authority); err != nil {
			return Facts{}, err
		}
	}
	for _, b := range m.Blocks {
		f.Blocks = append(f.Blocks, Line{Name: b.Name, Reason: b.Reason})
	}
	return f.bounded(), nil
}

// Question is one question to another node, or something that it has to keep. Authority and Closure are what the asker runs under.
type Question struct {
	ID        record.UUID // of this question
	Node      record.UUID
	Authority record.Hash
	Closure   record.UUID
	Dial      func(context.Context, record.UUID) (participant.Ends, participant.Carrier, error)
}

// Facts asks once, on a session of its own. Every error is a wait: the node said nothing of itself.
func (q Question) Facts(ctx context.Context) (Facts, error) {
	asked, m, err := q.sends(ctx, record.TakeoverQuestion{Ask: q.ID})
	if err != nil {
		return Facts{}, err
	}
	answer, err := record.CheckFacts(asked, m)
	if err != nil {
		return Facts{}, err
	}
	return factsOf(answer)
}

// sends gives the message that was sent, and what came back, which nobody has checked.
func (q Question) sends(ctx context.Context, payload any) (asked, answer record.NormalControl, err error) {
	e, c, err := q.Dial(ctx, q.Node)
	if err != nil {
		return asked, answer, err
	}
	defer func() { _ = c.Close() }() // the answer is there or not, whatever the close says
	if e.Peer.Node != q.Node {
		return asked, answer, fmt.Errorf("the session is with node %s", e.Peer.Node)
	}
	if err := c.Send(ctx, q.Authority, q.Closure, payload); err != nil {
		return asked, answer, err
	}
	if answer, err = c.Receive(ctx); err != nil {
		return asked, answer, ended(ctx, c, err)
	}
	h := record.ControlHeader{Authority: q.Authority, Closure: q.Closure, Session: e.Session, Sender: e.Self, Receiver: e.Peer}
	return record.NormalControl{Header: h, Payload: payload}, answer, nil
}

// Fence asks for one of the things that C3 needs of a node, or brings it, and gives the bytes of the answer. What the store
// of that node says comes back as the same error. Every other one is a wait.
func (q Question) Fence(ctx context.Context, ask record.FenceAsk) ([]byte, error) {
	ask.Ask = q.ID
	asked, m, err := q.sends(ctx, ask)
	if err != nil {
		return nil, err
	}
	a, err := record.CheckFence(asked, m)
	if err != nil {
		return nil, err
	}
	floor := ask.What == record.FenceFloor || ask.What == record.FenceKeepFloor
	switch detail := reasonText(a.Detail); {
	case a.State == record.FenceTold:
		return a.Bytes, nil
	case a.State == record.FenceRefused:
		return nil, errors.New("that node does not take this one for a node of its authority")
	case a.State == record.FenceLost && floor:
		return nil, fmt.Errorf("%w: at that node: %s", participant.ErrFloorLost, detail)
	case a.State == record.FenceNever && floor:
		return nil, fmt.Errorf("%w: at that node: %s", participant.ErrNoFloor, detail)
	case a.State == record.FenceConflict && floor:
		return nil, fmt.Errorf("%w: at that node: %s", participant.ErrFloorConflict, detail)
	case a.State == record.FenceConflict:
		return nil, fmt.Errorf("%w: at that node: %s", participant.ErrJoinConflict, detail)
	default:
		return nil, fmt.Errorf("that node could not say it: %s", detail)
	}
}

// ended names what a build without the question does with it: it ends the session, and has no words for it.
func ended(ctx context.Context, c participant.Carrier, err error) error {
	select {
	case <-c.Done():
		if ctx.Err() == nil {
			return fmt.Errorf("it ended the session at the question; a build that does not know the question does that, and so does a break of the network: %w", err)
		}
	default:
	}
	return err
}
