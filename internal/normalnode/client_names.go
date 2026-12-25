package normalnode

import (
	"git.buetow.org/homelabfs/internal/fsapi"
)

// UNLINK, RMDIR and RENAME. Their intent names the objects that have the names, so
// that the effect is on what the origin saw and on nothing else: O looks the names up
// at A, and A denies the request if it finds another object by then (sameIntent).

// nameTries bounds how often one call looks and asks again. Each denial for a
// difference means that somebody else's mutation was done in between.
const nameTries = 8

// namedObjects is what the names of a call have at one look: object has Name, and
// replaced has the NewName of a RENAME, nil if that is free.
type namedObjects struct {
	object   fsapi.ObjectID
	replaced *fsapi.ObjectID
}

func (n namedObjects) same(m namedObjects) bool {
	if n.replaced == nil || m.replaced == nil {
		return n.object == m.object && n.replaced == m.replaced
	}
	return n.object == m.object && *n.replaced == *m.replaced
}

// mutateNames looks before each try. After Unavailable, which says that nothing was
// done, it looks again: only if a name has another object by now can a new request
// succeed where the last one did not, so only then it asks again, as a new operation.
// Else the denial had another reason, and the caller hears it. The new look is not older
// than the plan that was denied: A publishes a slot to readers before it plans the next.
// A call in doubt (IO) is never repeated.
func (c *Client) mutateNames(call clientCall) fsapi.Result {
	var last namedObjects
	for try := range nameTries {
		seen, code := c.look(call)
		if code != fsapi.OK {
			return fsapi.Result{Code: code}
		}
		if try > 0 && seen.same(last) {
			break
		}
		if result := c.send(call, &seen); result.Code != fsapi.Unavailable {
			return result
		}
		last = seen
	}
	return fsapi.Result{Code: fsapi.Unavailable}
}

// look asks A for the objects under the names of call, with the caller's credentials.
// A refusal of Name ends the call: it is the answer of one committed cut, and nothing
// was sent. NewName is a second read, of a later cut. So what A says there is not the
// answer: A judges both names at one cut when it plans, and gives the errno.
func (c *Client) look(call clientCall) (seen namedObjects, code fsapi.Errno) {
	command := call.command
	if seen.object, code = c.lookup(call, command.Parent, command.Name); code != fsapi.OK || command.Operation != fsapi.RenameOp {
		return seen, code
	}
	switch replaced, code := c.lookup(call, command.Destination, command.NewName); code {
	case fsapi.OK:
		seen.replaced = &replaced
	case fsapi.Unavailable:
		return seen, code
	}
	return seen, fsapi.OK
}

// lookup ends with Unavailable if A does not answer, or when the node stops.
func (c *Client) lookup(call clientCall, parent fsapi.ObjectID, name string) (fsapi.ObjectID, fsapi.Errno) {
	call.command = fsapi.Command{Operation: fsapi.Lookup, Mount: call.command.Mount, Parent: parent, Name: name, Unreferenced: true}
	r := c.readUntil(c.halted, call)
	switch {
	case r.Code == fsapi.IO, r.Code == fsapi.OK && r.Attr == nil: // of a mutation IO says "in doubt"
		return fsapi.ObjectID{}, fsapi.Unavailable
	case r.Code != fsapi.OK:
		return fsapi.ObjectID{}, r.Code
	case r.Attr.Object.Home != call.command.Mount:
		return fsapi.ObjectID{}, fsapi.Unsupported
	}
	return r.Attr.Object, fsapi.OK
}
