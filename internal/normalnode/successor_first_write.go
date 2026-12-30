package normalnode

// The first write of a successor (task ad5, T12; docs/spec/Takeover/19-the-successor.md, "Reads begin with the first write"). A
// reply to a read names a certificate of its authority, and a new authority has none, so behind V1 a client that only reads would
// get UNAVAILABLE until somebody writes.

import (
	"context"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// firstWritePause is between two tries: B may not serve yet, and the etcd gate opens by its own look.
const firstWritePause = 200 * time.Millisecond

// writesFirst sets the access time of the root to what it is, until a slot of the authority hash is known here, of whomever. It goes
// the way of any client's call. No file and no time of access or change of content differs behind it, only the ctime of the root.
// Not the mode: a client that sets that at the same moment would lose its change.
func (v *successorServer) writesFirst(ctx context.Context, hash record.Hash, k *succession) {
	c := v.n.client
	root, atime, ok := k.root()
	if !ok {
		return
	}
	command := fsapi.Command{Operation: fsapi.Setattr, Mount: root.Home, Object: root, Attributes: fsapi.Attributes{Atime: &atime}}
	for c.newest(hash) == nil {
		if now, ok := v.n.repl.installedHash(); !ok || now != hash {
			return // what it was for is over
		}
		request := fsapi.NewRequest(fsapi.Cred{})
		if c.Dispatch(ctx, request, command) == nil {
			if _, err := request.Completion().Wait(ctx); err != nil {
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(firstWritePause):
		}
	}
}

// root is the root of the files that the old authority left, with its access time.
func (k *succession) root() (id fsapi.ObjectID, atime fsapi.Timestamp, ok bool) {
	image := k.view.Inherited().Files.Image
	for _, o := range image.Objects {
		if o.Attr.Object == image.Root {
			return image.Root, o.Attr.Atime, true
		}
	}
	return id, atime, false
}
