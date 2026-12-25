package transport

// For the review of T6 slice 6i-4: package transport_test serves a real session with the participant's own
// function, which this package cannot import (REVIEW-ad5-t6-5.md, part 19).

import (
	"encoding/binary"
	"testing"

	"git.buetow.org/homelabfs/internal/secevent"
)

// ReviewPair is a session that one endpoint dialled to the other, and the security
// events of the one that accepted it. The read timeout is 5 s.
func ReviewPair(t *testing.T, events secevent.Hook) (mine, theirs *TakeoverSession) {
	t.Helper()
	ends := make([]*Endpoint, 2)
	for i := range ends {
		cfg := takeoverConfig(t, byte(2+i), byte(12+i))
		if i == 1 {
			cfg.SecurityEvents = events
		}
		ends[i] = endpoint(t, cfg)
	}
	return openTakeover(t, ends[0], ends[1])
}

// ReviewFrame is body as a whole frame of s, with every sum and identity right, whatever the body says.
func ReviewFrame(t *testing.T, s *TakeoverSession, body []byte) []byte {
	t.Helper()
	id, c := s.c.endpoint.cfg.Identity, s.c
	f := Frame{Kind: NormalControl, Class: c.class, Session: c.session, Connection: c.connection, Source: id.Node, SourceIncarnation: id.Incarnation,
		Destination: c.peer, DestinationIncarnation: c.peerInc, Binding: uid(20), Correlation: uid(21), Body: body}
	b, err := Encode(standIn(f), MaxMessage)
	if err != nil {
		t.Fatal(err)
	}
	binary.BigEndian.PutUint16(b[8:], 3)
	binary.BigEndian.PutUint16(b[12:], uint16(NormalControl))
	return b
}

// ReviewWrite puts bytes on the wire past every check of the sender.
func ReviewWrite(s *TakeoverSession, b []byte) error { _, err := s.c.raw.Write(b); return err }
