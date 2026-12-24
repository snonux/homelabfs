package normalnode

import (
	"fmt"
	"math"
	"reflect"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// The mapping between a client's command and the intent of its REQUEST (G-09
// for internal, class 2 documents; docs/design/Core-client-io.md). Both
// directions are here: intentOf at the origin O and commandOf at A. O compares
// A's grant with its own request byte for byte, so an intent must be exactly
// the one that A's planner derives from the command.

// record.Intent kinds of the client path.
const (
	intentCreate uint16 = 1
	intentWrite  uint16 = 8
)

// clientFlags are the only flags a CREATE of this path has: the new object is
// not opened, so an access mode, Append or Sync would promise nothing.
var clientFlags = fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}

// intentOf returns the intent of c; allocation names the object of a CREATE. A
// command with any field that the intent does not carry is refused, so that
// nothing the caller asked for is dropped in silence.
func intentOf(c fsapi.Command, allocation fsapi.ObjectID) (record.Intent, error) {
	var intent record.Intent
	switch c.Operation {
	case fsapi.Create:
		if !c.Flags.Create || !c.Flags.Exclusive || c.Flags.Validate() != nil {
			return intent, fmt.Errorf("normalnode: only an exclusive CREATE: %w", fsapi.Unsupported)
		}
		c.Flags.Access = clientFlags.Access // no handle results
		intent = record.Intent{Kind: intentCreate, Arguments: record.Create{Parent: c.Parent, Name: c.Name, Object: allocation, Exclusive: true, RequestedMode: c.Mode, Umask: c.Umask}}
	case fsapi.Write:
		if c.Offset < 0 || len(c.Data) == 0 {
			return intent, fmt.Errorf("normalnode: write range: %w", fsapi.Invalid)
		}
		intent = record.Intent{Kind: intentWrite, Arguments: record.Write{Object: c.Object, Offset: uint64(c.Offset), Data: c.Data}}
	default:
		return intent, fmt.Errorf("normalnode: operation %d is not carried: %w", c.Operation, fsapi.Unsupported)
	}
	back, _, err := commandOf(intent, c.Mount)
	if err != nil {
		return intent, err
	}
	if !reflect.DeepEqual(back, c) {
		return intent, fmt.Errorf("normalnode: operation %d with arguments that are not carried: %w", c.Operation, fsapi.Unsupported)
	}
	return intent, nil
}

// commandOf returns the command and the allocation that intent stands for on
// volume. An intent outside this path is an error.
func commandOf(intent record.Intent, volume fsapi.UUID) (fsapi.Command, fsapi.ObjectID, error) {
	c := fsapi.Command{Mount: volume}
	if len(intent.SelectedMetadata) != 0 {
		return c, fsapi.ObjectID{}, fmt.Errorf("normalnode: an origin does not select metadata: %w", fsapi.Invalid)
	}
	switch a := intent.Arguments.(type) {
	case record.Create:
		if intent.Kind == intentCreate && a.Exclusive {
			c.Operation, c.Parent, c.Name, c.Mode, c.Umask, c.Flags = fsapi.Create, a.Parent, a.Name, a.RequestedMode, a.Umask, clientFlags
			return c, a.Object, nil
		}
	case record.Write:
		if intent.Kind == intentWrite && a.Offset <= math.MaxInt64 {
			c.Operation, c.Object, c.Offset, c.Data = fsapi.Write, a.Object, int64(a.Offset), a.Data
			return c, fsapi.ObjectID{}, nil
		}
	}
	return c, fsapi.ObjectID{}, fmt.Errorf("normalnode: intent %d is not served: %w", intent.Kind, fsapi.Unsupported)
}

// planningOf is A's planning input for one REQUEST that names volume and view.
// An error closes the session: no node with the same key sends such a request.
func planningOf(q record.Request, volume, view fsapi.UUID) (Planning, error) {
	d := q.Document
	if d.Class != 2 || d.Internal == nil || d.Original != nil {
		return Planning{}, fmt.Errorf("normalnode: not an internal request document: %w", fsapi.Unsupported)
	}
	if d.Internal.NamespaceVolume != volume || d.Internal.View != view {
		return Planning{}, fmt.Errorf("normalnode: request for another volume or namespace view: %w", fsapi.Invalid)
	}
	command, allocation, err := commandOf(d.Internal.Intent, volume)
	if err != nil {
		return Planning{}, err
	}
	w := q.Credentials
	return Planning{Command: command, Allocation: allocation, Cred: fsapi.Cred{UID: w.UID, GID: w.GID, Groups: slices.Clone(w.Groups)}}, nil
}

// wireCredentials is cred in the wire's sorted form without duplicates.
func wireCredentials(cred fsapi.Cred) record.Credentials {
	groups := slices.Clone(cred.Groups)
	slices.Sort(groups)
	return record.Credentials{UID: cred.UID, GID: cred.GID, Groups: slices.Compact(groups)}
}

// errnoOf maps a wire code that is not success. One that fsapi does not know,
// or OK, never becomes a success.
func errnoOf(code uint16) fsapi.Errno {
	if code == 0 || int(code) >= len(fsapi.Errnos()) {
		return fsapi.Unavailable
	}
	return fsapi.Errno(code)
}
