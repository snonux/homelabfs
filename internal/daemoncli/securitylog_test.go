package daemoncli

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/secevent"
)

type securityTold struct {
	Reason, Peer string
	New, Total   uint64
}

func toldOf(t *testing.T, b *bytes.Buffer) (out []securityTold) {
	t.Helper()
	for d := json.NewDecoder(b); d.More(); {
		var one securityTold
		if err := d.Decode(&one); err != nil {
			t.Fatal(err)
		}
		out = append(out, one)
	}
	b.Reset()
	return out
}

// A node that floods the log hides neither another node nor another kind of refusal, and no event gets lost.
func TestSecurityLog(t *testing.T) {
	var b bytes.Buffer
	l := newSecurityLog(slog.New(slog.NewJSONHandler(&b, nil)))
	l.record(secevent.Event{Reason: secevent.TakeoverAskRefused, Peer: uuidN(3)})
	var all sync.WaitGroup
	for range 8 {
		all.Go(func() {
			for range 1000 {
				l.record(secevent.Event{Reason: secevent.TransportStreamDenied, Peer: uuidN(2)})
			}
		})
	}
	all.Wait()
	l.record(secevent.Event{Reason: secevent.TakeoverAskRefused, Peer: uuidN(2)})
	l.record(secevent.Event{Peer: uuidN(2)}) // no reason
	l.tell()
	got := toldOf(t, &b)
	want := []securityTold{{"transport-stream-denied", uuidN(2).String(), 8000, 8000}, {"takeover-ask-refused", uuidN(2).String(), 1, 1}, {"takeover-ask-refused", uuidN(3).String(), 1, 1}}
	if len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("%+v", got)
	}
	if l.tell(); len(toldOf(t, &b)) != 0 {
		t.Fatal("told twice")
	}
	l.record(secevent.Event{Reason: secevent.TakeoverAskRefused, Peer: uuidN(3)})
	l.tell()
	if got := toldOf(t, &b); len(got) != 1 || got[0] != (securityTold{"takeover-ask-refused", uuidN(3).String(), 1, 2}) {
		t.Fatalf("%+v", got)
	}
}

// The memory has an end, whoever comes, and beyond it the events are still counted.
func TestSecurityLogIsBounded(t *testing.T) {
	var b bytes.Buffer
	l := newSecurityLog(slog.New(slog.NewJSONHandler(&b, nil)))
	const nodes = 200
	for i := range nodes {
		for _, r := range []secevent.Reason{secevent.TransportStreamDenied, secevent.TakeoverAskRefused} {
			l.record(secevent.Event{Reason: r, Peer: uuidN(byte(i + 1))})
		}
	}
	l.tell()
	var sum uint64
	got := toldOf(t, &b)
	for _, one := range got {
		sum += one.New
	}
	if len(got) != len(l.counts) || len(got) > maxSecurityLines+2 || sum != 2*nodes {
		t.Fatalf("%d lines of %d, %d events", len(got), len(l.counts), sum)
	}
}
