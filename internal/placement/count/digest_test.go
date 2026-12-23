package count

import (
	"crypto/sha256"
	"encoding/binary"
	"runtime"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// digestOf is the specified digest of identities given in (domain, serial)
// order.
func digestOf(ids ...Identity) record.Hash {
	var b []byte
	for _, id := range ids {
		b = append(b, id.Domain[:]...)
		b = binary.BigEndian.AppendUint64(b, id.Serial)
	}
	return sha256.Sum256(b)
}

// The digest is that of the sorted identity set whatever order the charges
// arrive in, also when a later summary follows more charges.
func TestDigestDoesNotDependOnTheChargeOrder(t *testing.T) {
	c, err := NewCounter(launchB, []record.UUID{domainB, domainC}, at(100, 0), Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Register(closureX, members); err != nil {
		t.Fatal(err)
	}
	want := func(last uint64, bucket uint64, ids ...Identity) {
		t.Helper()
		_, s := summarize(t, c, launchB, last)
		if b := bucketByID(t, s, bucket); b.Digest != digestOf(ids...) || b.Identities != uint32(len(ids)) {
			t.Fatalf("bucket %d: %d identities, digest %x", bucket, b.Identities, b.Digest)
		}
	}
	chargeOne(t, c, domainB, 3, 100, volA)
	chargeOne(t, c, domainB, 5, 100, volA)
	want(104, 100, Identity{domainB, 3}, Identity{domainB, 5})
	chargeOne(t, c, domainC, 1, 100, volA) // still in order
	want(104, 100, Identity{domainB, 3}, Identity{domainB, 5}, Identity{domainC, 1})
	chargeOne(t, c, domainB, 4, 100, volA) // out of order
	chargeOne(t, c, domainC, 2, 100, volA)
	want(104, 100, Identity{domainB, 3}, Identity{domainB, 4}, Identity{domainB, 5}, Identity{domainC, 1}, Identity{domainC, 2})
}

// A summary of identities charged in order costs the same however many there
// are: it copies, sorts and hashes none of them. The bound is on bytes
// allocated, so it does not depend on the machine's speed.
func TestSummaryCostDoesNotGrowWithTheIdentities(t *testing.T) {
	c := newCounter(t, launchB, 100, Config{})
	const n = 20000
	for i := range uint64(n) {
		chargeOne(t, c, domainB, i+1, 100+i%5, volA)
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, s := summarize(t, c, launchB, 104)
	runtime.ReadMemStats(&after)
	if got := after.TotalAlloc - before.TotalAlloc; s.Requests() != n || got > 64<<10 {
		t.Fatalf("%d requests, %d bytes allocated for one summary", s.Requests(), got)
	}
}

// The identity credit is over all buckets and closures, and comes back when a
// bucket leaves the dedup horizon.
func TestIdentityCreditIsReleasedAtTheHorizon(t *testing.T) {
	c := newCounter(t, launchB, 100, Config{IdentityCredit: 3})
	chargeOne(t, c, domainB, 1, 100, volA)
	chargeOne(t, c, domainB, 2, 101, volA)
	chargeOne(t, c, domainB, 3, 101, volA)
	if o := chargeOne(t, c, domainB, 4, 102, volA); o != Flagged || c.Tracked() != 3 {
		t.Fatalf("over the credit: %v, tracked %d", o, c.Tracked())
	}
	if o := chargeOne(t, c, domainB, 5, 108, volA); o != Counted || c.Tracked() != 3 {
		t.Fatalf("one bucket expired: %v, tracked %d", o, c.Tracked())
	}
	if o := chargeOne(t, c, domainB, 3, 108, volA); o != Duplicate {
		t.Fatalf("a tracked identity of an older bucket: %v", o)
	}
}
