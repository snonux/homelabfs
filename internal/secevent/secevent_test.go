package secevent

import (
	"net/netip"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

func uid(n byte) fsapi.UUID { var u fsapi.UUID; u[15] = n; return u }

type clock struct{ now time.Time }

func (c *clock) Now() time.Time { return c.now }

func newSink(t *testing.T, c Config) (*Sink, *clock) {
	t.Helper()
	clk := &clock{now: time.Unix(1_800_000_000, 0)}
	c.Now = clk.Now
	s, err := NewSink(c)
	if err != nil {
		t.Fatal(err)
	}
	return s, clk
}

func event(n byte) Event {
	return Event{Reason: TransportStreamDenied, Cluster: uid(1), Peer: uid(n), PeerIncarnation: uid(n + 1), Volume: uid(0x11), Kind: 5, Direction: 1}
}

// TestEventHasNoPayloadField pins the structural guarantee: an Event has only
// fixed-size identifiers and small integers, so it cannot carry file contents,
// frame bodies, error text or credentials (Security.md "Log security events
// without logging file contents or credentials").
func TestEventHasNoPayloadField(t *testing.T) {
	ty := reflect.TypeOf(Event{})
	for i := range ty.NumField() {
		f := ty.Field(i)
		switch f.Type.Kind() {
		case reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		case reflect.Array:
			if f.Type != reflect.TypeOf(fsapi.UUID{}) && (f.Name != "Source" || f.Type != reflect.TypeOf([16]byte{})) {
				t.Fatalf("field %s is neither a UUID nor the source address: %v", f.Name, f.Type)
			}
		case reflect.Struct:
			if f.Type != reflect.TypeOf(time.Time{}) {
				t.Fatalf("field %s has struct type %v", f.Name, f.Type)
			}
		default:
			t.Fatalf("field %s has variable-size or opaque type %v", f.Name, f.Type)
		}
	}
}

func TestNewSinkBounds(t *testing.T) {
	for _, c := range []Config{
		{Capacity: 0, Burst: 1, Interval: time.Second},
		{Capacity: MaxCapacity + 1, Burst: 1, Interval: time.Second},
		{Capacity: 1, Burst: 0, Interval: time.Second},
		{Capacity: 1, Burst: MaxBurst + 1, Interval: time.Second},
		{Capacity: 1, Burst: 1, Interval: 0},
		{Capacity: 1, Burst: 1, Interval: MaxInterval + 1},
	} {
		if _, err := NewSink(c); err == nil {
			t.Fatalf("accepted %+v", c)
		}
	}
}

func TestRateLimitAndSuppressedCounts(t *testing.T) {
	s, clk := newSink(t, Config{Capacity: 16, Burst: 3, Interval: time.Second})
	for i := range 10 {
		s.Record(event(byte(i)))
	}
	st := s.Stats()
	if len(s.Snapshot()) != 3 || st.Recorded != 3 || st.Suppressed != 7 || st.SuppressedBy[TransportStreamDenied] != 7 {
		t.Fatalf("burst: %d events, %+v", len(s.Snapshot()), st)
	}
	clk.now = clk.now.Add(999 * time.Millisecond)
	s.Record(event(20))
	if s.Stats().Recorded != 3 {
		t.Fatal("window refilled early")
	}
	clk.now = clk.now.Add(time.Millisecond)
	for i := range 5 {
		s.Record(event(byte(30 + i)))
	}
	if st := s.Stats(); st.Recorded != 6 || st.Suppressed != 10 {
		t.Fatalf("second window: %+v", st)
	}
	// A clock that steps backwards never refills the budget.
	clk.now = clk.now.Add(-time.Hour)
	s.Record(event(40))
	if s.Stats().Recorded != 6 {
		t.Fatal("backwards clock refilled the budget")
	}
}

func TestRingKeepsNewestAndStamps(t *testing.T) {
	s, clk := newSink(t, Config{Capacity: 2, Burst: 10, Interval: time.Second})
	for i := range 4 {
		clk.now = clk.now.Add(time.Millisecond)
		s.Record(event(byte(i)))
	}
	got := s.Snapshot()
	if len(got) != 2 || got[0].Peer != uid(2) || got[1].Peer != uid(3) || !got[1].At.Equal(clk.now) {
		t.Fatalf("ring %+v", got)
	}
	if st := s.Stats(); st.Overwritten != 2 || st.Recorded != 4 {
		t.Fatalf("stats %+v", st)
	}
	got[0].Peer = uid(0x99)
	if s.Snapshot()[0].Peer != uid(2) {
		t.Fatal("snapshot aliases the ring")
	}
}

func TestInvalidReasonRejected(t *testing.T) {
	s, _ := newSink(t, Config{Capacity: 4, Burst: 4, Interval: time.Second})
	for _, r := range []Reason{0, reasonEnd, 255} {
		e := event(1)
		e.Reason = r
		s.Record(e)
	}
	if st := s.Stats(); st.Recorded != 0 || st.Invalid != 3 || len(s.Snapshot()) != 0 {
		t.Fatalf("invalid reasons recorded: %+v", st)
	}
	if Reason(0).Valid() || reasonEnd.Valid() || !TransportStreamDenied.Valid() {
		t.Fatal("Valid")
	}
}

func TestNilHookIsNoop(t *testing.T) {
	var h Hook
	h.Emit(event(1)) // must not panic
	s, _ := newSink(t, Config{Capacity: 4, Burst: 4, Interval: time.Second})
	h = s.Record
	h.Emit(event(1))
	if len(s.Snapshot()) != 1 {
		t.Fatal("hook did not reach sink")
	}
}

func TestStringIsFixedFieldsOnly(t *testing.T) {
	got := event(0x22).String()
	for _, want := range []string{"reason=transport-stream-denied", "cluster=", "peer=", "volume=", "kind=5"} {
		if !strings.Contains(got, want) {
			t.Fatalf("%q lacks %q", got, want)
		}
	}
	e := event(1)
	e.Reason = 200
	if !strings.Contains(e.String(), "reason=invalid(200)") {
		t.Fatal(e.String())
	}
}

func TestConcurrentRecord(t *testing.T) {
	s, _ := newSink(t, Config{Capacity: 8, Burst: 50, Interval: time.Minute})
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range 20 {
				s.Record(event(byte(i*20 + j)))
			}
		}()
	}
	wg.Wait()
	if st := s.Stats(); st.Recorded != 50 || st.Suppressed != 110 || len(s.Snapshot()) != 8 {
		t.Fatalf("%+v", st)
	}
}

// The rendering names an address and a user only where the event is about one.
func TestSourceAndUserAreRendered(t *testing.T) {
	plain := event(1).String()
	if strings.Contains(plain, "source=") || strings.Contains(plain, "uid=") {
		t.Fatal(plain)
	}
	for _, a := range []string{"10.0.0.7", "fd78::7"} {
		e := Event{Reason: TransportSourceRefused, Source: SourceOf(netip.MustParseAddr(a))}
		if !strings.HasSuffix(e.String(), " source="+a) {
			t.Fatal(e)
		}
	}
	if e := (Event{Reason: AdminPeerRefused}); !strings.HasSuffix(e.String(), " uid=0") {
		t.Fatal(e)
	}
	if SourceOf(netip.Addr{}) != ([16]byte{}) {
		t.Fatal("no address has a source")
	}
}
