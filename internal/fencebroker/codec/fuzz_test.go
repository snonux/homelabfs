package codec

import (
	"bytes"
	"crypto/ed25519"
	"testing"
)

// Each decoder either refuses its input or accepts bytes that re-encode
// identically: there is exactly one encoding of every accepted value.

func FuzzDecodeRequest(f *testing.F) {
	f.Add(mustRequest(f, fixtureRequest1(f)), Form1)
	f.Add(mustRequest(f, fixtureRequest2(f)), Form2)
	f.Fuzz(func(t *testing.T, data []byte, form uint8) {
		r, err := DecodeRequest(data, form)
		if err != nil {
			return
		}
		again, err := EncodeRequest(r)
		if err != nil || !bytes.Equal(again, data) {
			t.Fatalf("accepted request does not re-encode identically: %v", err)
		}
	})
}

func FuzzDecodeAttestation(f *testing.F) {
	f.Add(mustSigned(f, fixtureBody(f, fixtureRequest1(f)), brokerKey), Form1)
	f.Add(mustSigned(f, fixtureBody(f, fixtureRequest2(f)), brokerKey), Form2)
	f.Fuzz(func(t *testing.T, data []byte, form uint8) {
		s, err := DecodeAttestation(data, form)
		if err != nil {
			return
		}
		body, err := encodeBody(s.Body)
		if err != nil || !bytes.Equal(body, s.BodyBytes) || !bytes.Equal(data[:len(body)], body) {
			t.Fatalf("accepted attestation body does not re-encode identically: %v", err)
		}
	})
}

func FuzzDecodeAllowlist(f *testing.F) {
	b, _ := mustAllowlist(f)
	f.Add(b)
	f.Fuzz(func(t *testing.T, data []byte) {
		a, err := DecodeAllowlist(data)
		if err != nil {
			return
		}
		again, err := EncodeAllowlist(a)
		if err != nil || !bytes.Equal(again, data) {
			t.Fatalf("accepted allowlist does not re-encode identically: %v", err)
		}
	})
}

func FuzzOpenRecordedStop(f *testing.F) {
	f.Add(mustRecorded(f, fixtureStop(f)))
	f.Add(mustRecorded(f, fixtureRestart(f)))
	f.Add(mustRecorded(f, atCold(fixtureLater(f))))
	pub := brokerKey.Public().(ed25519.PublicKey)
	f.Fuzz(func(t *testing.T, data []byte) {
		s, err := OpenRecordedStop(data, pub)
		if err != nil {
			return
		}
		if again, err := SignRecordedStop(s, brokerKey); err != nil || !bytes.Equal(again, data) {
			t.Fatalf("accepted recorded stop does not re-encode identically: %v", err)
		}
	})
}
