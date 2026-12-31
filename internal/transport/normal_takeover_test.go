package transport

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"net"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

var takeoverCapability = NormalCapability{3, 3, 3, 3, 18}

// stepPayloads is one body of each kind of a takeover session, for controlFrame's header.
func stepPayloads() []any {
	to := record.Launch{Node: uid(14), Incarnation: uid(99)}
	return []any{
		record.StepAsk{Ask: uid(40), Attempt: uid(41), Step: 19, To: to, Trigger: 1, Closes: []record.StepClose{{Predecessor: record.Hash{1}}}},
		record.StepAnswer{Ask: uid(40), Answer: append([]byte("HFSNTPA\x00"), make([]byte, 32)...)},
		record.StepRefusal{Ask: uid(40), Attempt: uid(41), Step: 19, Verdict: record.StepBusy},
		record.TakeoverQuestion{Ask: uid(40)},
		record.ReportAsk{Ask: uid(40), Attempt: uid(41), Promise: record.Hash{2}, To: to, What: record.ReportSeal},
		record.ReportPart{Ask: uid(40), State: record.ReportBusy, By: to},
		record.FenceAsk{Ask: uid(40), What: record.FenceJoins},
		record.FenceSaid{Ask: uid(40), State: record.FenceRefused, By: to},
	}
}

// The step kinds pass with features 18 and only with it, on the control class.
func TestStepKindsNeedTheTakeoverSession(t *testing.T) {
	for _, p := range stepPayloads() {
		f, _ := controlFrame(t, NormalControl, Control, p)
		wire, err := EncodeNormalFrame(f, MaxMessage, takeoverCapability)
		if err != nil {
			t.Fatalf("%T: %v", p, err)
		}
		if got, err := DecodeNormalFrame(wire, MaxMessage, takeoverCapability); err != nil || !bytes.Equal(got.Body, f.Body) {
			t.Fatalf("%T: %v", p, err)
		}
		for _, c := range []NormalCapability{runtimeCapability, transactionCapability, orderCapability} {
			if _, err := EncodeNormalFrame(f, MaxMessage, c); err == nil || !strings.Contains(err.Error(), "without the takeover feature") {
				t.Errorf("%T out with features %d: %v", p, c.Features, err)
			}
			if _, err := DecodeNormalFrame(wire, MaxMessage, c); err == nil || !strings.Contains(err.Error(), "without the takeover feature") {
				t.Errorf("%T in with features %d: %v", p, c.Features, err)
			}
		}
		for _, class := range []Class{Live, Bulk} {
			f.Class = class
			if _, err := EncodeNormalFrame(f, MaxMessage, takeoverCapability); err == nil {
				t.Errorf("%T on class %d", p, class)
			}
		}
	}
}

// Nothing that an older session carries passes on a takeover session.
func TestTakeoverSessionCarriesNothingElse(t *testing.T) {
	frames, features := framesBefore(t)
	for i, b := range frames {
		if _, err := DecodeNormalFrame(b, MaxMessage, features[i]); err != nil {
			t.Fatal(err)
		}
		if _, err := DecodeNormalFrame(b, MaxMessage, takeoverCapability); err == nil {
			t.Errorf("frame %d of features %d passed", i, features[i].Features)
		}
	}
	for _, kind := range []Kind{Data, Accepted, Progress, StatusReply} {
		for _, class := range []Class{Control, Live, Bulk} {
			f, _ := controlFrame(t, kind, class, record.Cancel{Operation: uid(30)})
			if err := checkNormalFrame(f, MaxMessage, takeoverCapability); err == nil || !strings.Contains(err.Error(), "record on a takeover session") {
				t.Errorf("kind %d on class %d: %v", kind, class, err)
			}
		}
	}
}

// Every other set of features with bit 4 stays unknown.
func TestTakeoverFeaturesAreExact(t *testing.T) {
	for features := range uint64(256) {
		known := features == 1 || features == 3 || features == 7 || features == 15 || features == 18 || features == 34 || features == 67 || features == 79
		if _, err := EncodeNormalCapability(NormalCapability{3, 3, 3, 3, features}); (err == nil) != known {
			t.Errorf("features %d: %v", features, err)
		}
	}
	for bit := range 64 {
		if _, err := EncodeNormalCapability(NormalCapability{3, 3, 3, 3, 18 ^ 1<<bit}); err == nil {
			t.Errorf("features 18 with bit %d changed", bit)
		}
	}
}

// The greeting by hand, and the one limit that it asks for.
func TestTakeoverGreetingBytes(t *testing.T) {
	g := NormalGreeting{Revision: 7, Limits: Limits{Message: 1 << 20, Queue: 64, Bytes: 4 << 20, Operations: 64}, Cluster: uid(1), Capability: takeoverCapability}
	b, err := EncodeNormalGreeting(g)
	if err != nil {
		t.Fatal(err)
	}
	older := g
	older.Capability = orderCapability
	want, err := EncodeNormalGreeting(older)
	if err != nil {
		t.Fatal(err)
	}
	want[len(want)-1] = 18
	if !bytes.Equal(b, want) || hex.EncodeToString(b[len(b)-24:]) != "4846534e4341500000030003000300030000000000000012" {
		t.Fatalf("%x\n%x", b, want)
	}
	if got, err := DecodeNormalGreeting(b); err != nil || got != g {
		t.Fatalf("%+v, %v", got, err)
	}
	g.Limits.Message--
	if _, err := EncodeNormalGreeting(g); err == nil || !strings.Contains(err.Error(), "below 1 MiB") {
		t.Fatalf("a message limit below 1 MiB: %v", err)
	}
	older.Limits.Message--
	if _, err := EncodeNormalGreeting(older); err != nil {
		t.Fatalf("the limit of older sessions: %v", err)
	}
}

// The largest stored answer and the largest body fit the message of 1 MiB with all envelopes.
func TestLargestStepFrameFitsAMessage(t *testing.T) {
	f, _ := controlFrame(t, NormalControl, Control, record.StepAnswer{Ask: uid(40), Answer: append([]byte("HFSNTPA\x00"), make([]byte, record.MaxStepAnswer-8)...)})
	wire, err := EncodeNormalFrame(f, minTakeoverMessage, takeoverCapability)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeNormalFrame(wire, minTakeoverMessage, takeoverCapability); err != nil {
		t.Fatal(err)
	}
	if most := HeaderSize + 28 + 128 + record.MaxStepControl; most > minTakeoverMessage {
		t.Fatalf("the largest body makes %d bytes", most)
	}
}

// No Endpoint offers 18, also when its Negotiator advertises it.
func TestNoEndpointOffersATakeoverSession(t *testing.T) {
	e := endpoint(t, normalConfig(t, 2, 18))
	if n, err := e.normalCapability(); err == nil {
		t.Fatalf("offers %+v", n)
	}
	if b := firstFrame(t, e, Control); len(b) != 0 {
		t.Fatalf("sent %x", b)
	}
}

// greet sends a control HELLO with features to e as peer 2 and returns what e answers.
func greet(t *testing.T, e *Endpoint, session byte, c NormalCapability) []byte {
	t.Helper()
	body, err := EncodeNormalGreeting(NormalGreeting{Revision: e.cfg.Registry.Revision(), Limits: Limits{Message: 1 << 20, Queue: 8, Bytes: 4 << 20, Operations: 8}, Cluster: e.cfg.Identity.Cluster, Capability: c})
	if err != nil {
		t.Fatal(err)
	}
	hello, err := EncodeNormalFrame(Frame{Kind: Hello, Class: Control, Connection: uid(session), Source: uid(2), SourceIncarnation: uid(102), Destination: e.cfg.Identity.Node, Correlation: uid(session + 1), Body: body}, MaxMessage, c)
	if err != nil {
		t.Fatal(err)
	}
	addr, err := e.Address()
	if err != nil {
		t.Fatal(err)
	}
	dialer := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP("127.0.0.2")}, Timeout: 3 * time.Second}
	conn, err := dialer.DialContext(context.Background(), "tcp", addr.String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Write(hello); err != nil {
		t.Fatal(err)
	}
	b, _ := readRaw(conn, MaxMessage)
	return b
}

// A node that does not know the takeover session refuses its greeting and keeps the normal
// session that it has with the same peer.
func TestTakeoverGreetingLeavesTheNormalSession(t *testing.T) {
	for _, features := range []uint64{3, 7, 15} {
		a, b := endpoint(t, normalConfig(t, 2, features)), endpoint(t, normalConfig(t, 3, features))
		c, d := connect(t, a, b, Control)
		if got := greet(t, b, 50, takeoverCapability); len(got) != 0 {
			t.Fatalf("features %d answered %x", features, got)
		}
		ready := sessionControl(t, c, record.SessionReady{Local: record.Hash{1}, Peer: record.Hash{2}})
		if err := c.SendNormal(t.Context(), ready); err != nil {
			t.Fatalf("features %d: the normal session is gone: %v", features, err)
		}
		if got := receiveWire(t, d); !bytes.Equal(got, ready) {
			t.Fatalf("features %d: another frame", features)
		}
	}
}

// The refusal is that of the features: the same greeting with 3 is answered.
func TestGreetIsAnsweredOtherwise(t *testing.T) {
	e := endpoint(t, normalConfig(t, 3, 3))
	b := greet(t, e, 50, runtimeCapability)
	if len(b) < HeaderSize || Kind(binary.BigEndian.Uint16(b[12:])) != Hello {
		t.Fatalf("no answer to a normal greeting: %x", b)
	}
}
