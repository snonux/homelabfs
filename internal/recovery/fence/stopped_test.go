package fence

import "testing"

// Stopped closes with the first Stop, and a second Stop changes nothing.
func TestParticipantStopped(t *testing.T) {
	p := &Participant{halt: make(chan struct{})}
	select {
	case <-p.Stopped():
		t.Fatal("stopped before Stop")
	default:
	}
	p.Stop()
	p.Stop()
	select {
	case <-p.Stopped():
	default:
		t.Fatal("not closed by Stop")
	}
	if _, err := p.Admit(); err == nil {
		t.Fatal("admitted after Stop")
	}
}
