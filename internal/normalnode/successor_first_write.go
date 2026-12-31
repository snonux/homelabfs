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
// A client that sets the access time meanwhile loses nothing: the client path runs one mutation after the other, and right before this one
// is sent it looks once more whether the authority has a slot (lacksFirst). Only this node takes calls, so nothing else comes between.
func (v *successorServer) writesFirst(ctx context.Context, hash record.Hash, k *succession) {
	c := v.n.client
	root, atime, ok := k.root()
	if !ok {
		return
	}
	command := fsapi.Command{Operation: fsapi.Setattr, Mount: root.Home, Object: root, Attributes: fsapi.Attributes{Atime: &atime}}
	for c.lacksFirst(hash) {
		request := fsapi.NewRequest(fsapi.Cred{})
		if c.dispatchFirst(ctx, request, command, hash) == nil {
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

// dispatchFirst is Dispatch for a write that is dropped if the authority hash has a slot, or is another one by now, when its turn comes.
func (c *Client) dispatchFirst(ctx context.Context, r *fsapi.Request, command fsapi.Command, hash record.Hash) error {
	if c.reserved() && !c.survives {
		return fsapi.Unsupported
	}
	return c.admit(ctx, r, command, clientJob{first: hash})
}

// lacksFirst: hash is still the authority here, and no slot of it is known.
func (c *Client) lacksFirst(hash record.Hash) bool {
	now, ok := c.repl.installedHash()
	return ok && now == hash && c.newest(hash) == nil
}

// root is the root of the files that the old authority left, with its access time.
func (k *succession) root() (id fsapi.ObjectID, atime fsapi.Timestamp, ok bool) {
	image := k.image()
	if image == nil {
		return id, atime, false
	}
	for _, o := range image.Objects {
		if o.Attr.Object == image.Root {
			return image.Root, o.Attr.Atime, true
		}
	}
	return id, atime, false
}
