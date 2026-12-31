package transport

// M1 frontend forwarding, before origin admission. These messages are
// neither REQUESTs nor receipts. C alone submits an operation, including
// for A's frontend. A lost observation never means that a reader finished.

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"reflect"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

const (
	// Frontend is the normal-only tag on the control connection.
	Frontend Kind = 23
	// FrontendFeatures adds frontend forwarding to the base runtime, and an
	// empty PING (keepalive.go), nothing else.
	FrontendFeatures = 3 | 64
	// OrderFrontendFeatures is that beside the transaction kinds and the one order.
	OrderFrontendFeatures = 15 | 64

	frontendGroups = 16
	frontendWrite  = 16 << 10
	frontendRead   = 64 << 10
)

var errFrontend = errors.New("invalid frontend message or binding")

// FrontendCall is one fsapi step of a single ingress RPC. The session
// owner enforces a fresh ID per step, consecutive steps on the same XID
// and one installation. Neither ID nor XID is an origin request number.
type FrontendCall struct {
	Header    record.ControlHeader
	ID        fsapi.UUID
	XID, Step uint32
	Cred      fsapi.Cred
	Command   fsapi.Command
}

// FrontendReply binds C's result to the complete call, including credentials.
type FrontendReply struct {
	Header    record.ControlHeader
	ID        fsapi.UUID
	Call      record.Hash
	Operation fsapi.Operation
	Result    fsapi.Result
}

// FrontendObserved identifies a positive completion of A's final reply.
// Only the session owner can establish that this is the last outstanding
// step and that the caller has actually completed its observation.
type FrontendObserved struct {
	Header record.ControlHeader
	ID     fsapi.UUID
	Reply  record.Hash
}

func reverseFrontend(h record.ControlHeader) record.ControlHeader {
	h.Sender, h.Receiver = h.Receiver, h.Sender
	return h
}

// NewFrontendReply takes an owned snapshot for the return path.
func NewFrontendReply(c FrontendCall, r fsapi.Result) (FrontendReply, error) {
	raw, err := EncodeFrontend(c)
	if err != nil || !frontendResult(c.Command.Operation, r) || !answersFrontend(c.Command, r) {
		return FrontendReply{}, errFrontend
	}
	r.Data = bytes.Clone(r.Data)
	if r.Attr != nil {
		attr := *r.Attr
		r.Attr = &attr
	}
	return FrontendReply{reverseFrontend(c.Header), c.ID, sha256.Sum256(raw), c.Command.Operation, r}, nil
}

// CheckFrontendReply matches a decoded reply against the original call.
func CheckFrontendReply(c FrontendCall, r FrontendReply) error {
	raw, err := EncodeFrontend(c)
	if err != nil || r.Header != reverseFrontend(c.Header) || r.ID != c.ID || r.Call != sha256.Sum256(raw) ||
		r.Operation != c.Command.Operation || !frontendResult(r.Operation, r.Result) || !answersFrontend(c.Command, r.Result) {
		return errFrontend
	}
	return nil
}

// NewFrontendObserved binds the confirmation to all bytes of the final reply.
func NewFrontendObserved(r FrontendReply) (FrontendObserved, error) {
	raw, err := EncodeFrontend(r)
	if err != nil {
		return FrontendObserved{}, err
	}
	return FrontendObserved{reverseFrontend(r.Header), r.ID, sha256.Sum256(raw)}, nil
}

// CheckFrontendObserved checks one confirmation against the outstanding reply.
func CheckFrontendObserved(r FrontendReply, o FrontendObserved) error {
	want, err := NewFrontendObserved(r)
	if err != nil || want != o {
		return errFrontend
	}
	return nil
}

func frontendCommand(q fsapi.Command) bool {
	want := fsapi.Command{Operation: q.Operation, Mount: q.Mount}
	object := q.Object
	switch q.Operation {
	case fsapi.Getattr:
		want.Object = object
	case fsapi.Create, fsapi.Lookup:
		if q.Name == "" || q.Name == "." || q.Name == ".." || len(q.Name) > 255 || strings.ContainsAny(q.Name, "/\x00") {
			return false
		}
		object = q.Parent
		want.Parent, want.Name = object, q.Name
		if q.Operation == fsapi.Lookup {
			want.Unreferenced = true
		} else {
			if q.Flags.Validate() != nil || q.Mode > 07777 || q.Umask > 0777 {
				return false
			}
			want.Mode, want.Umask = q.Mode, q.Umask
			want.Flags = fsapi.OpenFlags{Access: q.Flags.Access, Create: true, Exclusive: true}
		}
	case fsapi.Read:
		if q.Size > frontendRead || fsapi.ValidateRange(q.Offset, q.Size) != nil {
			return false
		}
		want.Object, want.Offset, want.Size = object, q.Offset, q.Size
	case fsapi.Write:
		if len(q.Data) == 0 || len(q.Data) > frontendWrite || fsapi.ValidateRange(q.Offset, int64(len(q.Data))) != nil {
			return false
		}
		want.Object, want.Offset, want.Data = object, q.Offset, q.Data
	case fsapi.Sync:
		if !q.Durability.Valid() {
			return false
		}
		want.Object, want.Durability = object, q.Durability
	default:
		return false
	}
	return object.Valid() && object.Home == q.Mount && reflect.DeepEqual(want, q)
}

func frontendResult(op fsapi.Operation, r fsapi.Result) bool {
	switch op {
	case fsapi.Getattr, fsapi.Lookup, fsapi.Create, fsapi.Read, fsapi.Write, fsapi.Sync:
	default:
		return false
	}
	want := fsapi.Result{Code: r.Code}
	if !r.Code.Valid() || r.Code != fsapi.OK {
		return r.Code.Valid() && reflect.DeepEqual(want, r)
	}
	switch op {
	case fsapi.Getattr, fsapi.Lookup, fsapi.Create, fsapi.Write:
		if r.Attr == nil || r.Attr.Validate() != nil || (op == fsapi.Create || op == fsapi.Write) && r.Attr.Kind != fsapi.Regular {
			return false
		}
		want.Attr = r.Attr
		if op == fsapi.Write {
			if r.Count <= 0 || r.Count > frontendWrite {
				return false
			}
			want.Count = r.Count
		}
	case fsapi.Read:
		if len(r.Data) > frontendRead {
			return false
		}
		want.Data, want.Count = r.Data, int64(len(r.Data))
	}
	return reflect.DeepEqual(want, r)
}

// Called only after both shapes are validated.
func answersFrontend(q fsapi.Command, r fsapi.Result) bool {
	if r.Code != fsapi.OK {
		return true
	}
	switch q.Operation {
	case fsapi.Read:
		return r.Count <= q.Size
	case fsapi.Write:
		return r.Attr.Object == q.Object && r.Count == int64(len(q.Data)) && r.Attr.Size >= q.Offset+r.Count
	case fsapi.Lookup, fsapi.Create:
		return r.Attr.Object.Home == q.Mount && r.Attr.Object != q.Parent
	case fsapi.Getattr:
		return r.Attr.Object == q.Object
	}
	return q.Operation == fsapi.Sync
}
