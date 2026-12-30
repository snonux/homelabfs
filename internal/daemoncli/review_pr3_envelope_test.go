package daemoncli

import (
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/secevent"
	"git.buetow.org/homelabfs/internal/transport"
)

// Attack of the independent review of pr3: the false claims are in the envelope alone. The body of a control
// message names its sender, receiver and session again, so that the codec refuses a forged one before the
// session's own check of the envelope; that of an origin record does not, and only this check is left.
func TestReviewPR3TheEnvelopeAloneIsChecked(t *testing.T) {
	s, auth, f := secured(t)
	a, b, c, v := s.launch(0), s.launch(1), s.launch(2), auth.Volumes[0]
	body, err := record.EncodeNormal(record.NormalRecord{
		Stream:   record.OriginStream{Cluster: auth.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: b.Node, Journal: uuidN(86)},
		Sequence: 1, Operation: uuidN(82), Creator: b, Payload: record.OriginOpen{Segment: uuidN(83), MaximumBytes: 1 << 20}})
	if err != nil {
		t.Fatal(err)
	}
	before, withC := s.journalBytes(0), s.session(0, 2)
	for name, forge := range map[string]func(*transport.Frame){
		"it is node C":         func(f *transport.Frame) { f.Source, f.SourceIncarnation = c.Node, c.Incarnation },
		"another node":         func(f *transport.Frame) { f.Source = c.Node },
		"another lifetime":     func(f *transport.Frame) { f.SourceIncarnation = uuidN(84) },
		"another session":      func(f *transport.Frame) { f.Session = uuidN(84) },
		"another connection":   func(f *transport.Frame) { f.Connection = uuidN(84) },
		"for node C":           func(f *transport.Frame) { f.Destination = c.Node },
		"for another lifetime": func(f *transport.Frame) { f.DestinationIncarnation = uuidN(84) },
		"another class":        func(f *transport.Frame) { f.Class = transport.Bulk },
	} {
		old, told := s.session(0, 1), s.refusals(0, 1, secevent.TransportStreamDenied)
		conn, frame := f.on(t, s.session(1, 0), transport.Live)
		frame.Kind, frame.Body = transport.Data, body
		forge(&frame)
		wire, err := transport.EncodeNormalFrame(frame, 1<<20, transport.NormalCapability{Journal: 3, Protocol: 3, Control: 3, Recovery: 3, Features: 15})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		conn.mu.Lock()
		_, err = conn.Conn.Write(wire)
		conn.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		s.await(name+": A ends the session and tells it", func() bool {
			return s.session(0, 1) != old && s.refusals(0, 1, secevent.TransportStreamDenied) == told+1
		})
		s.await(name+": B is READY again", func() bool {
			return s.session(0, 1) != fsapi.UUID{} && s.session(0, 1) == s.session(1, 0) && s.allReady()
		})
	}
	if s.session(0, 2) != withC || s.journalBytes(0) != before || s.launch(0) != a {
		t.Fatal("C lost its session, or a refused frame is in A's journals")
	}
}
