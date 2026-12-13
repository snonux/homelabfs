package emergency

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Journal 2.x frame envelope (Emergency-format.md l.121-127, D1): the exact
// 144-byte v1 header with major 2 and minor 0 (2.0) or 1 (2.1).
const (
	FrameMagic      = "HFSJREC\x00"
	FrameMajor      = 2
	FrameHeaderSize = 144
	frameOverhead   = FrameHeaderSize + 4
	// FrameMaxLength is the v1 frame cap, which applies unchanged.
	FrameMaxLength = record.MaxFrame
)

// FrameHeader is the owner-selected stream identity of one frame. Sender
// incarnation is the immutable creator (l.124-125).
type FrameHeader struct {
	Minor                             uint16
	Kind                              uint16
	Volume, Generation, Configuration UUID
	Epoch, Sequence                   uint64
	Operation, Incarnation            UUID
	Observed                          Time
}

func (h FrameHeader) validate() error {
	if err := checkMinor(h.Minor); err != nil {
		return err
	}
	if !knownKind(h.Kind) {
		return errorf(ErrUnknownKind, "record kind %d", h.Kind)
	}
	for _, f := range []namedUUID{
		{"header volume", h.Volume}, {"header generation", h.Generation},
		{"header configuration", h.Configuration}, {"header operation", h.Operation},
		{"header incarnation", h.Incarnation},
	} {
		if err := requireUUID(f.name, f.id); err != nil {
			return err
		}
	}
	if h.Sequence == 0 {
		return errorf(ErrValue, "header sequence 0")
	}
	return h.Observed.Validate()
}

// position is the header's own frame position.
func (h FrameHeader) position() Position {
	return Position{Volume: h.Volume, Generation: h.Generation, Configuration: h.Configuration, Epoch: h.Epoch, Sequence: h.Sequence}
}

// Frame is one decoded 2.x journal frame. Mode and Authority are zero for
// the structural kinds 67/68. Body is *Inherited for an inherited kind and
// ECommit, EDecision, EProtect, EImport, ECheckpoint or ModeInstall for the
// kinds 128-133.
type Frame struct {
	Header    FrameHeader
	Mode      uint8
	Authority AuthorityRef
	Body      any
}

func errorf(base error, format string, args ...any) error {
	return fmt.Errorf("%w: %s", base, fmt.Sprintf(format, args...))
}

// EncodeFrame encodes f and validates the result with DecodeFrame, so every
// encoded frame is one the strict decoder accepts.
func EncodeFrame(f Frame) ([]byte, error) {
	if err := f.Header.validate(); err != nil {
		return nil, err
	}
	payload, err := encodePayload(f)
	if err != nil {
		return nil, err
	}
	if len(payload) > FrameMaxLength-frameOverhead {
		return nil, errorf(ErrLength, "payload %d bytes", len(payload))
	}
	w := &writer{b: make([]byte, 0, frameOverhead+len(payload))}
	w.raw([]byte(FrameMagic))
	w.u16(FrameMajor)
	w.u16(f.Header.Minor)
	w.u16(FrameHeaderSize)
	w.u16(f.Header.Kind)
	w.u32(0)
	w.u32(uint32(frameOverhead + len(payload)))
	w.u32(uint32(len(payload)))
	w.u32(0)
	h := f.Header
	w.uuid(h.Volume)
	w.uuid(h.Generation)
	w.uuid(h.Configuration)
	w.u64(h.Epoch)
	w.u64(h.Sequence)
	w.uuid(h.Operation)
	w.uuid(h.Incarnation)
	w.time(h.Observed)
	w.u32(0)
	w.raw(payload)
	w.u32(crc32c(w.b))
	if _, err := DecodeFrame(w.b); err != nil {
		return nil, err
	}
	return w.b, nil
}

func encodePayload(f Frame) ([]byte, error) {
	w := &writer{}
	if !structural(f.Header.Kind) {
		if err := kindAllowed(f.Header.Kind, f.Mode, f.Header.Minor); err != nil {
			return nil, err
		}
		a, err := f.Authority.Encode(f.Header.Minor)
		if err != nil {
			return nil, err
		}
		w.u8(f.Mode)
		w.raw(a)
	}
	body, err := encodeBody(f.Header.Kind, f.Header.Minor, f.Body)
	if err != nil {
		return nil, err
	}
	w.raw(body)
	return w.b, nil
}

func encodeBody(kind, minor uint16, body any) ([]byte, error) {
	switch b := body.(type) {
	case *Inherited:
		return b.encode(kind, minor)
	case ECommit, EDecision, EProtect, EImport, ECheckpoint, ModeInstall:
		return encodeEmergencyBody(kind, minor, b)
	}
	return nil, errorf(ErrValue, "frame body type %T", body)
}

// DecodeFrame strictly decodes one complete 2.x frame. It never reads a v1
// frame (major 1): that is record.Decode's job, and no v2 default reaches it.
// A short input is ErrTruncated (a torn tail is decided by segment context).
func DecodeFrame(b []byte) (Frame, error) {
	return decodeFrame(b, false, nil)
}

func decodeFrame(b []byte, embedded bool, want *uint16) (Frame, error) {
	h, err := decodeHeader(b)
	if err != nil {
		return Frame{}, err
	}
	if want != nil && h.Minor != *want {
		return Frame{}, errorf(ErrVersion, "embedded frame 2.%d in a 2.%d body", h.Minor, *want)
	}
	f := Frame{Header: h}
	r := &reader{b: b[FrameHeaderSize : len(b)-4]}
	if !structural(h.Kind) {
		f.Mode = r.u8()
		f.Authority = r.authorityRef(h.Minor)
		if r.err != nil {
			return Frame{}, r.err
		}
		if err := kindAllowed(h.Kind, f.Mode, h.Minor); err != nil {
			return Frame{}, err
		}
		if err := checkPrefix(h, f.Mode, f.Authority); err != nil {
			return Frame{}, err
		}
	}
	ctx := &frameContext{header: h, mode: f.Mode, authority: f.Authority, embedded: embedded}
	if f.Body, err = decodeBody(r, ctx); err != nil {
		return Frame{}, err
	}
	if err := r.finish(); err != nil {
		return Frame{}, err
	}
	return f, nil
}

func decodeHeader(b []byte) (FrameHeader, error) {
	if len(b) < FrameHeaderSize {
		return FrameHeader{}, errorf(ErrTruncated, "incomplete fixed header")
	}
	if string(b[:8]) != FrameMagic {
		return FrameHeader{}, ErrMagic
	}
	major, minor := binary.BigEndian.Uint16(b[8:]), binary.BigEndian.Uint16(b[10:])
	if major != FrameMajor || binary.BigEndian.Uint16(b[12:]) != FrameHeaderSize {
		return FrameHeader{}, errorf(ErrVersion, "frame %d.%d", major, minor)
	}
	if err := checkMinor(minor); err != nil {
		return FrameHeader{}, err
	}
	if binary.BigEndian.Uint32(b[16:]) != 0 || binary.BigEndian.Uint32(b[28:]) != 0 || binary.BigEndian.Uint32(b[140:]) != 0 {
		return FrameHeader{}, ErrReserved
	}
	total, size := uint64(binary.BigEndian.Uint32(b[20:])), uint64(binary.BigEndian.Uint32(b[24:]))
	if total < frameOverhead || total > FrameMaxLength || total != frameOverhead+size {
		return FrameHeader{}, errorf(ErrLength, "frame lengths %d/%d", total, size)
	}
	r := &reader{b: b[32:140]}
	h := FrameHeader{Minor: minor, Kind: binary.BigEndian.Uint16(b[14:])}
	h.Volume, h.Generation, h.Configuration = r.uuid(), r.uuid(), r.uuid()
	h.Epoch, h.Sequence = r.u64(), r.u64()
	h.Operation, h.Incarnation = r.uuid(), r.uuid()
	h.Observed = r.time()
	if err := r.finish(); err != nil {
		return FrameHeader{}, err
	}
	if err := h.validate(); err != nil {
		return FrameHeader{}, err
	}
	if total > uint64(len(b)) {
		return FrameHeader{}, errorf(ErrTruncated, "incomplete bounded frame")
	}
	if total != uint64(len(b)) {
		return FrameHeader{}, errorf(ErrTrailing, "%d bytes after the frame", uint64(len(b))-total)
	}
	if crc32c(b[:len(b)-4]) != binary.BigEndian.Uint32(b[len(b)-4:]) {
		return FrameHeader{}, ErrCRC
	}
	return h, nil
}

// checkPrefix applies the mode+AuthorityRef prefix rules (l.131-134): mode 1
// needs a normal authority, mode 2 an EmergencyAuthority, and the authority
// covers the header volume. A tag-1 authority must name the header history;
// a tag-2 authority's history and designated launch are checked by the graph
// against the resolved object.
func checkPrefix(h FrameHeader, mode uint8, a AuthorityRef) error {
	if err := a.Validate(h.Minor); err != nil {
		return err
	}
	switch {
	case mode == ModeNormal && a.Tag != AuthorityNormalV1,
		mode == ModeEmergency && a.Tag != AuthorityEmergency:
		return errorf(ErrModeConfusion, "payload mode %d with authority tag %d", mode, a.Tag)
	}
	if a.Volume() != h.Volume {
		return errorf(ErrValue, "authority volume differs from header volume")
	}
	if a.Tag == AuthorityNormalV1 {
		n := a.NormalV1
		if n.Generation != h.Generation || n.Configuration != h.Configuration || n.Epoch != h.Epoch {
			return errorf(ErrValue, "normal authority does not name the header history")
		}
	}
	return nil
}

func decodeBody(r *reader, ctx *frameContext) (any, error) {
	kind := ctx.header.Kind
	if kind >= RecordECommit {
		return decodeEmergencyBody(r, ctx)
	}
	return decodeInherited(r, ctx)
}

// FrameRecordRef returns the tagged reference to the exact complete bytes of
// a decoded frame: encoding 2 with the frame's payload mode as protection.
// Reporter kinds 48-50 name their reporter stream (Journal-format l.540-551).
// SEAL needs its verified OPEN context and is refused, as in v1.
func FrameRecordRef(f Frame, b []byte) (RecordRef, error) {
	if f.Header.Kind == RecordSegmentSeal {
		return RecordRef{}, errorf(ErrValue, "SEAL requires explicit stream context")
	}
	frame := FrameRefV1{StreamKind: StreamOwner, Position: f.Header.position(), SHA256: sha256.Sum256(b)}
	protection := f.Mode
	if inh, ok := f.Body.(*Inherited); ok {
		switch v := inh.Body.Value.(type) {
		case record.Promise:
			frame.StreamKind, frame.Reporter, frame.ReporterIncarnation = StreamReporter, UUID(v.Reporter), UUID(v.ReporterIncarnation)
		case record.Accept:
			frame.StreamKind, frame.Reporter, frame.ReporterIncarnation = StreamReporter, UUID(v.Reporter), UUID(v.ReporterIncarnation)
		case record.TailReport:
			frame.StreamKind, frame.Reporter, frame.ReporterIncarnation = StreamReporter, UUID(v.Reporter), UUID(v.ReporterIncarnation)
		case record.SegmentOpen:
			// A structural frame has no mode of its own. In 2.1 every stream
			// is mode E (D5); a 2.0 OPEN needs the stream's mode as context.
			if f.Header.Minor == Minor20 {
				return RecordRef{}, errorf(ErrValue, "2.0 OPEN requires explicit stream mode context")
			}
			protection = ModeEmergency
			frame.StreamKind = v.StreamKind
			if v.Reporter != nil {
				frame.Reporter, frame.ReporterIncarnation = UUID(*v.Reporter), UUID(*v.ReporterIncarnation)
			}
		}
	}
	ref := RecordRef{Encoding: EncodingV2, Protection: protection, Frame: frame}
	return ref, ref.Validate(f.Header.Minor)
}

// SegmentDirectory is the canonical 2.x segment directory: the v1 layout
// with `/v2/` between `segments/` and the volume UUID (l.127-129), so a v2
// writer can never append to an old stream. A zero reporter selects the
// owner stream.
func SegmentDirectory(p Position, reporter, incarnation UUID) (string, error) {
	if err := p.validate(true); err != nil {
		return "", err
	}
	base := fmt.Sprintf("segments/v2/%s/%s/%s/e%020d/", record.UUID(p.Volume), record.UUID(p.Generation), record.UUID(p.Configuration), p.Epoch)
	switch {
	case reporter.IsZero() && incarnation.IsZero():
		return base + "owner", nil
	case reporter.IsZero() || incarnation.IsZero():
		return "", errorf(ErrZeroUUID, "reporter stream needs reporter and incarnation")
	}
	return fmt.Sprintf("%sevidence/%s/%s", base, record.UUID(reporter), record.UUID(incarnation)), nil
}

// SegmentName is the file name of a segment inside its directory: the
// 20-digit first sequence and either "open" or the 20-digit last sequence.
func SegmentName(first, last uint64, open bool) string {
	if open {
		return fmt.Sprintf("%020d-open.hfj", first)
	}
	return fmt.Sprintf("%020d-%020d.hfj", first, last)
}
