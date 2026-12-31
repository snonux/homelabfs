package daemoncli

// A node that comes back behind a takeover (task ad5, T14; docs/spec/Takeover/21-a-node-that-comes-back.md): the command at B or C
// that makes the file for it, and its own start under the successor.

import (
	"context"
	"errors"
	"io"

	"git.buetow.org/homelabfs/internal/admin"
)

const takeoverBaseHelp = `usage: homelabfs takeover-base --config FILE --volume UUID

For the node that a takeover replaced, once its guest runs again. Give the command on a node that
serves since that takeover. It writes what the authority began with beside the authority file of
this node, and prints two files. Copy both, under the same names, beside the authority file of the
node that comes back, for the user of its daemon and with nobody else able to write them (0600).
Then start its daemon. It takes the authority that etcd names and keeps copies again. It serves
no client: those stay where they are.

The daemon of that node needs ` + fenceDirField + ` and ` + guestField + `, and the
second one has to be of this start of its guest. Without the files it stays under the
old authority, which nothing serves any more.
` + olderBuildHelp

func runTakeoverBase(ctx context.Context, args []string, output, stderr io.Writer) error {
	f, config := takeoverFlags(admin.OpTakeoverBase, takeoverBaseHelp, stderr)
	r := admin.TakeoverRequest{Operation: admin.OpTakeoverBase}
	f.StringVar(&r.Volume, "volume", "", "the volume of the node")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *config == "" || r.Volume == "" || f.NArg() != 0 {
		return errors.New("takeover-base requires --config FILE and --volume, and no positional arguments")
	}
	return giveTakeoverCommand(ctx, *config, r, "", output, stderr)
}

func (t *takeoverControl) savesBase(ctx context.Context) (reply admin.TakeoverReply, err error) {
	if t.fence == nil {
		return reply, refusedFor(takeoverNotBuilt, "nothing: without the keys no takeover came before", "this daemon runs without "+fenceDirField+" and "+guestField)
	}
	if reply.Files, err = t.fence.base(ctx); err == nil {
		reply.Note = "copy these files under their names beside the authority file of the node that comes back, and start its daemon"
	}
	return reply, err
}

// followsSuccessor is the start of a node that a takeover replaced. False without an error: this start is any other one, and the
// installed authority is what counts. Only a stored successor makes this node ask etcd before that, so no start of a volume without a
// takeover waits for etcd here.
func (s *replicationServe) followsSuccessor(ctx context.Context) (bool, error) {
	if s.fence == nil || s.node.Replication().Installed() {
		return false, nil
	}
	if stored, err := s.node.HasStoredSuccessor(); err != nil || !stored {
		return false, err
	}
	return s.node.FollowSuccessor(ctx, s.reopening)
}
