package allorigin

import (
	"context"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// READ_REQUEST kinds (record.ReadRequest.Kind). ACCESS (5) has no fsapi
// operation and is not routed by Dispatch.
const (
	readLookup uint16 = iota + 1
	readGetattr
	readReaddir
	readRead
	_ // ACCESS
	readReadlink
)

// maxRead is the READ_REQUEST length bound; maxPage is A's READDIR page.
const (
	maxRead = 1 << 20
	maxPage = 1024
)

// Dispatch serves one filesystem command. Mutations are refused Unsupported
// (G-09); LOOKUP, GETATTR, READDIR (first page only), READ (by object, with no
// handle) and READLINK are routed to A's committed view; everything else is
// Unsupported. A filesystem refusal in A's reply is returned as its
// fsapi.Errno. A reply that does not answer the request, or names a cut older
// than one this adapter already saw, is an error and no result.
func (a *Adapter) Dispatch(ctx context.Context, cred fsapi.Cred, c fsapi.Command) (fsapi.Result, error) {
	switch c.Operation {
	case fsapi.Create, fsapi.Write, fsapi.Truncate, fsapi.RenameOp, fsapi.LinkOp, fsapi.Unlink, fsapi.Mkdir, fsapi.Rmdir, fsapi.SymlinkOp, fsapi.Setattr:
		return fsapi.Result{}, reject(fsapi.Unsupported, "application writes wait for G-09")
	}
	q, err := a.request(c)
	if err != nil {
		return fsapi.Result{}, err
	}
	q.Credentials = credentials(cred)
	p, err := a.route(ctx, q)
	if err != nil {
		return fsapi.Result{}, err
	}
	return result(c, p)
}

// request maps a read command to a READ_REQUEST, refusing every command
// outside the first cut before anything is sent.
func (a *Adapter) request(c fsapi.Command) (record.ReadRequest, error) {
	switch {
	case a.cfg.Launch.Node == a.cfg.Authority.Sequencer.Node:
		return record.ReadRequest{}, reject(fsapi.Unsupported, "A reads its own committed view; only non-owner reads are routed")
	case c.Mount != a.cfg.Volume:
		return record.ReadRequest{}, reject(fsapi.Invalid, "read for another mount")
	case c.Required != (fsapi.Position{}) || c.Generation.Valid() || c.Handle != 0:
		return record.ReadRequest{}, reject(fsapi.Unsupported, "routed reads take no handle, generation or required source cut")
	}
	q := record.ReadRequest{Volume: a.cfg.Volume, View: a.cfg.View, Object: c.Object}
	switch c.Operation {
	case fsapi.Lookup:
		name := c.Name
		q.Kind, q.Object, q.Name = readLookup, c.Parent, &name
	case fsapi.Getattr:
		q.Kind = readGetattr
	case fsapi.Readdir:
		if c.After != "" || c.DirectoryRevision != 0 || c.Limit < 0 {
			return q, reject(fsapi.Unsupported, "READDIR continuation is not routed")
		}
		q.Kind = readReaddir
	case fsapi.Read:
		if c.Offset < 0 || c.Size < 0 || c.Size > maxRead {
			return q, reject(fsapi.Invalid, "read range")
		}
		q.Kind, q.Offset, q.Length = readRead, uint64(c.Offset), uint32(c.Size)
	case fsapi.Readlink:
		q.Kind = readReadlink
	default:
		return q, reject(fsapi.Unsupported, "operation is not routed by the all-origin adapter")
	}
	return q, nil
}

// route sends one READ_REQUEST, at least as new as the newest cut already
// seen, checks that the reply answers it and records the reply's cut.
func (a *Adapter) route(ctx context.Context, q record.ReadRequest) (record.ReadReply, error) {
	q.Read = a.cfg.NewID()
	a.mu.Lock()
	q.AtLeast = a.seen
	a.mu.Unlock()
	h := record.ControlHeader{Authority: a.hash, Closure: a.cfg.Authority.Closure, Sender: a.cfg.Launch, Receiver: a.cfg.Authority.Sequencer, Session: a.cfg.Session}
	request := record.NormalControl{Header: h, Payload: q}
	if _, err := record.EncodeControl(request); err != nil {
		return record.ReadReply{}, reject(fsapi.Invalid, "malformed READ_REQUEST: "+err.Error())
	}
	reply, err := a.cfg.Reads.Serve(ctx, request)
	if err != nil {
		return record.ReadReply{}, fmt.Errorf("%s: read: %w", errPrefix, err)
	}
	if err := record.CheckReadReply(request, reply); err != nil {
		return record.ReadReply{}, fmt.Errorf("%s: reply does not answer the read: %w", errPrefix, err)
	}
	p := reply.Payload.(record.ReadReply)
	a.mu.Lock()
	if a.seen == nil || a.seen.Slot.Serial < p.Cut.Slot.Serial {
		c := p.Cut
		a.seen = &c
	}
	a.mu.Unlock()
	return p, nil
}

// result maps A's reply to the command's result. A nonzero code is the error.
func result(c fsapi.Command, p record.ReadReply) (fsapi.Result, error) {
	switch {
	case int(p.Code) >= len(fsapi.Errnos()):
		return fsapi.Result{}, reject(fsapi.Unavailable, fmt.Sprintf("reply code %d is no fsapi.Errno", p.Code))
	case p.Code != 0:
		return fsapi.Result{}, fmt.Errorf("%s: A refused the read: %w", errPrefix, fsapi.Errno(p.Code))
	}
	var r fsapi.Result
	switch c.Operation {
	case fsapi.Lookup:
		r.Attr = attr(*p.Object, *p.Attr)
	case fsapi.Getattr:
		r.Attr = attr(c.Object, *p.Attr)
	case fsapi.Readdir:
		if !p.EOF || (c.Limit != 0 && len(p.Entries) > c.Limit) || len(p.Entries) > maxPage {
			return fsapi.Result{}, reject(fsapi.Unsupported, "directory beyond A's first page or the caller's limit")
		}
		for _, e := range p.Entries {
			r.Entries = append(r.Entries, fsapi.DirEntry{Name: e.Name, Object: e.Object, Revision: e.EntryRevision})
		}
	case fsapi.Read:
		r.Data, r.Count = p.Data, int64(len(p.Data))
	case fsapi.Readlink:
		r.Data = p.Data
	}
	return r, nil
}

func attr(object fsapi.ObjectID, m record.Metadata) *fsapi.Attr {
	return &fsapi.Attr{Object: object, Kind: fsapi.Kind(m.Type), UID: m.UID, GID: m.GID, Mode: m.Mode, Size: int64(m.Size), Nlink: m.Nlink,
		Revision: m.Revision, Atime: m.Atime, Mtime: m.Mtime, Ctime: m.Ctime}
}

// credentials snapshots cred in the wire's sorted, duplicate-free group form.
func credentials(cred fsapi.Cred) record.Credentials {
	groups := slices.Clone(cred.Groups)
	slices.Sort(groups)
	return record.Credentials{UID: cred.UID, GID: cred.GID, Groups: slices.Compact(groups)}
}
