package record

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"testing"
)

// The bytes of minor 7 on a disk, pinned (REVIEW-ad5-t15.md, "The cut end"): nobody may change them without a new minor.
func TestReviewT15TheBytesOfCutEnds(t *testing.T) {
	r, p := closeWithCuts(t)
	raw, err := EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	p.Cuts = nil
	r.Payload = p
	plain, err := EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	// Behind the bytes of the report without them: the count, then stream (104), sequence, length and hash.
	if got, want := len(raw)-len(plain), 4+104+8+8+32; got != want {
		t.Fatalf("%d bytes more, want %d", got, want)
	}
	sum := sha256.Sum256(raw)
	if got := hex.EncodeToString(sum[:]); got != "2c8b7f03ac5691b9779252644ab0b80feb6d1b0e668d09329f072fc8e109bdd3" {
		t.Errorf("other bytes: %s", got)
	}
	for _, minor := range []uint16{0, 1, 5, 6, 8} { // the frame under each other version
		other := append([]byte(nil), raw...)
		binary.BigEndian.PutUint16(other[10:], minor)
		_, err := DecodeNormal(other)
		var e *Error
		if !errors.As(err, &e) {
			t.Errorf("minor %d: %v", minor, err)
		}
	}
	for n := range raw { // cut anywhere it is torn or refused, never another report
		if _, err := DecodeNormal(raw[:n]); err == nil {
			t.Fatalf("%d bytes are taken", n)
		}
	}
}
