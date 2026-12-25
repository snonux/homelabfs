package transport

import (
	"bytes"
	"encoding/hex"
	"os"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// framesBefore is, for each features value that existed before the takeover session, its
// greeting and one frame of kinds that it admits.
func framesBefore(t *testing.T) (frames [][]byte, features []NormalCapability) {
	t.Helper()
	add := func(b []byte, err error, c NormalCapability) {
		if err != nil {
			t.Fatal(err)
		}
		frames, features = append(frames, b), append(features, c)
	}
	for _, c := range []NormalCapability{runtimeCapability, transactionCapability, orderCapability} {
		body, err := EncodeNormalGreeting(NormalGreeting{Revision: 7, Limits: Limits{Message: 1 << 20, Queue: 64, Bytes: 4 << 20, Operations: 64}, Cluster: uid(1), Capability: c})
		if err != nil {
			t.Fatal(err)
		}
		hello := Frame{Kind: Hello, Class: Control, Connection: uid(11), Source: uid(12), SourceIncarnation: uid(13), Destination: uid(14), Correlation: uid(16), Body: body}
		b, err := EncodeNormalFrame(hello, MaxMessage, c)
		add(b, err, c)
		payloads := []any{record.Cancel{Operation: uid(30)}}
		if c.Features >= 7 {
			payloads = append(payloads, transactionPayloads()...)
		}
		if c.Features >= 15 {
			payloads = append(payloads, record.OrderKnown{Order: uid(0x70)})
		}
		for _, p := range payloads {
			f, _ := controlFrame(t, NormalControl, Live, p)
			b, err := EncodeNormalFrame(f, MaxMessage, c)
			add(b, err, c)
		}
		f, _ := controlFrame(t, NormalControl, Control, record.SessionReady{Local: record.Hash{1}, Peer: record.Hash{2}})
		b, err = EncodeNormalFrame(f, MaxMessage, c)
		add(b, err, c)
	}
	return frames, features
}

// testdata/frames_before_takeover.txt was written by the code of bfc46988, the last commit
// without features 18: one whole frame in hex per line. Never write it anew.
func TestFramesAreTheBytesOfBefore(t *testing.T) {
	recorded, err := os.ReadFile("testdata/frames_before_takeover.txt")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Fields(string(recorded))
	frames, features := framesBefore(t)
	if len(lines) != len(frames) || len(frames) < 20 {
		t.Fatalf("%d recorded, %d frames", len(lines), len(frames))
	}
	for i, got := range frames {
		want, err := hex.DecodeString(lines[i])
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("frame %d, features %d: other bytes than before", i, features[i].Features)
		}
		if f, err := DecodeNormalFrame(want, MaxMessage, features[i]); err != nil || !bytes.Equal(f.Body, want[HeaderSize:]) {
			t.Errorf("frame %d, features %d: read otherwise than before: %v", i, features[i].Features, err)
		}
	}
}
