package takeover

// How a controller moves a report and its frames (task ad5, T8b; docs/spec/Takeover/13-building-the-messages.md, "The
// messages of S1 and S2"): one ask at a time, each answer checked against its ask, and the whole against its digest.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/transport"
)

// ReportCall is one ask of kind 54 under the old authority and its closure.
type ReportCall struct {
	Authority record.Hash
	Closure   record.UUID
	Ask       record.ReportAsk
}

// ReportSessions asks the nodes for their reports. It keeps a session for the next part, and opens a new one when that
// is over.
type ReportSessions struct {
	Self  record.UUID // this node, which Own answers for without a session
	Own   func(context.Context, ReportCall) (record.ReportPart, error)
	Dial  func(context.Context, record.UUID) (participant.Ends, participant.Carrier, error)
	Clock transport.Clock

	mu   sync.Mutex // held for one ask
	open map[record.UUID]reportSession
}

type reportSession struct {
	ends    participant.Ends
	carrier participant.Carrier
}

// Ask sends one ask and gives its answer, checked against it. An error says nothing of the node: the same ask may be
// sent again.
func (s *ReportSessions) Ask(ctx context.Context, q ReportCall) (record.ReportPart, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel := s.Clock.WithTimeout(ctx, lookTime)
	defer cancel()
	node := q.Ask.To.Node
	if node == s.Self {
		return s.Own(ctx, q)
	}
	kept, ok := s.open[node]
	part, err := s.over(ctx, kept, ok, q)
	if err != nil && ok && ctx.Err() == nil { // the session that was kept can have ended since
		part, err = s.over(ctx, reportSession{}, false, q)
	}
	return part, err
}

func (s *ReportSessions) over(ctx context.Context, on reportSession, open bool, q ReportCall) (part record.ReportPart, err error) {
	node := q.Ask.To.Node
	if !open {
		if on.ends, on.carrier, err = s.Dial(ctx, node); err != nil {
			return part, err
		}
	}
	defer func() {
		if err != nil {
			_ = on.carrier.Close() // a late answer must not come to the next ask
			delete(s.open, node)
			return
		}
		if s.open == nil {
			s.open = map[record.UUID]reportSession{}
		}
		s.open[node] = on
	}()
	if on.ends.Peer.Node != node {
		return part, fmt.Errorf("the session is with node %s", on.ends.Peer.Node)
	}
	if err = on.carrier.Send(ctx, q.Authority, q.Closure, q.Ask); err != nil {
		return part, err
	}
	m, err := on.carrier.Receive(ctx)
	if err != nil {
		return part, ended(ctx, on.carrier, err)
	}
	h := record.ControlHeader{Authority: q.Authority, Closure: q.Closure, Session: on.ends.Session, Sender: on.ends.Self, Receiver: on.ends.Peer}
	return record.CheckReport(record.NormalControl{Header: h, Payload: q.Ask}, m)
}

// Close ends the sessions that are kept.
func (s *ReportSessions) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, on := range s.open {
		_ = on.carrier.Close()
	}
	s.open = nil
}

// reportSays is an answer without anything of the whole.
type reportSays struct {
	node record.UUID
	part record.ReportPart
}

func (e *reportSays) Error() string {
	if e.part.State == record.ReportBusy && e.part.Detail != "" { // not always work: it can be that etcd is away
		return fmt.Sprintf("node %s is busy: %s", e.node, reasonText(e.part.Detail))
	}
	what := map[uint8]string{record.ReportBusy: "is at work", record.ReportRefused: "does not take this launch for the controller of the attempt", record.ReportNotSaid: "cannot say it now",
		record.ReportTooLarge: "says that it does not fit", record.ReportPerson: "needs a person"}[e.part.State]
	return fmt.Sprintf("node %s %s: %s", e.node, what, reasonText(e.part.Detail))
}

const (
	busyPause = 200 * time.Millisecond
	mostBusy  = 5 * time.Second
	busyFor   = 40 // answers in a row, about three minutes; then the step is a wait, and begins again
)

// Courier moves whole things in parts for one attempt. Call has its authority, closure, ID and promise.
type Courier struct {
	Ask   func(context.Context, ReportCall) (record.ReportPart, error)
	NewID func() (record.UUID, error)
	Wait  func(context.Context, time.Duration) error
	Now   func() time.Time // for the age of Looks, or nil
	// Busy hears it once if a node is busy with one ask for some seconds, as the wait that the step would come to, and with nil each time
	// that a node gives another answer. It may be nil.
	Busy  func(node record.UUID, err error)
	Looks Looks // of the step that runs; nil keeps none, and each question has a new name
	Call  ReportCall
	names func(error) error // an error of the ask that runs, by the name of its wait. Nil is asks, of the launch that is asked
}

// waitsAs has the waits of an ask at a launch begin with what.
func (c Courier) waitsAs(what string, at record.Launch) Courier {
	c.names = func(err error) error {
		err = asks(at.Node, at, err)
		if why := WaitReason(err); why != "" && why != noAnswerOf+at.Node.String() {
			return &passing{what + at.Node.String(), err}
		}
		return err
	}
	return c
}

// Report is the whole report of the launch from, sealed now if it is not yet. It is checked to be one, and nothing more.
func (c Courier) Report(ctx context.Context, a record.NormalAuthority, p record.TransitionPromise, from record.Launch) (s survey.Set, err error) {
	raw, err := c.pull(ctx, from, record.ReportAsk{What: record.ReportSeal}, record.MaxReportWhole)
	if err != nil {
		return s, asks(from.Node, from, err)
	}
	frames, err := framesOf(raw)
	if err == nil {
		s, err = survey.ReadSet(a, p, frames)
	}
	if err != nil {
		return s, person("report-invalid:"+from.Node.String(), err)
	}
	return s, nil
}

// Keep has the node of to keep s, and gives the frames in which it does.
func (c Courier) Keep(ctx context.Context, s survey.Set, to record.Launch) ([]record.NormalRef, error) {
	c.names = func(err error) error { return asks(to.Node, s.Reporter(), err) }
	left, err := c.push(ctx, to, record.ReportAsk{What: record.ReportKeep}, framed(s.Frames))
	if err != nil {
		return nil, c.names(err)
	}
	refs, err := keptRefs(left, to.Node, len(s.Frames))
	if err != nil {
		return nil, person("report-invalid:"+to.Node.String(), err)
	}
	return refs, nil
}

// keptRefs are the frames in which node keeps n frames of another one: each in a journal of its own, and no two in one.
func keptRefs(raw []byte, node record.UUID, n int) (refs []record.NormalRef, err error) {
	if len(raw) != n*record.NormalRefSize {
		return nil, fmt.Errorf("takeover: %d bytes for %d frames that are kept", len(raw), n)
	}
	for ; len(raw) > 0; raw = raw[record.NormalRefSize:] {
		ref, err := record.DecodeNormalRef(raw[:record.NormalRefSize])
		if err != nil {
			return nil, err
		}
		if ref.Kind != record.NormalForwardedReportKind || ref.Stream.Origin != node || slices.Contains(refs, ref) {
			return nil, errors.New("takeover: a frame that keeps no report, or is named twice")
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

// once asks until the node is not busy with it.
func (c Courier) once(ctx context.Context, to record.Launch, q record.ReportAsk) (part record.ReportPart, err error) {
	q.Attempt, q.Promise, q.To = c.Call.Ask.Attempt, c.Call.Ask.Promise, to
	call, pause := c.Call, busyPause
	for range busyFor {
		if q.Ask, err = c.NewID(); err != nil {
			return part, err
		}
		call.Ask = q
		if part, err = c.Ask(ctx, call); err != nil {
			return part, err
		}
		if part.By != to {
			return part, &handedOn{to.Node}
		}
		if part.State != record.ReportBusy {
			if c.Busy != nil {
				c.Busy(to.Node, nil)
			}
			break
		}
		if err = c.Wait(ctx, pause); err != nil {
			return part, err
		}
		if 2*pause >= mostBusy && pause < mostBusy && c.Busy != nil {
			c.Busy(to.Node, c.busyWith(to, part))
		}
		pause = min(2*pause, mostBusy)
	}
	if part.State != record.ReportTold && part.State != record.ReportMore {
		return part, &reportSays{to.Node, part}
	}
	return part, nil
}

func (c Courier) busyWith(at record.Launch, part record.ReportPart) error {
	says := &reportSays{at.Node, part}
	if c.names != nil {
		return c.names(says)
	}
	return asks(at.Node, at, says)
}

// handedOn: another launch of the node answers than the one of the pair.
type handedOn struct{ node record.UUID }

func (e *handedOn) Error() string { return "another launch of node " + e.node.String() + " answers" }

// pull gets the whole that q asks for, of no more than most bytes.
func (c Courier) pull(ctx context.Context, from record.Launch, q record.ReportAsk, most uint64) ([]byte, error) {
	var out []byte
	for {
		q.Offset = uint64(len(out))
		part, err := c.once(ctx, from, q)
		if err != nil {
			return nil, err
		}
		if part.Total > most {
			return nil, fmt.Errorf("node %s has %d bytes, and %d are taken", from.Node, part.Total, most)
		}
		q.Digest, q.Total = part.Digest, part.Total
		if out = append(out, part.Bytes...); uint64(len(out)) == part.Total {
			break
		}
	}
	if sha256.Sum256(out) != q.Digest {
		return nil, fmt.Errorf("the parts of node %s are not the whole that it named", from.Node)
	}
	return out, nil
}

// push brings raw to a node, and gives what that left. The node says which part is next, so it can be started again
// meanwhile, and a part can come twice.
func (c Courier) push(ctx context.Context, to record.Launch, q record.ReportAsk, raw []byte) ([]byte, error) {
	q.Digest, q.Total = sha256.Sum256(raw), uint64(len(raw))
	for tries := 0; ; {
		q.Bytes = raw[q.Offset:min(q.Offset+record.MaxReportPart, q.Total)]
		part, err := c.once(ctx, to, q)
		if err != nil {
			return nil, err
		}
		if part.State == record.ReportTold {
			if sha256.Sum256(part.Bytes) != part.Digest {
				return nil, fmt.Errorf("what node %s left is not what it named", to.Node)
			}
			return part.Bytes, nil
		}
		if part.Offset <= q.Offset { // it lost what it had, or it never moves
			if tries++; tries > 3 {
				return nil, fmt.Errorf("node %s wants the same part again and again", to.Node)
			}
		}
		q.Offset = part.Offset
	}
}

// framesOf takes apart what goes with a length before each frame.
func framesOf(raw []byte) (frames [][]byte, err error) {
	for r := bytes.NewBuffer(raw); r.Len() > 0; {
		head := r.Next(4)
		if len(head) < 4 {
			return nil, errors.New("the bytes end within a length")
		}
		n := int(binary.BigEndian.Uint32(head))
		if n == 0 || n > r.Len() {
			return nil, errors.New("the bytes end within a frame")
		}
		frames = append(frames, r.Next(n))
	}
	return frames, nil
}

func framed(frames [][]byte) (raw []byte) {
	for _, f := range frames {
		raw = append(binary.BigEndian.AppendUint32(raw, uint32(len(f))), f...)
	}
	return raw
}
