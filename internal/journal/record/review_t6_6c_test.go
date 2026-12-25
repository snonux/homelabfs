package record

// Independent review of T6 slice 6c, the refusals by name
// (docs/spec/Takeover/12-participant-messages.md, "Refusals"). See REVIEW-ad5-t6.md.

import (
	"bytes"
	"math"
	"math/rand/v2"
	"strings"
	"testing"
)

// waits lists the only pairs after which an asker may send the same request again by itself.
func waits(verdict uint8, reason uint16) bool {
	return verdict == StepBusy && reason == 0 || verdict == StepNotYet && reason >= 1 && reason <= 5
}

// Every verdict with many reasons, as the fields of a body and through the codec: what the reader
// makes of it is a wait or another launch only for the pairs that the table has.
func TestReviewT66cEveryPair(t *testing.T) {
	_, back := stepHeader()
	reasons := []uint16{0x100, 0x101, 0x201, 0x8001, math.MaxUint16 - 1, math.MaxUint16}
	for r := range uint16(64) {
		reasons = append(reasons, r)
	}
	taken := 0
	for v := range 256 {
		for _, reason := range reasons {
			for _, r := range []StepRefusal{stepRefusal(uint8(v), reason), fullRefusal(uint8(v), reason)} {
				verdict, n, known := r.Read()
				switch {
				case verdict < StepBusy || verdict > StepOtherLaunch:
					t.Fatalf("%d.%d is read as verdict %d", v, reason, verdict)
				case (verdict == StepBusy || verdict == StepNotYet) != waits(uint8(v), reason):
					t.Fatalf("%d.%d is read as %d.%d", v, reason, verdict, n)
				case verdict == StepOtherLaunch && (v != int(StepOtherLaunch) || reason != 0):
					t.Fatalf("%d.%d is another launch", v, reason)
				case verdict == StepNever && v != int(StepNever):
					t.Fatalf("%d.%d is NEVER", v, reason)
				case !known && verdict != StepNever && (verdict != StepPerson || n != 0):
					t.Fatalf("%d.%d is not known, and read as %d.%d", v, reason, verdict, n)
				case known && (verdict != uint8(v) || n != reason):
					t.Fatalf("%d.%d is known as %d.%d", v, reason, verdict, n)
				case r.Name() == "" || !known && !strings.Contains(r.Name(), "unknown"):
					t.Fatalf("%d.%d has the name %q", v, reason, r.Name())
				}
				b, err := EncodeControl(NormalControl{Header: back, Payload: r})
				if err != nil {
					continue
				}
				c, err := DecodeControl(b)
				if err != nil {
					t.Fatal(err)
				}
				got, ok := c.Payload.(StepRefusal)
				if !ok || got.Verdict != r.Verdict || got.Reason != r.Reason {
					t.Fatalf("%d.%d came as %+v", v, reason, c.Payload)
				}
				taken++
			}
		}
	}
	if taken < 1000 {
		t.Fatal("hardly any body was taken:", taken)
	}
}

// A refusal that was cut or changed, with a checksum that fits again, is an error or a refusal, never
// an answer. (Without the checksum every such change is an error.)
func TestReviewT66cChangedBytes(t *testing.T) {
	_, back := stepHeader()
	rng := rand.New(rand.NewPCG(6, 3))
	refusals, broken := 0, 0
	for _, r := range []StepRefusal{fullRefusal(StepBusy, 0), fullRefusal(StepNotYet, StepNotShown), fullRefusal(StepNotYet, 1),
		fullRefusal(StepNever, StepNeverRevision), fullRefusal(StepPerson, StepPersonRefused), fullRefusal(StepPerson, StepPersonRevisionAhead), fullRefusal(StepOtherLaunch, 0)} {
		b, err := EncodeControl(NormalControl{Header: back, Payload: r})
		if err != nil {
			t.Fatal(err)
		}
		look := func(b []byte) {
			if _, err := DecodeControl(b); err == nil {
				t.Fatalf("%s was changed, and is taken", r.Name())
			}
			if len(b) < 4 {
				return
			}
			fixCRC(b)
			c, err := DecodeControl(b)
			if err != nil {
				broken++
				return
			}
			got, ok := c.Payload.(StepRefusal)
			if !ok {
				if StepControl(c.Payload) {
					t.Fatalf("%s became %T", r.Name(), c.Payload)
				}
				return // of another kind, which no asker waits for
			}
			refusals++
			if v, _, known := got.Read(); !known && v != StepPerson && v != StepNever {
				t.Fatalf("%s became %s", r.Name(), got.Name())
			}
		}
		for n := range b {
			look(bytes.Clone(b[:n]))
			for x := 1; x < 256; x++ {
				other := bytes.Clone(b)
				other[n] ^= byte(x)
				look(other)
			}
		}
		for range 5000 { // two places at once: the kind and something else
			other := bytes.Clone(b)
			for range 2 + rng.IntN(3) {
				other[rng.IntN(len(b))] = byte(rng.IntN(256))
			}
			look(other)
		}
		look(append(bytes.Clone(b), 0))
		body := b[24 : len(b)-4]
		for _, kind := range []uint16{49, 50, 51} { // cut, in a frame that is whole
			for n := range body {
				cut, err := normalEnvelope("HFSNCTL\x00", kind, body[:n])
				if err != nil {
					t.Fatal(err)
				}
				if c, err := DecodeControl(cut); err == nil {
					t.Fatalf("%s, %d bytes of kind %d, is %+v", r.Name(), n, kind, c.Payload)
				}
			}
		}
	}
	t.Logf("%d still refusals, %d broken", refusals, broken)
	if refusals == 0 || broken == 0 {
		t.Fatal("nothing was looked at")
	}
}
