package transport

import (
	"bytes"
	"encoding/binary"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// NormalCapability names the indivisible normal all-origin representation.
// Features 1 is representation only; features 3 adds tag 22 CONTROL and the
// runtime greeting; features 7 adds the transaction kinds of CONTROL (r15) and
// features 15 the two of the one order. Features 18 is a takeover session (ad5,
// T6; docs/spec/Takeover/12-participant-messages.md): CONTROL with kinds 49 to 51
// and nothing else, no records; only an Endpoint with Config.Takeover has it.
// Only an Endpoint with Config.Normal set (off by default) negotiates 3, 7, 15
// or 67 or 79 (frontend calls), or the isolated restart descriptor 34. Emergency 2.0 is separate.
// support for normal 3.0 does not imply emergency or mixed-version service.
type NormalCapability struct {
	Journal, Protocol, Control, Recovery uint16
	Features                             uint64
}

// controls reports the control feature, transactions that of the transaction
// kinds, order that of the one order; a valid capability with a later one has
// those before it. A takeover capability is none of them but controls.
func (c NormalCapability) controls() bool     { return c.Features&2 != 0 }
func (c NormalCapability) transactions() bool { return c.Features&4 != 0 }
func (c NormalCapability) order() bool        { return c.Features&8 != 0 }
func (c NormalCapability) takeover() bool     { return c.Features&16 != 0 }
func (c NormalCapability) frontend() bool     { return c.Features&64 != 0 }

// takeoverFeatures is the one value of a takeover session: control and bit 4.
const takeoverFeatures = 2 | 16

// RestartFeatures identifies a separate control-only endpoint. Its STATUS
// pair binds a predecessor and a closure hash to a recovery session.
// No normal carrier or takeover message belongs to this descriptor.
const RestartFeatures = 2 | 32

// minTakeoverMessage is the smallest message limit that a side of a takeover session may
// offer: the largest stored answer then fits.
const minTakeoverMessage = 1 << 20

// EncodeNormalCapability returns the exact 24-byte descriptor of a supported c.
func EncodeNormalCapability(c NormalCapability) ([]byte, error) {
	if err := validateNormalCapability(c); err != nil {
		return nil, err
	}
	b := make([]byte, 24)
	copy(b, "HFSNCAP\x00")
	for i, v := range []uint16{c.Journal, c.Protocol, c.Control, c.Recovery} {
		binary.BigEndian.PutUint16(b[8+i*2:], v)
	}
	binary.BigEndian.PutUint64(b[16:], c.Features)
	return b, nil
}

// DecodeNormalCapability rejects every unknown/missing component or feature.
func DecodeNormalCapability(b []byte) (NormalCapability, error) {
	if len(b) != 24 || !bytes.Equal(b[:8], []byte("HFSNCAP\x00")) {
		return NormalCapability{}, fmt.Errorf("normal capability descriptor")
	}
	c := NormalCapability{binary.BigEndian.Uint16(b[8:]), binary.BigEndian.Uint16(b[10:]), binary.BigEndian.Uint16(b[12:]), binary.BigEndian.Uint16(b[14:]), binary.BigEndian.Uint64(b[16:])}
	return c, validateNormalCapability(c)
}

// NormalControl is tag 22 CONTROL. It exists only in the protocol 3.0 normal
// envelope with the runtime capability; the closed 1.0 set rejects it.
const NormalControl Kind = 22

// normalGreetingSize is the 48-byte 1.0 greeting layout with journal 3.0,
// followed by the exact 24-byte negotiated HFSNCAP descriptor.
const normalGreetingSize = helloSize + 24

// NormalGreeting is the HELLO/HELLO_OK body of a runtime normal 3.0 session.
// An Endpoint with Config.Normal set sends and requires it on the control
// class; every other Endpoint sends and accepts only the 1.0 body.
type NormalGreeting struct {
	Revision   uint64
	Limits     Limits
	Cluster    fsapi.UUID
	Capability NormalCapability
}

// EncodeNormalGreeting returns the exact 72-byte runtime greeting body.
func EncodeNormalGreeting(g NormalGreeting) ([]byte, error) {
	descriptor, err := EncodeNormalCapability(g.Capability)
	if err != nil {
		return nil, err
	}
	b := append(encodeGreeting(greeting{g.Revision, g.Limits, g.Cluster}), descriptor...)
	binary.BigEndian.PutUint16(b, record.NormalMajor)
	if _, err := DecodeNormalGreeting(b); err != nil {
		return nil, err
	}
	return b, nil
}

// DecodeNormalGreeting accepts only journal 3.0 with runtime features (3, 7, 15 or 67) or those
// of a takeover session (18), whose sides take messages of at least 1 MiB.
func DecodeNormalGreeting(b []byte) (NormalGreeting, error) {
	if len(b) != normalGreetingSize || binary.BigEndian.Uint16(b) != record.NormalMajor || binary.BigEndian.Uint16(b[2:]) != 0 {
		return NormalGreeting{}, fmt.Errorf("normal greeting version or length")
	}
	legacy := bytes.Clone(b[:helloSize])
	binary.BigEndian.PutUint16(legacy, 1) // reuse the 1.0 field checks only
	g, err := decodeGreeting(legacy)
	if err != nil {
		return NormalGreeting{}, err
	}
	c, err := DecodeNormalCapability(b[helloSize:])
	if err != nil || !c.controls() || g.limits.Message < HeaderSize+normalGreetingSize {
		return NormalGreeting{}, fmt.Errorf("normal greeting capability or limits")
	}
	if c.takeover() && g.limits.Message < minTakeoverMessage {
		return NormalGreeting{}, fmt.Errorf("takeover greeting: message limit below 1 MiB")
	}
	return NormalGreeting{g.revision, g.limits, g.cluster, c}, nil
}

// EncodeNormalFrame represents a 3.0 transport envelope. Source is always the
// authenticated forwarder; creator identities inside Body are preserved exactly.
// Capability validation is mandatory but is not peer authentication/readiness.
func EncodeNormalFrame(f Frame, limit uint32, c NormalCapability) ([]byte, error) {
	if err := checkNormalFrame(f, limit, c); err != nil {
		return nil, err
	}
	b, err := Encode(standIn(f), limit)
	if err != nil {
		return nil, err
	}
	binary.BigEndian.PutUint16(b[8:], 3)
	binary.BigEndian.PutUint16(b[12:], uint16(f.Kind))
	return b, nil
}

// checkNormalFrame validates f as a 3.0 envelope without encoding it.
func checkNormalFrame(f Frame, limit uint32, c NormalCapability) error {
	if err := validateNormalCapability(c); err != nil {
		return err
	}
	if err := validateNormalMessage(f, c); err != nil {
		return err
	}
	return validateFrame(standIn(f), limit)
}

// standIn maps normal-only tags to DATA for the shared layout checks.
func standIn(f Frame) Frame {
	if f.Kind == NormalControl || f.Kind == Frontend {
		f.Kind = Data
	}
	return f
}

// DecodeNormalFrame owns envelope and creator bytes. Decode stays strictly
// 1.0 and rejects this envelope; only a normal session's Conn reads it.
func DecodeNormalFrame(b []byte, limit uint32, c NormalCapability) (Frame, error) {
	if err := validateNormalCapability(c); err != nil {
		return Frame{}, err
	}
	if len(b) < HeaderSize || len(b) > MaxMessage || uint64(len(b)) > uint64(limit) || limit > MaxMessage || binary.BigEndian.Uint16(b[8:]) != 3 || binary.BigEndian.Uint16(b[10:]) != 0 {
		return Frame{}, fmt.Errorf("normal transport version/size")
	}
	owned := bytes.Clone(b)
	binary.BigEndian.PutUint16(owned[8:], 1)
	kind := Kind(binary.BigEndian.Uint16(owned[12:]))
	if kind == NormalControl || kind == Frontend {
		binary.BigEndian.PutUint16(owned[12:], uint16(Data))
	}
	f, err := Decode(owned, limit)
	if err != nil {
		return Frame{}, err
	}
	f.Kind = kind
	if err := validateNormalMessage(f, c); err != nil {
		return Frame{}, err
	}
	return f, nil
}

// validateNormalCapability accepts the representation-only descriptor
// (features 1) and the runtime descriptors (features 3, records and control;
// features 7, the transaction kinds too; features 15, the one order too) and that
// of a takeover (18), ordered restart (34) or M1 frontend (67, or 79 with the one order) session.
func validateNormalCapability(c NormalCapability) error {
	if c.Journal == 3 && c.Protocol == 3 && c.Control == 3 && c.Recovery == 3 {
		switch c.Features {
		case 1, 3, 7, 15, takeoverFeatures, RestartFeatures, FrontendFeatures, OrderFrontendFeatures:
			return nil
		}
	}
	return fmt.Errorf("unsupported normal component version/features")
}

func validateNormalMessage(f Frame, c NormalCapability) error {
	if c.Features == RestartFeatures && f.Kind != Hello && f.Kind != HelloOK {
		if f.Class != Control || f.Kind != Status && f.Kind != StatusReply || !restartBody(f) || f.Correlation != f.Session {
			return fmt.Errorf("invalid restart control")
		}
		return nil
	}
	switch f.Kind {
	case Hello, HelloOK:
		g, err := DecodeNormalGreeting(f.Body)
		if err != nil || f.Class != Control || g.Capability != c {
			return fmt.Errorf("normal greeting/capability")
		}
		return nil
	case NormalControl:
		if !c.controls() {
			return fmt.Errorf("normal control without the control feature")
		}
		return validateControlBody(f, c)
	case Frontend:
		if !c.frontend() {
			return fmt.Errorf("frontend without negotiated feature")
		}
		_, err := DecodeFrontendFrame(f)
		return err
	case Ping:
		if !c.keepalives() || !keepaliveFrame(f) {
			return fmt.Errorf("ping without the frontend feature, or with content")
		}
		return nil
	case Data, Accepted, Progress, StatusReply:
		if c.takeover() {
			return fmt.Errorf("normal record on a takeover session")
		}
		if f.Kind == Data && f.Class != Live && f.Class != Bulk || f.Kind != Data && f.Class != Control {
			return fmt.Errorf("normal message class")
		}
		return validateNormalBody(f)
	}
	return fmt.Errorf("normal typed-frame envelope kind")
}

// validateControlBody fixes the class by control kind and binds the control
// header to the frame's transport source, destination and session. A
// transaction kind needs the session's own feature. The step kinds pass on a
// takeover session and only there, and nothing else passes on it.
func validateControlBody(f Frame, n NormalCapability) error {
	c, err := record.DecodeControl(f.Body)
	if err != nil {
		return err
	}
	if m, ok := c.Payload.(record.SessionManifest); ok {
		capability, err := DecodeNormalCapability(m.Capability[:])
		if err != nil || (capability.frontend() || n.frontend()) && capability != n {
			return fmt.Errorf("frontend feature differs from session manifest")
		}
	}
	if record.TransactionControl(c.Payload) && !n.transactions() {
		return fmt.Errorf("transaction control without the transaction feature")
	}
	if record.OrderControl(c.Payload) && !n.order() {
		return fmt.Errorf("order control without the order feature")
	}
	step := record.StepControl(c.Payload)
	if step && !n.takeover() {
		return fmt.Errorf("step control without the takeover feature")
	}
	if !step && n.takeover() {
		return fmt.Errorf("normal control on a takeover session")
	}
	class := Live
	switch c.Payload.(type) {
	case record.SessionManifest, record.SessionReady, record.Durable, record.Published, record.FormationVote, record.EarlierDataChecked,
		record.StepAsk, record.StepAnswer, record.StepRefusal, record.TakeoverQuestion, record.TakeoverFacts, record.ReportAsk, record.ReportPart,
		record.FenceAsk, record.FenceSaid:
		class = Control
	case record.StageRequest, record.StageChunk:
		class = Bulk
	}
	if f.Class != class {
		return fmt.Errorf("normal control class")
	}
	h := c.Header
	if h.Sender != (record.Launch{Node: f.Source, Incarnation: f.SourceIncarnation}) || h.Receiver != (record.Launch{Node: f.Destination, Incarnation: f.DestinationIncarnation}) || h.Session != f.Session {
		return fmt.Errorf("normal control header differs from transport identity")
	}
	return nil
}

func validateNormalBody(f Frame) error {
	r, err := record.DecodeNormal(f.Body)
	if err != nil {
		return err
	}
	valid := f.Kind == Data
	switch r.Payload.(type) {
	case record.MemoryAcceptance:
		valid = valid || f.Kind == Accepted
	case record.NormalFrontier:
		valid = valid || f.Kind == Progress || f.Kind == StatusReply
	case record.NormalRecovery:
		valid = valid || f.Kind == StatusReply
	case record.SourceRelease, record.OriginOpen: // only for who fills a copy from its memory (normalnode/own_frames.go)
		valid = valid || f.Kind == Progress
	}
	if !valid {
		return fmt.Errorf("normal message/body kind mismatch")
	}
	return nil
}

// The first status is just the installed hash. Two more round trips on
// that connection bind the seal and activation to the same authority. An origin
// that may have left a write open sends RestartOpen for RestartSeal: beside the
// proposal it has the reports of its earlier returns and the last frames of its journal. The answer is the seal and, if the
// origin never had the open write, A's grant for it. If a write is open the origin then
// sends RestartEnd for RestartActivate, with what it wrote behind its report: nothing, its
// DECLINE, or its fragment and its DECLINE. The answer has a certificate, and
// RestartFinish brings the result.
const (
	RestartSeal     byte = 1
	RestartActivate byte = 2
	RestartOpen     byte = 3
	RestartEnd      byte = 4
	RestartFinish   byte = 5
	// RestartFloor is only in the first answer: behind it stands where the origin's report
	// must start (record.ReportFloor).
	RestartFloor byte = 6
)

// maxRestartOpen bounds RestartOpen: a report, a proof, one write's frames and the earlier
// reports, or a seal and a grant. The restart endpoint takes no longer message. Reports and
// seals name each change of the run once, and there are at most 255 (a seal of 180 KiB).
const maxRestartOpen = 1<<20 - 1<<10

// MaxReturns bounds how often an origin may come back: RestartOpen has a report of each.
const MaxReturns = 64

func restartBody(f Frame) bool {
	n := len(f.Body)
	if n <= 32 {
		return n == 32
	}
	switch f.Body[32] {
	case RestartFloor:
		return f.Kind == StatusReply && n == 33+record.ReportFloorSize
	case RestartSeal:
		if n > 64<<10 || n <= 37 {
			return false
		}
		if f.Kind == StatusReply {
			return true
		}
		size := binary.BigEndian.Uint32(f.Body[33:])
		return size > 0 && int64(size) < int64(n-37)
	case RestartActivate:
		return n == 65
	case RestartOpen:
		if n > maxRestartOpen {
			return false
		}
		parts, ok := SplitRestart(f.Body[33:])
		if f.Kind == StatusReply {
			return ok && len(parts) <= 2
		}
		return ok && len(parts) >= 2 && len(parts) <= 6+MaxReturns-1
	case RestartEnd:
		if f.Kind == StatusReply || n < 65 || n > 64<<10 {
			return n > 65 && n <= 64<<10
		}
		parts, ok := SplitRestart(f.Body[65:])
		return n == 65 || ok && len(parts) <= 2
	case RestartFinish:
		if f.Kind == StatusReply {
			return n == 65
		}
		return n > 65 && n <= 64<<10
	}
	return false
}

// JoinRestart makes a payload of parts: the proof, the report, then frames in a RestartOpen.
func JoinRestart(parts ...[]byte) []byte {
	var out []byte
	for _, p := range parts {
		out = binary.BigEndian.AppendUint32(out, uint32(len(p)))
		out = append(out, p...)
	}
	return out
}

// SplitRestart is its inverse. The parts share b.
func SplitRestart(b []byte) (parts [][]byte, ok bool) {
	for len(b) > 0 {
		if len(b) < 4 {
			return nil, false
		}
		n := int64(binary.BigEndian.Uint32(b))
		if n == 0 || n > int64(len(b)-4) {
			return nil, false
		}
		parts, b = append(parts, b[4:4+n:4+n]), b[4+n:]
	}
	return parts, len(parts) > 0
}
