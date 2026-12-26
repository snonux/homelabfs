package normalnode

import (
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"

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
	intentCreate   uint16 = 1
	intentMkdir    uint16 = 2
	intentSymlink  uint16 = 3
	intentLink     uint16 = 4
	intentUnlink   uint16 = 5
	intentRmdir    uint16 = 6
	intentRename   uint16 = 7
	intentWrite    uint16 = 8
	intentTruncate uint16 = 9
	intentSetattr  uint16 = 10
)

// record.Rename policies.
const (
	renameReplace   uint8 = 1
	renameNoReplace uint8 = 2
)

// Bits of record.Setattr's Mask.
const (
	maskMode uint16 = 1 << iota
	maskUID
	maskGID
	maskAtime
	maskMtime
)

// explicitTime is the record.TimeSelection of a time that the caller gave.
const explicitTime = 1

// maxName is the longest name, as in the wire's names and the planner's.
const maxName = 255

// clientFlags are the only flags a CREATE of this path has: the new object is
// not opened, so an access mode, Append or Sync would promise nothing.
var clientFlags = fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}

// creates reports whether op makes a new object, whose ID the origin allocates.
func creates(op fsapi.Operation) bool {
	return op == fsapi.Create || op == fsapi.Mkdir || op == fsapi.SymlinkOp
}

// finds reports whether the intent of op also names what A finds under its names.
// The origin looks that up first (client_names.go).
func finds(op fsapi.Operation) bool {
	return op == fsapi.Unlink || op == fsapi.Rmdir || op == fsapi.RenameOp
}

// intentOf returns the intent of c. object is the one that c creates, or for UNLINK,
// RMDIR and RENAME the one that has c.Name; replaced is the one that has c.NewName, or
// nil. A command with any field that the intent does not carry is refused, so that
// nothing the caller asked for is dropped in silence.
func intentOf(c fsapi.Command, object fsapi.ObjectID, replaced *fsapi.ObjectID) (record.Intent, error) {
	var intent record.Intent
	for _, id := range []fsapi.ObjectID{c.Object, c.Parent, c.Destination} {
		if id.Valid() && id.Home != c.Mount {
			return intent, fmt.Errorf("normalnode: an object of another volume: %w", fsapi.Unsupported)
		}
	}
	if len(c.Name) > maxName || len(c.NewName) > maxName {
		return intent, fsapi.NameTooLong // no wire form, for the name or for this errno
	}
	if finds(c.Operation) && (!component(c.Name) || c.Operation == fsapi.RenameOp && !component(c.NewName)) {
		return intent, fmt.Errorf("normalnode: not the name of an entry: %w", fsapi.Invalid) // a LOOKUP takes "."
	}
	switch c.Operation {
	case fsapi.Create:
		if !c.Flags.Create || !c.Flags.Exclusive || c.Flags.Validate() != nil {
			return intent, fmt.Errorf("normalnode: only an exclusive CREATE: %w", fsapi.Unsupported)
		}
		c.Flags.Access = clientFlags.Access // no handle results
		intent = record.Intent{Kind: intentCreate, Arguments: record.Create{Parent: c.Parent, Name: c.Name, Object: object, Exclusive: true, RequestedMode: c.Mode, Umask: c.Umask}}
	case fsapi.Mkdir:
		intent = record.Intent{Kind: intentMkdir, Arguments: record.Mkdir{Parent: c.Parent, Name: c.Name, Object: object, RequestedMode: c.Mode, Umask: c.Umask}}
	case fsapi.SymlinkOp:
		intent = record.Intent{Kind: intentSymlink, Arguments: record.Symlink{Parent: c.Parent, Name: c.Name, Object: object, Text: c.Data}}
	case fsapi.LinkOp:
		if c.DestinationMount != c.Mount {
			return intent, fmt.Errorf("normalnode: LINK to another volume: %w", fsapi.CrossDevice)
		}
		intent = record.Intent{Kind: intentLink, Arguments: record.Link{Source: c.Object, TargetParent: c.Destination, TargetName: c.NewName}}
	case fsapi.Unlink:
		intent = record.Intent{Kind: intentUnlink, Arguments: record.Unlink{Parent: c.Parent, Name: c.Name, Removed: object}}
	case fsapi.Rmdir:
		intent = record.Intent{Kind: intentRmdir, Arguments: record.Rmdir{Parent: c.Parent, Name: c.Name, Removed: object}}
	case fsapi.RenameOp:
		if c.DestinationMount != c.Mount {
			return intent, fmt.Errorf("normalnode: RENAME to another volume: %w", fsapi.CrossDevice)
		}
		policy := renameReplace
		if c.NoReplace {
			policy = renameNoReplace
		}
		intent = record.Intent{Kind: intentRename, Arguments: record.Rename{SourceParent: c.Parent, SourceName: c.Name, Source: object, DestinationParent: c.Destination, DestinationName: c.NewName,
			Policy: policy, Replaced: replaced, Noop: replaced != nil && *replaced == object}}
	case fsapi.Write:
		if c.Offset < 0 || len(c.Data) == 0 {
			return intent, fmt.Errorf("normalnode: write range: %w", fsapi.Invalid)
		}
		intent = record.Intent{Kind: intentWrite, Arguments: record.Write{Object: c.Object, Offset: uint64(c.Offset), Data: c.Data}}
	case fsapi.Truncate:
		if c.Size < 0 {
			return intent, fmt.Errorf("normalnode: size: %w", fsapi.Invalid)
		}
		intent = record.Intent{Kind: intentTruncate, Arguments: record.Truncate{Object: c.Object, Size: uint64(c.Size)}}
	case fsapi.Setattr:
		a, err := setattrOf(c.Object, c.Attributes)
		if err != nil {
			return intent, err
		}
		intent = record.Intent{Kind: intentSetattr, Arguments: a}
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

// component reports whether name can be that of an entry.
func component(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\x00")
}

// setattrOf returns the arguments of a SETATTR. A time of "now" is refused: the
// intent holds the time itself, and it is A's clock that would give it.
func setattrOf(object fsapi.ObjectID, a fsapi.Attributes) (record.Setattr, error) {
	s := record.Setattr{Object: object, Mode: a.Mode, UID: a.UID, GID: a.GID}
	if a.AtimeNow && a.Atime != nil || a.MtimeNow && a.Mtime != nil {
		return s, fmt.Errorf("normalnode: SETATTR with a time and now: %w", fsapi.Invalid)
	}
	if a.AtimeNow || a.MtimeNow {
		return s, fmt.Errorf("normalnode: SETATTR with now: %w", fsapi.Unsupported)
	}
	for _, field := range []struct {
		set bool
		bit uint16
	}{{a.Mode != nil, maskMode}, {a.UID != nil, maskUID}, {a.GID != nil, maskGID}, {a.Atime != nil, maskAtime}, {a.Mtime != nil, maskMtime}} {
		if field.set {
			s.Mask |= field.bit
		}
	}
	if s.Mask == 0 {
		return s, fmt.Errorf("normalnode: SETATTR of nothing: %w", fsapi.Invalid)
	}
	if a.Atime != nil {
		s.Atime = &record.TimeSelection{Source: explicitTime, Value: *a.Atime}
	}
	if a.Mtime != nil {
		s.Mtime = &record.TimeSelection{Source: explicitTime, Value: *a.Mtime}
	}
	return s, nil
}

// attributesOf is setattrOf's way back. The wire has checked the mask.
func attributesOf(s record.Setattr) (a fsapi.Attributes, ok bool) {
	a = fsapi.Attributes{Mode: s.Mode, UID: s.UID, GID: s.GID}
	for _, t := range []struct {
		from *record.TimeSelection
		to   **fsapi.Timestamp
	}{{s.Atime, &a.Atime}, {s.Mtime, &a.Mtime}} {
		if t.from == nil {
			continue
		}
		if t.from.Source != explicitTime {
			return a, false
		}
		value := t.from.Value
		*t.to = &value
	}
	return a, true
}

// commandOf returns the command and the allocation that intent stands for on
// volume. An intent outside this path is an error. The objects that an UNLINK, RMDIR or
// RENAME names are not in the command: A looks for itself, and compares (sameIntent).
func commandOf(intent record.Intent, volume fsapi.UUID) (fsapi.Command, fsapi.ObjectID, error) {
	c := fsapi.Command{Mount: volume}
	if len(intent.SelectedMetadata) != 0 {
		return c, fsapi.ObjectID{}, fmt.Errorf("normalnode: an origin does not select metadata: %w", fsapi.Invalid)
	}
	kind, allocation, ok := uint16(0), fsapi.ObjectID{}, true
	switch a := intent.Arguments.(type) {
	case record.Create:
		kind, allocation, ok = intentCreate, a.Object, a.Exclusive
		c.Operation, c.Parent, c.Name, c.Mode, c.Umask, c.Flags = fsapi.Create, a.Parent, a.Name, a.RequestedMode, a.Umask, clientFlags
	case record.Mkdir:
		kind, allocation = intentMkdir, a.Object
		c.Operation, c.Parent, c.Name, c.Mode, c.Umask = fsapi.Mkdir, a.Parent, a.Name, a.RequestedMode, a.Umask
	case record.Symlink:
		kind, allocation = intentSymlink, a.Object
		c.Operation, c.Parent, c.Name, c.Data = fsapi.SymlinkOp, a.Parent, a.Name, a.Text
	case record.Link:
		kind = intentLink
		c.Operation, c.Object, c.Destination, c.DestinationMount, c.NewName = fsapi.LinkOp, a.Source, a.TargetParent, volume, a.TargetName
	case record.Unlink:
		kind = intentUnlink
		c.Operation, c.Parent, c.Name = fsapi.Unlink, a.Parent, a.Name
	case record.Rmdir:
		kind = intentRmdir
		c.Operation, c.Parent, c.Name = fsapi.Rmdir, a.Parent, a.Name
	case record.Rename:
		kind, ok = intentRename, a.Policy == renameReplace || a.Policy == renameNoReplace
		c.Operation, c.Parent, c.Name, c.NoReplace = fsapi.RenameOp, a.SourceParent, a.SourceName, a.Policy == renameNoReplace
		c.Destination, c.DestinationMount, c.NewName = a.DestinationParent, volume, a.DestinationName
	case record.Write:
		kind, ok = intentWrite, a.Offset <= math.MaxInt64
		c.Operation, c.Object, c.Offset, c.Data = fsapi.Write, a.Object, int64(a.Offset), a.Data
	case record.Truncate:
		kind, ok = intentTruncate, a.Size <= math.MaxInt64
		c.Operation, c.Object, c.Size = fsapi.Truncate, a.Object, int64(a.Size)
	case record.Setattr:
		kind = intentSetattr
		c.Operation, c.Object = fsapi.Setattr, a.Object
		c.Attributes, ok = attributesOf(a)
	}
	if kind == 0 || kind != intent.Kind || !ok {
		return fsapi.Command{Mount: volume}, fsapi.ObjectID{}, fmt.Errorf("normalnode: intent %d is not served: %w", intent.Kind, fsapi.Unsupported)
	}
	return c, allocation, nil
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
	// Exact compares against the original request. A plan must own its
	// bytes and attributes even if its caller edits them in place.
	return Planning{Command: command.Clone(), Allocation: allocation, Cred: fsapi.Cred{UID: w.UID, GID: w.GID, Groups: slices.Clone(w.Groups)}}, nil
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
