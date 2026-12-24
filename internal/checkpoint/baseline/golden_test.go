package baseline

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

// Versions 1 and 2 have the bytes that they had before version 3 (task 9d5, slice 6c6). The
// hashes were taken from the software before the slice.
func TestReceiptFloorKeepsVersions1And2(t *testing.T) {
	first, _ := made(t)
	b, _, _ := second(t, claimRetired)
	ranged, _ := manifestOf(t, b)
	for _, v := range []struct {
		name string
		raw  []byte
		want string
	}{{"version 1", first, goldenFirst}, {"version 2", ranged, goldenSecond}} {
		sum := sha256.Sum256(v.raw)
		if got := hex.EncodeToString(sum[:]); got != v.want {
			t.Errorf("%s: %d bytes with hash %s", v.name, len(v.raw), got)
		}
	}
}

const (
	goldenFirst  = "aa6e5415811266e2a9be03b2919d2a8b5dd5aa7b8dfece18273e03c4b8141f29"
	goldenSecond = "cc5974a2c04f2fb703deddac97dda4eaf74f5e0a4b528d9e8498d92b7cb635ca"
)
