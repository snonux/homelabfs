package transport

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// HFSNFWD1, big endian. Fixed fields precede raw name and data bytes.
// The final CRC32C covers the magic, subtype, header, ID and entire payload.
const (
	frontendMagic       = "HFSNFWD1"
	frontendCallTag     = 1
	frontendReplyTag    = 2
	frontendObservedTag = 3
	frontendRecordTag   = 4
	frontendAnswerTag   = 5
)

type frontendPrefix struct {
	Tag    uint8
	Header record.ControlHeader
	ID     fsapi.UUID
}

func (p frontendPrefix) valid() bool {
	h := p.Header
	return p.ID.Valid() && h.Authority != (record.Hash{}) && h.Closure.Valid() && h.Session.Valid() &&
		h.Sender.Node != h.Receiver.Node && h.Sender.Node.Valid() && h.Sender.Incarnation.Valid() &&
		h.Receiver.Node.Valid() && h.Receiver.Incarnation.Valid()
}

type frontendCallBody struct {
	XID, Step      uint32
	UID, GID, PID  uint32
	GroupCount     uint8
	Groups         [frontendGroups]uint32
	Operation      fsapi.Operation
	Mount          fsapi.UUID
	Object, Parent fsapi.ObjectID
	Access         fsapi.AccessMode
	Mode, Umask    uint16
	Offset, Size   int64
	Durability     fsapi.DurabilityRequest
	NameBytes      uint8
	DataBytes      uint32
}

type frontendReplyBody struct {
	Call      record.Hash
	Operation fsapi.Operation
	Code      fsapi.Errno
	Count     int64
	Attr      fsapi.Attr // zero when absent
	DataBytes uint32
}

func (c FrontendCall) valid() bool {
	return c.XID != 0 && c.Step >= 1 && c.Step <= 8 && len(c.Cred.Groups) <= frontendGroups && frontendCommand(c.Command)
}

func (r FrontendReply) valid() bool {
	return r.Call != (record.Hash{}) && frontendResult(r.Operation, r.Result)
}

// EncodeFrontend accepts exactly one message of this file or of frontend_record.go.
func EncodeFrontend(m any) ([]byte, error) {
	switch x := m.(type) {
	case FrontendCall:
		if !x.valid() {
			return nil, errFrontend
		}
		q, c := x.Command, x.Cred
		p := frontendCallBody{XID: x.XID, Step: x.Step, UID: c.UID, GID: c.GID, PID: c.PID, GroupCount: uint8(len(c.Groups)),
			Operation: q.Operation, Mount: q.Mount, Object: q.Object, Parent: q.Parent, Access: q.Flags.Access, Mode: q.Mode, Umask: q.Umask,
			Offset: q.Offset, Size: q.Size, Durability: q.Durability, NameBytes: uint8(len(q.Name)), DataBytes: uint32(len(q.Data))}
		copy(p.Groups[:], c.Groups)
		return encodeFrontend(frontendPrefix{frontendCallTag, x.Header, x.ID}, p, q.Name, q.Data)
	case FrontendReply:
		if !x.valid() {
			return nil, errFrontend
		}
		r := x.Result
		p := frontendReplyBody{Call: x.Call, Operation: x.Operation, Code: r.Code, Count: r.Count, DataBytes: uint32(len(r.Data))}
		if r.Attr != nil {
			p.Attr = *r.Attr
		}
		return encodeFrontend(frontendPrefix{frontendReplyTag, x.Header, x.ID}, p, "", r.Data)
	case FrontendObserved:
		if x.Reply != (record.Hash{}) {
			return encodeFrontend(frontendPrefix{frontendObservedTag, x.Header, x.ID}, x.Reply, "", nil)
		}
	case FrontendRecord:
		if n := len(x.Body); n > 0 && n <= frontendRecord {
			return encodeFrontend(frontendPrefix{frontendRecordTag, x.Header, x.ID}, uint32(n), "", x.Body)
		}
	case FrontendAnswer:
		if n := len(x.Body); n <= frontendRecord && x.Call != (record.Hash{}) {
			return encodeFrontend(frontendPrefix{frontendAnswerTag, x.Header, x.ID}, struct {
				Call  record.Hash
				Bytes uint32
			}{x.Call, uint32(n)}, "", x.Body)
		}
	}
	return nil, errFrontend
}

func encodeFrontend(p frontendPrefix, body any, name string, data []byte) ([]byte, error) {
	if !p.valid() {
		return nil, errFrontend
	}
	raw, err := binary.Append([]byte(frontendMagic), binary.BigEndian, p)
	if err != nil {
		return nil, err
	}
	raw, err = binary.Append(raw, binary.BigEndian, body)
	if err != nil {
		return nil, err
	}
	raw = append(raw, name...)
	raw = append(raw, data...)
	return binary.BigEndian.AppendUint32(raw, crc32.Checksum(raw, crc32.MakeTable(crc32.Castagnoli))), nil
}

// DecodeFrontend returns owned values. No count in the message can control
// an allocation before the length and the relevant limit have been checked.
func DecodeFrontend(raw []byte) (any, error) {
	_, m, err := decodeFrontend(raw)
	return m, err
}

// DecodeFrontendFrame also checks the transport binding. The session owner
// must check the negotiated descriptor, connection, authority and roles.
func DecodeFrontendFrame(f Frame) (any, error) {
	if f.Kind != Frontend || f.Class != Control || !f.Connection.Valid() {
		return nil, errFrontend
	}
	p, m, err := decodeFrontend(f.Body)
	h := p.Header
	if err != nil || h.Session != f.Session || h.Closure != f.Binding || p.ID != f.Correlation ||
		h.Sender != (record.Launch{Node: f.Source, Incarnation: f.SourceIncarnation}) ||
		h.Receiver != (record.Launch{Node: f.Destination, Incarnation: f.DestinationIncarnation}) {
		return nil, errFrontend
	}
	return m, nil
}

func decodeFrontend(raw []byte) (frontendPrefix, any, error) {
	var p frontendPrefix
	end := len(raw) - 4
	if end < len(frontendMagic) || len(raw) > frontendRead+1024 || string(raw[:len(frontendMagic)]) != frontendMagic ||
		crc32.Checksum(raw[:end], crc32.MakeTable(crc32.Castagnoli)) != binary.BigEndian.Uint32(raw[end:]) {
		return p, nil, errFrontend
	}
	b := raw[len(frontendMagic):end]
	n, err := binary.Decode(b, binary.BigEndian, &p)
	if err != nil || !p.valid() {
		return p, nil, errFrontend
	}
	b = b[n:]
	switch p.Tag {
	case frontendCallTag:
		return p.decodeCall(b)
	case frontendReplyTag:
		return p.decodeReply(b)
	case frontendObservedTag:
		if len(b) == len(record.Hash{}) && record.Hash(b) != (record.Hash{}) {
			return p, FrontendObserved{p.Header, p.ID, record.Hash(b)}, nil
		}
	case frontendRecordTag, frontendAnswerTag:
		return p.decodeRecord(b)
	}
	return p, nil, errFrontend
}

func (p frontendPrefix) decodeCall(b []byte) (frontendPrefix, any, error) {
	var w frontendCallBody
	n, err := binary.Decode(b, binary.BigEndian, &w)
	if err != nil || w.GroupCount > frontendGroups || w.DataBytes > frontendWrite || len(b)-n != int(w.NameBytes)+int(w.DataBytes) {
		return p, nil, errFrontend
	}
	for _, g := range w.Groups[w.GroupCount:] {
		if g != 0 {
			return p, nil, errFrontend
		}
	}
	c := fsapi.Cred{UID: w.UID, GID: w.GID, PID: w.PID}
	c.Groups = append(c.Groups, w.Groups[:w.GroupCount]...)
	nameEnd := n + int(w.NameBytes)
	q := fsapi.Command{Operation: w.Operation, Mount: w.Mount, Object: w.Object, Parent: w.Parent, Mode: w.Mode, Umask: w.Umask,
		Offset: w.Offset, Size: w.Size, Durability: w.Durability, Name: string(b[n:nameEnd]), Unreferenced: w.Operation == fsapi.Lookup}
	q.Flags = fsapi.OpenFlags{Access: w.Access, Create: w.Operation == fsapi.Create, Exclusive: w.Operation == fsapi.Create}
	if w.DataBytes != 0 {
		q.Data = bytes.Clone(b[nameEnd:])
	}
	x := FrontendCall{p.Header, p.ID, w.XID, w.Step, c, q}
	if !x.valid() {
		return p, nil, errFrontend
	}
	return p, x, nil
}

func (p frontendPrefix) decodeReply(b []byte) (frontendPrefix, any, error) {
	var w frontendReplyBody
	n, err := binary.Decode(b, binary.BigEndian, &w)
	if err != nil || w.DataBytes > frontendRead || len(b)-n != int(w.DataBytes) {
		return p, nil, errFrontend
	}
	r := fsapi.Result{Code: w.Code, Count: w.Count}
	if w.Attr != (fsapi.Attr{}) {
		r.Attr = &w.Attr
	}
	if w.DataBytes != 0 {
		r.Data = bytes.Clone(b[n:])
	}
	x := FrontendReply{p.Header, p.ID, w.Call, w.Operation, r}
	if !x.valid() {
		return p, nil, errFrontend
	}
	return p, x, nil
}
