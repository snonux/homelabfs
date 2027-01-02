package daemoncli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"git.buetow.org/homelabfs/internal/admin"
)

// takeover-start and takeover-end (task ad5, T9, slice 9e; docs/spec/Takeover/18-building-the-controller.md, "9e"). The
// daemon does the work and goes on with it; the command asks, prints and leaves.

// olderBuildHelp: validateAuditLine refuses a field that it does not know, and OpenAudit then refuses the start.
const olderBuildHelp = `
An older build of the daemon does not start with an audit that has a line of takeover-start,
takeover-end, takeover-floors, takeover-base or etcd-accept, also of a refused one. The way back to it: with the daemon
stopped, move
` + serveAdminAudit + ` out of control_dir and keep it. The daemon begins a new one.
`

const takeoverStartHelp = `usage: homelabfs takeover-start --config FILE --volume UUID --lost-node UUID --authority HASH
                               [--supersede UUID]... [--node-gone UUID]... [--on-b]
                               [--cold] [--stops-recorded] [--admit UUID] [--copy-to UUID]
       homelabfs takeover-start --owner-stays, with the same options, on A if one other node is lost

Begins the takeover of the role of A, which is lost, at the daemon of this node. Give it on C, the
node that is neither A nor B: if its daemon ends, a later command can still go on there. An
attempt that began at B ends for good with the daemon of B, so there it needs --on-b.

WITHOUT ` + fenceDirField + ` AND ` + guestField + ` IT IS REFUSED
(TAKEOVER_NOT_BUILT): such a daemon cannot finish an attempt. Each node needs both from its first start on.
With them the attempt goes on by itself until B and C serve, but for one stop: the fence broker has to
end the guest of A, and a person approves that. replication-lag then names the file to write
(takeover.controller.approval): approval/ATTEMPT-NUMBER below the first directory, strict JSON with
version 1, attempt, number, run and plan_sha256 of the plan that the broker has, and target with vm,
node, incarnation and launch as shown. It counts once, and only for that launch.
Behind a takeover the next one needs the node that was lost back, with its base (takeover-base).
Look at takeover-plan first, on both nodes. While all three run, give takeover-floors once on each.
Every try leaves lines in the audit of the daemon, also a refused one. See below for an older build.

--supersede  an attempt to give up. Every attempt over the volume that etcd or this node still
             has must be named.
--node-gone  a node of which you know that no controller runs there any more.
--cold       B was started again too, as all nodes were down. Give it on B's node or C's, once both
             run; behind a takeover the two are the node that served clients, and the old A's, back again.
             The fence broker has to prove the end of each earlier guest launch: by the record of
             a stop, made before that guest started again, or by a restart of the host since, or by a later
             start of the guest that the launch guard recorded in the same boot of the host. For one
             without it the attempt waits, with the volume closed. If only the daemon was started
             again, have the broker stop the guest first. End a daemon that still answers cleanly before
             the broker stops its guest: a stop within a write can leave a journal that no takeover reads.
--stops-recorded  you know from the fence broker that it recorded the stop of each earlier launch
             of a guest that was started again since the authority began, or that its launch guard started
             that guest again in the same boot of the host. Without it such a guest is refused (CANNOT_FENCE). --cold says it too.
             hfs-fence broker-show, on the host of the guests, says what is recorded.
             If it is not true, the attempt waits for that record with the volume closed.
--owner-stays one other node is lost, B or C, and A lives: name that node as the lost one, and give it on A. A
             stays the sequencer in the launch that runs. If B is lost, C becomes the partner. If C is lost, B
             stays it, and the volume goes on without waiting for C: that is the way on if C ended within a
             write of its own, or stays away. The clients wait until it is finished, and the fence broker has to
             end the guest of the lost node, which a person approves as above. That node comes back by
             takeover-base. If A was started again since the authority began, it is refused: then A is the
             lost one, and C the place.
--admit      takes this node in beside the three of the authority, without a copy of the volume: its clients
             can read and write behind the takeover. Its place has to be prepared since the first start
             (authority-first --spare), else it is refused, with nothing stopped. Then give the node the
             files of takeover-base --new-disk, and start its daemon. The node that is given up
             keeps copies only from then on, as behind every takeover.
--copy-to    the copy of the lost node goes to this node, which is the fourth one and has none, or the one that
             --admit takes in. The lost node stays admitted and keeps no copy from then on. Until the other node has
             its files (takeover-base) and all frames, the volume has two copies: see first that it runs.
             It serves no clients until a later takeover.
` + olderBuildHelp

const takeoverEndHelp = `usage: homelabfs takeover-end --config FILE --volume UUID --attempt UUID

Gives an attempt up that began at this node: nobody is asked for it any more. It opens no gate:
a node that it stopped stays stopped, and once it was reserved in etcd (step D2) no node serves until
a later attempt finishes. The next takeover-start has to name it (--supersede).
` + olderBuildHelp

// takeoverWarning is said before a start is sent, as afterwards it is too late.
const takeoverWarning = `takeover-start: before it begins, know this:
  - Do not stop or restart the daemons of B and of C before the takeover is finished. Only the present
    launch of B has the RAM of the old authority. Without it only a cold start (--cold) can finish.
    With all_origin_transactions not even that can: if B is started again before step S1 is over, which
    comes behind the wait for a person, the volume stays closed for good.
` + takeoverPair + takeoverWarns

// takeoverPair is about both nodes of the pair (docs/spec/Takeover/21-a-node-that-comes-back.md, "Before the commit").
const takeoverPair = `    That holds until the first write of the new authority, a moment behind FINISHED. If one of the two
    ends between step I4 and that write, the next takeover needs the node of A too: bring that back
    first (takeover-base), then give the command about the new authority.
`

const takeoverWarns = `  - Nothing takes back what the attempt stops: from its step D2 on, the reservation in etcd, no node
    serves under the old authority again, also after takeover-end. The volume is closed until a
    takeover finishes.
  - Without a fence broker, its approval and the keys of both nothing finishes it, and the nodes stay stopped.
  - B and C read all their journals into memory for it. If one of them ends for lack of it, the volume
    stays closed.
  - The end of this command does not end the attempt. replication-lag shows it (takeover.controller).
`

// coldWarning is takeoverWarning for --cold, where no launch of B has a RAM to lose.
const coldWarning = `takeover-start --cold: before it begins, know this:
  - Do not stop or restart the daemons of B and of C before the takeover is finished. A guest of them
    that ends needs a proof of the fence broker too, and then a new command with --supersede.
` + takeoverPair + `  - The attempt needs the proof of the end of each earlier guest launch. The broker has it if it stopped
    the guest itself, or if the host started again since and the launch guard started that guest. If a
    guest ended by itself, only a restart of the host brings one, and that ends every guest on it.
` + takeoverWarns

// takeoverOwnerWarns is takeoverWarns for the pair of A and the node that is not lost.
var takeoverOwnerWarns = strings.Replace(takeoverWarns, "B and C read", "A and the other node that stays read", 1)

// ownerStaysWarning is takeoverWarning for --owner-stays, where A lives and B or C is lost.
var ownerStaysWarning = `takeover-start --owner-stays: before it begins, know this:
  - Do not stop or restart the daemons of A and of the node that is not lost before the change is finished. The
    attempt is over with the present launch of A, and the volume then stays closed until the lost node
    is back with its disk: only a takeover at C with A as the lost node can finish then (with --cold if
    B was started again). Without that disk nothing can.
    With all_origin_transactions a B that was started again needs the file of takeover-journals from A's disk too.
  - See to it that the guest of the lost node is off. One that hangs, as with a disk that fails, does not follow
    the stop of the fence broker, and A and the other node stay stopped until somebody switches it off.
` + strings.Replace(takeoverPair, "the node of A too", "the lost node too", 1) + takeoverOwnerWarns

var errTakeoverRefused = errors.New("the command is refused, and nothing was written")

func runTakeoverStart(ctx context.Context, args []string, output, stderr io.Writer) error {
	f, config := takeoverFlags("takeover-start", takeoverStartHelp, stderr)
	r := admin.TakeoverRequest{Operation: admin.OpTakeoverStart}
	f.StringVar(&r.Volume, "volume", "", "the volume to take over")
	f.StringVar(&r.LostNode, "lost-node", "", "the node that is lost, A of the old authority, or with --owner-stays B or C")
	f.StringVar(&r.Authority, "authority", "", "the hash of the old authority, 64 hexadecimal digits")
	f.Func("supersede", "an attempt to give up; may be repeated", intoList(&r.Supersede))
	f.Func("node-gone", "a node where no controller runs any more; may be repeated", intoList(&r.NodeGone))
	f.BoolVar(&r.OnB, "on-b", false, "this node is B, and that is meant")
	f.BoolVar(&r.Cold, "cold", false, "all daemons were down, that of B too, and the fence broker can prove each end")
	f.BoolVar(&r.OwnerStays, "owner-stays", false, "this node is A and lives, and one other node is lost")
	f.Func("admit", "a node to take in, whose place is prepared", onceFlag(&r.Admit, "admit"))
	f.Func("copy-to", "the node that gets the copy of the lost one", onceFlag(&r.CopyTo, "copy-to"))
	f.BoolVar(&r.Recorded, "stops-recorded", false, "the fence broker recorded the stop of each guest that was started again")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *config == "" || r.Volume == "" || r.LostNode == "" || r.Authority == "" || f.NArg() != 0 {
		return errors.New("takeover-start requires --config FILE, --volume, --lost-node and --authority, and no positional arguments")
	}
	warning := takeoverWarning
	switch {
	case r.OwnerStays:
		warning = ownerStaysWarning
	case r.Cold:
		warning = coldWarning
	}
	return giveTakeoverCommand(ctx, *config, r, warning, output, stderr)
}

func runTakeoverEnd(ctx context.Context, args []string, output, stderr io.Writer) error {
	f, config := takeoverFlags("takeover-end", takeoverEndHelp, stderr)
	r := admin.TakeoverRequest{Operation: admin.OpTakeoverEnd}
	f.StringVar(&r.Volume, "volume", "", "the volume of the attempt")
	f.StringVar(&r.Attempt, "attempt", "", "the attempt to give up")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *config == "" || r.Volume == "" || r.Attempt == "" || f.NArg() != 0 {
		return errors.New("takeover-end requires --config FILE, --volume and --attempt, and no positional arguments")
	}
	return giveTakeoverCommand(ctx, *config, r, "", output, stderr)
}

func takeoverFlags(name, help string, stderr io.Writer) (f *flag.FlagSet, config *string) {
	f = flag.NewFlagSet(name, flag.ContinueOnError)
	f.SetOutput(stderr)
	f.Usage = func() {
		_, _ = io.WriteString(stderr, help)
		f.PrintDefaults()
	}
	return f, f.String("config", "", "configuration of this node")
}

func intoList(list *[]string) func(string) error {
	return func(v string) error {
		if v == "" {
			return errors.New("empty")
		}
		*list = append(*list, v)
		return nil
	}
}

func giveTakeoverCommand(ctx context.Context, config string, r admin.TakeoverRequest, warning string, output, stderr io.Writer) error {
	c, err := withSockets(loadStatusConfig(ctx, config))
	if err != nil {
		return err
	}
	if !c.AllOrigin || !c.AllOriginTakeover {
		return fmt.Errorf("%s needs all_origin_takeover in the configuration", r.Operation)
	}
	if err := checkNode(c); err != nil {
		return err
	}
	if _, err := io.WriteString(stderr, warning); err != nil {
		return err // whoever did not read it begins nothing
	}
	r.ExpectedNode = c.NodeID
	reply, err := admin.CallTakeoverCommand(ctx, filepath.Join(c.ControlDir, serveAdminSocket), r)
	if err != nil {
		return err
	}
	e := json.NewEncoder(output)
	e.SetIndent("", "  ")
	if err := e.Encode(reply); err != nil {
		return err
	}
	if len(reply.Refused) > 0 {
		return fmt.Errorf("%w: %d reasons", errTakeoverRefused, len(reply.Refused))
	}
	return nil
}
