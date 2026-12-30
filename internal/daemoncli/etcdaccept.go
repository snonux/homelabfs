package daemoncli

// etcd-accept (task ad5, T13; docs/spec/Takeover/08-rc01-close-and-notes.md, "The way back after a restored etcd"): a
// person says to the etcd gate of this node which etcd is the right one. The daemon refuses what it can tell to be
// wrong: from what its gate saw, from each endpoint of its configuration, and from what the nodes of the authority say.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

const etcdAcceptHelp = `usage: homelabfs etcd-accept --config FILE --volume UUID --etcd ID --revision N

For a node with all_origin_etcd_gate whose gate stays closed because etcd was restored from a
backup, or is another one: says that this etcd is the right one. replication-lag shows both values
(etcd_gate.etcd and etcd_gate.revision). Give it on each node whose gate waits for it. It opens no
gate: the gate opens as after any outage, once this etcd confirms the authority of the node.
` + olderBuildHelp

const etcdAcceptWarning = `etcd-accept: before you name an etcd, know this:
  - etcd alone says which authority is the active one. If the etcd before still runs somewhere, or
    comes back, a takeover can be finished there while this one still names the old authority: then
    two sides acknowledge writes, and one of them loses its own. Every member of it has to be stopped
    for good, and its data moved away.
  - What the copy forgot stays forgotten. Take the newest copy that there is.
  - The daemon refuses what it and the other nodes can tell to be wrong. The above it cannot see.
`

func runEtcdAccept(ctx context.Context, args []string, output, stderr io.Writer) error {
	f, config := takeoverFlags(admin.OpEtcdAccept, etcdAcceptHelp, stderr)
	r := admin.TakeoverRequest{Operation: admin.OpEtcdAccept}
	f.StringVar(&r.Volume, "volume", "", "the volume of the node")
	f.StringVar(&r.Etcd, "etcd", "", "the ID of the etcd, 16 hexadecimal digits")
	f.Int64Var(&r.Revision, "revision", 0, "a revision that this etcd has reached")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *config == "" || r.Volume == "" || r.Etcd == "" || r.Revision <= 0 || f.NArg() != 0 {
		return errors.New("etcd-accept requires --config FILE, --volume, --etcd and --revision, and no positional arguments")
	}
	return giveTakeoverCommand(ctx, *config, r, etcdAcceptWarning, output, stderr)
}

// The names of what refuses an etcd, beside those of etcdgate and takeover.
const (
	blockAttemptRuns = "ATTEMPT_RUNS_HERE"
	blockNodeSilent  = "NODE_DID_NOT_SAY"
	blockPromise     = "PROMISE_ABOVE_THE_GRANT"
)

const (
	needsRightEtcd = "a person: find out which etcd is the right one; replication-lag of each node shows the one that it sees (etcd_gate.etcd). Then give the command again"
	needsNewerCopy = "a person: this etcd is not the right one, as it is older than what the nodes went through. Bring back a newer copy, or the etcd before. With this one no gate may open"
)

func etcdName(store uint64) string { return fmt.Sprintf("%016x", store) }

func namedEtcd(r admin.TakeoverRequest) (e etcdgate.Etcd, err error) {
	if e.Store, err = strconv.ParseUint(r.Etcd, 16, 64); err != nil || etcdName(e.Store) != r.Etcd {
		return e, errors.New("the ID of an etcd has 16 hexadecimal digits, as etcd_gate.etcd of replication-lag shows it")
	}
	e.Revision = r.Revision
	return e, nil
}

// acceptEtcd carries the command out.
func (t *takeoverControl) acceptEtcd(ctx context.Context, r admin.TakeoverRequest) (reply admin.TakeoverReply, err error) {
	named, err := namedEtcd(r)
	if err != nil {
		return reply, err
	}
	switch at := t.runner.At(); {
	case t.gate == nil:
		return reply, refusedFor(takeover.BlockNoGate, "nothing: without the gate no etcd is refused here", "this daemon runs without all_origin_etcd_gate")
	case at.Runs:
		return reply, refusedFor(blockAttemptRuns, "let the attempt go on, or give it up (takeover-end)", "attempt "+at.Stand.Attempt.String()+" is at work at this node")
	}
	a := acceptance{node: t.gate.node, facts: t.facts, open: t.gate.reader.open, named: named}
	if err := t.gate.keeper.Accept(ctx, named, a.others); err != nil {
		return reply, refusedByGate(err)
	}
	s := t.gate.keeper.Status()
	t.log.Warn("etcd gate: a person said that this etcd is the right one", "etcd", r.Etcd, "revision", r.Revision, "gate", s.State)
	reply.Note = "accepted: the gate of this node goes on with this etcd. It is " + s.State
	if s.Waits != "" {
		reply.Note += ", as " + s.Waits
	}
	return reply, nil
}

func refusedFor(name, needs, reason string) error {
	return &takeover.Refused{Lines: []takeover.Line{{Name: name, Reason: reason, Needs: needs}}}
}

// refusedByGate says what a person does about a refusal of the gate itself.
func refusedByGate(err error) error {
	r := new(etcdgate.Refused)
	if !errors.As(err, &r) {
		return err
	}
	needs := map[string]string{
		etcdgate.NotWaiting:  "nothing by this command: etcd_gate.waits of replication-lag says what the gate waits for",
		etcdgate.GateEnded:   "nothing by this command: only the takeover that began goes on",
		etcdgate.NoAuthority: "nothing by this command: a node that was started again serves nothing under the authority before",
		etcdgate.NoAnswer:    "see to etcd and the way to it, and give the command again",
		etcdgate.OtherEtcd:   needsRightEtcd,
		etcdgate.Forgot:      needsNewerCopy,
	}
	return refusedFor(r.Name, needs[r.Name], r.Reason)
}

// acceptance asks whoever else can tell that a named etcd is the wrong one.
type acceptance struct {
	node  *normalnode.EtcdGate
	facts func(context.Context, record.UUID) (takeover.Facts, error)
	open  func() ([]*coord.Client, error)
	named etcdgate.Etcd
}

func (a acceptance) others(ctx context.Context, look coord.GateLook) (err error) {
	installed, hash, ok := a.node.Installed()
	if !ok {
		return &etcdgate.Refused{Name: etcdgate.NoAuthority, Reason: "the authority is gone"}
	}
	members, err := a.open()
	if err != nil {
		return err
	}
	defer func() {
		for _, m := range members {
			err = errors.Join(err, m.Close())
		}
	}()
	answers, lines := a.endpoints(ctx, members, installed.Volumes[0].Volume)
	for _, node := range installed.Admitted {
		if len(answers) > 0 {
			lines = append(lines, a.nodeSays(ctx, node, hash, look, answers[0])...)
		}
	}
	if len(lines) > 0 {
		return &takeover.Refused{Lines: lines}
	}
	return nil
}

// endpoints looks at each endpoint of the configuration alone: one of the etcd before between those of the new one would be
// asked in turn with them. One that does not answer says nothing.
func (a acceptance) endpoints(ctx context.Context, members []*coord.Client, volume record.UUID) (answers []*coord.Client, lines []takeover.Line) {
	var silent error
	for i, m := range members {
		look, err := m.GateLook(ctx, volume, a.node.Local().Node)
		switch {
		case err != nil:
			silent = errors.Join(silent, err)
		case look.Store != a.named.Store || look.Revision < a.named.Revision:
			lines = append(lines, takeover.Line{Name: etcdgate.OtherEtcd, Needs: "a person: stop that member for good, or take it out of all_origin_etcd_endpoints at the next planned start. " + takeover.RestartCost,
				Reason: fmt.Sprintf("endpoint %d of the configuration is etcd %s at revision %d", i+1, etcdName(look.Store), look.Revision)})
		default:
			answers = append(answers, m)
		}
	}
	if len(answers) == 0 && len(lines) == 0 {
		lines = append(lines, takeover.Line{Name: etcdgate.NoAnswer, Reason: fmt.Sprint(silent), Needs: "see to etcd and the way to it, and give the command again"})
	}
	return answers, lines
}

// factsTime is that of one node, as for a takeover.
const factsTime = 50 * time.Second

// attempts reads what etcd has of an attempt.
type attempts interface {
	GetAttempt(context.Context, fsapi.UUID) (coord.AttemptRecord, error)
}

// nodeSays is what stands against the etcd by the word of one node. Each node of the authority has to say it: a takeover
// that this etcd forgot, and that came to its end elsewhere, shows nowhere else.
func (a acceptance) nodeSays(ctx context.Context, node record.UUID, hash record.Hash, look coord.GateLook, etcd attempts) []takeover.Line {
	ctx, cancel := context.WithTimeout(ctx, factsTime)
	defer cancel()
	f, err := a.facts(ctx, node)
	if errors.Is(err, takeover.ErrLookRuns) {
		return []takeover.Line{{Name: takeover.BlockOtherLook, Needs: "give the command again, and at one node after the other: a node makes one look at a time, for another etcd-accept, a takeover command or a plan. " +
			"Only if this stays so for minutes, see to the disk of that node", Reason: fmt.Sprintf("node %s looks for somebody else: %v", node, err)}}
	}
	if err != nil {
		return []takeover.Line{{Name: blockNodeSilent, Needs: "start the daemon of that node, see to the network between the two, and give the command again. " + takeover.RestartCost,
			Reason: fmt.Sprintf("node %s does not say what it has: %v", node, err)}}
	}
	return againstEtcd(ctx, a.named, node, hash, f, look, etcd)
}

// unsureOf are the blocks of a node that can hide an attempt or an emergency which this etcd does not have.
var unsureOf = []string{takeover.BlockStopped, takeover.BlockAnswerUnread, takeover.BlockAnswers, takeover.BlockMore, takeover.BlockUnknown,
	takeover.BlockEmergency, takeover.BlockEmergencyUnknown, takeover.BlockEmergencyChanged}

func againstEtcd(ctx context.Context, named etcdgate.Etcd, node record.UUID, hash record.Hash, f takeover.Facts, look coord.GateLook, etcd attempts) (lines []takeover.Line) {
	add := func(name, needs, reason string, args ...any) {
		lines = append(lines, takeover.Line{Name: name, Needs: needs, Reason: "node " + node.String() + ": " + fmt.Sprintf(reason, args...)})
	}
	if has, err := record.NormalAuthorityHash(f.Authority); err != nil || has != hash {
		add(takeover.BlockAuthority, needsNewerCopy, "it runs under authority %x (%v), and this node under %x", has[:], err, hash[:])
	}
	switch {
	case !f.Gate:
		add(takeover.BlockNoGate, takeover.NeedsGate, "it runs without the etcd gate")
	case f.Etcd != named.Store:
		add(etcdgate.OtherEtcd, needsRightEtcd, "its last look saw etcd %s (all zeros: none answered)", etcdName(f.Etcd))
	}
	if g := look.Grant; g == nil || f.Epoch > g.Grant.History.Epoch || f.Term > g.Grant.History.CoordinatorTerm {
		add(blockPromise, needsNewerCopy, "it keeps a promise or a grant of epoch %d and term %d, and etcd has none as high", f.Epoch, f.Term)
	}
	for _, b := range f.Blocks {
		if slices.Contains(unsureOf, b.Name) {
			add(b.Name, b.Needs, "%s", b.Reason)
		}
	}
	for _, id := range f.Answered {
		if _, err := etcd.GetAttempt(ctx, id); errors.Is(err, coord.ErrNotFound) {
			add(takeover.BlockRestored, needsNewerCopy, "it answered attempt %s, and etcd does not have it", id)
		} else if err != nil {
			add(etcdgate.NoAnswer, "see to etcd and the way to it, and give the command again", "whether etcd has attempt %s, which it answered, is not known: %v", id, err)
		}
	}
	return lines
}
