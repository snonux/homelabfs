package simtest

import (
	"bytes"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// Intent is one client operation on a name directly under the root, in the
// oracle's vocabulary: write, append, truncate, chmod, create, rename or
// unlink. It is the original input, never resolved redo.
type Intent struct {
	Kind    string
	Name    string
	NewName string
	Data    []byte
	Offset  int64
	Size    int64
	Mode    uint16
}

// Submit invokes one client call at origin n: the external history records
// the invocation, and REQUEST carries the claim to A.
func (w *World) Submit(n Node, attempt string, in Intent) *Call {
	w.T.Helper()
	return w.submit(n, attempt, w.uuid("op/"+attempt), in)
}

func (w *World) submit(n Node, attempt string, id record.UUID, in Intent) *Call {
	call := w.History.invoke(attempt, id, n, in)
	c := w.claimFor(n, attempt, id, in)
	w.O[n].claims[id] = c
	w.Bus.enqueue(&Message{From: n, To: NodeA, Label: "request", Unchecked: true, Frame: transport.Frame{Class: transport.Live}, deliver: func() error { return w.A.submit(c) }})
	return call
}

// claimFor resolves the planning command on A's committed view (the
// frontend's path resolution; A re-resolves names and permissions when it
// plans) and builds the internal request document without an intent.
func (w *World) claimFor(n Node, attempt string, id record.UUID, in Intent) *claim {
	c := &claim{id: id, origin: n, intent: in, cred: Owner.Clone()}
	root := w.Root()
	switch in.Kind {
	case "write", "append":
		flags := fsapi.OpenFlags{Access: fsapi.WriteOnly, Append: in.Kind == "append"}
		c.command = fsapi.Command{Operation: fsapi.Write, Handle: w.A.open(w.A.lookup(in.Name), flags), Offset: in.Offset, Data: bytes.Clone(in.Data)}
	case "truncate":
		c.command = fsapi.Command{Operation: fsapi.Truncate, Object: w.A.lookup(in.Name), Size: in.Size}
	case "chmod":
		mode := in.Mode
		c.command = fsapi.Command{Operation: fsapi.Setattr, Object: w.A.lookup(in.Name), Attributes: fsapi.Attributes{Mode: &mode}}
	case "create":
		c.allocation = w.Allocation(attempt)
		c.command = fsapi.Command{Operation: fsapi.Create, Parent: root, Name: in.Name, Mode: in.Mode, Flags: fsapi.OpenFlags{Access: fsapi.WriteOnly, Create: true, Exclusive: true}}
	case "rename":
		c.command = fsapi.Command{Operation: fsapi.RenameOp, Parent: root, Name: in.Name, Destination: root, NewName: in.NewName, DestinationMount: w.volume}
	case "unlink":
		c.command = fsapi.Command{Operation: fsapi.Unlink, Parent: root, Name: in.Name}
	default:
		w.fatal("simtest: unsupported intent %q", in.Kind)
	}
	c.command.Mount = w.volume
	if c.command.Handle != 0 {
		c.command.Generation = w.A.Store.Generation()
	}
	c.wire = record.Request{Operation: id, Origin: w.Stream(n), Credentials: record.Credentials{UID: Owner.UID, GID: Owner.GID, Groups: Owner.Groups},
		Document: record.RequestDocument{Class: 2, Internal: &record.InternalRequest{Version: 1, NamespaceVolume: w.volume, View: w.uuid("policy"),
			ID: record.RequestID{Session: fsapi.SessionID{Principal: fsapi.Principal{Realm: w.uuid("realm"), Subject: "u"}, Anchor: w.volume, Nonce: w.uuid("nonce/" + attempt)}, Number: 1}}}}
	return c
}

// matches is the G-09 glue check: the granted intent must carry the
// client's own kind and visible arguments. Only an append's offset is A's
// choice; resolved objects come from A's committed cut.
func (c *claim) matches(g record.NormalGrant) error {
	in, args := c.intent, g.Mutation.Intent.Arguments
	ok := false
	switch a := args.(type) {
	case record.Write:
		ok = (in.Kind == "write" && int64(a.Offset) == in.Offset || in.Kind == "append") && bytes.Equal(a.Data, in.Data)
	case record.Truncate:
		ok = in.Kind == "truncate" && int64(a.Size) == in.Size
	case record.Setattr:
		ok = in.Kind == "chmod" && a.Mode != nil && *a.Mode == in.Mode && a.Mask == 1
	case record.Create:
		ok = in.Kind == "create" && a.Name == in.Name && a.Object == c.allocation && a.RequestedMode == in.Mode
	case record.Rename:
		ok = in.Kind == "rename" && a.SourceName == in.Name && a.DestinationName == in.NewName
	case record.Unlink:
		ok = in.Kind == "unlink" && a.Name == in.Name
	}
	if !ok {
		return fmt.Errorf("simtest: granted intent %T does not carry the client's %s", args, in.Kind)
	}
	return nil
}

// request is O's immutable claim bound to the granted intent: exactly the
// grant's request part with A's selected metadata removed.
func (c *claim) request(g record.NormalGrant) record.Request {
	r := c.wire
	internal := *r.Document.Internal
	internal.Intent = g.Document.Internal.Intent
	internal.Intent.SelectedMetadata = nil
	r.Document = record.RequestDocument{Class: 2, Internal: &internal}
	return r
}

// target is the object a committed reply names: the allocation of a create,
// otherwise the object A resolved for the source name.
func target(g record.NormalGrant) (fsapi.ObjectID, int64) {
	switch a := g.Mutation.Intent.Arguments.(type) {
	case record.Write:
		return a.Object, int64(a.Offset)
	case record.Truncate:
		return a.Object, 0
	case record.Setattr:
		return a.Object, 0
	case record.Create:
		return a.Object, 0
	case record.Rename:
		return a.Source, 0
	case record.Unlink:
		return a.Removed, 0
	}
	return fsapi.ObjectID{}, 0
}
