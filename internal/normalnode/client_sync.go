package normalnode

import (
	"context"
	"reflect"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

// Without ClientOptions.Retirement neither side retires a barrier. This bounds the
// outstanding and retained operations for the entire install, including those that lost
// an answer. With it the bound is on those that are not retired yet: the origin forgets
// one that has its answer, and A one that its own copy has (releasePublished).
// The lab mount has its own bound (maxMountBarriers).
const maxClientBarriers = 32

func checkSync(q fsapi.Command) error {
	if !q.Durability.Valid() || !q.Object.Valid() || q.Object.Home != q.Mount {
		return fsapi.Invalid
	}
	want := fsapi.Command{Operation: fsapi.Sync, Mount: q.Mount, Object: q.Object, Durability: q.Durability}
	if !reflect.DeepEqual(q, want) {
		return fsapi.Unsupported
	}
	return nil
}

// Sync shares the mutation queue. Check the named object on A, then ask
// for a conservative cut covering every origin. No object handle is held.
func (c *Client) syncCall(call clientCall) fsapi.Result {
	ctx, cancel := context.WithTimeout(c.ctx, c.timeout)
	defer cancel()
	if c.syncs.Load() >= int64(c.barrierLimit) {
		return failed(fsapi.Busy)
	}
	mode := call.command.Durability
	call.command.Operation, call.command.Durability = fsapi.Getattr, 0
	got := c.readUntil(ctx, call)
	if got.Code != fsapi.OK {
		return got
	}
	if got.Attr == nil || got.Attr.Object != call.command.Object {
		return failed(fsapi.IO)
	}
	if (mode == fsapi.DirectoryDurability) != (got.Attr.Kind == fsapi.Directory) {
		return failed(fsapi.Invalid)
	}
	scope := origin.FileSync
	switch mode {
	case fsapi.DataDurability:
		scope = origin.DataSync
	case fsapi.DirectoryDurability:
		scope = origin.DirectorySync
	}
	return c.syncBarrier(ctx, scope, call.doubt)
}

func (c *Client) syncBarrier(ctx context.Context, scope origin.BarrierScope, d *doubt) fsapi.Result {
	a, _, err := c.repl.clientAuthority()
	if err != nil {
		return failed(err)
	}
	h, o, err := c.session(a)
	if err != nil {
		return failed(err)
	}
	id, err := newCorrelation()
	if err != nil {
		return failed(err)
	}
	ctx, wait := c.replies.add(ctx, id, h)
	defer c.replies.take(id, wait)
	if c.current(h) != nil || ctx.Err() != nil {
		return failed(fsapi.Unavailable)
	}
	c.syncs.Add(1)
	if _, err := o.SubmitBarrier(sending(ctx), id, scope); err != nil {
		if d != nil {
			d.lost = syncLost(err)
		}
		return failed(err)
	}
	st, err := o.WaitBarrier(ctx, id)
	if d != nil {
		d.lost = err != nil && syncLost(err)
	}
	if err != nil || st.State != origin.BarrierDone {
		return failed(err)
	}
	return fsapi.Result{Code: fsapi.OK}
}
