package count

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func uid(b byte) record.UUID {
	var u record.UUID
	for i := range u {
		u[i] = b
	}
	return u
}

func hashOf(b byte) record.Hash {
	var h record.Hash
	for i := range h {
		h[i] = b
	}
	return h
}

// at returns the wall time `sec` seconds into bucket `bucket`.
func at(bucket uint64, sec int64) record.Time {
	return record.Time{Seconds: int64(bucket)*BucketSeconds + sec}
}

var (
	closureX  = uid(0x11)
	sessionX  = uid(0x71)
	volA      = uid(0x21)
	volB      = uid(0x22)
	members   = []record.UUID{volA, volB}
	authority = hashOf(0xa1)
	domainA   = uid(0x31)
	domainB   = uid(0x32)
	domainC   = uid(0x33)
	launchA   = record.Launch{Node: uid(0x41), Incarnation: uid(0x51)}
	launchB   = record.Launch{Node: uid(0x42), Incarnation: uid(0x52)}
	launchC   = record.Launch{Node: uid(0x43), Incarnation: uid(0x53)}
	launchB2  = record.Launch{Node: uid(0x42), Incarnation: uid(0x62)}
)

func domainOf(l record.Launch) record.UUID {
	switch l.Node {
	case launchA.Node:
		return domainA
	case launchB.Node:
		return domainB
	}
	return domainC
}

// newCounter opens admission exactly at the start of bucket `opened`, so
// Started == opened.
func newCounter(t testing.TB, l record.Launch, opened uint64, cfg Config) *Counter {
	t.Helper()
	c, err := NewCounter(l, []record.UUID{domainOf(l)}, at(opened, 0), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Register(closureX, members); err != nil {
		t.Fatal(err)
	}
	return c
}

// header is the control header from reporter `from` to collector A.
func header(from record.Launch) record.ControlHeader {
	h := record.ControlHeader{Authority: authority, Closure: closureX, Sender: from, Receiver: launchA, Session: sessionX}
	if from == launchA {
		h.Session = launchA.Incarnation
	}
	return h
}

func chargeOne(t testing.TB, c *Counter, domain record.UUID, serial, bucket uint64, vols ...record.UUID) Outcome {
	t.Helper()
	o, err := c.Charge(Admission{Identity: Identity{domain, serial}, Closure: closureX, Volumes: vols, Bucket: bucket})
	if err != nil {
		t.Fatalf("charge %x/%d: %v", domain[:1], serial, err)
	}
	return o
}

func summarize(t testing.TB, c *Counter, from record.Launch, last uint64) ([]byte, Summary) {
	t.Helper()
	frame, s, err := c.Summarize(header(from), closureX, last, at(last+1, 1))
	if err != nil {
		t.Fatalf("summarize %d: %v", last, err)
	}
	return frame, s
}

func bucketByID(t testing.TB, s Summary, id uint64) Bucket {
	t.Helper()
	for _, b := range s.Buckets {
		if b.ID == id {
			return b
		}
	}
	t.Fatalf("bucket %d not in window %d..%d", id, s.First, s.Last)
	return Bucket{}
}

func volumeCount(b Bucket, v record.UUID) uint32 {
	for _, c := range b.Volumes {
		if c.Volume == v {
			return c.Requests
		}
	}
	return 0
}
