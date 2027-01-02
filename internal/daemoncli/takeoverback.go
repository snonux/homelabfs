package daemoncli

// A node that comes back behind a takeover (task ad5, T14; docs/spec/Takeover/21-a-node-that-comes-back.md): the command at B or C
// that makes the file for it, and its own start under the successor.

import (
	"context"
	"errors"
	"io"

	"git.buetow.org/homelabfs/internal/admin"
)

const takeoverBaseHelp = `usage: homelabfs takeover-base --config FILE --volume UUID [--new-disk]

For the node that a takeover replaced, once its guest runs again. Give the command on a node that
serves since that takeover. It writes what the authority began with beside the authority file of
this node, and prints two files. Copy both, under the same names, beside the authority file of the
node that comes back, for the user of its daemon and with nobody else able to write them (0600).
Then start its daemon. It takes the authority that etcd names and keeps copies again. It serves
no client: those stay where they are. Only the fourth node, which keeps no copy, serves again, and only
in its first start with both files. Without the second one it waits for it.

The daemon of that node needs ` + fenceDirField + ` and ` + guestField + `, and the
second one has to be of this start of its guest. Without the files it stays under the
old authority, which nothing serves any more.

--new-disk is for a node whose disk is gone: it gets a new, empty control directory with its old ID
(node-init --node-id). It prints up to five files then, all that such a disk needs. Copy them as
above. Once the node keeps copies again, give takeover-floors there while all three nodes run: without it
that node can be of no takeover. It is only for the node that this takeover was made without. One
that ran under the present authority needs disk-fill --new-disk. The fourth node takes these files in
both cases, and needs no floors.
` + olderBuildHelp

func runTakeoverBase(ctx context.Context, args []string, output, stderr io.Writer) error {
	f, config := takeoverFlags(admin.OpTakeoverBase, takeoverBaseHelp, stderr)
	r := admin.TakeoverRequest{Operation: admin.OpTakeoverBase}
	f.StringVar(&r.Volume, "volume", "", "the volume of the node")
	f.BoolVar(&r.NewDisk, "new-disk", false, "the disk of the node that comes back is gone, and it has a new, empty one")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *config == "" || r.Volume == "" || f.NArg() != 0 {
		return errors.New("takeover-base requires --config FILE and --volume, takes --new-disk, and has no positional arguments")
	}
	return giveTakeoverCommand(ctx, *config, r, "", output, stderr)
}

func (t *takeoverControl) savesBase(ctx context.Context, newDisk bool) (reply admin.TakeoverReply, err error) {
	if t.fence == nil {
		return reply, refusedFor(takeoverNotBuilt, "nothing: without the keys no takeover came before", "this daemon runs without "+fenceDirField+" and "+guestField)
	}
	if reply.Files, err = t.fence.base(ctx); err != nil {
		return reply, err
	}
	reply.Note = "copy these files under their names beside the authority file of the node that comes back, and start its daemon"
	if newDisk {
		reply.Note = "copy these files under their names into the new, empty control directory of the node whose disk is gone, and start its daemon. " +
			"Once it keeps copies, give takeover-floors there while all three nodes run"
		reply.Files, err = t.fence.newDisk(ctx, reply.Files)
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
